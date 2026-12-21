package main

import (
	"regexp"
	"strings"
)

const (
	footerEffortWord = `(?:low|medium|high|xhigh|max|fast|mini|nano|pro|thinking|auto)`
	footerEffortOpt  = `(?:\s+` + footerEffortWord + `|\s*\(` + footerEffortWord + `\))?`
	footerQuotaTok   = `(?:[a-z]{0,2}(?:5h|\d+m|周|日|月)\s*(?:已用|剩)?\s*\d+(?:\.\d+)?%)`
)

var (
	// Primary status-bar segments: EVERY pattern is strictly full-segment anchored (^...$)
	// so trailing natural-language prose can never match a status footer.
	footerPrimaryCtxRe = regexp.MustCompile(
		`^ctx(?::|\s+)\s*(?:未知|就绪|\d+(?:\.\d+)?(?:[km]|%)(?:\s*/\s*\d+(?:\.\d+)?[km])?(?:\s*\(\d+(?:\.\d+)?[km]\s*/\s*\d+(?:\.\d+)?[km]\))?)$`,
	)
	footerPrimaryPctRe = regexp.MustCompile(
		`^\d{1,3}(?:\.\d+)?%\s+(?:context\s+)?(?:left|remaining|used|ctx|quota|free)$`,
	)
	footerPrimaryTokensRe = regexp.MustCompile(
		`^\d+(?:\.\d+)?[km]?(?:/\d+(?:\.\d+)?[km]?)?\s+tokens$`,
	)
	footerPrimaryGPTRe = regexp.MustCompile(
		`^gpt-\d[a-z0-9._-]*` + footerEffortOpt + `$`,
	)
	footerPrimaryGrokRe = regexp.MustCompile(
		`^grok(?:-\d[a-z0-9._-]*|\s+(?:build\s+)?\d[a-z0-9._-]*)` + footerEffortOpt + `$`,
	)
	footerPrimaryGeminiRe = regexp.MustCompile(
		`^(?:agy\s+)?gemini(?:-[a-z0-9._-]+|\s+\d+(?:\.\d+)?(?:\s+(?:neon|carbon|hydrogen|argon|pro|flash|ultra|nano)){0,2})` + footerEffortOpt + `$`,
	)
	footerPrimaryClaudeRe = regexp.MustCompile(
		`^claude(?:-[a-z0-9._-]+|\s+(?:sonnet|opus|haiku)(?:\s+\d+(?:\.\d+)*)?|\s+\d+(?:\.\d+)*(?:\s+(?:sonnet|opus|haiku))?)` + footerEffortOpt + `$`,
	)
	footerPrimaryShortcutRe = regexp.MustCompile(
		`^(?:\?\s*for\s+shortcuts|←\s*for\s+agents|shift\+tab:(?:mode|plan|auto|edit|normal|accept\s+edits|bypass)|shift\+tab\s+to\s+(?:cycle(?:\s+(?:modes?|permissions?))?|accept\s+edits)|ctrl\+o\s+to\s+(?:expand|collapse|view|toggle)(?:\s+(?:transcript|output|details|thinking))?|[▲⚠]\s*\d+\s+warnings?)$`,
	)

	// Companion status-bar segments: valid ONLY when paired with >= 1 primary segment
	// via |, │, or · so standalone words/paths in user drafts never act as footers.
	footerCompanionModeRe = regexp.MustCompile(
		`^(?:low|medium|high|xhigh|max|fast|auto|plan|edit|normal|always-approve|accept\s+edits|bypass\s+permissions|full-auto|read-only|workspace-write|sandbox|f2\s+to\s+view|esc\s+to\s+clear)$`,
	)
	footerCompanionPathRe = regexp.MustCompile(
		`^(?:~(?:/[a-z0-9._/@:+-]+)?|/[a-z0-9._-]+/[a-z0-9._/@:+-]+|\./[a-z0-9._/@:+-]+|[a-z]:\\[a-z0-9._\\@:+-]+)$`,
	)
	footerCompanionQuotaLineRe = regexp.MustCompile(
		`^(?:(?:收口线|清屏线)\s+\d+(?:\.\d+)?[km](?:\s*\(/usage\))?|/usage查总额|达\d+[km]建议清屏|3×建议/(?:new|clear)|(?:codex|claude|grok|gemini|agy|kimi|qwen)\s+(?:就绪|额度就绪|自动压缩就绪|自动压缩|官方\s*cli\s*直连))$`,
	)
	footerCompanionQuotaBadgeRe = regexp.MustCompile(
		`^(?:(?:codex|claude|grok|gemini|agy|kimi|qwen)\s+)?` + footerQuotaTok + `(?:\s+` + footerQuotaTok + `)*(?:\s*\(剩\d{1,3}%\))?$`,
	)
)

func isStatusBulletOnly(s string) bool {
	switch s {
	case "•", "●", "◆", "▸", "▪", "○":
		return true
	default:
		return false
	}
}

func stripLeadingStatusBullet(s string) string {
	for _, b := range []string{"•", "●", "◆", "▸", "▪", "○"} {
		if strings.HasPrefix(s, b) {
			rest := strings.TrimPrefix(s, b)
			if len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
				return strings.TrimSpace(rest)
			}
		}
	}
	return s
}

func splitFooterSegments(s string) ([]string, bool) {
	var segs []string
	var cur strings.Builder
	for _, r := range s {
		if r == '|' || r == '│' || r == '·' {
			part := strings.TrimSpace(cur.String())
			if part == "" {
				return nil, false
			}
			segs = append(segs, part)
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	part := strings.TrimSpace(cur.String())
	if part == "" {
		return nil, false
	}
	segs = append(segs, part)
	return segs, true
}

func isPrimaryFooterSegment(seg string) bool {
	return footerPrimaryCtxRe.MatchString(seg) ||
		footerPrimaryPctRe.MatchString(seg) ||
		footerPrimaryTokensRe.MatchString(seg) ||
		footerPrimaryGPTRe.MatchString(seg) ||
		footerPrimaryGrokRe.MatchString(seg) ||
		footerPrimaryGeminiRe.MatchString(seg) ||
		trioExtraModelFooter.MatchString(seg) ||
		footerPrimaryClaudeRe.MatchString(seg) ||
		footerPrimaryShortcutRe.MatchString(seg)
}

func isCompanionFooterSegment(seg string) bool {
	return footerCompanionModeRe.MatchString(seg) ||
		footerCompanionPathRe.MatchString(seg) ||
		footerCompanionQuotaLineRe.MatchString(seg) ||
		footerCompanionQuotaBadgeRe.MatchString(seg)
}

// isKnownStatusFooterLine validates the ENTIRE trimmed line segment-by-segment
// (excluding horizontal separators). Every pipe/dot-delimited segment must match
// a strict full-segment footer grammar and at least one primary status anchor
// must be present, so trailing prose like "ctx 1k 只是示例，请保留" is always rejected.
func isKnownStatusFooterLine(line string) bool {
	if isHorizontalSeparatorLine(line) {
		return false
	}
	inner, _ := unwrapBoxFrame(line)
	s := strings.TrimSpace(inner)
	if s == "" {
		return false
	}
	segs, ok := splitFooterSegments(strings.ToLower(s))
	if !ok {
		return false
	}
	hasPrimary := false
	for _, rawSeg := range segs {
		if isStatusBulletOnly(rawSeg) {
			continue
		}
		seg := stripLeadingStatusBullet(rawSeg)
		if isPrimaryFooterSegment(seg) {
			hasPrimary = true
			continue
		}
		if isCompanionFooterSegment(seg) {
			continue
		}
		return false
	}
	return hasPrimary
}
