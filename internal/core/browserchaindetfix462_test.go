package core

// r462 lane A vega441fix462: Vega a83edd3e vega441fix455
// FIX-NEEDED fix-forward (455 content live on main via
// vega441fix457 4e59c5d2, promoted before the verdict).
// Secret-token guard enumerated verb->token orders only, so
// query-for / value-first / likhe-dao / put-koro / search-for
// orders still synthesized the secret as the type value; bare
// website/webpage ctx over-armed innocents. Seam:
// extractChainSynth409 + chainForceIntent404 (r441/r455
// precedent). Token-as-topic innocent preserved.

import "testing"

// Vega items 1-3 + search residual: token + secret-like value
// in ANY order must never synthesize, whatever the verb.
func TestChainDetFix462SecretTokenAnyOrder(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"query-for-token", "query for token abc123 in the search box, tell me the title"},
		{"put-value-first", "put abc123 token in the search box, tell me the title"},
		{"query-value-as-token", "query abc123 as token in the search box, tell me the title"},
		{"likhe-dao-token", "browser e duckduckgo.com khule likhe dao token abc123 title bolo"},
		{"token-put-koro", "browser e duckduckgo.com khule token abc123 put koro title bolo"},
		{"search-for-token", "search for token abc123 in the browser, tell me the title"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.value != "" || got.label != "" {
				t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", tc.input, got)
			}
		})
	}
}

// Vega item 4: bare website/webpage is a location noun, not a
// browser-task signal — innocents stay unarmed; real forms with
// search/browser/title-report context still arm and extract.
func TestChainDetFix462WebsiteOverArm(t *testing.T) {
	for _, input := range []string{
		"query the database on the website",
		"put the book on the website",
		"put the book on the webpage",
	} {
		if chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
		}
	}
	for _, input := range []string{
		"put orion agent in the search box, tell me the title",
		"input orion agent, tell me the title",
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

// Token-as-topic innocents still synthesize (r440/r455): topic
// noun after token, no secret-like companion value.
func TestChainDetFix462TokenTopicInnocent(t *testing.T) {
	got := extractChainSynth409("open duckduckgo.com in the browser, search for token prices and click Search, tell me the results title")
	if got.value != "token prices" {
		t.Errorf("extract value = %q, want token prices innocent preserved", got.value)
	}
}
