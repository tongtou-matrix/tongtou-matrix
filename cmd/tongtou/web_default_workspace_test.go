package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultWorkspaceReload(t *testing.T) {
	for _, name := range []string{"project", ".grok"} {
		t.Run(name, func(t *testing.T) {
			state := testStateDir(t)
			project := filepath.Join(t.TempDir(), name, "sample")
			if err := os.MkdirAll(project, 0700); err != nil {
				t.Fatal(err)
			}
			t.Chdir(project)
			want, err := filepath.EvalSymlinks(project)
			if err != nil {
				t.Fatal(err)
			}
			a := parityApp(t, state)
			req := streamRequest{ThreadID: "th-default", Mode: "solo", Prompt: "offline",
				Seats: []streamSeatReq{{Role: "lead", Route: "sim:offline"}}}
			if name == ".grok" {
				want = ""
				req.Permission = "workspace"
				msg := parityPost(t, a, "stream", req, http.StatusBadRequest)
				if !strings.Contains(msg, "select a project") || newStudioState("", state).getThread(req.ThreadID) != nil {
					t.Fatalf("invalid write was not rejected before persistence: %s", msg)
				}
				req.Permission = "read_only"
			}
			if got := a.studio.getWorkspace(); got != want {
				t.Fatalf("default %q, want %q", got, want)
			}
			for i := 1; i <= 3; i++ {
				if body := parityPost(t, a, "stream", req, http.StatusOK); !strings.Contains(body, `"persisted":true`) {
					t.Fatalf("request %d: %s", i, body)
				}
				a = parityApp(t, state)
				th := a.studio.getThread(req.ThreadID)
				if th == nil || th.Worktree != want || len(th.Turns) != i || th.Turns[i-1].Worktree != want {
					t.Fatalf("inconsistent workspace after request %d", i)
				}
			}
		})
	}
}

func TestDefaultWorkspaceRoots(t *testing.T) {
	state := testStateDir(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.VolumeName(home) + string(filepath.Separator)
	for _, dir := range []string{root, home, state, filepath.Dir(state)} {
		t.Chdir(dir)
		s := newStudioState("", state)
		if _, err := s.validateWorkspacePath(dir); err == nil || s.getWorkspace() != "" {
			t.Fatalf("unsafe default %q", dir)
		}
	}
}
