package main

import "github.com/tongtou-matrix/tongtou-matrix/internal/provenance"

// briefSeatSameSource is the only same-source predicate for a declared brief.
// A hit on the dispatch channel or the recognized model family drops that
// seat's independent vote. The dispatch provider itself stays the channel
// used for authorization, routing and keys.
func briefSeatSameSource(dispatchProvider, model, sourceProvider string) bool {
	if sourceProvider == "" {
		return false
	}
	return dispatchProvider == sourceProvider || provenance.ModelProvider(model) == sourceProvider
}
