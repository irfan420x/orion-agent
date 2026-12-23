package tools

import "testing"

// rawpath1245: dedupeSearchURL trimmed the trailing slash from
// Path only, leaving RawPath stale. For https://example.com/a%2Fb/
// String() then discarded RawPath and re-encoded the decoded
// Path, so the merge key collided with the different two-segment
// URL https://example.com/a/b — the second result was dropped
// and the first gained a corroboration it did not earn.
func TestMergeSearchResultsEncodedSlashNotDeduped1245(t *testing.T) {
	env := mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "encoded", URL: "https://example.com/a%2Fb/"},
		}},
		{name: "lite", results: []searchResult{
			{Title: "segments", URL: "https://example.com/a/b"},
		}},
	}, 10)
	if env.totalFound != 2 || len(env.results) != 2 {
		t.Fatalf("distinct URLs merged: totalFound=%d results=%d (%+v), want 2/2",
			env.totalFound, len(env.results), env.results)
	}

	// Positives: the same page under trivially different
	// spellings still merges into one corroborated result.
	env = mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "one", URL: "https://EXAMPLE.com/News/"},
			{Title: "encoded", URL: "https://example.com/a%2Fb/"},
		}},
		{name: "lite", results: []searchResult{
			{Title: "one again", URL: "https://example.com/News"},
			{Title: "encoded again", URL: "https://example.com/a%2Fb"},
		}},
	}, 10)
	if env.totalFound != 2 || len(env.results) != 2 {
		t.Fatalf("same-page spellings not merged: totalFound=%d results=%d (%+v), want 2/2",
			env.totalFound, len(env.results), env.results)
	}
}
