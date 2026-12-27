package main

import (
	"errors"
	"os"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/ipc"
)

func TestB03TreeScopeEmptyWorkspace(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("project", 0700); err != nil {
		t.Fatal(err)
	}
	project := treeScope("project", "codex")
	helper := treeScope("", "")
	probe := treeScope("", "agy")
	blank := treeScope(" \t\n", " AGY ")
	if helper != (ipc.TreeScope{}) || probe != (ipc.TreeScope{Seat: "agy"}) || blank != probe {
		t.Errorf("unexpected helper scopes: %+v %+v %+v", helper, probe, blank)
	}
	for _, tc := range []struct {
		name         string
		failed, next ipc.TreeScope
		want         error
	}{
		{"project then helper", project, helper, nil},
		{"helper then project", helper, project, nil},
		{"different seat", probe, project, nil},
		{"same seat", blank, treeScope("project", "agy"), ipc.ErrTreeQuarantined},
		{"explicit cwd", project, treeScope(".", ""), ipc.ErrTreeQuarantined},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var registry ipc.TreeRegistry
			first, err := registry.Reserve(t.Context(), tc.failed)
			if err != nil {
				t.Fatal(err)
			}
			first.Finish(false)
			next, err := registry.Reserve(t.Context(), tc.next)
			if next != nil {
				next.Finish(true)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("reserve after quarantine: got %v, want %v", err, tc.want)
			}
		})
	}
}
