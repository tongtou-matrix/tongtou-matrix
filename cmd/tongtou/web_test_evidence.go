package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
)

type localTestEvidence struct {
	ID                        string        `json:"id"`
	ProcessID                 string        `json:"process_id"`
	WorktreeSHA256            string        `json:"worktree_sha256"`
	EvidenceClass             string        `json:"evidence_class"`
	EvidenceKind              string        `json:"evidence_kind,omitempty"`
	VerificationStatus        string        `json:"verification_status,omitempty"`
	SeparateFromModelOpinions bool          `json:"separate_from_model_opinions"`
	Preset                    string        `json:"preset"`
	State                     string        `json:"state"`
	StartedAt                 time.Time     `json:"started_at"`
	DurationMS                int64         `json:"duration_ms"`
	ExitCode                  int           `json:"exit_code"`
	Passed                    bool          `json:"passed"`
	HasSkips                  bool          `json:"has_skips"`
	GoTest                    *goTestCounts `json:"go_test,omitempty"`
	HeadSHA                   string        `json:"head_sha"`
	DiffSHA256                string        `json:"diff_sha256"`
	PostHeadSHA               string        `json:"post_head_sha"`
	PostDiffSHA256            string        `json:"post_diff_sha256"`
	TreeUnchanged             bool          `json:"tree_unchanged"`
	OutputTail                string        `json:"output_tail"`
	SealedSHA16               string        `json:"sealed_sha16"`
}

func presetEvidenceKind(preset string) string {
	if preset == "go_vet" {
		return "static_check"
	}
	return "unit_test"
}

func (ev localTestEvidence) effectiveKind() string {
	if ev.EvidenceKind != "" {
		return ev.EvidenceKind
	}
	return presetEvidenceKind(ev.Preset)
}

func (ev localTestEvidence) effectiveStatus() string {
	if ev.State != "passed" || ev.ExitCode != 0 || ev.GoTest.failed() {
		return "FAIL"
	}
	if !ev.TreeUnchanged {
		return "STALE"
	}
	if ev.HasSkips || ev.GoTest.gap() {
		return "EVIDENCE_GAP"
	}
	return ev.VerificationStatus
}

type localPreset struct {
	Preset         string `json:"preset"`
	CommandSummary string `json:"command_summary"`
	Recommended    bool   `json:"recommended"`
	marker         string
	argv           []string
}

func localPresets() []localPreset {
	preset := func(name, marker string, argv ...string) localPreset {
		return localPreset{Preset: name, marker: marker, argv: argv, CommandSummary: strings.Join(argv, " ")}
	}
	return []localPreset{
		preset("go_test", "go.mod", "go", "test", "-json", "-count=1", "./..."),
		preset("go_test_race", "go.mod", "go", "test", "-race", "-json", "-count=1", "./..."),
		preset("go_vet", "go.mod", "go", "vet", "./..."),
		preset("npm_test", "package.json", "npm", "test"),
		preset("pytest", "pyproject.toml", "pytest", "-q"),
		preset("cargo_test", "Cargo.toml", "cargo", "test"),
	}
}

func (a *webApp) serveTestRun(w http.ResponseWriter, r *http.Request) {
	if !a.allowAutonomousWrite(w, r) {
		return
	}
	store, err := autonomousStoreForState(a.autonomousStateDir())
	if err != nil || store.PrivilegedDisabled || isPrivilegedDisabledEnv() {
		worktreeError(w, 403, "privileged_disabled")
		return
	}
	var in struct {
		Confirmed bool   `json:"confirmed"`
		Preset    string `json:"preset"`
		Timeout   int    `json:"timeout_seconds"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !in.Confirmed {
		worktreeError(w, 400, "confirmation_required")
		return
	}
	if in.Timeout < 0 || in.Timeout > 300 {
		worktreeError(w, 400, "invalid_timeout")
		return
	}
	if in.Timeout == 0 {
		in.Timeout = 120
	}
	for _, preset := range localPresets() {
		if in.Preset != preset.Preset {
			continue
		}
		dir := a.testWorktree(w, r)
		if dir == "" {
			return
		}
		a.startTest(w, r, &localTestRun{
			proc: managedProcess{Kind: "test_evidence", Worktree: dir, Preset: preset.Preset, CommandSummary: preset.CommandSummary},
			argv: preset.argv, timeout: time.Duration(in.Timeout) * time.Second, generation: store.StopGeneration,
		})
		return
	}
	worktreeError(w, 400, "invalid_preset")
}

// Require a server binding. A parallel tab without a thread may also
// select a linked checkout registered by the current repository.
func (a *webApp) testWorktree(w http.ResponseWriter, r *http.Request) string {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["worktree"]) > 1 || len(q["thread_id"]) > 1 {
		worktreeError(w, 400, "invalid_binding")
		return ""
	}
	s := a.studio
	s.mu.RLock()
	dir, status, err := s.studioBoundWorktreeLocked(r)
	s.mu.RUnlock()
	if err == nil {
		return dir
	}
	raw := q.Get("worktree")
	if raw != "" && q.Get("thread_id") == "" && a.parallelTestTree(r.Context(), raw) {
		return raw
	}
	worktreeError(w, status, "worktree_unavailable")
	return ""
}

func (a *webApp) parallelTestTree(ctx context.Context, dir string) bool {
	if checked, err := a.studio.validateWorkspacePath(dir); err != nil || checked != dir {
		return false
	}
	if a.runner.tabSelected(dir) {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	trees, err := a.studio.worktreeSnapshot(ctx, "")
	if err != nil {
		return false
	}
	for _, tree := range trees {
		if tree.Path == dir {
			root, err := worktreeGit(ctx, dir, "rev-parse", "--show-toplevel")
			if err != nil || worktreePath(root) != dir {
				return false
			}
			common, err := worktreeGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
			if err != nil {
				return false
			}
			bound, err := worktreeGit(ctx, a.studio.getWorkspace(), "rev-parse", "--path-format=absolute", "--git-common-dir")
			return err == nil && common == bound
		}
	}
	return false
}

func (a *webApp) serveTestEvidence(w http.ResponseWriter, r *http.Request) {
	dir := a.testWorktree(w, r)
	if dir == "" {
		return
	}
	presets := localPresets()
	for i, p := range presets {
		info, err := os.Lstat(filepath.Join(dir, p.marker))
		presets[i].Recommended = err == nil && info.Mode().IsRegular()
	}
	evidence, err := a.runner.readEvidence(a.autonomousStateDir(), dir)
	if err != nil {
		worktreeError(w, 500, "evidence_unavailable")
		return
	}
	jsonReply(w, map[string]any{"worktree": dir, "presets": presets, "evidence": evidence})
}

type testTree struct{ head, diff string }

// Stream exact bytes (including NULs and trailing LF) into one digest.
// No truncation of a large binary diff, no inherited GIT_DIR or index.
func snapshotTestTree(parent context.Context, dir string) (testTree, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if !realWorktreeDir(dir) {
		return testTree{}, errState
	}
	head, err := worktreeGit(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil || (len(head) != 40 && len(head) != 64) {
		return testTree{}, errState
	}
	sum := sha256.New()
	for _, args := range [][]string{{"status", "--porcelain=v1", "-z"}, {"diff", "--no-ext-diff", "--binary", "HEAD"}} {
		opts := []string{"--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "protocol.allow=never"}
		cmd := exec.CommandContext(ctx, "git", append(opts, args...)...)
		cmd.Dir, cmd.Stdout = dir, sum
		cmd.Env = append(testCommandEnv(), "LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0")
		configureSubprocessGroup(cmd)
		if err := cmd.Run(); err != nil {
			return testTree{}, err
		}
	}
	check, err := worktreeGit(ctx, dir, "rev-parse", "--verify", "HEAD")
	if err != nil || check != head {
		return testTree{}, errors.New("HEAD changed during snapshot")
	}
	return testTree{head, hex.EncodeToString(sum.Sum(nil))}, nil
}

const testTailLimit = 16 << 10

type testOutput struct {
	buf       []byte
	truncated bool
	pem       bool
	overlap   string
	stream    goTestStream
}

func (out *testOutput) Write(b []byte) (int, error) {
	n := len(b)
	// Detect a PEM header even across chunks or before the retained tail.
	if !out.pem {
		const prefix = "-----BEGIN "
		scan := out.overlap + strings.ToUpper(string(b))
		out.pem = strings.Contains(scan, prefix)
		out.overlap = strings.Clone(scan[max(0, len(scan)-len(prefix)+1):])
	}
	out.stream.write(b)
	if excess := len(out.buf) + n - testTailLimit; excess > 0 {
		out.truncated = true
		if n >= testTailLimit {
			out.buf = out.buf[:0]
			b = b[n-testTailLimit:]
		} else {
			out.buf = out.buf[:copy(out.buf, out.buf[excess:])]
		}
	}
	out.buf = append(out.buf, b...)
	return n, nil
}

func (out *testOutput) clean() string {
	if out.pem {
		return "Output withheld by redaction check"
	}
	raw := out.buf
	if out.truncated {
		// A partial line can have lost its credential prefix.
		_, raw, _ = bytes.Cut(raw, []byte("\n"))
	}
	text, err := redact.RedactPlainText(strings.ToValidUTF8(string(raw), "?"))
	if err != nil || len(text) > testTailLimit || redact.VerifyCleanFinalBytes([]byte(text)) != nil {
		return "Output withheld by redaction check"
	}
	return text
}

func evidenceKey(dir string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(normalizeWorktreeLockKey(dir))))
}

// Caliber A over the canonical JSON with the self-referential digest
// blanked, plus the final file path. Keep the on-disk envelope valid JSON.
func evidenceWire(ev localTestEvidence, path string) ([]byte, error) {
	ev.SealedSHA16 = ""
	body, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	_, sealResult, err := seal.SealBytes(body, path)
	if err != nil {
		return nil, err
	}
	ev.SealedSHA16 = sealResult.SHA256_16
	raw, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	return raw, redact.VerifyCleanFinalBytes(raw)
}

func saveTestEvidenceFromStream(state string, p managedProcess, pre, post testTree, output *testOutput) (localTestEvidence, error) {
	counts := output.stream.finish(p.Preset)
	dir := filepath.Join(state, "test-evidence")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return localTestEvidence{}, err
	}
	if !privateEvidenceDir(dir) {
		return localTestEvidence{}, errState
	}
	key := evidenceKey(p.Worktree)
	passed := p.State == "passed" && p.ExitCode == 0
	unchanged := pre == post
	kind := presetEvidenceKind(p.Preset)
	hasSkips := counts != nil && (counts.Skip != 0 || counts.Empty != 0)
	verifStatus := "PASS"
	switch {
	case !passed || counts.failed():
		verifStatus = "FAIL"
	case !unchanged:
		verifStatus = "STALE"
	case kind == "static_check":
		verifStatus = "STATIC_PASS"
	case counts.gap():
		verifStatus = "EVIDENCE_GAP"
	}
	ev := localTestEvidence{
		ID:        fmt.Sprintf("%s-%019d-%s", key, p.EndedAt.UnixNano(), p.ID),
		ProcessID: p.ID, WorktreeSHA256: key,
		EvidenceClass: "local_test_execution", EvidenceKind: kind, VerificationStatus: verifStatus,
		SeparateFromModelOpinions: true,
		Preset:                    p.Preset, State: p.State, StartedAt: p.StartedAt, DurationMS: p.EndedAt.Sub(p.StartedAt).Milliseconds(),
		ExitCode: p.ExitCode, Passed: verifStatus == "PASS", HasSkips: hasSkips, GoTest: counts,
		HeadSHA: pre.head, DiffSHA256: pre.diff, PostHeadSHA: post.head, PostDiffSHA256: post.diff,
		TreeUnchanged: unchanged, OutputTail: output.clean(),
	}
	path := filepath.Join(dir, ev.ID+".json")
	raw, err := evidenceWire(ev, path)
	if err != nil {
		return localTestEvidence{}, err
	}
	if err = writeAtomicFile(path, raw); err != nil {
		return localTestEvidence{}, err
	}
	err = json.Unmarshal(raw, &ev)
	return ev, err
}

func (m *managedProcessRegistry) readEvidence(state, worktree string) ([]localTestEvidence, error) {
	dir := filepath.Join(state, "test-evidence")
	list := make([]localTestEvidence, 0, 20)
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return list, nil
	}
	if !privateEvidenceDir(dir) {
		return nil, errState
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	key := evidenceKey(worktree)
	m.mu.Lock()
	cache := m.recent
	m.mu.Unlock()
	for i := len(files) - 1; i >= 0 && len(list) < 20; i-- {
		f := files[i]
		if !strings.HasPrefix(f.Name(), key+"-") || !strings.HasSuffix(f.Name(), ".json") || !f.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, f.Name())
		ev, ok := verifiedTestEvidence(path, key, cache)
		if ok {
			list = append(list, ev)
		}
	}
	return list, nil
}

func verifiedTestEvidence(path, key string, cache []localTestEvidence) (localTestEvidence, bool) {
	var ev localTestEvidence
	f, err := os.Open(path)
	if err != nil {
		return ev, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, seal.MaxArtifactBytes+1))
	if err != nil || len(raw) > seal.MaxArtifactBytes {
		return ev, false
	}
	for _, known := range cache {
		if known.ID+".json" == filepath.Base(path) {
			want, _ := json.Marshal(known)
			return known, bytes.Equal(want, raw)
		}
	}
	if json.Unmarshal(raw, &ev) != nil || ev.ID+".json" != filepath.Base(path) || ev.WorktreeSHA256 != key ||
		ev.EvidenceClass != "local_test_execution" || !ev.SeparateFromModelOpinions {
		return ev, false
	}
	want, err := evidenceWire(ev, path)
	return ev, err == nil && bytes.Equal(want, raw)
}

func privateEvidenceDir(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0 && realWorktreeDir(dir)
}
