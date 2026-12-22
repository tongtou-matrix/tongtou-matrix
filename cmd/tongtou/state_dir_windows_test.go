//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/seal"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"

	"golang.org/x/sys/windows"
)

func TestWinStateACL(t *testing.T) {
	for _, name := range []string{
		"parent", "state", "transcript.key", "audit.jsonl",
		"transcripts", "transcripts/sessions/one.ndjson",
		"test-evidence", "test-evidence/ev.json",
	} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "parent", "state")
			if _, err := openState(root); err != nil {
				t.Fatal(err)
			}
			target, perm := filepath.Join(root, name), "FR"
			switch name {
			case "transcripts", "transcripts/sessions/one.ndjson":
				checkTranscriptACL(t, root, target)
				return
			case "test-evidence", "test-evidence/ev.json":
				checkTestEvidenceACL(t, root, name == "test-evidence")
				return
			case "parent":
				target, perm = filepath.Dir(root), "0x40" // delete-child
			case "state":
				target = root
			}
			grantUsersAccess(t, target, perm)
			if _, err := openState(root); err == nil {
				t.Fatal("unsafe DACL accepted")
			}
		})
	}
}

// Grant Users access only on this synthetic object, without inheritance.
func grantUsersAccess(t *testing.T, target, perm string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")(A;;" + perm + ";;;BU)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	const flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	if err = windows.SetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, flags, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func checkTranscriptACL(t *testing.T, root, target string) {
	t.Helper()
	t.Setenv("TONGTOU_TRANSCRIPT_FORCE_NONE", "")
	s, err := transcript.NewStore(transcript.Options{StateDir: root, AllowPlaintext: true})
	if err != nil {
		t.Fatal(err)
	}
	turn, err := s.BeginTurn(transcript.ModeFull)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := s.Append(turn, transcript.AppendInput{SessionID: "one", RawInput: "local example"})
	if err != nil || !saved.Persisted {
		t.Fatalf("append: %+v %v", saved, err)
	}
	if rows, err := s.Show("one"); err != nil || len(rows) != 1 {
		t.Fatalf("initial transcript: %d rows, %v", len(rows), err)
	}
	grantUsersAccess(t, target, "FR")
	if rows, err := s.Show("one"); err == nil || len(rows) != 0 {
		t.Fatal("transcript returned despite unsafe DACL")
	}
	next, err := s.BeginTurn(transcript.ModeFull)
	if target == filepath.Join(root, "transcripts") {
		if err == nil {
			t.Fatal("began a turn in an unsafe transcript directory")
		}
		// The earlier valid handle must also fail when Append reopens the directory.
		next = turn
	} else if err != nil {
		t.Fatalf("failed before reaching the session file: %v", err)
	}
	input := transcript.AppendInput{SessionID: "one", RawInput: "second local example"}
	if saved, err := s.Append(next, input); err == nil || saved.Persisted {
		t.Fatal("appended a transcript despite unsafe DACL")
	}
}

func checkTestEvidenceACL(t *testing.T, root string, directory bool) {
	t.Helper()
	p := managedProcess{ID: "ev", Worktree: t.TempDir(), Preset: "pytest", State: "passed", EndedAt: time.Now()}
	ev, err := saveTestEvidenceFromStream(root, p, testTree{}, testTree{}, &testOutput{})
	if err != nil {
		t.Fatal(err)
	}
	var registry managedProcessRegistry
	if list, err := registry.readEvidence(root, p.Worktree); err != nil || len(list) != 1 || list[0].ID != ev.ID {
		t.Fatalf("initial evidence: %d entries, %v", len(list), err)
	}
	dir, name := filepath.Join(root, "test-evidence"), ev.ID+".json"
	if directory {
		grantUsersAccess(t, dir, "FR")
		if privateDirectory(dir) == nil {
			t.Fatal("evidence directory with unsafe DACL accepted")
		}
		if list, err := registry.readEvidence(root, p.Worktree); err == nil || len(list) != 0 {
			t.Fatal("unsafe directory listed")
		}
		return
	}
	grantUsersAccess(t, filepath.Join(dir, name), "FR")
	if _, err := readPrivateFile(dir, name, seal.MaxArtifactBytes); err == nil {
		t.Fatal("evidence file with unsafe DACL accepted")
	}
	registry.recent = []localTestEvidence{ev}
	if list, err := registry.readEvidence(root, p.Worktree); err != nil || len(list) != 0 {
		t.Fatalf("expected unsafe cached file to be omitted: %d entries, %v", len(list), err)
	}
	if _, err := saveTestEvidenceFromStream(root, p, testTree{}, testTree{}, &testOutput{}); err == nil {
		t.Fatal("replaced evidence with unsafe DACL")
	}
}

func TestWinNativePairPipe(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	old := os.Stdout
	os.Stdout = w
	accepted := privatePairPipe(int(w.Fd()))
	os.Stdout = old
	if accepted {
		t.Fatal("redirected stdout accepted")
	}
	if interactiveTerminal(r) || interactiveTerminal(w) || !privatePairPipe(int(w.Fd())) {
		t.Fatal("native pipe misclassified")
	}
}

func TestWinLocalInput(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "state")
	if err := privateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "example.txt")
	if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if b, err := readEvidenceInput(path, "", 4); err != nil || string(b) != "test" {
		t.Fatalf("read: %v", err)
	}
	if _, err := readEvidenceInput(path, dir, 4); err == nil {
		t.Fatal("state opened as workspace input")
	}
	if _, err := readEvidenceInput(path, "", 3); err == nil {
		t.Fatal("input cap ignored")
	}
	if err := os.Link(path, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if _, err := readEvidenceInput(path, "", 4); err == nil {
		t.Fatal("hard link accepted")
	}
}
