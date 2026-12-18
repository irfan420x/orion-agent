package core

// r455 lane A vega441fix455: Vega 1dc73f25 chaindetfix441
// FIX-NEEDED fix-forward (441 in main via chaindetfix443).
// (1) Secret token slips through newly armed put/query/likhe
// forms: chainSecretTyped423 verb list lacked put/query/likhe,
// so "put token abc123 in the box" armed and extracted the
// secret as the type value. (2) chainArm441 bare box/title
// context over-arms innocents ("put the book in the box").
// Seam: extractChainSynth409 + chainForceIntent404 (r441
// precedent). Innocent search-token-prices path preserved:
// token stays out of chainSecretValue423.

import "testing"

// Secret token on put/query/likhe forms must never synthesize.
func TestChainDetFix455SecretTokenPutQueryLikhe(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"put-bare-token", "put token abc123 in the box, tell me the title"},
		{"query-bare-token", "query token abc123 in the search box, tell me the title"},
		{"put-my-token", "put my token abc123 in the search box, tell me the title"},
		{"query-the-token", "open duckduckgo.com in the browser, query the token abc123, tell me the title"},
		{"likhe-token", "browser e example.com khule token abc123 likhe title bolo"},
		{"put-otp", "put the otp 123456 in the box, tell me the title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.value != "" || got.label != "" {
				t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", tc.input, got)
			}
		})
	}
}

// Innocent non-browser put/query with bare box/title must stay
// unarmed; real browser forms (search box, title-report shape)
// still arm and extract.
func TestChainDetFix455OverArmInnocents(t *testing.T) {
	for _, input := range []string{
		"put the book in the box",
		"query the database for the title",
		"put the title on the poster",
		"put the book in the box, tell me when done",
	} {
		if chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
		}
	}
	for _, input := range []string{
		"put orion agent in the box, tell me the title",
		"input orion agent, tell me the title",
		"query orion agent in the search box, tell me the title",
		"put orion agent in the search field, tell me the title",
		"browser e duckduckgo.com khule orion agent likhe title bolo",
	} {
		if !chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed real form", input)
		}
		if got := extractChainSynth409(input); got.value != "orion agent" {
			t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
		}
	}
}

// Innocent token-as-topic search still synthesizes (r440).
func TestChainDetFix455TokenPricesInnocent(t *testing.T) {
	got := extractChainSynth409("open duckduckgo.com in the browser, search for token prices and click Search, tell me the results title")
	if got.value != "token prices" {
		t.Errorf("extract value = %q, want token prices innocent preserved", got.value)
	}
}
