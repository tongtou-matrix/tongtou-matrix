package main

import (
	"fmt"
	"strings"
)

const (
	maxHandoffBriefBytes    = 64 * 1024
	grokContextWindowTokens = 256000
	usageSourceMeasured     = "measured"
	usageSourceEstimated    = "estimated"
	usageSourceUnknown      = "unknown"
)

func normalizeUsageSource(src string, tokens int) string {
	if tokens <= 0 {
		return usageSourceUnknown
	}
	switch strings.ToLower(strings.TrimSpace(src)) {
	case usageSourceMeasured:
		return usageSourceMeasured
	case usageSourceEstimated:
		return usageSourceEstimated
	case usageSourceUnknown:
		return usageSourceUnknown
	default:
		return usageSourceEstimated
	}
}

func syncLifecycleUsageSources(lc *threadLifecycle) {
	if lc == nil {
		return
	}
	lc.LeadUsageSource = normalizeUsageSource(lc.LeadUsageSource, lc.LeadTokens)
	lc.DeputyAUsageSource = normalizeUsageSource(lc.DeputyAUsageSource, lc.DeputyATokens)
	lc.DeputyBUsageSource = normalizeUsageSource(lc.DeputyBUsageSource, lc.DeputyBTokens)
	lc.BladeUsageSource = normalizeUsageSource(lc.BladeUsageSource, lc.BladeTokens)
	lc.UsageSources = map[string]string{
		"lead":     lc.LeadUsageSource,
		"deputy_a": lc.DeputyAUsageSource,
		"deputy_b": lc.DeputyBUsageSource,
		"blade":    lc.BladeUsageSource,
	}
}

func setLifecycleSeatUsageSource(lc *threadLifecycle, role, src string) {
	if lc == nil {
		return
	}
	switch role {
	case "lead":
		lc.LeadUsageSource = src
	case "deputy_a":
		lc.DeputyAUsageSource = src
	case "deputy_b":
		lc.DeputyBUsageSource = src
	case "blade":
		lc.BladeUsageSource = src
	}
	syncLifecycleUsageSources(lc)
}

func isClaudeModelSlug(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(m, "claude") || m == "sonnet" || m == "opus" || m == "haiku" ||
		strings.HasPrefix(m, "sonnet-") || strings.HasPrefix(m, "opus-") || strings.HasPrefix(m, "haiku-")
}

func isClaudeSeat(route, model string) bool {
	r := strings.ToLower(strings.TrimSpace(route))
	if r == "cli:claude" || r == "cli:agy-claude" || r == "api:anthropic" || r == "sub:claude" {
		return true
	}
	return isClaudeModelSlug(model)
}

func estimateTurnTokens(prompt, output, reasoning string, freshSession bool) int {
	chars := len(prompt) + len(output) + len(reasoning)
	toks := (chars + 3) / 4
	if freshSession {
		toks += 1800
	} else {
		toks += 250
	}
	return toks
}

func updateSeatNeutralUsage(
	sr threadSeatTurn,
	effPrompt string,
	basePtr, toksPtr, cachedBasePtr, cachedPtr *int,
	multPtr *float64,
	srcPtr *string,
) {
	explicitSrc := strings.ToLower(strings.TrimSpace(sr.UsageSource))
	switch {
	case explicitSrc == usageSourceUnknown && sr.Tokens <= 0:
		*srcPtr = usageSourceUnknown
	case sr.Tokens > 0:
		if *basePtr <= 0 {
			*basePtr = max(1800, sr.Tokens)
		}
		*toksPtr = sr.Tokens
		if explicitSrc == usageSourceEstimated {
			*srcPtr = usageSourceEstimated
		} else {
			*srcPtr = usageSourceMeasured
		}
	case strings.TrimSpace(effPrompt) != "" || strings.TrimSpace(sr.Output) != "" || strings.TrimSpace(sr.Reasoning) != "":
		est := estimateTurnTokens(effPrompt, sr.Output, sr.Reasoning, *toksPtr == 0)
		if *basePtr <= 0 {
			*basePtr = max(1800, est)
		}
		*toksPtr += est
		*srcPtr = usageSourceEstimated
	default:
		*srcPtr = normalizeUsageSource(*srcPtr, *toksPtr)
	}

	if sr.CachedTokens > 0 {
		if *cachedBasePtr <= 0 || sr.CachedTokens < *cachedBasePtr {
			*cachedBasePtr = sr.CachedTokens
		}
		*cachedPtr = sr.CachedTokens
	} else if sr.HasCachedTokens {
		*cachedPtr = 0
	} else if sr.Tokens > 0 && *cachedPtr > 0 {
		*cachedPtr = 0
	}
	*multPtr = 1.0
}

func capHandoffBrief(text, sha16 string, maxBytes int) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	trailer := fmt.Sprintf("\n[TRUNCATED bytes=%d sha256_16=%s]", len(text), sha16)
	if len(trailer) >= maxBytes {
		return truncateUTF8(trailer, maxBytes)
	}
	return truncateUTF8(text, maxBytes-len(trailer)) + trailer
}

func leadContextWindowTokens(route, model string) int {
	if isClaudeSeat(route, model) {
		return 200000
	}
	combined := strings.ToLower(strings.TrimSpace(route + " " + model))
	switch {
	case strings.Contains(combined, "grok"), strings.Contains(combined, "codex"), strings.Contains(combined, "gpt-"):
		return grokContextWindowTokens
	case strings.Contains(combined, "agy"), strings.Contains(combined, "gemini"):
		return leadEffectiveWindowTokens
	default:
		return leadEffectiveWindowTokens
	}
}

func buildGrokNeutralQuotaInfo(lc *threadLifecycle) routeQuotaInfo {
	grokToks, grokSrc := 0, usageSourceUnknown
	if lc != nil {
		grokToks = lc.DeputyATokens
		grokSrc = normalizeUsageSource(lc.DeputyAUsageSource, grokToks)
	}
	if grokToks <= 0 || grokSrc == usageSourceUnknown {
		return routeQuotaInfo{
			Route:       "cli:grok",
			BadgeZH:     "会话用量未知 · 就绪",
			BadgeEN:     "Session usage unknown · Ready",
			DetailZH:    "Grok CLI 本会话尚未采集到上下文用量（分步收口或手动 /clear 单席软清屏重置本席上下文）",
			DetailEN:    "Grok CLI session context usage not yet observed (resets on slice close or manual single-seat /clear)",
			UsedPctMax:  0,
			Source:      "session_meter",
			UsageSource: usageSourceUnknown,
		}
	}
	grokPct := max(1, min(100, (grokToks*100)/grokContextWindowTokens))
	grokK := fmt.Sprintf("%dk", grokToks/1000)
	if grokToks < 10000 {
		grokK = fmt.Sprintf("%.1fk", float64(grokToks)/1000.0)
	}
	srcZH, srcEN := "实测", "measured"
	if grokSrc == usageSourceEstimated {
		srcZH, srcEN = "估算", "est."
	}
	return routeQuotaInfo{
		Route:       "cli:grok",
		BadgeZH:     fmt.Sprintf("会话 %s/256k (%d%% · %s)", grokK, grokPct, srcZH),
		BadgeEN:     fmt.Sprintf("Ctx %s/256k (%d%% · %s)", grokK, grokPct, srcEN),
		DetailZH:    fmt.Sprintf("Grok CLI 本会话上下文用量（%s；分步收口或手动 /clear 单席软清屏重置本席上下文）", srcZH),
		DetailEN:    fmt.Sprintf("Grok CLI session context usage (%s; resets on slice close or manual single-seat /clear)", srcEN),
		UsedPctMax:  grokPct,
		Source:      "session_meter",
		UsageSource: grokSrc,
	}
}
