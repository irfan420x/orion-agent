package core

// r543 lane A barequant543: Vega chaindet525 verdict
// cc9eb7ab residual 3 fix-forward. r525 made quantifier-led
// objects determiner-led with no following-noun check, so a
// sole quantifier typed value ("put one/all/each in the
// box, tell me the title") stopped arming on weak context.
// Seam: chainForceIntent404 + extractChainSynth409 (r525/
// r542 precedent). browser.go untouched.

import "testing"

// Vega residual 3 exact shape plus same-class variants: sole
// quantifier value arms and extracts.
func TestBareQuant543SoleQuantifierValueArms(t *testing.T) {
	for _, tc := range []struct{ input, value string }{
		{"put one in the box, tell me the title", "one"},
		{"put all in the box, tell me the title", "all"},
		{"put each in the box, tell me the title", "each"},
		{"put two in the box, tell me the title", "two"},
		{"put both in the box, tell me the title", "both"},
		{"input one, tell me the title", "one"},
		{"query all, tell me the title", "all"},
		// Mixed turn: bare sole-quantifier put beats an
		// earlier determiner-led query (r528 preference).
		{"query my database, put one in the box, tell me the title", "one"},
	} {
		if !chainForceIntent404(tc.input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed", tc.input)
		}
		if got := extractChainSynth409(tc.input); got.value != tc.value {
			t.Errorf("extract(%q) value = %q, want %q", tc.input, got.value, tc.value)
		}
	}
}

// Innocents pinned: quantifier+noun physical/system objects
// stay unarmed on weak context; canonical chain unchanged.
func TestBareQuant543InnocentsPreserved(t *testing.T) {
	for _, input := range []string{
		"put one book in the box, tell me the title",
		"put all books in the box, tell me the title",
		"put each book in the box, tell me the title",
		"put two books in the box, tell me the title",
		"put another book in the box, tell me the title",
		"query all databases, tell me the title",
		"query every database, tell me the title",
		"put the book in the box, tell me the title",
	} {
		if chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
		}
	}
	input := "open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the results title"
	if got := extractChainSynth409(input); got.value != "orion agent" || got.label != "Search" {
		t.Errorf("extract(%q) = %+v, want orion agent/Search", input, got)
	}
}
