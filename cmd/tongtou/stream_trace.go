package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var (
	skillPathRe  = regexp.MustCompile(`[^\s"']*/(?:builtin/)?skills/([A-Za-z0-9_.-]+/[^\s"']+)`)
	pluginPathRe = regexp.MustCompile(`[^\s"']*/plugins/([A-Za-z0-9_.-]+/[^\s"']+)`)
	shellWrapRe  = regexp.MustCompile(`^(?:/bin/|/usr/bin/)?(?:zsh|bash|sh)\s+-l?c\s+(.+)$`)
	peerCmdRe    = regexp.MustCompile(`(?:^|[/"'\s])tongtou(?:\.exe)?["']?\s+peer(?:\s|$)`)
)

const (
	agyDefaultSonnetModel = "claude-sonnet-5-5"
	agyDefaultOpusModel   = "claude-opus-5-5"
)

func agySlugHasEffort(slug string) bool {
	for _, sfx := range []string{"-low", "-medium", "-high", "-xhigh"} {
		if strings.HasSuffix(slug, sfx) {
			return true
		}
	}
	return false
}

func resolveAGYModelSlug(model, effort string) string {
	model = strings.TrimSpace(model)
	effort = validEffort(effort)
	if model == "" {
		return ""
	}
	if model == "orchestrator" || strings.HasPrefix(model, "gemini-pro-orchestrator") {
		if model == "orchestrator" {
			return "gemini-pro-orchestrator"
		}
		return model
	}
	var embeddedEffort string
	base := model
	for _, sfx := range []string{"-xhigh", "-high", "-medium", "-low", "-max"} {
		if strings.HasSuffix(model, sfx) {
			base = strings.TrimSuffix(model, sfx)
			embeddedEffort = strings.TrimPrefix(sfx, "-")
			break
		}
	}
	bases := map[string]string{
		"gemini-4-neon":       "high",
		"gemini-4-carbon":     "high",
		"gemini-4-hydrogen":   "high",
		agyDefaultSonnetModel: "medium",
		agyDefaultOpusModel:   "medium",
	}
	if defEff, ok := bases[base]; ok {
		eff := effort
		if eff == "" {
			eff = embeddedEffort
		}
		if eff == "" {
			eff = defEff
		}
		supportsXHigh := base == "gemini-4-neon" || base == "gemini-4-hydrogen"
		if eff == "max" {
			if supportsXHigh {
				eff = "xhigh"
			} else {
				eff = "high"
			}
		}
		if eff == "xhigh" && !supportsXHigh {
			eff = "high"
		}
		return base + "-" + eff
	}
	return model
}

func agySettingsJSON(writable bool) string {
	deny := []string{
		"command(rm -rf)",
		"command(sudo)",
		"command(git reset --hard)",
		"command(git push --force)",
		"command(git push -f)",
		"define_subagent",
		"run_workflow",
		"browser_subagent",
		"open_browser_url",
	}
	if !writable {
		deny = append(deny,
			"command(*)",
			"write_file(*)",
			"write_file",
			"write_to_file",
			"edit_file",
			"replace_file_content",
			"multi_replace_file_content",
			"sed_file",
			"notebook_edit",
			"notebook_execution",
			"delete_knowledge",
			"run_command",
			"send_command_input",
			"manage_task",
			"call_mcp_tool",
		)
	}
	payload := map[string]any{
		"permissions": map[string]any{
			"deny": deny,
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return `{"permissions":{"deny":["run_command","write_file","invoke_subagent","run_workflow"]}}`
	}
	return string(b)
}

func isPurePeerCommand(rawCmd string) bool {
	s := strings.TrimSpace(rawCmd)
	if s == "" || strings.ContainsAny(s, ";|&><\n\r`") || strings.Contains(s, "$(") {
		return false
	}
	return peerCmdRe.MatchString(s)
}

func cleanWorkspaceDisplayArg(workDir, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	if m := shellWrapRe.FindStringSubmatch(s); len(m) == 2 {
		inner := strings.TrimSpace(m[1])
		if len(inner) >= 2 && ((inner[0] == '\'' && inner[len(inner)-1] == '\'') || (inner[0] == '"' && inner[len(inner)-1] == '"')) {
			inner = inner[1 : len(inner)-1]
		}
		s = strings.TrimSpace(inner)
	}
	if workDir != "" {
		roots := []string{filepath.Clean(workDir)}
		if realWD, err := filepath.EvalSymlinks(workDir); err == nil && realWD != "" && realWD != roots[0] {
			roots = append(roots, filepath.Clean(realWD))
		}
		for _, wd := range roots {
			if wd == "" || wd == "/" {
				continue
			}
			for _, cdPrefix := range []string{
				"cd " + wd + " && ",
				`cd "` + wd + `" && `,
				"cd '" + wd + "' && ",
			} {
				s = strings.TrimPrefix(s, cdPrefix)
			}
			s = strings.ReplaceAll(s, wd+"/", "")
			s = strings.ReplaceAll(s, wd, ".")
		}
	}
	s = skillPathRe.ReplaceAllString(s, "skill:$1")
	s = pluginPathRe.ReplaceAllString(s, "plugin:$1")
	runes := []rune(s)
	if len(runes) > 92 {
		s = string(runes[:92]) + "…"
	}
	return redact.RedactCrashText(s)
}

func strParam(params map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := params[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func intParam(params map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := params[k].(type) {
		case float64:
			if int(v) > 0 {
				return int(v)
			}
		case int:
			if v > 0 {
				return v
			}
		}
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func formatTerminalToolStep(workDir, tool string, params map[string]any) string {
	switch tool {
	case "run_command", "run_terminal_command", "Bash", "command_execution", "notebook_execution", "send_command_input":
		rawCmd := strParam(params, "CommandLine", "command", "cmd", "Input", "toolSummary")
		if isPurePeerCommand(rawCmd) {
			return ""
		}
		arg := cleanWorkspaceDisplayArg(workDir, rawCmd)
		if arg != "" {
			return "● Ran (" + arg + ")"
		}
		return "● Ran"
	case "read_file", "view_file", "Read", "read_resource":
		p := cleanWorkspaceDisplayArg(workDir, strParam(params, "Path", "target_file", "TargetFile", "AbsolutePath", "file_path", "path", "Uri"))
		startL := intParam(params, "StartLine", "offset", "start_line")
		endL := intParam(params, "EndLine", "end_line")
		if p != "" && startL > 0 && endL >= startL {
			p = fmt.Sprintf("%s:%d-%d", p, startL, endL)
		} else if p != "" && startL > 0 {
			p = fmt.Sprintf("%s:%d+", p, startL)
		}
		if p != "" {
			return "● Explored 1 file (" + p + ")"
		}
		return "● Explored 1 file"
	case "list_dir", "LS":
		p := cleanWorkspaceDisplayArg(workDir, strParam(params, "DirectoryPath", "Path", "Directory", "path", "target_directory"))
		if p == "" {
			p = "."
		}
		return "● Listed (" + p + ")"
	case "grep_search", "grep", "find_by_name", "Grep", "Glob":
		q := strParam(params, "Query", "Pattern", "query", "pattern")
		dir := cleanWorkspaceDisplayArg(workDir, strParam(params, "SearchPath", "SearchDirectory", "Path", "path"))
		composed := q
		if dir != "" && dir != "." {
			if composed != "" {
				composed += " in " + dir
			} else {
				composed = dir
			}
		}
		arg := cleanWorkspaceDisplayArg(workDir, composed)
		if arg != "" {
			return "● Searched (" + arg + ")"
		}
		return "● Searched"
	case "edit_file", "search_replace", "write", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content", "sed_file", "Edit", "Write", "MultiEdit":
		p := cleanWorkspaceDisplayArg(workDir, strParam(params, "Path", "target_file", "TargetFile", "file_path", "path"))
		if p != "" {
			return "● Edited 1 file (" + p + ")"
		}
		return "● Edited 1 file"
	case "search_web", "web_search", "web_fetch", "read_url_content", "WebSearch", "WebFetch":
		q := cleanWorkspaceDisplayArg(workDir, strParam(params, "query", "Query", "Url", "url"))
		if q != "" {
			return "● Searched web (" + q + ")"
		}
		return "● Searched web"
	default:
		arg := cleanWorkspaceDisplayArg(workDir, strParam(params, "Path", "CommandLine", "Query", "Pattern", "Directory", "Description", "Role"))
		if arg != "" {
			return "● Ran " + tool + " (" + arg + ")"
		}
		return "● Ran " + tool
	}
}

func looksLikeStaleSessionErr(err error) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	hasSessionNoun := false
	for _, noun := range []string{"session", "conversation", "resume", "thread"} {
		if strings.Contains(lower, noun) {
			hasSessionNoun = true
			break
		}
	}
	if !hasSessionNoun {
		return false
	}
	for _, pred := range []string{"not found", "no such", "expired", "invalid", "unknown", "does not exist", "missing"} {
		if strings.Contains(lower, pred) {
			return true
		}
	}
	return false
}

func filteredCLIEnv(cliName string, extra ...string) []string {
	allowedKey := map[string]string{
		"claude": "ANTHROPIC_API_KEY",
		"codex":  "OPENAI_API_KEY",
		"grok":   "XAI_API_KEY",
		"gemini": "GEMINI_API_KEY",
		"agy":    "GEMINI_API_KEY",
		"qwen":   "DASHSCOPE_API_KEY",
		"kimi":   "MOONSHOT_API_KEY",
	}[cliName]
	blocked := map[string]bool{"AGY_CLI_AUTO_COMPACT_OVERRIDE": true}
	// A verified Windows Node entry must not preload arbitrary modules.
	if runtime.GOOS == "windows" {
		blocked["NODE_OPTIONS"], blocked["NODE_PATH"] = true, true
	}
	for _, p := range allStudioHTTPPresets() {
		if p.APIKeyEnv != "" && !strings.EqualFold(p.APIKeyEnv, allowedKey) {
			blocked[strings.ToUpper(p.APIKeyEnv)] = true
		}
	}
	rawEnv := os.Environ()
	out := make([]string, 0, len(rawEnv)+len(extra)+4)
	// Apply the same filtering to per-seat additions, except for the
	// explicitly generated peer bridge. Never inherit the parent's bridge.
	for i, kv := range append(rawEnv, extra...) {
		eq := strings.IndexByte(kv, '=')
		if eq > 0 {
			k := strings.ToUpper(kv[:eq])
			if k == "CLAUDE_CONFIG_DIR" && defaultClaudeConfig(kv[eq+1:]) {
				continue
			}
			peer := i >= len(rawEnv) && (k == "TONGTOU_PEER_CAP" || k == "TONGTOU_PEER_URL" || k == "TONGTOU_PEER_STATE_DIR" || k == "TONGTOU_PEER_SESSION" || k == "TONGTOU_PEER_TURN")
			if blocked[k] || (!peer && isHostTerminalSessionEnv(k)) || (cliName != "grok" && grokCredentialEnv(k)) {
				continue
			}
		}
		out = append(out, kv)
	}
	if strings.EqualFold(cliName, "agy") {
		out = append(out, "AGY_CLI_AUTO_COMPACT_OVERRIDE=60%")
	}
	out = append(out, "NO_COLOR=1", "TERM=dumb")
	if cliName == "grok" {
		out = append(out, "GROK_LAYOUT_INNER=1")
	}
	return out
}

func grokCredentialEnv(key string) bool {
	if key == "XAI_API_KEY" || key == "GROK_API_KEY" {
		return true
	}
	return strings.HasPrefix(key, "GROK_") && (strings.HasSuffix(key, "_TOKEN") ||
		strings.HasSuffix(key, "_KEY") || strings.HasSuffix(key, "_SECRET") || strings.HasSuffix(key, "_PASSWORD"))
}

func isHostTerminalSessionEnv(upperKey string) bool {
	switch upperKey {
	case "TONGTOU_BUS_SESSION", "TONGTOU_SEAT", "TERM_SESSION_ID", "TMUX", "TMUX_PANE":
		return true
	case "GROK_WINDOW_TASK", "GROK_LAYOUT_INNER":
		return true
	}
	return strings.HasPrefix(upperKey, "ITERM_") ||
		strings.HasPrefix(upperKey, "ITERM2_") ||
		strings.HasPrefix(upperKey, "GROK_TRIO_") ||
		strings.HasPrefix(upperKey, "GROK_TMUX_") ||
		strings.HasPrefix(upperKey, "GROK_PANE_") ||
		strings.HasPrefix(upperKey, "GROK_SESSION_") ||
		strings.HasPrefix(upperKey, "TRIO_") ||
		strings.HasPrefix(upperKey, "TT_TRIO_") ||
		strings.HasPrefix(upperKey, "TONGTOU_PEER_")
}

func readBoundedNDJSONLines(r io.Reader, onLine func(string), onOversized func()) error {
	const maxLineBytes = 4 << 20
	br := bufio.NewReaderSize(r, 64<<10)
	var lineBuf []byte
	oversized := false
	for {
		frag, isPrefix, err := br.ReadLine()
		if len(frag) > 0 && !oversized {
			if len(lineBuf)+len(frag) > maxLineBytes {
				oversized = true
				lineBuf = lineBuf[:0]
			} else {
				lineBuf = append(lineBuf, frag...)
			}
		}
		if !isPrefix && (len(frag) > 0 || len(lineBuf) > 0 || oversized) {
			if oversized {
				if onOversized != nil {
					onOversized()
				}
				oversized = false
			} else {
				line := strings.TrimSpace(string(lineBuf))
				lineBuf = lineBuf[:0]
				if line != "" {
					onLine(line)
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}
