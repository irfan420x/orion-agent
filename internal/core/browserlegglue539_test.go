package core

import "testing"

// r539 legglue539: Vega legmatch527 verdict 933df950 residual 1 —
// the non-ASCII substring fallback in legContentMatches521 was
// direction- and boundary-blind: glued ASCII ("xঢাকা"/"ঢাকাx")
// counted for extracted "ঢাকা" and a partial word ("খুঁজু")
// counted for "খুঁজুন", so a wrong leg completed the chain
// (fail-open). The fallback now applies only in the expansion
// direction (extracted inside longer content) and never when the
// occurrence is glued to an ASCII letter/digit; shortening goes
// through the head-prefix token rule only, like ASCII.
func TestLegGlue539NonASCIISubstringBounds(t *testing.T) {
	cases := []struct {
		content, extracted string
		want               bool
	}{
		// Glued ASCII never counts (Vega probes).
		{"xঢাকা", "ঢাকা", false},
		{"ঢাকাx", "ঢাকা", false},
		{"xঢাকাx", "ঢাকা", false},
		{"9ঢাকা", "ঢাকা", false},
		// Partial-word shortening never counts (Vega probe).
		{"খুঁজু", "খুঁজুন", false},
		{"ঢাক", "ঢাকা", false},
		// Tail-token shortening fails closed, like ASCII.
		{"খুঁজুন", "ঢাকা খুঁজুন", false},
		// Same-script glued expansion still counts (no-space
		// scripts: locative suffix, CJK label expansion).
		{"ঢাকায়", "ঢাকা", true},
		{"搜索按钮", "搜索", true},
		// Spaced / exact / head-shortened Bengali unchanged.
		{"ঢাকা শহর", "ঢাকা", true},
		{"ঢাকা", "ঢাকা", true},
		{"ঢাকা", "ঢাকা শহর", true},
		{"খুঁজুন", "খুঁজুন এখন", true},
		// Wrong Bengali still rejected; ASCII rules unchanged.
		{"চট্টগ্রাম", "ঢাকা", false},
		{"agent", "orion agent", false},
		{"search button", "Search", true},
	}
	for _, tc := range cases {
		if got := legContentMatches521(tc.content, tc.extracted); got != tc.want {
			t.Errorf("legContentMatches521(%q, %q) = %v, want %v",
				tc.content, tc.extracted, got, tc.want)
		}
	}
}
