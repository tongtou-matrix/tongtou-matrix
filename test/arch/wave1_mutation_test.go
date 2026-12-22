package arch_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

type mutationSource struct{ pkg, file, digest string }
type mutation struct {
	mutationSource
	id, function, before, after string
}

func waveMutations() [8]mutation {
	evidence := mutationSource{"evidence", "v2_verify.go", "f242f2b904baf9202030367ed62c533854c6bb055b43ff955192e1b56f8c1f1a"}
	seal := mutationSource{"seal", "seal.go", "42f21805fad650072114405e889dfe81cd4cc9afcc1d08b96fdfa2a0fb267c13"}
	provenance := mutationSource{"provenance", "governance_v2.go", "7f7786e7fcae66fa233dea44f3dd544bf09e6dc6f90b82e936a6746f1e2f5297"}
	return [8]mutation{
		{evidence, "01", "scanTopLevelSchemaVer", "found", "false"},
		{evidence, "02", "scanTopLevelSchemaVer", "err != io.EOF", "err != nil && err != io.EOF"},
		{evidence, "03", "verdictsMatch", "m.OfficialPass != r.OfficialPass", "false"},
		{seal, "04", "SealBytes", `bytes.ContainsRune(body, '\r')`, "false"},
		{seal, "05", "SealBytes", `bytes.HasPrefix(line, []byte("path="))`, "false"},
		{provenance, "06", "ValidateSeatRebindEpoch", "next.RouteEpoch < prev.RouteEpoch", "next.RouteEpoch < prev.RouteEpoch-1"},
		{provenance, "07", "ValidateSeatRebindEpoch", "next.RouteEpoch <= prev.RouteEpoch", "next.RouteEpoch < prev.RouteEpoch"},
		{provenance, "08", "EligibleReviewer", `!slices.Contains(cleanNonEmpty(rec.AuthorAccounts), revAcc)`, "true"},
	}
}

// Match a single expression inside the named function. The bare identifier
// in 01 must specifically be the entire condition, never a read or assignment.
func (m mutation) replace(path string, src []byte) ([]byte, error) {
	if fmt.Sprintf("%x", sha256.Sum256(src)) != m.digest {
		return nil, fmt.Errorf("baseline changed for %s", m.file)
	}
	fs := token.NewFileSet()
	file, err := parser.ParseFile(fs, path, src, 0)
	if err != nil {
		return nil, err
	}
	count, lo, hi := 0, 0, 0
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != m.function {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			expr, _ := n.(ast.Expr)
			if m.before == "found" {
				branch, ok := n.(*ast.IfStmt)
				if !ok {
					return true
				}
				expr = branch.Cond
			}
			if expr != nil {
				start, end := fs.Position(expr.Pos()).Offset, fs.Position(expr.End()).Offset
				if string(src[start:end]) == m.before {
					count++
					lo, hi = start, end
				}
			}
			return true
		})
	}
	if count != 1 || m.before == m.after {
		return nil, fmt.Errorf("expected one change, matched %d", count)
	}
	return bytes.Join([][]byte{src[:lo], []byte(m.after), src[hi:]}, nil), nil
}

func (m mutation) overlay(t *testing.T, root string) (string, error) {
	src := filepath.Join(root, "internal", m.pkg, m.file)
	raw, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	changed, err := m.replace(src, raw)
	if err != nil {
		return "", err
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, m.file)
	if err = os.WriteFile(dst, changed, 0600); err != nil {
		return "", err
	}
	data, err := json.Marshal(map[string]any{"Replace": map[string]string{src: dst}})
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "overlay.json")
	t.Logf("MUT-%s original=%s overlay=%x", m.id, m.digest, sha256.Sum256(changed))
	return path, os.WriteFile(path, data, 0600)
}

type mutationEvent struct{ Action, Package, Test, Output, FailedBuild string }
type mutationRun struct {
	events  []mutationEvent
	status  int
	problem string
}

func mutationCommand(t *testing.T, root string, args ...string) mutationRun {
	// Give each invocation its own compile/startup margin outside go test's timer.
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	flags := []string{"test", "-json", "-count=1", "-timeout=60s"}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, opt := range info.Settings {
			if opt.Key == "-race" && opt.Value == "true" {
				flags = append(flags, "-race")
			}
		}
	}
	start := time.Now()
	cmd := exec.CommandContext(ctx, "go", append(flags, args...)...)
	cmd.Dir = root
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	result := mutationRun{status: cmd.ProcessState.ExitCode()}
	t.Logf("%s exit=%d elapsed=%v", cmd.String(), result.status, time.Since(start))
	switch {
	case ctx.Err() != nil || bytes.Contains(data, []byte("test timed out")):
		result.problem = "timeout"
	case err != nil && result.status != 1:
		result.problem = "execution"
	default:
		result.decode(data)
		if stderr.Len() != 0 && result.problem == "" {
			result.problem = "unexpected stderr"
		}
	}
	if result.problem != "" {
		t.Logf("%s: %v %s %s", result.problem, err, stderr.String(), data)
	}
	return result
}

func (r *mutationRun) decode(data []byte) {
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var e mutationEvent
		err := dec.Decode(&e)
		if err == io.EOF {
			return
		}
		if err != nil {
			r.problem = "invalid JSON"
			return
		}
		switch {
		case e.Action == "build-fail" || e.FailedBuild != "" || strings.Contains(e.Output, "[build failed]"):
			r.problem = "compile"
			return
		case strings.Contains(e.Output, "DATA RACE"), strings.Contains(e.Output, "panic:"), strings.Contains(e.Output, "fatal error:"):
			r.problem = "runtime"
			return
		}
		r.events = append(r.events, e)
	}
}

func (r mutationRun) baseline(t *testing.T, mutants [8]mutation) {
	if r.problem != "" || r.status != 0 {
		t.Fatal("unmodified packages must pass before mutation")
	}
	passed := map[string]bool{}
	for _, e := range r.events {
		if e.Action == "pass" {
			passed[e.Package+"/"+e.Test] = true
		}
	}
	for _, m := range mutants {
		prefix := "github.com/tongtou-matrix/tongtou-matrix/internal/" + m.pkg + "/"
		if !passed[prefix] || !passed[prefix+"TestWaveMut"+m.id] {
			t.Fatalf("missing baseline PASS for MUT-%s", m.id)
		}
	}
}

// A failing process alone proves nothing. Require the target test's own
// negative-control assertion and matching test and package terminal events.
func (r mutationRun) classify(m mutation) string {
	if r.problem != "" {
		return r.problem
	}
	target := "TestWaveMut" + m.id
	started, marker := false, false
	test, pkg := "", ""
	for _, e := range r.events {
		if e.Action == "build-output" {
			continue
		}
		if e.Package != "github.com/tongtou-matrix/tongtou-matrix/internal/"+m.pkg ||
			e.Test != "" && e.Test != target {
			return "unexpected target"
		}
		switch e.Action {
		case "run":
			started = e.Test == target
		case "output":
			if started && e.Test == target && strings.Contains(e.Output, ": MUT-"+m.id+" ") {
				marker = true
			}
		case "skip":
			return "skipped"
		case "fail", "pass":
			if e.Test == target {
				test = e.Action
			} else {
				pkg = e.Action
			}
		}
	}
	if started && test == "fail" && pkg == "fail" && marker && r.status == 1 {
		return "killed"
	}
	if started && test == "pass" && pkg == "pass" && !marker && r.status == 0 {
		return "survived"
	}
	return "unexpected result"
}

func TestWave1MutationAccounting(t *testing.T) {
	m := waveMutations()[0]
	pkg := "github.com/tongtou-matrix/tongtou-matrix/internal/" + m.pkg
	run := mutationRun{status: 1, events: []mutationEvent{
		{Package: pkg, Test: "TestWaveMut01", Action: "run"},
		{Package: pkg, Test: "TestWaveMut01", Action: "output", Output: "case.go:2: MUT-01 duplicate schema version"},
		{Package: pkg, Test: "TestWaveMut01", Action: "fail"},
		{Package: pkg, Action: "fail"},
	}}
	if run.classify(m) != "killed" {
		t.Fatal("missing positive control")
	}
	for _, problem := range []string{"compile", "timeout", "runtime", "invalid JSON", "execution"} {
		invalid := run
		invalid.problem = problem
		if invalid.classify(m) == "killed" {
			t.Fatal(problem)
		}
	}
	run.events[1].Output = "positive control failed"
	if run.classify(m) == "killed" {
		t.Fatal("unrelated failure counted")
	}
	run.status = 0
	run.events[2].Action, run.events[3].Action = "pass", "pass"
	if run.classify(m) != "survived" {
		t.Fatal("survivor not counted")
	}
	if _, err := m.replace("drift.go", []byte("package evidence")); err == nil {
		t.Fatal("source drift accepted")
	}
}

func TestWave1Mutation(t *testing.T) {
	root := repositoryRoot(t)
	mutants := waveMutations()
	args := []string{"./internal/seal", "./internal/evidence", "./internal/provenance"}
	if runtime.GOOS == "windows" {
		// The full evidence suite requires Unix rollback isolation. Keep all
		// eight unmodified controls mandatory before applying the overlays.
		args = append([]string{"-run", "^TestWaveMut0[1-8]$"}, args...)
	}
	baseline := mutationCommand(t, root, args...)
	baseline.baseline(t, mutants)
	counts := map[string]int{}
	for _, m := range mutants {
		overlay, err := m.overlay(t, root)
		if err != nil {
			t.Errorf("MUT-%s overlay: %v", m.id, err)
			continue
		}
		run := mutationCommand(t, root, "-overlay", overlay, "-run", "^TestWaveMut"+m.id+"$", "./internal/"+m.pkg)
		outcome := run.classify(m)
		counts[outcome]++
		t.Logf("MUT-%s %s", m.id, outcome)
		if outcome != "killed" && outcome != "survived" {
			t.Errorf("MUT-%s invalid: %s", m.id, outcome)
		}
	}
	t.Logf("MUTATION_SUMMARY killed=%d/%d survived=%d compile_errors=%d timeouts=%d",
		counts["killed"], len(mutants), counts["survived"], counts["compile"], counts["timeout"])
	if counts["survived"] > 0 || counts["killed"] != len(mutants) || t.Context().Err() != nil {
		t.Fatal("every frozen mutation must be killed by its designated assertion within the deadline")
	}
}
