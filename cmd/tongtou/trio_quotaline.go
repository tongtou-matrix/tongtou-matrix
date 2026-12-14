package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// readLatestGrokLiveTokens estimates active Grok TUI session context tokens scoped to this window's launch time.
func readLatestGrokLiveTokens(sinceUnix int64) int {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return 0
	}
	root := filepath.Join(home, ".grok", "sessions")
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return 0
	}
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
		if st, serr := d.Info(); serr == nil && st.ModTime().After(cutoff) && st.ModTime().After(newestMod) {
			newestMod = st.ModTime()
			newestDir = filepath.Dir(path)
		}
		return nil
	})
	if newestDir == "" {
		if sinceUnix > 0 {
			return 0
		}
		return 1800
	}
	var totalBytes int64
	for _, fn := range []string{"system_prompt.txt", "chat_history.jsonl"} {
		if st, serr := os.Lstat(filepath.Join(newestDir, fn)); serr == nil && st.Mode().IsRegular() {
			totalBytes += st.Size()
		}
	}
	return max(1200, int((totalBytes+3)/4))
}

// readCodexLiveCtxPct reads active turn input_tokens scoped to this window's worktree and launch time.
func readCodexLiveCtxPct(worktree string, sinceUnix int64) (ctxPct int, ctxTokens int) {
	p := newestCodexSessionFileScoped(worktree, sinceUnix)
	if p == "" {
		return 0, 0
	}
	raw, err := readTailBytes(p, 48<<10)
	if err != nil || len(raw) == 0 {
		return 0, 0
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		ln := lines[i]
		if !strings.Contains(ln, `"last_token_usage"`) {
			continue
		}
		var ev struct {
			Payload struct {
				Info *struct {
					ModelContextWindow int `json:"model_context_window"`
					LastTokenUsage     *struct {
						InputTokens int `json:"input_tokens"`
					} `json:"last_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(ln), &ev) == nil && ev.Payload.Info != nil && ev.Payload.Info.LastTokenUsage != nil {
			toks := ev.Payload.Info.LastTokenUsage.InputTokens
			win := ev.Payload.Info.ModelContextWindow
			if win <= 0 {
				win = 258400
			}
			return min(100, (toks*100)/win), toks
		}
	}
	return 0, 0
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

func renderTerminalQuotaLineScoped(seat, worktree string, sinceUnix int64, tmuxStyled bool) string {
	seat = strings.ToLower(strings.TrimSpace(seat))
	switch seat {
	case "codex":
		ctxPct, _ := readCodexLiveCtxPct(worktree, sinceUnix)
		q := readCodexLocalQuota()
		if !tmuxStyled {
			if q != nil {
				return fmt.Sprintf("● | ctx %d%% | Codex %s", ctxPct, q.BadgeZH)
			}
			return fmt.Sprintf("● | ctx %d%% | Codex 就绪", ctxPct)
		}
		ctxCol := tmuxPctColor(ctxPct)
		if q != nil {
			qCol := tmuxPctColor(q.UsedPctMax)
			rem := max(0, 100-q.UsedPctMax)
			return fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#475569]│ #[fg=#38bdf8]Codex%s #[fg=#64748b](剩%d%%)",
				ctxCol, ctxPct, "#[fg="+qCol+"] "+q.BadgeZH, rem)
		}
		return fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#475569]│ #[fg=#38bdf8]Codex 额度就绪", ctxCol, ctxPct)

	case "grok":
		toks := readLatestGrokLiveTokens(sinceUnix)
		pct := min(100, (toks*100)/256000)
		kStr := fmt.Sprintf("%.1fk", float64(toks)/1000.0)
		if !tmuxStyled {
			return fmt.Sprintf("● | ctx %d%% (%s/256k) | 收口线 300k · /usage查总额", pct, kStr)
		}
		col := tmuxPctColor(pct)
		return fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#94a3b8](%s/256k) #[fg=#475569]│ #[fg=#c084fc]清屏线 #[fg=%s]300k #[fg=#64748b](/usage)",
			col, pct, kStr, col)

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
		toks := readLatestClaudeLiveTokens()
		pct := min(100, (toks*100)/200000)
		kStr := fmt.Sprintf("%.1fk", float64(toks)/1000.0)
		if !tmuxStyled {
			return fmt.Sprintf("● | ctx %d%% (%s/200k) | Claude 自动压缩就绪", pct, kStr)
		}
		col := tmuxPctColor(pct)
		return fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx #[fg=%s]%d%% #[fg=#94a3b8](%s/200k) #[fg=#475569]│ #[fg=#f59e0b]Claude 自动压缩", col, pct, kStr)

	default:
		label := strings.ToUpper(seat)
		if tmuxStyled {
			return fmt.Sprintf("#[fg=#22c55e] ● #[fg=#475569]│ #[fg=#cbd5e1]ctx 就绪 #[fg=#475569]│ #[fg=#38bdf8]%s 官方 CLI 直连", label)
		}
		return fmt.Sprintf("● | ctx 就绪 | %s 官方 CLI 直连", label)
	}
}

func readLatestClaudeLiveTokens() int {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return 1500
	}
	root := filepath.Join(home, ".claude", "projects")
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return 1500
	}
	var newestSize int64
	var newestMod time.Time
	cutoff := time.Now().Add(-24 * time.Hour)
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if st, serr := d.Info(); serr == nil && st.ModTime().After(cutoff) && st.ModTime().After(newestMod) {
			newestMod = st.ModTime()
			newestSize = st.Size()
		}
		return nil
	})
	if newestSize == 0 {
		return 1500
	}
	return min(200000, max(1500, int((newestSize+7)/8)))
}
