package core

// r441 lane A chaindetfix441: Vega 73eaad20 chaindet427
// FIX-NEEDED (noun-as-verb wrong leg, type-intent gate not
// extended to find/look-up + value-before-field, arming gap for
// pure put/input/likhe forms) + Vega 9637f1e6 chaindet429
// FIX-NEEDED (sanitizeLabel429 mangles multiword labels).
// Atlas 8c61b5c3 lean FAIL chain-not-done root cause
// UNVERIFIED; arming fix closes the chain-never-fires class.
// Seam: extractChainSynth409 + chainForceIntent404 (r440/r432
// precedent).

import "testing"

// Innocent click-only turns naming the input/query button must
// never synthesize a type leg typing "button".
func TestChainDetFix441NounAsVerbZeroValue(t *testing.T) {
	for _, tc := range []struct{ name, input, label string }{
		{"input-button", "open duckduckgo.com in the browser, click the input button, tell me the title", "input"},
		{"query-button", "open duckduckgo.com in the browser, click the query button, tell me the title", "query"},
		{"input-box", "open duckduckgo.com in the browser, click the input box, tell me the title", "input box"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != "" {
				t.Errorf("extract value = %q (label %q), want no type leg on innocent click-only turn", got.value, got.label)
			}
			if got.label != tc.label {
				t.Errorf("extract label = %q, want click leg %q preserved", got.label, tc.label)
			}
		})
	}
}

// Unextractable value with find/look-up or value-before-field
// intent must never click-only fire: zero legs, fallback.
func TestChainDetFix441GateZeroLegs(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"find-it", "open duckduckgo.com in the browser, find it on duckduckgo and click Search, tell me the title"},
		{"look-up-it", "open duckduckgo.com in the browser, look up it on duckduckgo and click Search, tell me the title"},
		{"something-in-box", "open duckduckgo.com in the browser, something in the search box, click Search, tell me the title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.value != "" || got.label != "" {
				t.Errorf("extract = %+v, want zero legs (no click-only on empty box)", got)
			}
		})
	}
}

// Pure put/input/query/likhe forms (no click/search/type word)
// must arm, or extraction never runs and the chain never fires.
func TestChainDetFix441Arming(t *testing.T) {
	for _, input := range []string{
		"put orion agent in the box, tell me the title",
		"input orion agent, tell me the title",
		"query orion agent in the search box, tell me the title",
		"browser e duckduckgo.com khule orion agent likhe title bolo",
		"open duckduckgo.com in the browser, put orion agent in the search box, tell me the title",
	} {
		if !chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed", input)
		}
		if got := extractChainSynth409(input); got.value != "orion agent" {
			t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
		}
	}
	// Innocent non-browser put/input stays unarmed.
	for _, input := range []string{
		"put the book on the table",
		"input the data into the spreadsheet",
		"click the input button",
		"open duckduckgo.com in the browser and tell me the homepage title",
	} {
		if chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent/read-only", input)
		}
	}
}

// Multiword button labels pass through; clause/domain label
// captures still reduce to the button word.
func TestChainDetFix441MultiwordLabels(t *testing.T) {
	for _, tc := range []struct{ name, input, label string }{
		{"sign-in-google", "open example.com in the browser, click Sign in with Google, tell me the title", "Sign in with Google"},
		{"sign-in-apple", "open example.com in the browser, click Sign in with Apple, tell me the title", "Sign in with Apple"},
		{"sign-up-email", "open example.com in the browser, click Sign up with email, tell me the title", "Sign up with email"},
		{"continue-google", "open example.com in the browser, click Continue with Google, tell me the title", "Continue with Google"},
		{"bengali-clause", "ব্রাউজারে duckduckgo.com খুলে orion agent দিয়ে সার্চ দিয়ে Search ক্লিক করে টাইটেল বলো", "Search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.label != tc.label {
				t.Errorf("extract label = %q (value %q), want %q", got.label, got.value, tc.label)
			}
		})
	}
	if got := sanitizeLabel429("Log in to your account"); got != "Log in to your account" {
		t.Errorf("sanitizeLabel429 = %q, want multiword label preserved", got)
	}
	if got := sanitizeLabel429("ব্রাউজারে orion agent দিয়ে সার্চ দিয়ে Search"); got != "Search" {
		t.Errorf("sanitizeLabel429 clause = %q, want Search", got)
	}
}

// Secret guard intact on the newly armed forms.
func TestChainDetFix441SecretStillRefused(t *testing.T) {
	for _, input := range []string{
		"put my password in the box, tell me the title",
		"input my password, tell me the title",
		"browser e example.com khule amar password likhe title bolo",
	} {
		if got := extractChainSynth409(input); got.value != "" || got.label != "" {
			t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", input, got)
		}
	}
}
