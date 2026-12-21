package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func worktreeVariants(worktree string) []string {
	wt := strings.TrimSpace(worktree)
	if wt == "" {
		return nil
	}
	clean := filepath.Clean(wt)
	out := []string{clean}
	if realPath, err := filepath.EvalSymlinks(clean); err == nil && realPath != "" && realPath != clean {
		out = append(out, filepath.Clean(realPath))
	}
	return out
}

func grokDirMatchesWorktree(root, sessionDir string, variants []string) bool {
	if len(variants) == 0 {
		return true
	}
	rel, err := filepath.Rel(root, sessionDir)
	if err == nil && rel != "." && rel != "" {
		top := strings.Split(filepath.ToSlash(rel), "/")[0]
		if unesc, uerr := url.PathUnescape(top); uerr == nil && unesc != "" {
			cleanUnesc := filepath.Clean(unesc)
			for _, v := range variants {
				if cleanUnesc == v {
					return true
				}
			}
		}
	}
	for _, metaName := range []string{"metadata.json", "session.json", "state.json"} {
		if raw, rerr := os.ReadFile(filepath.Join(sessionDir, metaName)); rerr == nil && len(raw) > 0 {
			text := string(raw)
			for _, v := range variants {
				if strings.Contains(text, v) {
					return true
				}
			}
		}
	}
	return false
}

// readLatestGrokLiveTokens estimates active Grok TUI session context tokens scoped to launch time.
func readLatestGrokLiveTokens(sinceUnix int64) int {
	toks, _ := readLatestGrokLiveTokensScoped("", sinceUnix)
	return toks
}

// readLatestGrokLiveTokensScoped scopes Grok session logs to worktree + sinceUnix so other windows never pollute this bar.
func readLatestGrokLiveTokensScoped(worktree string, sinceUnix int64) (int, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return 0, false
	}
	root := filepath.Join(home, ".grok", "sessions")
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return 0, false
	}
	variants := worktreeVariants(worktree)
	var newestDir string
	var newestMod time.Time
	cutoff := time.Now().Add(-24 * time.Hour)
	if sinceUnix > 0 {
		cutoff = time.Unix(sinceUnix-2, 0)
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || d.Name() != "chat_history.jsonl" {
			return nil
		}
		st, serr := d.Info()
		if serr != nil || !st.ModTime().After(cutoff) || !st.ModTime().After(newestMod) {
			return nil
		}
		dir := filepath.Dir(path)
		if !grokDirMatchesWorktree(root, dir, variants) {
			return nil
		}
		newestMod = st.ModTime()
		newestDir = dir
		return nil
	})
	if newestDir == "" {
		return 0, false
	}
	var totalBytes int64
	for _, fn := range []string{"system_prompt.txt", "chat_history.jsonl"} {
		if st, serr := os.Lstat(filepath.Join(newestDir, fn)); serr == nil && st.Mode().IsRegular() {
			totalBytes += st.Size()
		}
	}
	return max(1200, int((totalBytes+3)/4)), true
}

func scanJSONLLines(path string, maxFileBytes int64, fn func(line string)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	skipFirst := false
	if st, serr := f.Stat(); serr == nil && maxFileBytes > 0 && st.Size() > maxFileBytes {
		if _, seekErr := f.Seek(st.Size()-maxFileBytes, io.SeekStart); seekErr == nil {
			skipFirst = true
		}
	}
	r := bufio.NewReaderSize(io.LimitReader(f, maxFileBytes), 64<<10)
	if skipFirst {
		_, _ = r.ReadString('\n')
	}
	for {
		line, err := r.ReadString('\n')
		if len(line) > 0 {
			fn(strings.TrimSpace(line))
		}
		if err != nil {
			break
		}
	}
}

func parseCodexSessionMetrics(path string) (ctxPct, ctxTokens, cachedLow, cachedLatest int) {
	if path == "" {
		return 0, 0, 0, 0
	}
	win := 258400
	scanJSONLLines(path, 32<<20, func(ln string) {
		if !strings.Contains(ln, `"last_token_usage"`) && !strings.Contains(ln, `"cached_input_tokens"`) {
			return
		}
		var ev struct {
			Payload struct {
				Info *struct {
					ModelContextWindow int             `json:"model_context_window"`
					LastTokenUsage     json.RawMessage `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
			Usage json.RawMessage `json:"usage"`
		}
		if json.Unmarshal([]byte(ln), &ev) != nil {
			return
		}
		var raw json.RawMessage
		if ev.Payload.Info != nil && len(ev.Payload.Info.LastTokenUsage) > 0 {
			if ev.Payload.Info.ModelContextWindow > 0 && int64(ev.Payload.Info.ModelContextWindow) <= maxSafeTokenCount {
				win = ev.Payload.Info.ModelContextWindow
			}
			raw = ev.Payload.Info.LastTokenUsage
		} else if len(ev.Usage) > 0 {
			raw = ev.Usage
		}
		u, ok := parseCodexUsageRaw(raw)
		if !ok {
			return
		}
		if u.InputTokens > 0 {
			ctxTokens = u.InputTokens
		}
		if u.HasCached {
			cachedLatest = u.CachedTokens
			if u.CachedTokens > 0 && (cachedLow == 0 || u.CachedTokens < cachedLow) {
				cachedLow = u.CachedTokens
			}
		}
	})
	if ctxTokens > 0 && win > 0 {
		ctxPct = min(100, int((int64(ctxTokens)*100)/int64(win)))
	}
	return ctxPct, ctxTokens, cachedLow, cachedLatest
}

// readCodexLiveCtxPct reads active turn input_tokens scoped to this window's worktree and launch time.
func readCodexLiveCtxPct(worktree string, sinceUnix int64) (ctxPct int, ctxTokens int) {
	p := newestCodexSessionFileScoped(worktree, sinceUnix)
	ctxPct, ctxTokens, _, _ = parseCodexSessionMetrics(p)
	return ctxPct, ctxTokens
}

func tmuxPctColor(usedPct int) string {
	if usedPct >= 85 {
		return "#f43f5e"
	}
	if usedPct >= 60 {
		return "#f59e0b"
	}
	return "#22c55e"
}

func newestCodexSessionFileScoped(worktree string, sinceUnix int64) string {
	if sinceUnix <= 0 && worktree == "" {
		return newestCodexSessionFile()
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	root := filepath.Join(home, ".codex", "sessions")
	var newest string
	var newestMod time.Time
	cutoff := time.Now().Add(-14 * 24 * time.Hour)
	if sinceUnix > 0 {
		cutoff = time.Unix(sinceUnix-2, 0)
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		st, serr := d.Info()
		if serr != nil || !st.ModTime().After(cutoff) || !st.ModTime().After(newestMod) {
			return nil
		}
		if worktree != "" {
			if f, ferr := os.Open(path); ferr == nil {
				head := make([]byte, 2048)
				n, _ := f.Read(head)
				_ = f.Close()
				if n > 0 && !strings.Contains(string(head[:n]), worktree) {
					return nil
				}
			}
		}
		newestMod = st.ModTime()
		newest = path
		return nil
	})
	return newest
}

// renderTerminalQuotaLine produces a fast (<15ms), zero-network status bar line for terminal panes.
func renderTerminalQuotaLine(seat string, tmuxStyled bool) string {
	return renderTerminalQuotaLineScoped(seat, "", 0, tmuxStyled)
}

func formatCodexQuotaLine(ctxPct, cachedLow, cachedLatest int, q *routeQuotaInfo, tmuxStyled bool) string {
	warn3x := cachedLow > 0 && cachedLatest > 0 && int64(cachedLatest) >= int64(cachedLow)*3
	if !tmuxStyled {
		base := fmt.Sprintf("● | ctx %d%% | Codex 就绪", ctxPct)
		if q != nil {
			base = fmt.Sprintf("● | ctx %d%% | Codex %s", ctxPct, q.BadgeZH)
		}
		if warn3x {
			base += " | 3×建议/new"
		}
		return base
	}
	ctxCol := tmuxPctColor(ctxPct)
	var line string
	if q != nil {
		qCol := tmuxPctColor(q.UsedPctMax)
		rem := max(0, 100-q.UsedPctMax)
		line = fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#475569]│ #[fg=#38bdf8]Codex%s #[fg=#64748b](剩%d%%)",
			ctxCol, ctxPct, "#[fg="+qCol+"] "+q.BadgeZH, rem)
	} else {
		line = fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#475569]│ #[fg=#38bdf8]Codex 额度就绪", ctxCol, ctxPct)
	}
	if warn3x {
		line += " #[fg=#475569]│ #[fg=#f59e0b]3×建议/new"
	}
	return line
}

func formatClaudeQuotaLine(toks, cachedLow, cachedLatest int, tmuxStyled bool) string {
	pct := min(100, int((int64(toks)*100)/200000))
	kStr := fmt.Sprintf("%.1fk", float64(toks)/1000.0)
	warn3x := cachedLatest > 0 && int64(cachedLatest) >= int64(max(cachedLow, claudeCachedBaselineFloor))*3
	if !tmuxStyled {
		line := fmt.Sprintf("● | ctx %d%% (%s/200k) | Claude 自动压缩就绪", pct, kStr)
		if warn3x {
			line += " | 3×建议/clear"
		}
		return line
	}
	col := tmuxPctColor(pct)
	line := fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#94a3b8](%s/200k) #[fg=#475569]│ #[fg=#f59e0b]Claude 自动压缩", col, pct, kStr)
	if warn3x {
		line += " #[fg=#475569]│ #[fg=#f59e0b]3×建议/clear"
	}
	return line
}

func formatGrokQuotaLine(toks int, found, tmuxStyled bool) string {
	if !found {
		if !tmuxStyled {
			return "● | ctx 未知 | 收口线 300k · /usage查总额"
		}
		return "#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=#94a3b8]未知 #[fg=#475569]│ #[fg=#c084fc]清屏线 #[fg=#94a3b8]300k #[fg=#64748b](/usage)"
	}
	pct := min(toks, deputyAbsoluteTokenLimit) * 100 / deputyAbsoluteTokenLimit
	kStr := fmt.Sprintf("%.1fk", float64(toks)/1000.0)
	warn300k := toks >= deputyAbsoluteTokenLimit
	if !tmuxStyled {
		line := fmt.Sprintf("● | ctx %d%% (%s/300k) | 收口线 300k · /usage查总额", pct, kStr)
		if warn300k {
			line += " | 达300k建议清屏"
		}
		return line
	}
	col := tmuxPctColor(pct)
	line := fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#94a3b8](%s/300k) #[fg=#475569]│ #[fg=#c084fc]清屏线 #[fg=%s]300k #[fg=#64748b](/usage)",
		col, pct, kStr, col)
	if warn300k {
		line += " #[fg=#475569]│ #[fg=#f59e0b]达300k建议清屏"
	}
	return line
}

func renderTerminalQuotaLineScoped(seat, worktree string, sinceUnix int64, tmuxStyled bool) string {
	seat = strings.ToLower(strings.TrimSpace(seat))
	switch seat {
	case "codex":
		p := newestCodexSessionFileScoped(worktree, sinceUnix)
		ctxPct, _, cachedLow, cachedLatest := parseCodexSessionMetrics(p)
		q := readCodexLocalQuota()
		return formatCodexQuotaLine(ctxPct, cachedLow, cachedLatest, q, tmuxStyled)

	case "grok":
		toks, found := readLatestGrokLiveTokensScoped(worktree, sinceUnix)
		return formatGrokQuotaLine(toks, found, tmuxStyled)

	case "agy":
		agyQ, _ := readAGYLocalQuota()
		if agyQ != nil {
			if !tmuxStyled {
				return "● | " + agyQ.BadgeZH
			}
			col := tmuxPctColor(agyQ.UsedPctMax)
			return fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=%s]%s", col, agyQ.BadgeZH)
		}
		if tmuxStyled {
			return "#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#38bdf8]AGY Gemini 4 Neon"
		}
		return "● | AGY Gemini 4 Neon"

	case "claude":
		toks, cachedLow, cachedLatest, found := readLatestClaudeLiveMetrics(worktree, sinceUnix)
		if !found {
			if !tmuxStyled {
				return "● | ctx 未知 | Claude 自动压缩就绪"
			}
			return "#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=#94a3b8]未知 #[fg=#475569]│ #[fg=#f59e0b]Claude 自动压缩"
		}
		return formatClaudeQuotaLine(toks, cachedLow, cachedLatest, tmuxStyled)

	default:
		label := strings.ToUpper(seat)
		if tmuxStyled {
			return fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx 就绪 #[fg=#475569]│ #[fg=#38bdf8]%s 官方 CLI 直连", label)
		}
		return fmt.Sprintf("● | ctx 就绪 | %s 官方 CLI 直连", label)
	}
}

func parseClaudeSessionMetrics(path string, fileSize int64) (ctxTokens, cachedLow, cachedLatest int) {
	if path != "" {
		scanJSONLLines(path, 32<<20, func(ln string) {
			if !strings.Contains(ln, `"usage"`) {
				return
			}
			var ev struct {
				Usage   json.RawMessage `json:"usage"`
				Message struct {
					Usage json.RawMessage `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(ln), &ev) != nil {
				return
			}
			u, ok := parseClaudeUsageRaw(ev.Message.Usage)
			if !ok {
				u, ok = parseClaudeUsageRaw(ev.Usage)
			}
			if !ok {
				return
			}
			if u.HasCached {
				cachedLatest = u.CachedTokens
				if u.CachedTokens > 0 && (cachedLow == 0 || u.CachedTokens < cachedLow) {
					cachedLow = u.CachedTokens
				}
			}
			if u.InputTokens > 0 {
				ctxTokens = u.InputTokens
			}
		})
	}
	if ctxTokens == 0 {
		if fileSize == 0 {
			return 1500, cachedLow, cachedLatest
		}
		ctxTokens = min(200000, max(1500, int((fileSize+7)/8)))
	}
	return ctxTokens, cachedLow, cachedLatest
}

func claudeProjectSlug(wt string) string {
	r := strings.NewReplacer("/", "-", "\\", "-", ".", "-", "_", "-", " ", "-")
	return r.Replace(filepath.Clean(wt))
}

func claudeSessionMatchesWorktree(root, path string, variants []string) bool {
	if len(variants) == 0 {
		return true
	}
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && rel != "" {
		top := strings.Split(filepath.ToSlash(rel), "/")[0]
		for _, v := range variants {
			if strings.EqualFold(top, claudeProjectSlug(v)) {
				return true
			}
		}
	}
	if f, err := os.Open(path); err == nil {
		head := make([]byte, 4096)
		n, _ := f.Read(head)
		_ = f.Close()
		if n > 0 {
			text := string(head[:n])
			for _, v := range variants {
				if strings.Contains(text, v) {
					return true
				}
			}
		}
	}
	return false
}

func readLatestClaudeLiveMetrics(worktree string, sinceUnix int64) (ctxTokens, cachedLow, cachedLatest int, found bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return 0, 0, 0, false
	}
	root := filepath.Join(home, ".claude", "projects")
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return 0, 0, 0, false
	}
	variants := worktreeVariants(worktree)
	var newestPath string
	var newestSize int64
	var newestMod time.Time
	cutoff := time.Now().Add(-24 * time.Hour)
	if sinceUnix > 0 {
		cutoff = time.Unix(sinceUnix-2, 0)
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		st, serr := d.Info()
		if serr != nil || !st.ModTime().After(cutoff) || !st.ModTime().After(newestMod) {
			return nil
		}
		if !claudeSessionMatchesWorktree(root, path, variants) {
			return nil
		}
		newestMod = st.ModTime()
		newestSize = st.Size()
		newestPath = path
		return nil
	})
	if newestPath == "" {
		return 0, 0, 0, false
	}
	toks, low, latest := parseClaudeSessionMetrics(newestPath, newestSize)
	return toks, low, latest, true
}

func readLatestClaudeLiveTokens() int {
	toks, _, _, _ := readLatestClaudeLiveMetrics("", 0)
	return toks
}
