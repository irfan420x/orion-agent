package core

import "testing"

// r541 legtail541: Vega legmatch527 verdict 933df950 residual 4 —
// head-only shortening. legContentMatches521 counted a head-prefix
// covering >=half the extracted characters ("room" for "room 101")
// but never a tail-shortened leg ("settings" for "account
// settings", "results" for "search results"), so a legit leg whose
// call content was the extracted tail never completed the chain.
// Shortening is now symmetric: content tokens equal to the
// extracted token suffix at >=half character coverage count.
// Vega's fail-closed examples stay closed ("101"/"now"/"agent"
// are all under half), and partial/glued/substring forms and the
// Bengali rules are unchanged.
func TestLegTail541SuffixShortening(t *testing.T) {
	cases := []struct {
		content, extracted string
		want               bool
	}{
		// Tail-shortened at >=half coverage counts.
		{"settings", "account settings", true},
		{"results", "search results", true},
		{"agent settings", "orion agent settings", true},
		{"Settings", "Account Settings", true},
		{"settings!", "account settings", true},
		// Head shortening unchanged.
		{"room", "room 101", true},
		{"Search", "Search now", true},
		// Vega residual-4 examples stay fail-closed (under half).
		{"101", "room 101", false},
		{"now", "search now", false},
		{"agent", "orion agent", false},
		{"orion", "orion agent", false},
		// Middle tokens and reordered forms never count.
		{"agent", "orion agent settings", false},
		{"settings account", "account settings", false},
		{"account", "account settings page", false},
		// Partial/glued/substring forms still fail closed.
		{"setting", "account settings", false},
		{"xsettings", "account settings", false},
		{"settingsx", "account settings", false},
		{"ear", "Search", false},
		// Exact/expanded and Bengali rules unchanged.
		{"account settings", "account settings", true},
		{"the account settings page", "account settings", true},
		{"খুঁজুন", "খুঁজুন", true},
		{"খুঁজু", "খুঁজুন", false},
		// Non-ASCII tail tokens keep the r539 bound.
		{"খুঁজুন", "ঢাকা খুঁজুন", false},
		{"xঢাকা", "ঢাকা", false},
		{"ঢাকায়", "ঢাকা", true},
		{"cafe", "café", true},
	}
	for _, tc := range cases {
		if got := legContentMatches521(tc.content, tc.extracted); got != tc.want {
			t.Errorf("legContentMatches521(%q, %q) = %v, want %v",
				tc.content, tc.extracted, got, tc.want)
		}
	}
}
