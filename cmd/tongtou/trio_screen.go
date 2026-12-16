package main

import (
	"regexp"
	"strings"
	"unicode"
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
	statusCtxBarRe     = regexp.MustCompile(`^(?:[•●◆▸▪]\s*(?:[|│]\s*)?)?ctx\s+(?:\d|未知)`)
	statusPercentBarRe = regexp.MustCompile(`^(?:[•●◆▸▪]\s*(?:[|│]\s*)?)?\d{1,3}%\s+(?:context\s+)?(?:left|remaining|used|ctx|quota|free)\b`)
	statusGPTFooterRe  = regexp.MustCompile(`^gpt-\d[^\s]*(?:\s+(?:low|medium|high|xhigh|max|fast|mini|nano|pro)|\s*\([^)]+\))?(?:\s*[·|│].*)?$`)
	statusModelBarRe   = regexp.MustCompile(`^(?:grok|gemini|claude)(?:-[a-z0-9._-]+|\s+(?:\d[a-z0-9._-]*|sonnet|opus|haiku|pro|flash|neon|carbon)(?:\s+[a-z0-9._-]+){0,2})(?:\s+(?:low|medium|high|xhigh|max|fast|mini)|\s*\([^)]+\))?(?:\s*[·|│].*)?$`)
	statusShortcutRe   = regexp.MustCompile(`^(?:←\s*for\s+agents|\?\s*for\s+shortcuts|shift\+tab:mode\b|shift\+tab\s+to\s+cycle\b|shift\+tab:[^│|·]*[│|·]|ctrl\+o\s+to\s+)`)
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

func isHorizontalSeparatorLine(s string) bool {
	ruleCount := 0
	for _, r := range strings.TrimSpace(s) {
		if r == '─' || r == '═' || r == '━' {
			ruleCount++
		} else if !strings.ContainsRune("┄┅┈┉╭╮╰╯┌┐└┘├┤┬┴┼ ", r) {
			return false
		}
	}
	return ruleCount >= 3
}

// findInputRegionEnd locates the bottom boundary of the active prompt's input area.
// When a horizontal separator exists below promptIdx, the input region is strictly
// lines[promptIdx:sepIdx] and no line above sepIdx may ever be classified as status chrome.
func findInputRegionEnd(lines []string, promptIdx int) (int, bool) {
	for k := promptIdx + 1; k < len(lines); k++ {
		if isHorizontalSeparatorLine(lines[k]) {
			return k, true
		}
	}
	return len(lines), false
}

// isKnownStatusChromeLine matches ONLY genuine TUI horizontal borders and structurally
// anchored CLI status footers so arbitrary user prose (e.g. containing "清屏线" or
// starting with "Tab:") is never mistaken for status chrome.
func isKnownStatusChromeLine(line string) bool {
	if isHorizontalSeparatorLine(line) {
		return true
	}
	inner, _ := unwrapBoxFrame(line)
	s := strings.TrimSpace(inner)
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if statusCtxBarRe.MatchString(low) || statusPercentBarRe.MatchString(low) || statusShortcutRe.MatchString(low) {
		return true
	}
	modelCandidate := strings.TrimSpace(strings.TrimLeft(low, "•●◆▸▪"))
	modelCandidate = strings.TrimSpace(strings.TrimPrefix(modelCandidate, "|"))
	modelCandidate = strings.TrimSpace(strings.TrimPrefix(modelCandidate, "│"))
	return statusGPTFooterRe.MatchString(modelCandidate) || statusModelBarRe.MatchString(modelCandidate)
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
		endIdx, hasSep := findInputRegionEnd(nonEmpty, i)
		if hasSep {
			for _, inBox := range nonEmpty[i+1 : endIdx] {
				if isLoadingOrBusyLine(inBox) {
					return promptStateNone, "", -1
				}
				inner, _ := unwrapBoxFrame(inBox)
				if strings.TrimSpace(inner) != "" {
					return promptStateDraft, "", i
				}
			}
			for _, below := range nonEmpty[endIdx+1:] {
				if isLoadingOrBusyLine(below) || !isKnownStatusChromeLine(below) {
					return promptStateNone, "", -1
				}
			}
			return promptStateEmpty, "", i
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

func terminalCellWidth(s string) int {
	w := 0
	for _, r := range s {
		if r == 0 || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if (r >= 0x1100 && r <= 0x115F) || r == 0x2329 || r == 0x232A ||
			(r >= 0x2E80 && r <= 0x303E) || (r >= 0x3040 && r <= 0xA4CF) ||
			(r >= 0xAC00 && r <= 0xD7A3) || (r >= 0xF900 && r <= 0xFAFF) ||
			(r >= 0xFE10 && r <= 0xFE19) || (r >= 0xFE30 && r <= 0xFE6F) ||
			(r >= 0xFF00 && r <= 0xFF60) || (r >= 0xFFE0 && r <= 0xFFE6) ||
			(r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x20000 && r <= 0x3FFFD) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

// extractStagedInputLines preserves hard newlines, interior blank lines, and exact
// leading indentation inside the input region. When a horizontal separator exists below
// promptIdx, every line strictly above that separator is treated as user input verbatim.
func extractStagedInputLines(rawLines []string, promptIdx int, promptContent string, boxed bool) ([]string, int) {
	endIdx, hasSep := findInputRegionEnd(rawLines, promptIdx)
	sepWidth := 0
	if hasSep {
		sepWidth = terminalCellWidth(strings.TrimSpace(rawLines[endIdx]))
	}
	lines := make([]string, 0, endIdx-promptIdx)
	lines = append(lines, strings.TrimRight(promptContent, " \t"))
	for k := promptIdx + 1; k < endIdx; k++ {
		if !hasSep && isKnownStatusChromeLine(rawLines[k]) {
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
	return lines, sepWidth
}

// matchLinesExactOrSoftWrap checks each expected line against either an exact captured
// line (identical indentation and content) or a width-verified terminal soft-wrap where
// each wrapped row reaches the right edge of effectiveWidth (within 1 cell for wide CJK)
// and continuation rows preserve exact characters without inventing whitespace.
func matchLinesExactOrSoftWrap(wantLines, gotLines []string, gutterWidth, effectiveWidth int) bool {
	if len(wantLines) == 0 || len(gotLines) < len(wantLines) {
		return false
	}
	canSoftWrapAfter := func(gi int) bool {
		if effectiveWidth <= 0 {
			return false
		}
		w := terminalCellWidth(gotLines[gi])
		if gi == 0 {
			w += gutterWidth
		}
		return w >= effectiveWidth-1
	}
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
		} else if want != "" && gotLines[gi] != "" && canSoftWrapAfter(gi) && strings.HasPrefix(want, gotLines[gi]) {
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
				if !strings.HasPrefix(want, cur) || !canSoftWrapAfter(gj) {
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

func linesMatchDisplayWrap(expected string, gotLines []string, gutterWidth, effectiveWidth int) bool {
	norm := strings.ReplaceAll(strings.ReplaceAll(expected, "\r\n", "\n"), "\r", "\n")
	wantLines := strings.Split(norm, "\n")
	for i := range wantLines {
		wantLines[i] = strings.TrimRight(wantLines[i], " \t")
	}
	return matchLinesExactOrSoftWrap(wantLines, gotLines, gutterWidth, effectiveWidth)
}

func screenMatchesStagedInput(screenText, expected string, exactCmd bool, paneWidth int) bool {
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
	inputLines, sepWidth := extractStagedInputLines(rawLines, promptIdx, promptContent, boxed)
	if exactCmd {
		want := strings.TrimSpace(expected)
		return len(inputLines) == 1 && trimmedPrompt == want && inputLines[0] == want
	}
	effectiveWidth := paneWidth
	if effectiveWidth <= 0 && sepWidth >= 20 {
		effectiveWidth = sepWidth
	}
	if boxed {
		if effectiveWidth > 2 {
			effectiveWidth -= 2
		} else {
			effectiveWidth = 0
		}
	}
	return linesMatchDisplayWrap(expected, inputLines, gutterWidth, effectiveWidth)
}
