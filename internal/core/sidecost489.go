package core

import "sort"

// r489 sidecost: bound the selector side call's header count.
//
// Root cause of the side-channel cost gap (Atlas cost order
// 6e82b342; HCN DDG retests side=13960-15951): the memory
// selector runs on every turn and sent the whole eligible
// manifest — up to maxTypedMemories (200) headers, each with a
// 240-rune description — to the main model whenever side_calls
// is unconfigured. Its prompt therefore scaled with
// memory-store size, not relevance. Extraction (10x2000 runes,
// every 5 turns/10 tools) and compaction (input-capped,
// episodic) are already bounded; the selector header count was
// the unbounded leg.
//
// Fix: rank headers locally by shared content-token overlap
// with the input (the same deterministic signal the keyword
// fallback uses, over name+description+type) and send at most
// maxSelectorManifest489. Ties keep manifest order (newest
// first), so a no-overlap turn still sends the newest 25 and
// the semantic leg is preserved, bounded. Selected headers
// stay in manifest order. A manifest at or under the cap is
// returned unchanged, so its prompt is byte-identical.
const maxSelectorManifest489 = 25

func selectorCandidates489(manifest []TypedMemory, input string) []TypedMemory {
	if len(manifest) <= maxSelectorManifest489 {
		return manifest
	}
	query := contentTokens(input)
	type ranked struct {
		idx   int
		score int
	}
	order := make([]ranked, len(manifest))
	for i, m := range manifest {
		score := 0
		if len(query) > 0 {
			score = sharedTokenCount(query, contentTokens(m.Name+" "+m.Description+" "+m.Type))
		}
		order[i] = ranked{idx: i, score: score}
	}
	sort.SliceStable(order, func(i, j int) bool {
		return order[i].score > order[j].score
	})
	keep := make(map[int]struct{}, maxSelectorManifest489)
	for _, r := range order[:maxSelectorManifest489] {
		keep[r.idx] = struct{}{}
	}
	out := make([]TypedMemory, 0, maxSelectorManifest489)
	for i, m := range manifest {
		if _, ok := keep[i]; ok {
			out = append(out, m)
		}
	}
	return out
}
