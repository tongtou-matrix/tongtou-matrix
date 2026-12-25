package main

// materialGaps records which review materials were actually truncated.
// A complete prompt that merely discusses a truncation marker stays clear.
type materialGaps struct {
	Prompt      bool `json:"prompt_incomplete,omitempty"`
	Diff        bool `json:"diff_incomplete,omitempty"`
	Drafts      bool `json:"drafts_incomplete,omitempty"`
	Critiques   bool `json:"critiques_incomplete,omitempty"`
	Synthesis   bool `json:"synthesis_incomplete,omitempty"`
	QuorumTopic bool `json:"quorum_topic_incomplete,omitempty"`
}

func (g materialGaps) blocksAccept() bool {
	return g.Prompt || g.Diff || g.Drafts || g.Critiques || g.Synthesis || g.QuorumTopic
}

func previewOnlyMaterial(g materialGaps) bool { return g.blocksAccept() }

func takePreview(text string, cap int) (string, bool) {
	if cap <= 0 || len(text) <= cap {
		return text, false
	}
	return truncatePreviewWithMarker(text, cap), true
}
