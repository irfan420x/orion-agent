package core

// r445 lane A clickaux445: Atlas 33c1536d live FAIL on main
// f9bf82ee — 23,272 tok (under 25k), chain value "orion agent"
// correct, click text "করো" garbage, provider 400/429 final,
// title NOT verified. Root cause: the click-label leg had no
// Bengali instruction-auxiliary guard (startsAux427 romanized
// only), so "click করো" captured the auxiliary as the label
// and blocked bengali/banglish/implied-Search recovery.
// Seam: extractChainSynth409 (r440/r441 precedent).

import "testing"

// A Bengali auxiliary after click/ক্লিক is instruction, never
// the button label; the real label is recovered from before
// the click, or the implied Search leg fires in search context.
func TestClickAux445BengaliAuxNeverLabel(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"click-koro", "open duckduckgo.com in the browser, type orion agent in the search box and click করো, tell me the results title", "orion agent", "Search"},
		{"click-kore", "open duckduckgo.com in the browser, type orion agent in the search box and click করে, tell me the results title", "orion agent", "Search"},
		{"click-koro-title-bolo", "browser e duckduckgo.com khule search box e orion agent likhe click করো title বলো", "orion agent", "Search"},
		{"label-before-click-koro", "browser e duckduckgo.com khule search box e orion agent likhe Search button e click করো, title বলো", "orion agent", "Search"},
		{"batone-click-koro", "ব্রাউজারে duckduckgo.com খুলে সার্চ বক্সে orion agent লিখে সার্চ বাটনে click করো, টাইটেল বলো", "orion agent", "Search"},
		{"batone-click-bengali", "ব্রাউজারে duckduckgo.com খুলে সার্চ বক্সে orion agent লিখে সার্চ বাটনে ক্লিক করো, টাইটেল বলো", "orion agent", "Search"},
		{"clause-reduces-to-koro", "ব্রাউজারে duckduckgo.com খুলে orion agent সার্চ করো ক্লিক করে টাইটেল বলো", "orion agent", "Search"},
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

// Innocent paths: real labels untouched, aux-only click with
// no value synthesizes nothing, no Search invented outside
// search context, secret still refused.
func TestClickAux445InnocentPreserved(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"click-search", "open duckduckgo.com in the browser, type orion agent and click Search, tell me the title", "orion agent", "Search"},
		{"click-home", "open example.com in the browser and click Home, tell me the title", "", "Home"},
		{"multiword", "open example.com in the browser, click Sign in with Google, tell me the title", "", "Sign in with Google"},
		{"aux-click-only", "open duckduckgo.com in the browser and click করো, tell me the title", "", ""},
		{"aux-no-search-context", "open example.com in the browser, type hello world and click করো, tell me the title", "hello world", ""},
		{"secret", "open example.com in the browser, type my password and click করো", "", ""},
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
