package main

import (
	"regexp"
	"strings"
	"unicode"
)

const (
	spinnerRunes = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏◐◓◑◒⣾⣽⣻⢿⡿⣟⣯⣷"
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
	loadingBusyTokens  = []string{"loading", "thinking", "working", "connecting", "initializing", "starting", "booting", "generating", "running", "still streaming", "streaming", "waiting for response", "esc to interrupt", "ctrl+c to cancel", "ctrl-c to cancel", "加载中", "思考中", "处理中", "正在生成"}
	awaitPanePatterns  = [][2]string{
		{"do you trust the contents", "trust confirmation prompt"}, {"trust this folder", "trust folder prompt"}, {"do you want to proceed", "confirmation prompt"},
		{"please sign in", "sign-in prompt"}, {"sign in to", "sign-in prompt"}, {"sign in with", "sign-in prompt"}, {"login required", "sign-in prompt"},
		{"enter api key", "API key prompt"}, {"enter your api key", "API key prompt"}, {"paste your api key", "API key prompt"}, {"api key:", "API key prompt"}, {"api key required", "API key prompt"},
		{"allow once", "permission prompt"}, {"allow always", "permission prompt"}, {"allow for this session", "permission prompt"}, {"do you want to allow", "permission prompt"},
		{"allow this command", "permission prompt"}, {"allow this tool", "permission prompt"}, {"[y/n]", "y/N confirmation prompt"}, {"(y/n)", "y/N confirmation prompt"},
		{" y/n?", "y/N confirmation prompt"}, {"press enter to continue", "enter confirmation prompt"}, {"press enter to confirm", "enter confirmation prompt"},
	}
	busyPanePatterns = []string{"esc to interrupt", "ctrl+c to cancel", "ctrl-c to cancel", "working (", "waiting for response", "thinking...", "thinking…", "running tool", "running command", "running...", "running…", "generating...", "generating…"}
)

type promptCandidate struct {
	idx     int
	content string
	glyph   rune
	boxed   bool
}

type activeInputRegion struct {
	promptIdx     int
	promptGlyph   rune
	promptContent string
	boxed         bool
	endIdx        int
	hasBottomSep  bool
	ambiguous     bool
	reason        string
}

func normalizeScreenText(screenText string) string {
	clean := ansiEscapeRe.ReplaceAllString(screenText, "")
	return strings.ReplaceAll(strings.ReplaceAll(clean, "\r\n", "\n"), "\r", "\n")
}

func isPromptPlaceholder(rest string) bool {
	low := strings.ToLower(strings.TrimSpace(rest))
	return low == "" || exactPromptPlaceholders[low]
}

func isDedicatedPromptGlyph(g rune) bool {
	return g == '›' || g == '❯'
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

func extractPromptLineRaw(rawLine string) (content string, glyph rune, boxed bool, ok bool) {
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
		return strings.TrimPrefix(after, " "), '❯', isBoxed, true
	case strings.HasPrefix(rest, "›"):
		after := strings.TrimPrefix(rest, "›")
		return strings.TrimPrefix(after, " "), '›', isBoxed, true
	case rest[0] == '>' && (len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t'):
		after := rest[1:]
		return strings.TrimPrefix(after, " "), '>', isBoxed, true
	}
	return "", 0, isBoxed, false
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

// isKnownStatusFooterLine matches ONLY structurally anchored CLI status footers
// (excluding horizontal separators) so arbitrary user prose such as "Tab: ..." or
// "...清屏线..." is never mistaken for status chrome.
func isKnownStatusFooterLine(line string) bool {
	if isHorizontalSeparatorLine(line) {
		return false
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

func isKnownStatusChromeLine(line string) bool {
	return isHorizontalSeparatorLine(line) || isKnownStatusFooterLine(line)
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

// findVerifiedInputBottom locates the bottom boundary of the active input region by
// scanning bottom-up past ONLY blank lines and verified status-footer lines. A horizontal
// separator is accepted as the bottom border ONLY when every non-empty line strictly below
// it is a recognized status footer, so interior Markdown horizontal rules (e.g. "───")
// above remaining draft lines are never mistaken for the input-box bottom edge.
func findVerifiedInputBottom(rawLines []string) (endIdx int, hasBottomSep bool, ok bool) {
	bot := len(rawLines) - 1
	for bot >= 0 && strings.TrimSpace(rawLines[bot]) == "" {
		bot--
	}
	if bot < 0 {
		return 0, false, false
	}
	for bot >= 0 {
		if strings.TrimSpace(rawLines[bot]) == "" || isKnownStatusFooterLine(rawLines[bot]) {
			bot--
			continue
		}
		break
	}
	if bot < 0 {
		return 0, false, false
	}
	if isHorizontalSeparatorLine(rawLines[bot]) {
		return bot, true, true
	}
	return bot + 1, false, true
}

// locateActiveInputRegion is the single input-region locator shared by BOTH first-probe
// readiness checks and second-probe pre-Enter verification. It anchors the verified bottom
// border/footer first, then resolves the active prompt line via layout borders or
// unambiguous prompt candidates, failing closed whenever multiple candidates cannot be
// safely disambiguated.
func locateActiveInputRegion(rawLines []string) activeInputRegion {
	endIdx, hasBottomSep, ok := findVerifiedInputBottom(rawLines)
	if !ok {
		return activeInputRegion{promptIdx: -1, reason: "no recognized input prompt in bottom screen"}
	}
	winStart := endIdx
	seenNonEmpty := 0
	for i := endIdx - 1; i >= 0 && seenNonEmpty < 25; i-- {
		if strings.TrimSpace(rawLines[i]) != "" {
			seenNonEmpty++
		}
		winStart = i
	}

	if hasBottomSep {
		botSepW := terminalCellWidth(strings.TrimSpace(rawLines[endIdx]))
		for s := endIdx - 1; s >= winStart; s-- {
			if !isHorizontalSeparatorLine(rawLines[s]) {
				continue
			}
			if terminalCellWidth(strings.TrimSpace(rawLines[s])) < botSepW-2 {
				continue
			}
			firstIdx := -1
			for k := s + 1; k < endIdx; k++ {
				if strings.TrimSpace(rawLines[k]) != "" {
					firstIdx = k
					break
				}
			}
			if firstIdx < 0 {
				continue
			}
			content, glyph, boxed, isPrompt := extractPromptLineRaw(rawLines[firstIdx])
			if !isPrompt {
				continue
			}
			spoofed := false
			for k := s - 1; k >= winStart; k-- {
				if isKnownStatusFooterLine(rawLines[k]) && k > winStart && isHorizontalSeparatorLine(rawLines[k-1]) {
					break
				}
				ec, eg, _, eok := extractPromptLineRaw(rawLines[k])
				if !eok {
					continue
				}
				if isPromptPlaceholder(ec) || (glyph == '>' && isDedicatedPromptGlyph(eg)) {
					spoofed = true
					break
				}
			}
			if spoofed {
				continue
			}
			return activeInputRegion{
				promptIdx:     firstIdx,
				promptGlyph:   glyph,
				promptContent: content,
				boxed:         boxed,
				endIdx:        endIdx,
				hasBottomSep:  true,
			}
		}
	}

	var cands []promptCandidate
	for i := winStart; i < endIdx; i++ {
		if strings.TrimSpace(rawLines[i]) == "" {
			continue
		}
		content, glyph, boxed, pok := extractPromptLineRaw(rawLines[i])
		if pok {
			cands = append(cands, promptCandidate{idx: i, content: content, glyph: glyph, boxed: boxed})
		}
	}
	if len(cands) == 0 {
		return activeInputRegion{promptIdx: -1, endIdx: endIdx, hasBottomSep: hasBottomSep, reason: "no recognized input prompt in bottom screen"}
	}
	if len(cands) == 1 {
		c := cands[0]
		return activeInputRegion{
			promptIdx:     c.idx,
			promptGlyph:   c.glyph,
			promptContent: c.content,
			boxed:         c.boxed,
			endIdx:        endIdx,
			hasBottomSep:  hasBottomSep,
		}
	}

	// Single dedicated Unicode prompt (›/❯) at cands[0] followed only by ASCII '>' lines
	// (Markdown blockquotes inside that prompt's multi-line draft).
	if isDedicatedPromptGlyph(cands[0].glyph) {
		allLaterASCIIQuote := true
		for _, c := range cands[1:] {
			if c.glyph != '>' {
				allLaterASCIIQuote = false
				break
			}
		}
		if allLaterASCIIQuote {
			c := cands[0]
			return activeInputRegion{
				promptIdx:     c.idx,
				promptGlyph:   c.glyph,
				promptContent: c.content,
				boxed:         c.boxed,
				endIdx:        endIdx,
				hasBottomSep:  hasBottomSep,
			}
		}
	}

	// An earlier empty/placeholder prompt cannot be a submitted historical turn;
	// treat it as the start of an active multi-line draft so neither probe skips it.
	for _, c := range cands[:len(cands)-1] {
		if isPromptPlaceholder(c.content) {
			return activeInputRegion{
				promptIdx:     c.idx,
				promptGlyph:   c.glyph,
				promptContent: c.content,
				boxed:         c.boxed,
				endIdx:        endIdx,
				hasBottomSep:  hasBottomSep,
			}
		}
	}

	return activeInputRegion{
		promptIdx:    -1,
		endIdx:       endIdx,
		hasBottomSep: hasBottomSep,
		ambiguous:    true,
		reason:       "ambiguous multiple prompt candidates without top input border",
	}
}

func classifyPaneScreen(paneText string) (status, detail string) {
	clean := normalizeScreenText(paneText)
	rawLines := strings.Split(clean, "\n")
	var nonEmpty []string
	for _, ln := range rawLines {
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
	reg := locateActiveInputRegion(rawLines)
	if reg.promptIdx < 0 {
		return seatStatusUnknown, reg.reason
	}
	for _, ln := range rawLines[reg.promptIdx+1 : reg.endIdx] {
		if isLoadingOrBusyLine(ln) {
			return seatStatusUnknown, "loading or streaming indicator below prompt"
		}
	}
	if !isPromptPlaceholder(reg.promptContent) {
		return seatStatusHasDraft, "uncommitted draft in input prompt"
	}
	for _, ln := range rawLines[reg.promptIdx+1 : reg.endIdx] {
		inner := ln
		if reg.boxed {
			inner, _ = unwrapBoxFrame(ln)
		}
		if strings.TrimSpace(inner) != "" {
			return seatStatusHasDraft, "uncommitted draft in input prompt"
		}
	}
	return seatStatusReadyIdle, ""
}

// extractRegionInputLines preserves hard newlines, interior blank lines, and exact
// leading indentation inside the verified input region [reg.promptIdx, reg.endIdx).
func extractRegionInputLines(rawLines []string, reg activeInputRegion) []string {
	lines := make([]string, 0, reg.endIdx-reg.promptIdx)
	lines = append(lines, strings.TrimRight(reg.promptContent, " \t"))
	for k := reg.promptIdx + 1; k < reg.endIdx; k++ {
		ln := strings.TrimRight(rawLines[k], " \t")
		if reg.boxed {
			ln, _ = unwrapBoxFrame(ln)
		}
		lines = append(lines, ln)
	}
	for len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// screenMatchesStagedInput verifies that the active input region captured via
// `tmux capture-pane -p -J` matches expected exactly line-for-line. Because tmux -J
// already rejoins terminal soft-wrapped rows (GRID_LINE_WRAPPED), every newline that
// survives in screenText is treated as an explicit content boundary without any
// width-based re-joining heuristic.
func screenMatchesStagedInput(screenText, expected string, exactCmd bool) bool {
	clean := normalizeScreenText(screenText)
	rawLines := strings.Split(clean, "\n")
	reg := locateActiveInputRegion(rawLines)
	if reg.promptIdx < 0 {
		return false
	}
	for _, ln := range rawLines[reg.promptIdx+1 : reg.endIdx] {
		if isLoadingOrBusyLine(ln) {
			return false
		}
	}
	trimmedPrompt := strings.TrimSpace(reg.promptContent)
	if trimmedPrompt == "" || isPromptPlaceholder(trimmedPrompt) {
		return false
	}
	inputLines := extractRegionInputLines(rawLines, reg)
	if exactCmd {
		want := strings.TrimSpace(expected)
		return len(inputLines) == 1 && trimmedPrompt == want && inputLines[0] == want
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(expected, "\r\n", "\n"), "\r", "\n")
	wantLines := strings.Split(norm, "\n")
	if len(wantLines) != len(inputLines) {
		return false
	}
	for i := range wantLines {
		if strings.TrimRight(wantLines[i], " \t") != inputLines[i] {
			return false
		}
	}
	return true
}
