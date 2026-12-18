package core

// r557 lane A fieldval557: Vega clickaux531 verdict 9a603c58
// residuals 5,7 (probe-proven, fix-forward; named next slice
// in r556 status 248e5a7e). Seam: extractChainSynth409
// (r445/r518/r531 precedent).
//
// Residual 5 root cause: searchVerbRest412 skips
// search-as-field (box/field/button/for next) and
// search-after-click/press/the, but not search-as-label
// before click — in "enter field e hello likhe search click
// kore ..." the rest "click kore ..." sanitizes to the
// invented value "click" and precedes the correct Banglish
// likhe rest in candidate order.
// Residual 7 root cause: clauseValue427 separators carry a
// leading space (" field e "), so seg-initial "field e
// hello" (after " search box e " strips) never matches and
// the field marker pollutes the value.

import "testing"

// Residual 5: enter/fill + field-e/box-e + likhe + label
// search click — value is the likhe clause, never "click".
func TestFieldVal557EnterFillLikheSearchClick(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"enter-field-e", "browser e duckduckgo.com khule enter field e hello likhe search click kore title bolo", "hello", "Search"},
		{"fill-box-e", "browser e duckduckgo.com khule fill box e hello likhe search click kore title bolo", "hello", "Search"},
		{"enter-field-e-press", "browser e duckduckgo.com khule enter field e hello likhe search press kore title bolo", "hello", "Search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}

// Residual 7: stacked box-e + field-e markers — the likhe
// value is clean, no "field e" prefix pollution.
func TestFieldVal557StackedBoxFieldMarker(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"box-e-field-e", "browser e duckduckgo.com khule search box e field e hello likhe Search click kore title bolo", "hello", "Search"},
		{"field-e-box-e", "browser e duckduckgo.com khule search field e box e hello likhe Search click kore title bolo", "hello", "Search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}

// Innocent paths preserved: bare search verb still extracts
// its value, search-for, real typing, r531 field-e likhe,
// quoted literal value "click" stays literal.
func TestFieldVal557InnocentPreserved(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"bare-search", "open duckduckgo.com in the browser, search orion agent and click Search, tell me the title", "orion agent", "Search"},
		{"search-for", "open duckduckgo.com in the browser, search for orion agent and click Search, tell me the title", "orion agent", "Search"},
		{"real-typing", "open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the title", "orion agent", "Search"},
		{"field-e-likhe-531", "browser e duckduckgo.com khule search field e hello likhe Search click kore title bolo", "hello", "Search"},
		{"click-search-label", "open example.com in the browser and click Search, tell me the title", "", "Search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}
