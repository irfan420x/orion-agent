package tools

import "testing"

// dedupefallback1248: dedupeSearchURL's fallback (parse error or
// hostless URL) lower-cased the whole string, including the
// case-sensitive path and query. Hostless results are reachable
// (normalizeDDGResultHref passes relative hrefs through), so
// /News/Story merged onto the distinct page /news/story: the
// second result was dropped and the first gained a corroboration
// it did not earn — the rawpath1245 false-corroboration shape.
func TestMergeSearchResultsHostlessCaseNotDeduped1248(t *testing.T) {
	env := mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "upper", URL: "/News/Story"},
			{Title: "token", URL: "/search?Token=AbC"},
		}},
		{name: "lite", results: []searchResult{
			{Title: "lower", URL: "/news/story"},
			{Title: "token lower", URL: "/search?token=abc"},
		}},
	}, 10)
	if env.totalFound != 4 || len(env.results) != 4 {
		t.Fatalf("distinct hostless URLs merged: totalFound=%d results=%d (%+v), want 4/4",
			env.totalFound, len(env.results), env.results)
	}

	// Positives: the same hostless page under trivially different
	// spellings (whitespace, one trailing slash) still merges, and
	// the host branch still folds scheme/host case only.
	env = mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "one", URL: " /News/Story/ "},
			{Title: "host", URL: "https://EXAMPLE.com/News/"},
		}},
		{name: "lite", results: []searchResult{
			{Title: "one again", URL: "/News/Story"},
			{Title: "host again", URL: "https://example.com/News"},
		}},
	}, 10)
	if env.totalFound != 2 || len(env.results) != 2 {
		t.Fatalf("same-page spellings not merged: totalFound=%d results=%d (%+v), want 2/2",
			env.totalFound, len(env.results), env.results)
	}
}
