package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var (
	skillPathRe  = regexp.MustCompile(`[^\s"']*/(?:builtin/)?skills/([A-Za-z0-9_.-]+/[^\s"']+)`)
	pluginPathRe = regexp.MustCompile(`[^\s"']*/plugins/([A-Za-z0-9_.-]+/[^\s"']+)`)
	shellWrapRe  = regexp.MustCompile(`^(?:/bin/|/usr/bin/)?(?:zsh|bash|sh)\s+-l?c\s+(.+)$`)
)

func agySlugHasEffort(slug string) bool {
	for _, sfx := range []string{"-low", "-medium", "-high", "-xhigh"} {
		if strings.HasSuffix(slug, sfx) {
			return true
		}
	}
	return false
}

func agySettingsJSON(writable bool) string {
	deny := []string{
		"command(rm -rf)",
		"command(sudo)",
		"command(git reset --hard)",
		"command(git push --force)",
		"command(git push -f)",
		"invoke_subagent",
		"define_subagent",
		"run_workflow",
		"browser_subagent",
		"open_browser_url",
	}
	if !writable {
		deny = append(deny,
			"write_file",
			"write_to_file",
			"edit_file",
			"replace_file_content",
			"multi_replace_file_content",
			"sed_file",
			"notebook_edit",
			"delete_knowledge",
			"command(rm )",
			"command(git commit)",
			"command(git push)",
			"command(git checkout --)",
			"command(git restore)",
		)
	}
	payload := map[string]any{
		"permissions": map[string]any{
			"deny": deny,
		},
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return `{"permissions":{"deny":["invoke_subagent","run_workflow"]}}`
	}
	return string(b)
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
		arg := cleanWorkspaceDisplayArg(workDir, strParam(params, "CommandLine", "command", "cmd", "Input", "toolSummary"))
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
