package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var wtPathKey = []byte(rand.Text())
var errInventory = errors.New("inventory_unknown")

func wtDisplayID(path string) string { return redact.WorktreePathID(wtPathKey, []byte(path)) }

type wtRisk struct {
	Class     string `json:"class"`
	PathID    string `json:"path_id"`
	Action    string `json:"action"`
	Collision bool   `json:"collision,omitempty"`
}

type wtInventory struct {
	root   string
	names  map[string]string
	unsafe bool
}

func envName(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(strings.ToLower(part), ".env") {
			return true
		}
	}
	return false
}

// Preserve NUL-delimited path bytes. Never parse display-quoted status or
// read a file's contents for a collision report.
func (inv *wtInventory) collect(ctx context.Context, dir, class string, args ...string) error {
	raw, err := worktreeGitBytes(ctx, dir, args...)
	if err != nil || len(raw) > 0 && raw[len(raw)-1] != 0 {
		return errInventory
	}
	for len(raw) > 0 {
		var record []byte
		record, raw, _ = bytes.Cut(raw, []byte{0})
		name := string(record)
		if class == "tracked" {
			meta, rel, ok := strings.Cut(name, "\t")
			if !ok {
				return errInventory
			}
			name = rel
			// Reject submodules, links, unmerged, skip-worktree and assume-unchanged.
			if !(strings.HasPrefix(meta, "H 100644 ") || strings.HasPrefix(meta, "H 100755 ")) || !strings.HasSuffix(meta, " 0") {
				inv.unsafe = true
			}
		}
		if name == "" || !filepath.IsLocal(name) || path.Clean(name) != name || len(inv.names) >= 100000 {
			return errInventory
		}
		inv.names[name] = class
	}
	return nil
}

func inventoryWorktree(ctx context.Context, dir string) (wtInventory, error) {
	inv := wtInventory{root: dir, names: make(map[string]string)}
	if inv.collect(ctx, dir, "tracked", "ls-files", "--stage", "-v", "-z") != nil ||
		inv.collect(ctx, dir, "untracked", "ls-files", "--others", "--exclude-standard", "-z") != nil ||
		inv.collect(ctx, dir, "ignored", "ls-files", "--others", "--ignored", "--exclude-standard", "-z") != nil {
		return inv, errInventory
	}
	return inv, nil
}

func (inv wtInventory) risks(other wtInventory) []wtRisk {
	var names, targets []string
	for name, class := range inv.names {
		if class != "tracked" || envName(name) {
			names = append(names, name)
		}
	}
	for name := range other.names {
		targets = append(targets, strings.ToLower(name))
	}
	sort.Strings(names)
	sort.Strings(targets)
	var risks []wtRisk
	for _, name := range names {
		class := inv.names[name]
		if envName(name) {
			class = "env"
		}
		risks = append(risks, wtRisk{Class: class, PathID: wtDisplayID(filepath.Join(inv.root, name)), Action: "report_only", Collision: wtCollision(targets, strings.ToLower(name))})
		if len(risks) == 20 {
			break
		}
	}
	return risks
}

func wtCollision(sorted []string, name string) bool {
	i := sort.SearchStrings(sorted, name+"/")
	if i < len(sorted) && strings.HasPrefix(sorted[i], name+"/") {
		return true
	}
	for ; name != "."; name = path.Dir(name) {
		i = sort.SearchStrings(sorted, name)
		if i < len(sorted) && sorted[i] == name {
			return true
		}
	}
	return false
}

// Git status can omit empty directories and nested repositories. Restrict
// removal to the exact set of tracked regular files and their ancestors.
func (inv wtInventory) exactDisk(ctx context.Context, dir string) bool {
	if inv.unsafe {
		return false
	}
	allowed := map[string]bool{".": true}
	for name, class := range inv.names {
		if class != "tracked" || envName(name) {
			return false
		}
		for parent := path.Dir(name); !allowed[parent]; parent = path.Dir(parent) {
			allowed[parent] = true
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	seen := 0
	err = fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return errInventory
		}
		if name == ".git" && e.Type().IsRegular() {
			return nil
		}
		if e.IsDir() && allowed[name] {
			return nil
		}
		if !e.Type().IsRegular() || inv.names[name] != "tracked" {
			return errInventory
		}
		seen++
		return nil
	})
	return err == nil && seen == len(inv.names)
}

func creationRisks(ctx context.Context, dir, oid string) ([]wtRisk, error) {
	from, err := inventoryWorktree(ctx, dir)
	to := wtInventory{names: make(map[string]string)}
	if err != nil || to.collect(ctx, dir, "base", "ls-tree", "-rz", "--name-only", oid) != nil {
		return nil, errInventory
	}
	for name := range to.names {
		if envName(name) {
			return []wtRisk{{Class: "env", PathID: wtDisplayID(filepath.Join(dir, name)), Action: "report_only"}}, errInventory
		}
	}
	return from.risks(to), nil
}
