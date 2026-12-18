package core

// r440 lane A chaindetfix440: Vega f5f50f5f chaindet423
// FIX-NEEDED — (1) Bengali noun-সার্চ read-only turn synthesizes
// garbage value from the browser/site prefix, (2) bare
// "type token <value>" synthesizes a typed secret, (3) residual
// comma-tell capture. Seam: extractChainSynth409 (r412/r432
// precedent).

import "testing"

func TestChainDetFix440ZeroLegs(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"bengali-noun-search", "ব্রাউজারে duckduckgo.com খুলে সার্চ রেজাল্টের টাইটেল পড়ো"},
		{"bengali-noun-search-kore", "duckduckgo.com খুলে সার্চ করে টাইটেল বলো"},
		{"bare-token-type", "type token abc123xyz and click Verify"},
		{"bare-token-enter", "enter token abc123xyz and click Verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.value != "" || got.label != "" {
				t.Errorf("extract = %+v, want zero legs", got)
			}
		})
	}
}

func TestChainDetFix440InnocentStillExtracts(t *testing.T) {
	for _, tc := range []struct{ name, input, value string }{
		{"token-prices", "open duckduckgo.com in the browser, search for token prices and click Search, tell me the results title", "token prices"},
		{"bengali-legit", "ব্রাউজারে duckduckgo.com খুলে orion agent সার্চ করে টাইটেল বলো", "orion agent"},
		{"bengali-browser-prefix", "ব্রাউজারে orion agent সার্চ করো", "orion agent"},
		{"searching-comma-tell", "searching for orion agent, tell me the title", "orion agent"},
		{"search-comma-tell", "search for orion agent, tell me the title", "orion agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.value != tc.value {
				t.Errorf("extract value = %q (label %q), want %q", got.value, got.label, tc.value)
			}
		})
	}
}
