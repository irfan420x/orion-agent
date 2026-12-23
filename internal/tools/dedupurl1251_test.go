package tools

import "testing"

// dedupurl1251: the same search result spelled with a default port,
// userinfo, or a bare trailing "?" (ForceQuery) must merge into one
// corroborated result, not count as separate results. Non-default
// ports and real queries stay distinct (no over-dedupe).
func TestMergeSearchResultsDedupesURLVariants1251(t *testing.T) {
	same := [][2]string{
		{"http://example.com:80/a", "http://example.com/a"},
		{"https://example.com:443/a", "https://example.com/a"},
		{"https://user@example.com/a", "https://example.com/a"},
		{"https://user:pass@example.com/a", "https://example.com/a"},
		{"https://example.com/a?", "https://example.com/a"},
		{"https://[::1]:443/a", "https://[::1]/a"},
	}
	for _, pair := range same {
		env := mergeSearchResults([]searchBackendStatus{
			{name: "api", results: []searchResult{{Title: "A", URL: pair[0]}}},
			{name: "lite", results: []searchResult{{Title: "A", URL: pair[1]}}},
		}, 10)
		if env.totalFound != 1 || len(env.results) != 1 {
			t.Errorf("%q vs %q: totalFound=%d results=%d, want 1/1 (same page, variant spelling)",
				pair[0], pair[1], env.totalFound, len(env.results))
		}
	}
	distinct := [][2]string{
		{"https://example.com:8443/a", "https://example.com/a"},
		{"http://example.com:443/a", "http://example.com/a"},
		{"https://example.com/a?x=1", "https://example.com/a"},
		{"https://example.com/a?x=1", "https://example.com/a?x=2"},
	}
	for _, pair := range distinct {
		env := mergeSearchResults([]searchBackendStatus{
			{name: "api", results: []searchResult{{Title: "A", URL: pair[0]}}},
			{name: "lite", results: []searchResult{{Title: "B", URL: pair[1]}}},
		}, 10)
		if env.totalFound != 2 {
			t.Errorf("%q vs %q: totalFound=%d, want 2 (distinct pages must not merge)",
				pair[0], pair[1], env.totalFound)
		}
	}
}
