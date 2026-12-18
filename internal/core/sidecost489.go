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

// r513 sidecap (Vega sidecost490 residuals b+c): cap slots are
// spent only on selectable headers — already-surfaced names are
// excluded before ranking/capping, so they cannot crowd out
// mem-025+ at the selectorRequest seam — and ranking scores the
// bounded description the model actually sees
// (boundSelectorDescription, 240 runes), so a tail token past
// the display bound cannot rank a header in on invisible text.
func selectorCandidates489(manifest []TypedMemory, input string, surfaced []string) []TypedMemory {
	if len(surfaced) > 0 {
		excluded := make(map[string]struct{}, len(surfaced))
		for _, name := range surfaced {
			excluded[name] = struct{}{}
		}
		eligible := make([]TypedMemory, 0, len(manifest))
		for _, m := range manifest {
			if _, wasSurfaced := excluded[m.Name]; !wasSurfaced {
				eligible = append(eligible, m)
			}
		}
		manifest = eligible
	}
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
			score = sharedTokenCount(query, contentTokens(m.Name+" "+boundSelectorDescription(m.Description)+" "+m.Type))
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
