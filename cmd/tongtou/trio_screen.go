package main

import (
	"regexp"
	"strings"
)

const (
	promptStateNone  = 0
	promptStateEmpty = 1
	promptStateDraft = 2
	spinnerRunes     = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◐◓◑◒⣾⣽⣻⢿⡿⣟⣯⣷"
)

var (
	exactPromptPlaceholders = map[string]bool{
		"type a message": true, "type a message...": true, "type a message…": true, "type your message": true, "type your message...": true, "type your message…": true,
		"type here": true, "type here...": true, "type a prompt": true, "type a prompt...": true, "type /help for help": true, "placeholder": true,
		"ask anything": true, "ask anything...": true, "ask anything…": true, "ask a question": true, "ask a question...": true, "ask a follow-up": true, "ask a follow-up...": true,
		"ask codex to do anything": true, "ask codex to do anything...": true, "ask codex anything": true, "ask claude": true, "ask claude...": true, "ask grok": true, "ask grok...": true,
		"ask grok anything": true, "ask gemini": true, "ask antigravity": true, "send a message": true, "send a message...": true, "send a message…": true,
		"enter a prompt": true, "enter a prompt...": true, "enter your prompt": true, "enter message": true, "message...": true, "message…": true, "prompt...": true, "prompt…": true,
		"what can i help with?": true, "what can i help you with?": true, "what would you like to do?": true, "how can i help?": true, "how can i help you?": true,
	}
	statusCtxBarRe     = regexp.MustCompile(`^(?:[•●◆▸▪]\s*(?:\|\s*)?)?ctx\s+\d`)
	statusPercentBarRe = regexp.MustCompile(`^(?:[•●◆▸▪]\s*(?:\|\s*)?)?\d{1,3}%\s+(?:context\s+)?(?:left|remaining|used|ctx|quota|free)\b`)
	statusGPTFooterRe  = regexp.MustCompile(`^gpt-\d[^\s]*(?:\s+(?:low|medium|high|xhigh|max|fast|mini|nano|pro)|\s*\([^)]+\))?(?:\s*[·|].*)?$`)
	statusModelBarRe   = regexp.MustCompile(`^(?:grok|gemini|claude)(?:-[a-z0-9._-]+|\s+(?:\d[a-z0-9._-]*|sonnet|opus|haiku|pro|flash|neon|carbon)(?:\s+[a-z0-9._-]+){0,2})(?:\s+(?:low|medium|high|xhigh|max|fast|mini)|\s*\([^)]+\))?(?:\s*[·|].*)?$`)
	statusShortcutPfxs = []string{
		"shift+tab:", "shift+tab ", "← for agents", "? for shortcuts",
		"ctrl+o to ", "ctrl+c:", "ctrl+x:", "ctrl+g:", "ctrl+d:", "tab:", "esc:",
	}
	loadingBusyTokens = []string{"loading", "thinking", "working", "connecting", "initializing", "starting", "booting", "generating", "running", "still streaming", "streaming", "waiting for response", "esc to interrupt", "ctrl+c to cancel", "ctrl-c to cancel", "加载中", "思考中", "处理中", "正在生成"}
	awaitPanePatterns = [][2]string{
		{"do you trust the contents", "trust confirmation prompt"}, {"trust this folder", "trust folder prompt"}, {"do you want to proceed", "confirmation prompt"},
		{"please sign in", "sign-in prompt"}, {"sign in to", "sign-in prompt"}, {"sign in with", "sign-in prompt"}, {"login required", "sign-in prompt"},
		{"enter api key", "API key prompt"}, {"enter your api key", "API key prompt"}, {"paste your api key", "API key prompt"}, {"api key:", "API key prompt"}, {"api key required", "API key prompt"},
		{"allow once", "permission prompt"}, {"allow always", "permission prompt"}, {"allow for this session", "permission prompt"}, {"do you want to allow", "permission prompt"},
		{"allow this command", "permission prompt"}, {"allow this tool", "permission prompt"}, {"[y/n]", "y/N confirmation prompt"}, {"(y/n)", "y/N confirmation prompt"},
		{" y/n?", "y/N confirmation prompt"}, {"press enter to continue", "enter confirmation prompt"}, {"press enter to confirm", "enter confirmation prompt"},
	}
	busyPanePatterns = []string{"esc to interrupt", "ctrl+c to cancel", "ctrl-c to cancel", "working (", "waiting for response", "thinking...", "thinking…", "running tool", "running command", "running...", "running…", "generating...", "generating…"}
)

func isPromptPlaceholder(rest string) bool {
	low := strings.ToLower(strings.TrimSpace(rest))
	return low == "" || exactPromptPlaceholders[low]
}

func unwrapBoxFrame(line string) (inner string, boxed bool) {
	trimmed := strings.TrimRight(line, " \t")
	leftTrim := strings.TrimLeft(trimmed, " ")
	for _, b := range []string{"│", "┃"} {
		if strings.HasPrefix(leftTrim, b) {
			rest := strings.TrimPrefix(leftTrim, b)
			if strings.HasSuffix(rest, b) {
				rest = strings.TrimSuffix(rest, b)
			}
			return strings.TrimRight(rest, " \t"), true
		}
	}
	return trimmed, false
}

func extractPromptLineRaw(rawLine string) (content string, gutterWidth int, boxed bool, ok bool) {
	s, isBoxed := unwrapBoxFrame(rawLine)
	leadSpaces := 0
	for leadSpaces < len(s) && s[leadSpaces] == ' ' {
		leadSpaces++
	}
	rest := s[leadSpaces:]
	switch {
	case rest == "":
		return "", 0, isBoxed, false
	case strings.HasPrefix(rest, "❯"):
		after := strings.TrimPrefix(rest, "❯")
		if strings.HasPrefix(after, " ") {
			return after[1:], leadSpaces + 2, isBoxed, true
		}
		return after, leadSpaces + 1, isBoxed, true
	case strings.HasPrefix(rest, "›"):
		after := strings.TrimPrefix(rest, "›")
		if strings.HasPrefix(after, " ") {
			return after[1:], leadSpaces + 2, isBoxed, true
		}
		return after, leadSpaces + 1, isBoxed, true
	case rest[0] == '>' && (len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t'):
		after := rest[1:]
		if strings.HasPrefix(after, " ") {
			return after[1:], leadSpaces + 2, isBoxed, true
		}
		return after, leadSpaces + 1, isBoxed, true
	}
	return "", 0, isBoxed, false
}

func extractPromptLineContent(line string) (string, bool) {
	content, _, _, ok := extractPromptLineRaw(line)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(content), true
}

func isBoxBorderLine(s string) bool {
	hasRule := false
	for _, r := range strings.TrimSpace(s) {
		if r == '─' || r == '═' || r == '━' {
			hasRule = true
		} else if !strings.ContainsRune("┄┅┈┉╭╮╰╯┌┐└┘├┤┬┴┼ ", r) {
			return false
		}
	}
	return hasRule
}

// isKnownStatusChromeLine matches ONLY genuine TUI box borders and structurally anchored
// CLI footer/status bars so arbitrary user prose (e.g. "请检查 Ctrl+S 保存行为") is never
// mistaken for status chrome.
func isKnownStatusChromeLine(line string) bool {
	if isBoxBorderLine(line) {
		return true
	}
	inner, _ := unwrapBoxFrame(line)
	s := strings.TrimSpace(inner)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if statusCtxBarRe.MatchString(low) || statusPercentBarRe.MatchString(low) {
		return true
	}
	for _, pfx := range statusShortcutPfxs {
		if strings.HasPrefix(low, pfx) {
			return true
		}
	}
	modelCandidate := strings.TrimSpace(strings.TrimLeft(low, "•●◆▸▪"))
	modelCandidate = strings.TrimSpace(strings.TrimPrefix(modelCandidate, "|"))
	if statusGPTFooterRe.MatchString(modelCandidate) || statusModelBarRe.MatchString(modelCandidate) {
		return true
	}
	if strings.Contains(low, "· always-approve") || strings.Contains(low, "| always-approve") {
		return true
	}
	if strings.Contains(low, "清屏线") {
		return true
	}
	return false
}

func isLoadingOrBusyLine(line string) bool {
	if strings.ContainsAny(line, spinnerRunes) {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "│┃•●◆▸▪")))
	trimmed := strings.TrimRight(low, ".… ")
	for _, tok := range loadingBusyTokens {
		if trimmed == tok || strings.HasPrefix(low, tok+" ") || strings.HasPrefix(low, tok+"(") ||
			strings.HasPrefix(low, tok+"...") || strings.HasPrefix(low, tok+"…") || (len(tok) >= 10 && strings.Contains(low, tok)) {
			return true
		}
	}
	return false
}

func inspectActivePrompt(nonEmpty []string) (state int, content string, promptIdx int) {
	start := max(0, len(nonEmpty)-25)
	for i := len(nonEmpty) - 1; i >= start; i-- {
		c, ok := extractPromptLineContent(nonEmpty[i])
		if !ok {
			continue
		}
		if c != "" && !isPromptPlaceholder(c) {
			return promptStateDraft, c, i
		}
		hasUnrecognized := false
		for _, below := range nonEmpty[i+1:] {
			if isLoadingOrBusyLine(below) {
				return promptStateNone, "", -1
			}
			if !isKnownStatusChromeLine(below) {
				hasUnrecognized = true
			}
		}
		if hasUnrecognized {
			return promptStateDraft, "", i
		}
		return promptStateEmpty, "", i
	}
	return promptStateNone, "", -1
}

func classifyPaneScreen(paneText string) (status, detail string) {
	clean := ansiEscapeRe.ReplaceAllString(paneText, "")
	var nonEmpty []string
	for _, ln := range strings.Split(clean, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			nonEmpty = append(nonEmpty, t)
		}
	}
	if len(nonEmpty) == 0 {
		return seatStatusUnknown, "blank pane screen"
	}
	zone := nonEmpty[max(0, len(nonEmpty)-10):]
	zoneJoined := strings.ToLower(strings.Join(zone, "\n"))
	for _, ap := range awaitPanePatterns {
		if strings.Contains(zoneJoined, ap[0]) {
			return seatStatusAwaitingUser, ap[1]
		}
	}
	for _, bp := range busyPanePatterns {
		if strings.Contains(zoneJoined, bp) {
			return seatStatusBusy, "active indicator: " + bp
		}
	}
	for _, ln := range zone {
		low := strings.ToLower(ln)
		if low == "thinking" || strings.HasPrefix(low, "thinking ") || strings.HasPrefix(low, "thinking(") {
			return seatStatusBusy, "active indicator: thinking"
		}
		if strings.ContainsAny(ln, spinnerRunes) {
			return seatStatusBusy, "active spinner"
		}
	}
	switch st, _, _ := inspectActivePrompt(nonEmpty); st {
	case promptStateDraft:
		return seatStatusHasDraft, "uncommitted draft in input prompt"
	case promptStateEmpty:
		return seatStatusReadyIdle, ""
	default:
		return seatStatusUnknown, "no recognized input prompt in bottom screen"
	}
}

func findActivePromptRawIndex(rawLines []string) (promptIdx int, content string, gutterWidth int, boxed bool) {
	seenNonEmpty := 0
	for i := len(rawLines) - 1; i >= 0 && seenNonEmpty < 25; i-- {
		if strings.TrimSpace(rawLines[i]) == "" {
			continue
		}
		seenNonEmpty++
		c, gw, isBoxed, ok := extractPromptLineRaw(rawLines[i])
		if ok {
			return i, c, gw, isBoxed
		}
	}
	return -1, "", 0, false
}

// extractStagedInputLines preserves hard newlines, interior blank lines, and exact
// leading indentation from the active prompt line down to the first strict status-chrome line.
func extractStagedInputLines(rawLines []string, promptIdx int, promptContent string, boxed bool) []string {
	lines := make([]string, 0, len(rawLines)-promptIdx)
	lines = append(lines, strings.TrimRight(promptContent, " \t"))
	for k := promptIdx + 1; k < len(rawLines); k++ {
		if isKnownStatusChromeLine(rawLines[k]) {
			break
		}
		ln := strings.TrimRight(rawLines[k], " \t")
		if boxed {
			ln, _ = unwrapBoxFrame(ln)
		}
		lines = append(lines, ln)
	}
	for len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// matchLinesExactOrSoftWrap checks each expected line against either an exact captured
// line (identical indentation and content) or an exact contiguous concatenation of
// terminal-width soft-wrapped non-empty segments, never joining across hard newlines
// and never inventing or dropping spaces.
func matchLinesExactOrSoftWrap(wantLines, gotLines []string) bool {
	if len(wantLines) == 0 || len(gotLines) < len(wantLines) {
		return false
	}
	const minWrapSegmentBytes = 12
	nW, nG := len(wantLines), len(gotLines)
	memo := make([]int8, (nW+1)*(nG+1))
	var dfs func(wi, gi int) bool
	dfs = func(wi, gi int) bool {
		if wi == nW {
			return gi == nG
		}
		if gi >= nG {
			return false
		}
		idx := wi*(nG+1) + gi
		if memo[idx] != 0 {
			return memo[idx] == 1
		}
		want := wantLines[wi]
		matched := false
		if gotLines[gi] == want {
			matched = dfs(wi+1, gi+1)
		} else if want != "" && gotLines[gi] != "" && len(gotLines[gi]) >= minWrapSegmentBytes && strings.HasPrefix(want, gotLines[gi]) {
			var b strings.Builder
			b.WriteString(gotLines[gi])
			for gj := gi + 1; gj < nG; gj++ {
				if gotLines[gj] == "" {
					break
				}
				b.WriteString(gotLines[gj])
				cur := b.String()
				if cur == want {
					if dfs(wi+1, gj+1) {
						matched = true
						break
					}
				}
				if !strings.HasPrefix(want, cur) || len(gotLines[gj]) < minWrapSegmentBytes {
					break
				}
			}
		}
		if matched {
			memo[idx] = 1
		} else {
			memo[idx] = -1
		}
		return matched
	}
	return dfs(0, 0)
}

func linesMatchDisplayWrap(expected string, gotLines []string, gutterWidth int) bool {
	norm := strings.ReplaceAll(strings.ReplaceAll(expected, "\r\n", "\n"), "\r", "\n")
	wantLines := strings.Split(norm, "\n")
	for i := range wantLines {
		wantLines[i] = strings.TrimRight(wantLines[i], " \t")
	}
	if matchLinesExactOrSoftWrap(wantLines, gotLines) {
		return true
	}
	if gutterWidth > 0 && len(gotLines) > 1 {
		gutter := strings.Repeat(" ", gutterWidth)
		unguttered := make([]string, len(gotLines))
		unguttered[0] = gotLines[0]
		allHaveGutter := true
		for i := 1; i < len(gotLines); i++ {
			if gotLines[i] == "" {
				unguttered[i] = ""
				continue
			}
			if !strings.HasPrefix(gotLines[i], gutter) {
				allHaveGutter = false
				break
			}
			unguttered[i] = strings.TrimPrefix(gotLines[i], gutter)
		}
		if allHaveGutter && matchLinesExactOrSoftWrap(wantLines, unguttered) {
			return true
		}
	}
	return false
}

func screenMatchesStagedInput(screenText, expected string, exactCmd bool) bool {
	clean := ansiEscapeRe.ReplaceAllString(screenText, "")
	clean = strings.ReplaceAll(strings.ReplaceAll(clean, "\r\n", "\n"), "\r", "\n")
	rawLines := strings.Split(clean, "\n")
	promptIdx, promptContent, gutterWidth, boxed := findActivePromptRawIndex(rawLines)
	if promptIdx < 0 {
		return false
	}
	trimmedPrompt := strings.TrimSpace(promptContent)
	if trimmedPrompt == "" || isPromptPlaceholder(trimmedPrompt) {
		return false
	}
	inputLines := extractStagedInputLines(rawLines, promptIdx, promptContent, boxed)
	if exactCmd {
		want := strings.TrimSpace(expected)
		return len(inputLines) == 1 && trimmedPrompt == want && inputLines[0] == want
	}
	return linesMatchDisplayWrap(expected, inputLines, gutterWidth)
}
