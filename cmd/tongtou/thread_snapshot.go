package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func truncateTitle(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) > 36 {
		return string(r[:36]) + "…"
	}
	if len(r) == 0 {
		return "New Session"
	}
	return s
}

func (s *studioState) threadsPath() string {
	if s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "threads.json")
}

func (s *studioState) loadThreadsFromDisk() {
	path := s.threadsPath()
	if path == "" {
		return
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	s.threadsUnavailable = true
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > 32<<20 {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 32<<20))
	if err != nil {
		return
	}
	var loaded []*studioThread
	if json.Unmarshal(raw, &loaded) != nil || len(loaded) > 50 {
		return
	}
	seen := map[string]bool{}
	for _, th := range loaded {
		if th == nil || th.ID == "" || seen[th.ID] {
			return
		}
		seen[th.ID] = true
		s.verifyLedgerOnLoad(th)
		th.Worktree = storedWorktree(th.Worktree)
		for k := range th.CLISessions {
			if !strings.HasSuffix(k, "|v2") && !strings.Contains(k, "|v2|") {
				delete(th.CLISessions, k)
			}
		}
	}
	s.threads = loaded
	s.threadsUnavailable = false
}
