package core

// r528 lane A mixextract528: Vega 2ea8ddfe chaindet514
// residual 3 fix-forward. Mixed-intent turns arm correctly
// (per-occurrence object classification, r514) but extraction
// still took the FIRST put/input/query occurrence, so a
// determiner-led physical/system object earlier in the turn
// became the typed value ("query my database, put orion
// agent..." -> "my database, put orion agent"; "put the book
// in the box, orion agent likhe..." -> "the book", the put
// rest also being tried before the Banglish value-before-verb
// rest). Fix: put/input/query rest prefers the first
// bare-value occurrence, and the Banglish rest precedes the
// put rest (mirroring Bengali-script order). Single
// determiner-led occurrence, secret guards, arming and
// click-only innocents unchanged. Seam: extractChainSynth409
// + chainForceIntent404 (r514/r525 precedent). browser.go
// untouched.

import "testing"

// Vega residual 3 exact orders plus quantifier/possessive
// and type-kore variants of the same class.
func TestMixExtract528DeterminerFirst(t *testing.T) {
	for _, input := range []string{
		"query my database, put orion agent in the box, tell me the title",
		"put the book in the box, orion agent likhe title bolo",
		"put each book in the box, input orion agent, tell me the title",
		"query teachers' database, put orion agent in the search box and click Search",
		"put the book in the box, orion agent type kore title bolo",
	} {
		if !chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed mixed intent", input)
		}
		if got := extractChainSynth409(input); got.value != "orion agent" {
			t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
		}
	}
	if got := extractChainSynth409(
		"query teachers' database, put orion agent in the search box and click Search"); got.label != "Search" {
		t.Errorf("label = %q, want Search", got.label)
	}
}

// Innocent paths pinned: bare-first and single-occurrence
// behaviour byte-identical, unarmed innocents stay unarmed,
// secret zero-leg, click-only and canonical DDG chain intact.
func TestMixExtract528InnocentsPreserved(t *testing.T) {
	for _, tc := range []struct{ input, value, label string }{
		{"put orion agent in the box, tell me the title", "orion agent", ""},
		{"put orion agent in the box, query the database, tell me the title", "orion agent", ""},
		{"put the book in the search box, tell me the title", "the book", ""},
		{"put the book in the box, orion agent লিখে টাইটেল বলো", "orion agent", ""},
		{"click Search", "", "Search"},
		{"open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the results title", "orion agent", "Search"},
	} {
		if got := extractChainSynth409(tc.input); got.value != tc.value || got.label != tc.label {
			t.Errorf("extract(%q) = %+v, want value %q label %q", tc.input, got, tc.value, tc.label)
		}
	}
	for _, input := range []string{
		"put the book in the box, tell me the title",
		"query my database, tell me the title",
		"put each book in the box, query every database, tell me the title",
	} {
		if chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
		}
	}
	for _, input := range []string{
		"query my database, put token abc123xyz in the box, tell me the title",
		"put the book in the box, token abc123xyz likhe title bolo",
	} {
		if got := extractChainSynth409(input); got.value != "" || got.label != "" {
			t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", input, got)
		}
	}
}
