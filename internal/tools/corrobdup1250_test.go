package tools

import "testing"

// corrobdup1250: mergeSearchResults incremented the
// corroboration count on every duplicate URL, including
// duplicates from the SAME backend. The ranking contract is
// "seen by more backends first", but one backend returning a
// URL three times (the API backend appends AbstractURL and
// then Results/RelatedTopics with no intra-backend dedupe;
// lite/html parsers append per block) earned backends=3 and
// outranked a result genuinely corroborated by two backends.
func TestMergeSearchResultsSameBackendDuplicateNoCorroboration1250(t *testing.T) {
	env := mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "tripled", URL: "https://example.com/tripled"},
			{Title: "tripled again", URL: "https://EXAMPLE.com/tripled/"},
			{Title: "tripled thrice", URL: "https://example.com/tripled#frag"},
			{Title: "shared", URL: "https://example.com/shared"},
		}},
		{name: "lite", results: []searchResult{
			{Title: "shared again", URL: "https://example.com/shared"},
		}},
	}, 10)
	if env.totalFound != 2 || len(env.results) != 2 {
		t.Fatalf("dedupe broken: totalFound=%d results=%d (%+v), want 2/2",
			env.totalFound, len(env.results), env.results)
	}
	// "shared" is corroborated by two backends; "tripled" was
	// seen by one backend three times. Corroboration wins, so
	// shared ranks first despite tripled being first-seen.
	if env.results[0].URL != "https://example.com/shared" {
		t.Fatalf("same-backend duplicates inflated corroboration: order=%q,%q want shared first",
			env.results[0].URL, env.results[1].URL)
	}

	// Positive: a duplicate across backends still corroborates,
	// and a same-backend duplicate on top of that adds nothing
	// beyond the second backend.
	env = mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "solo", URL: "https://example.com/solo"},
			{Title: "both", URL: "https://example.com/both"},
			{Title: "both dup", URL: "https://example.com/both"},
		}},
		{name: "html", results: []searchResult{
			{Title: "both again", URL: "https://example.com/both"},
		}},
	}, 10)
	if env.totalFound != 2 || len(env.results) != 2 {
		t.Fatalf("dedupe broken: totalFound=%d results=%d (%+v), want 2/2",
			env.totalFound, len(env.results), env.results)
	}
	if env.results[0].URL != "https://example.com/both" {
		t.Fatalf("cross-backend corroboration lost: order=%q,%q want both first",
			env.results[0].URL, env.results[1].URL)
	}
}
