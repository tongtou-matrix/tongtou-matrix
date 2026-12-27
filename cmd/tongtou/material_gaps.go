package main

// materialGaps records which review materials were actually truncated.
// A complete prompt that merely discusses a truncation marker stays clear.
type materialGaps struct {
	Attachments bool `json:"attachments_incomplete,omitempty"`
	Prompt      bool `json:"prompt_incomplete,omitempty"`
	Diff        bool `json:"diff_incomplete,omitempty"`
	Drafts      bool `json:"drafts_incomplete,omitempty"`
	Critiques   bool `json:"critiques_incomplete,omitempty"`
	Synthesis   bool `json:"synthesis_incomplete,omitempty"`
	QuorumTopic bool `json:"quorum_topic_incomplete,omitempty"`
}

func (g materialGaps) blocksAccept() bool {
	return g.Attachments || g.Prompt || g.Diff || g.Drafts || g.Critiques || g.Synthesis || g.QuorumTopic
}

func previewOnlyMaterial(g materialGaps) bool { return g.blocksAccept() }

func takePreview(text string, cap int) (string, bool) {
	if cap <= 0 || len(text) <= cap {
		return text, false
	}
	return truncatePreviewWithMarker(text, cap), true
}

func stampReviewGaps(g *materialGaps, prompt, topic, synthesis string, drafts, critiques []threadSeatTurn) {
	if g == nil {
		return
	}
	markGap(&g.Prompt, prompt, maxLosslessReviewItemBytes)
	markGap(&g.QuorumTopic, topic, maxLosslessReviewItemBytes)
	markGap(&g.Synthesis, synthesis, maxLosslessReviewItemBytes)
	for _, st := range drafts {
		markGap(&g.Drafts, st.Output, maxLosslessReviewItemBytes)
	}
	for _, st := range critiques {
		markGap(&g.Critiques, st.Output, maxLosslessReviewItemBytes)
	}
}

func markGap(flag *bool, text string, cap int) {
	if flag != nil && cap > 0 && len(text) > cap {
		*flag = true
	}
}
