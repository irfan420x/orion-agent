package core

// r542 lane A mixbanglish542: Vega mixextract528 verdict
// c7a345e7 residual 1 fix-forward. r528 put the Banglish
// value-before-verb rest unconditionally before the
// put/input/query rest, so a later likhe clause beats an
// earlier explicit bare put ("put orion agent in the box,
// note likhe rakho..." -> "note"). Fix: Banglish-before-put
// only when the chosen put rest is determiner-led (the r528
// case); a bare put rest wins. Seam: extractChainSynth409 +
// chainForceIntent404 (r528 precedent). browser.go untouched.

import "testing"

// Vega residual 1 exact shape plus same-class variants:
// earlier bare put/input/query value, later likhe/type-kore
// clause must not override it.
func TestMixBanglish542BarePutBeatsLaterLikhe(t *testing.T) {
	for _, input := range []string{
		"put orion agent in the box, note likhe rakho, tell me the title",
		"put orion agent in the search box, hello likhe title bolo",
		"input orion agent, note likhe rakho, tell me the title",
		"query orion agent, note type kore title bolo",
	} {
		if !chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed", input)
		}
		if got := extractChainSynth409(input); got.value != "orion agent" {
			t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
		}
	}
}

// Innocents pinned: r528 determiner-led put still yields to
// the likhe value, single occurrences and secret guards
// unchanged.
func TestMixBanglish542InnocentsPreserved(t *testing.T) {
	for _, tc := range []struct{ input, value, label string }{
		{"put the book in the box, orion agent likhe title bolo", "orion agent", ""},
		{"query my database, orion agent likhe title bolo", "orion agent", ""},
		{"put orion agent in the box, tell me the title", "orion agent", ""},
		{"orion agent likhe title bolo", "orion agent", ""},
		{"click Search", "", "Search"},
		{"open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the results title", "orion agent", "Search"},
	} {
		if got := extractChainSynth409(tc.input); got.value != tc.value || got.label != tc.label {
			t.Errorf("extract(%q) = %+v, want value %q label %q", tc.input, got, tc.value, tc.label)
		}
	}
	for _, input := range []string{
		"put token abc123xyz in the box, note likhe rakho, tell me the title",
		"put orion agent in the box, token abc123xyz likhe title bolo",
	} {
		if got := extractChainSynth409(input); got.value != "" || got.label != "" {
			t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", input, got)
		}
	}
}
