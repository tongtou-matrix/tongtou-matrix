package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var (
	errHunkStale    = errors.New("hunk snapshot is stale; refresh the diff")
	errHunkDisabled = errors.New("hunk revert is disabled (TONGTOU_DISABLE_HUNK_REVERT=1)")
	errHunkText     = errors.New("hunk actions require a tracked regular UTF-8 text file")
	errHunkFormat   = errors.New("unsupported unstaged diff or Git text conversion")
	errHunkSize     = errors.New("file or diff is too large for hunk actions")
	errHunkWrite    = errors.New("failed to atomically replace the working-tree file")
	hunkHeader      = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$`)
)

const hunkMaxBytes = 8 << 20

const hunkNoNewline = `\ No newline at end of file`

type gitHunk struct {
	ID       string   `json:"hunk_id"`
	OldStart int      `json:"old_start"`
	OldCount int      `json:"old_count"`
	NewStart int      `json:"new_start"`
	NewCount int      `json:"new_count"`
	Lines    []string `json:"lines"`
	oldBytes []byte
	newBytes []byte
}

type gitHunkSnapshot struct {
	WorkspaceRoot string    `json:"workspace_root"`
	RelPath       string    `json:"rel_path"`
	IndexSHA      string    `json:"index_sha"`
	PreimageSHA   string    `json:"preimage_sha256"`
	Hunks         []gitHunk `json:"hunks"`
	workingBytes  []byte
	fileInfo      os.FileInfo
}

type gitHunkRevertRequest struct {
	RelPath     string `json:"rel_path"`
	PreimageSHA string `json:"preimage_sha256"`
	IndexSHA    string `json:"index_sha"`
	HunkID      string `json:"hunk_id"`
}

func openGitHunkTarget(workDir, stateDir, rel string) (*os.Root, error) {
	if workDir == "" || rel == "" || !utf8.ValidString(rel) || strings.ContainsAny(rel, "\\\x00") ||
		!filepath.IsLocal(rel) {
		return nil, errors.New("invalid relative file path")
	}
	for part := range strings.SplitSeq(rel, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return nil, errors.New("path escapes the permitted workspace files")
		}
	}
	if isSensitiveFileName(rel) || isForbiddenBrowsePath(filepath.Join(workDir, rel), stateDir) {
		return nil, errors.New("target outside confined workspace")
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, errors.New("bound workspace directory is unavailable")
	}
	return root, nil
}

func hunkFileInfo(root *os.Root, rel string) (os.FileInfo, error) {
	for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
		st, err := root.Lstat(dir)
		if err != nil || !st.IsDir() {
			return nil, errHunkText
		}
	}
	st, err := root.Lstat(rel)
	if err != nil || !st.Mode().IsRegular() || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return nil, errHunkText
	}
	return st, nil
}

type hunkGitOutput struct{ buffer bytes.Buffer }

func (out *hunkGitOutput) Write(p []byte) (int, error) {
	if len(p) > hunkMaxBytes-out.buffer.Len() {
		return 0, errHunkSize
	}
	return out.buffer.Write(p)
}

func hunkGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	options := []string{"--literal-pathspecs", "--no-replace-objects", "-c", "core.fsmonitor=false",
		"-c", "diff.suppressBlankEmpty=false"}
	cmd := exec.CommandContext(ctx, "git", append(options, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"LC_ALL=C", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0"}
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") && !strings.HasPrefix(variable, "LC_ALL=") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	var out hunkGitOutput
	cmd.Stdout = &out
	err := cmd.Run()
	return out.buffer.Bytes(), err
}

func readHunkFile(root *os.Root, rel string, st os.FileInfo) ([]byte, error) {
	file, err := root.Open(rel)
	if err != nil {
		return nil, errHunkText
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return nil, errHunkStale
	}
	data, err := io.ReadAll(io.LimitReader(file, hunkMaxBytes+1))
	if len(data) > hunkMaxBytes {
		return nil, errHunkSize
	}
	if err != nil {
		return nil, errHunkText
	}
	return data, nil
}

func hunkIndexEntry(ctx context.Context, workDir, rel string) (fingerprint, blob string, err error) {
	out, err := hunkGit(ctx, workDir, "ls-files", "--stage", "-z", "--", rel)
	entry, ok := bytes.CutSuffix(out, []byte{0})
	if err != nil || !ok || bytes.IndexByte(entry, 0) >= 0 {
		return "", "", errHunkText
	}
	meta, path, ok := bytes.Cut(entry, []byte{'\t'})
	fields := bytes.Fields(meta)
	if !ok || string(path) != rel || len(fields) != 3 || string(fields[2]) != "0" ||
		(string(fields[0]) != "100644" && string(fields[0]) != "100755") {
		return "", "", errHunkText
	}
	return digestHex(entry), string(fields[1]), nil
}

func hunkIsText(data []byte) bool {
	return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
}

func gitHunkSnapshotAt(ctx context.Context, root *os.Root, rel string, expected *gitHunkRevertRequest) (gitHunkSnapshot, error) {
	s := gitHunkSnapshot{WorkspaceRoot: root.Name(), RelPath: rel, Hunks: []gitHunk{}}
	var err error
	s.fileInfo, err = hunkFileInfo(root, rel)
	if err != nil {
		return s, err
	}
	s.workingBytes, err = readHunkFile(root, rel, s.fileInfo)
	if err != nil {
		return s, err
	}
	s.PreimageSHA = digestHex(s.workingBytes)
	if expected != nil && expected.PreimageSHA != s.PreimageSHA {
		return s, errHunkStale
	}
	if !hunkIsText(s.workingBytes) {
		return s, errHunkText
	}
	indexSHA, blob, err := hunkIndexEntry(ctx, root.Name(), rel)
	if expected != nil && (err != nil || expected.IndexSHA != indexSHA) {
		return s, errHunkStale
	}
	if err != nil {
		return s, err
	}
	s.IndexSHA = indexSHA
	indexBytes, err := hunkGit(ctx, root.Name(), "cat-file", "blob", blob)
	if err != nil || !hunkIsText(indexBytes) {
		return s, errHunkText
	}
	diff, err := hunkDiff(ctx, root.Name(), rel)
	if err != nil {
		return s, err
	}
	identity := strings.Join([]string{s.WorkspaceRoot, rel, s.IndexSHA, s.PreimageSHA}, "\x00")
	s.Hunks, err = parseGitHunks(diff, identity)
	if err != nil {
		return s, err
	}
	if err := checkHunkRanges(s.Hunks, indexBytes, s.workingBytes); err != nil {
		return s, err
	}
	return s, verifyGitHunkSnapshot(ctx, root, s)
}

func hunkDiff(ctx context.Context, dir, rel string) ([]byte, error) {
	attrs, err := hunkGit(ctx, dir, "check-attr", "--all", "-z", "--", rel)
	fields := bytes.Split(attrs, []byte{0})
	if err != nil || len(fields)%3 != 1 {
		return nil, errHunkFormat
	}
	for i := 0; i+2 < len(fields); i += 3 {
		if string(fields[i+1]) == "filter" {
			return nil, errors.New("Git-filtered files are outside the scope of hunk actions")
		}
	}
	diff, err := hunkGit(ctx, dir, "diff", "--no-ext-diff", "--no-textconv", "--no-color",
		"--no-renames", "--inter-hunk-context=0", "-U3", "--", rel)
	if err != nil {
		return nil, errHunkFormat
	}
	return diff, nil
}

func parseGitHunks(diff []byte, identity string) ([]gitHunk, error) {
	hunks := []gitHunk{}
	var current *gitHunk
	for line := range strings.SplitSeq(strings.TrimSuffix(string(diff), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "@@ "):
			h, err := newGitHunk(line)
			if err != nil {
				return nil, err
			}
			hunks = append(hunks, h)
			current = &hunks[len(hunks)-1]
		case current != nil:
			current.Lines = append(current.Lines, line)
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch"):
			return nil, errHunkText
		}
	}
	for i := range hunks {
		h := &hunks[i]
		if err := h.parseLines(); err != nil {
			return nil, err
		}
		h.ID = digestHex([]byte(identity + "\x00" + strings.Join(h.Lines, "\n")))
	}
	return hunks, nil
}

func newGitHunk(header string) (gitHunk, error) {
	match := hunkHeader.FindStringSubmatch(header)
	if match == nil {
		return gitHunk{}, errHunkFormat
	}
	values := [4]int{0, 1, 0, 1}
	for i, field := range match[1:] {
		if field == "" {
			continue
		}
		n, err := strconv.Atoi(field)
		if err != nil || n < 0 {
			return gitHunk{}, errHunkFormat
		}
		values[i] = n
	}
	return gitHunk{OldStart: values[0], OldCount: values[1], NewStart: values[2], NewCount: values[3],
		Lines: []string{header}}, nil
}

func (h *gitHunk) parseLines() error {
	oldCount, newCount := 0, 0
	for i, line := range h.Lines[1:] {
		if line == hunkNoNewline && i > 0 && h.Lines[i] != hunkNoNewline {
			continue
		}
		if line == "" || !strings.ContainsRune(" +-", rune(line[0])) {
			return errHunkFormat
		}
		content := line[1:]
		if i+2 == len(h.Lines) || h.Lines[i+2] != hunkNoNewline {
			content += "\n"
		}
		if line[0] != '+' {
			h.oldBytes = append(h.oldBytes, content...)
			oldCount++
		}
		if line[0] != '-' {
			h.newBytes = append(h.newBytes, content...)
			newCount++
		}
	}
	if oldCount != h.OldCount || newCount != h.NewCount {
		return errHunkFormat
	}
	return nil
}

func hunkLineOffsets(data []byte) []int {
	offsets := []int{0}
	for i, b := range data {
		if b == '\n' {
			offsets = append(offsets, i+1)
		}
	}
	if offsets[len(offsets)-1] < len(data) {
		offsets = append(offsets, len(data))
	}
	return offsets
}

func hunkByteRange(offsets []int, start, count int) (lo, hi int, ok bool) {
	if count != 0 {
		start--
	}
	if start < 0 || start >= len(offsets) || count >= len(offsets)-start {
		return 0, 0, false
	}
	return offsets[start], offsets[start+count], true
}

func checkHunkRanges(hunks []gitHunk, indexBytes, workBytes []byte) error {
	oldOffsets, newOffsets := hunkLineOffsets(indexBytes), hunkLineOffsets(workBytes)
	for _, h := range hunks {
		oldLo, oldHi, oldOK := hunkByteRange(oldOffsets, h.OldStart, h.OldCount)
		newLo, newHi, newOK := hunkByteRange(newOffsets, h.NewStart, h.NewCount)
		if !oldOK || !newOK || !bytes.Equal(indexBytes[oldLo:oldHi], h.oldBytes) ||
			!bytes.Equal(workBytes[newLo:newHi], h.newBytes) {
			return errHunkFormat
		}
	}
	return nil
}

func verifyGitHunkSnapshot(ctx context.Context, root *os.Root, s gitHunkSnapshot) error {
	indexSHA, _, err := hunkIndexEntry(ctx, root.Name(), s.RelPath)
	if err != nil || indexSHA != s.IndexSHA {
		return errHunkStale
	}
	st, err := hunkFileInfo(root, s.RelPath)
	if err != nil || !os.SameFile(st, s.fileInfo) || st.Mode() != s.fileInfo.Mode() {
		return errHunkStale
	}
	data, err := readHunkFile(root, s.RelPath, st)
	if err != nil || digestHex(data) != s.PreimageSHA {
		return errHunkStale
	}
	return nil
}

func revertGitHunk(ctx context.Context, workDir, stateDir string, in gitHunkRevertRequest) error {
	if os.Getenv("TONGTOU_DISABLE_HUNK_REVERT") == "1" {
		return errHunkDisabled
	}
	root, err := openGitHunkTarget(workDir, stateDir, in.RelPath)
	if err != nil {
		return err
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s, err := gitHunkSnapshotAt(ctx, root, in.RelPath, &in)
	if err != nil {
		return err
	}
	for _, h := range s.Hunks {
		if h.ID != in.HunkID {
			continue
		}
		lo, hi, _ := hunkByteRange(hunkLineOffsets(s.workingBytes), h.NewStart, h.NewCount)
		replacement := bytes.Join([][]byte{s.workingBytes[:lo], h.oldBytes, s.workingBytes[hi:]}, nil)
		return replaceGitHunkFile(ctx, root, s, replacement)
	}
	return errHunkStale
}

func replaceGitHunkFile(ctx context.Context, root *os.Root, s gitHunkSnapshot, data []byte) error {
	tempPath := filepath.Join(filepath.Dir(s.RelPath), ".tongtou-hunk-"+rand.Text())
	tmp, err := root.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errHunkWrite
	}
	defer root.Remove(tempPath)
	_, writeErr := tmp.Write(data)
	modeErr := tmp.Chmod(s.fileInfo.Mode().Perm())
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if errors.Join(writeErr, modeErr, syncErr, closeErr) != nil {
		return errHunkWrite
	}
	if err := verifyGitHunkSnapshot(ctx, root, s); err != nil {
		return err
	}
	if ctx.Err() != nil || root.Rename(tempPath, s.RelPath) != nil {
		return errHunkWrite
	}
	return nil
}

func hunkError(w http.ResponseWriter, status int, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	jsonReply(w, map[string]string{"error": err.Error()})
}

func (a *webApp) serveWorkspaceHunks(w http.ResponseWriter, r *http.Request) {
	s, status, err := a.workspaceHunkSnapshot(r)
	if err != nil {
		hunkError(w, status, err)
		return
	}
	for i := range s.Hunks {
		h := &s.Hunks[i]
		h.Lines = strings.Split(redact.RedactCrashText(strings.Join(h.Lines, "\n")), "\n")
	}
	jsonReply(w, s)
}

func (a *webApp) workspaceHunkSnapshot(r *http.Request) (gitHunkSnapshot, int, error) {
	a.studio.mu.RLock()
	defer a.studio.mu.RUnlock()
	workDir, status, err := a.studio.studioBoundWorktreeLocked(r)
	if err != nil {
		return gitHunkSnapshot{}, status, err
	}
	rel := r.URL.Query().Get("rel_path")
	root, err := openGitHunkTarget(workDir, a.studio.stateDir, rel)
	if err != nil {
		return gitHunkSnapshot{}, http.StatusBadRequest, err
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	s, err := gitHunkSnapshotAt(ctx, root, rel, nil)
	if err != nil {
		return gitHunkSnapshot{}, hunkErrorStatus(err), err
	}
	return s, http.StatusOK, nil
}

func (a *webApp) serveWorkspaceHunkRevert(w http.ResponseWriter, r *http.Request) {
	var in gitHunkRevertRequest
	if !readJSON(w, r, &in) {
		return
	}
	if status, err := a.applyWorkspaceHunk(r, in); err != nil {
		hunkError(w, status, err)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

func (a *webApp) applyWorkspaceHunk(r *http.Request, in gitHunkRevertRequest) (int, error) {
	a.studio.mu.RLock()
	defer a.studio.mu.RUnlock()
	workDir, status, err := a.studio.studioBoundWorktreeLocked(r)
	if err != nil {
		return status, err
	}
	owner := "hunk-revert-" + rand.Text()
	if !a.studio.tryAcquireWorktreeWrite(workDir, owner) {
		return http.StatusConflict, errors.New("worktree already has an active writer")
	}
	defer a.studio.releaseWorktreeWrite(workDir, owner)
	if err := revertGitHunk(r.Context(), workDir, a.studio.stateDir, in); err != nil {
		return hunkErrorStatus(err), err
	}
	return http.StatusOK, nil
}

func hunkErrorStatus(err error) int {
	switch {
	case errors.Is(err, errHunkStale):
		return http.StatusConflict
	case errors.Is(err, errHunkDisabled):
		return http.StatusForbidden
	case errors.Is(err, errHunkWrite):
		return http.StatusInternalServerError
	default:
		return http.StatusBadRequest
	}
}
