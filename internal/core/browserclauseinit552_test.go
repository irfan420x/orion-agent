package core

// r552 lane A clauseinit552: Vega c7a345e7 mixextract528
// residual 2 fix-forward. Bare-value preference (r528) only
// fired when the bare put/input/query occurrence was clause-
// initial after , ; . or and/then, so colon, "please put",
// newline and "also put" separators left the determiner-led
// first object as the typed value. Fix extends
// chainClauseInitial528 only; buried noun use, secret guard,
// arming and single-occurrence behaviour unchanged. Seam:
// extractChainSynth409 + chainForceIntent404 (r528 precedent).
// browser.go untouched.

import "testing"

// Vega residual 2 exact separator classes.
func TestClauseInit552Separators(t *testing.T) {
	for _, input := range []string{
		"query my database: put orion agent in the box, tell me the title",
		"query my database, please put orion agent in the box, tell me the title",
		"query my database\nput orion agent in the box, tell me the title",
		"query my database, also put orion agent in the box, tell me the title",
		"please put orion agent in the box, tell me the title",
		"also put orion agent in the box, tell me the title",
	} {
		if !chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed mixed intent", input)
		}
		if got := extractChainSynth409(input); got.value != "orion agent" {
			t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
		}
	}
}

// Innocents pinned: buried noun use never promoted, single
// determiner-led occurrence unchanged, secret zero-leg,
// canonical DDG chain intact.
func TestClauseInit552InnocentsPreserved(t *testing.T) {
	for _, tc := range []struct{ input, value, label string }{
		{"put the book in the search box, tell me the title", "the book", ""},
		{"put orion agent in the box, tell me the title", "orion agent", ""},
		{"open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the results title", "orion agent", "Search"},
	} {
		if got := extractChainSynth409(tc.input); got.value != tc.value || got.label != tc.label {
			t.Errorf("extract(%q) = %+v, want value %q label %q", tc.input, got, tc.value, tc.label)
		}
	}
	if got := extractChainSynth409(
		"query my database: put token abc123xyz in the box, tell me the title"); got.value != "" || got.label != "" {
		t.Errorf("extract(secret) = %+v, want zero legs, secret never synthesized", got)
	}
}
