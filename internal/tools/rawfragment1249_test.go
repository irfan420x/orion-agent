package tools

import "testing"

// rawfragment1249: dedupeSearchURL documents "fragment dropped", and
// the host branch does drop it (a stale RawFragment is harmless —
// url.URL.String omits the fragment when Fragment is empty). The
// fallback branch (parse error or hostless URL) kept the fragment,
// so a hostless result spelled /News/Story#Section1 did not merge
// with /News/Story/ from another backend: duplicate result shown,
// corroboration lost. Hostless results are reachable
// (normalizeDDGResultHref passes relative hrefs through).
func TestMergeSearchResultsHostlessFragmentDeduped1249(t *testing.T) {
	env := mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "frag", URL: "/News/Story#Section1"},
			{Title: "query frag", URL: "/search?Token=AbC#top"},
			{Title: "host frag", URL: "https://example.com/News/Story#%2Fencoded"},
		}},
		{name: "lite", results: []searchResult{
			{Title: "slash", URL: "/News/Story/"},
			{Title: "query", URL: "/search?Token=AbC"},
			{Title: "host", URL: "https://EXAMPLE.com/News/Story"},
		}},
	}, 10)
	if env.totalFound != 3 || len(env.results) != 3 {
		t.Fatalf("fragment spellings not merged: totalFound=%d results=%d (%+v), want 3/3",
			env.totalFound, len(env.results), env.results)
	}

	// Distinct pins: an encoded %23 is path data, not a fragment
	// delimiter, and a different query value is a different page —
	// neither may merge.
	env = mergeSearchResults([]searchBackendStatus{
		{name: "api", results: []searchResult{
			{Title: "encoded hash", URL: "/News%23Story"},
			{Title: "token", URL: "/search?Token=AbC"},
		}},
		{name: "lite", results: []searchResult{
			{Title: "plain", URL: "/News/Story"},
			{Title: "token other", URL: "/search?Token=XyZ"},
		}},
	}, 10)
	if env.totalFound != 4 || len(env.results) != 4 {
		t.Fatalf("distinct URLs merged: totalFound=%d results=%d (%+v), want 4/4",
			env.totalFound, len(env.results), env.results)
	}
}
