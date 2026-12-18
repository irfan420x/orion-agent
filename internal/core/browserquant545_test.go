package core

// r545 lane A quant545: Vega chaindet525 verdict cc9eb7ab
// residual 1 fix-forward. The r525 quantifier class stopped
// at one/two/each/every/all/another/no/both/either/neither,
// so the next ring (three/four/ten/several/many/few/most/
// various/certain/other/first/second/next/last/whole/
// enough-led objects) still armed on weak title context and
// extracted as a bare typed value. Seam:
// chainForceIntent404 + extractChainSynth409 (r525/r543
// precedent). browser.go untouched.

import "testing"

// Vega residual 1 exact class: quantifier/ordinal+noun
// physical/system objects stay unarmed on weak context.
func TestQuant545QuantifierNounInnocentsUnarmed(t *testing.T) {
	for _, input := range []string{
		"put three books in the box, tell me the title",
		"put four books in the box, tell me the title",
		"query ten databases, tell me the title",
		"put five books in the box, tell me the title",
		"put twelve books in the box, tell me the title",
		"put several books in the box, tell me the title",
		"put many books in the box, tell me the title",
		"put few books in the box, tell me the title",
		"put most books in the box, tell me the title",
		"put various books in the box, tell me the title",
		"put certain books in the box, tell me the title",
		"put other books in the box, tell me the title",
		"put first book in the box, tell me the title",
		"put second book in the box, tell me the title",
		"put next book in the box, tell me the title",
		"put last book in the box, tell me the title",
		"put whole thing in the box, tell me the title",
		"put enough books in the box, tell me the title",
		"query several databases, tell me the title",
		"query many databases, tell me the title",
	} {
		if chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
		}
	}
}

// Mixed turn: a quantifier-led first object loses extraction
// preference to a later bare typed value (r528 preference).
func TestQuant545MixedPreference(t *testing.T) {
	input := "query three databases, put orion agent in the box, tell me the title"
	if !chainForceIntent404(input) {
		t.Errorf("chainForceIntent404(%q) = false, want armed", input)
	}
	if got := extractChainSynth409(input); got.value != "orion agent" {
		t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
	}
}

// r543 semantics preserved for the new ring: a sole
// quantifier is the typed value itself and still arms and
// extracts; canonical chain unchanged.
func TestQuant545SoleQuantifierValuePreserved(t *testing.T) {
	for _, tc := range []struct{ input, value string }{
		{"put three in the box, tell me the title", "three"},
		{"put many in the box, tell me the title", "many"},
		{"put first in the box, tell me the title", "first"},
		{"put enough in the box, tell me the title", "enough"},
		{"input ten, tell me the title", "ten"},
	} {
		if !chainForceIntent404(tc.input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed", tc.input)
		}
		if got := extractChainSynth409(tc.input); got.value != tc.value {
			t.Errorf("extract(%q) value = %q, want %q", tc.input, got.value, tc.value)
		}
	}
	input := "open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the results title"
	if got := extractChainSynth409(input); got.value != "orion agent" || got.label != "Search" {
		t.Errorf("extract(%q) = %+v, want orion agent/Search", input, got)
	}
}
