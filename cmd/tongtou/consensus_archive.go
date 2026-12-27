package main

import (
	"cmp"
	"encoding/json"
	"net/http"
)

// beginBriefCommit holds studio.mu through receipt lookup and publication.
// An unbound archive covers the workspace. Looking only at the latest turn
// would let a newer conversation hide an older thread's outstanding items.
func (s *studioState) canArchiveBriefLocked(dir, threadID string) bool {
	if s.threadsUnavailable {
		return false
	}
	if threadID != "" {
		th := s.findThreadLocked(threadID)
		return th != nil && ledgerCloseError(th) == nil
	}
	key := normalizeWorktreeLockKey(dir)
	for _, th := range s.threads {
		if normalizeWorktreeLockKey(cmp.Or(th.Worktree, s.workspace)) == key && ledgerCloseError(th) != nil {
			return false
		}
	}
	return true
}

// Request IDs are workspace-scoped. Check both the ordinary retry and a
// competing publisher's receipt before returning it for a different action
// or thread. Older archives lack a binding, so check the whole workspace.
func (s *studioState) checkBriefResultLocked(raw []byte, status int, dir, threadID, action string) ([]byte, int) {
	if status != http.StatusOK {
		return raw, status
	}
	var got briefReceipt
	if json.Unmarshal(raw, &got) != nil {
		return nil, http.StatusInternalServerError
	}
	if got.Action != action {
		return nil, http.StatusConflict
	}
	if action == "archive" {
		if got.ArchiveThreadSHA256 == "" {
			if !s.canArchiveBriefLocked(dir, "") {
				return nil, http.StatusConflict
			}
		} else if got.ArchiveThreadSHA256 != briefDigest(threadID) {
			return nil, http.StatusConflict
		}
	}
	return raw, status
}
