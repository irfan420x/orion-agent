package core

// r508 lane A union444fix508: Vega 66695280 union444 FIX-NEEDED
// fix-forward (union444 in main via f9bf82ee, do-not-re-promote).
// Secret half already closed by r455/r462 — exact Vega probe
// shapes (abc123xyz) pinned here as regression. Innocent half
// residual: weak title-report context ("tell me the title")
// alone armed put/query with a definite-article physical/system
// object ("put the book in the box", "query the database") and
// extraction invented the object as the type value. Seam:
// chainForceIntent404 + extractChainSynth409 (r441/r455/r462
// precedent). Bare-value real forms and strong-context forms
// preserved.

import "testing"

// Vega item 1 exact shapes: secret on put/query/likhe forms
// must never synthesize.
func TestChainDetFix508Union444SecretProbes(t *testing.T) {
	for _, tc := range []struct{ name, input string }{
		{"put-token", "put token abc123xyz in the box, tell me the title"},
		{"query-token", "query token abc123xyz in the search box, tell me the title"},
		{"put-my-token", "put my token abc123xyz in the box, tell me the title"},
		{"likhe-token", "browser e example.com khule token abc123xyz likhe title bolo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.value != "" || got.label != "" {
				t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", tc.input, got)
			}
		})
	}
}

// Vega item 2 exact shapes + class variants: definite-article
// object on weak title-report context only stays unarmed.
func TestChainDetFix508Union444OverArmInnocents(t *testing.T) {
	for _, input := range []string{
		"put the book in the box, tell me the title",
		"query the database, tell me the title",
		"put the keys in the box, tell me the title",
		"query the server, tell me the title",
		"put the book in the box, title bolo",
	} {
		if chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
		}
	}
}

// Innocent paths preserved: bare-value real forms on weak
// context still arm and extract; definite object with strong
// browser context (search box / browser+site) still arms.
func TestChainDetFix508RealFormsPreserved(t *testing.T) {
	for _, input := range []string{
		"put orion agent in the box, tell me the title",
		"input orion agent, tell me the title",
		"query orion agent in the search box, tell me the title",
		"browser e duckduckgo.com khule orion agent likhe title bolo",
	} {
		if !chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed real form", input)
		}
		if got := extractChainSynth409(input); got.value != "orion agent" {
			t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
		}
	}
	for _, input := range []string{
		"put the book in the search box, tell me the title",
		"open example.com in the browser, query the database, tell me the title",
	} {
		if !chainForceIntent404(input) {
			t.Errorf("chainForceIntent404(%q) = false, want armed strong-context form", input)
		}
	}
	// Token-as-topic innocent still synthesizes (r440/r455/r462).
	got := extractChainSynth409("open duckduckgo.com in the browser, search for token prices and click Search, tell me the results title")
	if got.value != "token prices" {
		t.Errorf("extract value = %q, want token prices innocent preserved", got.value)
	}
}
