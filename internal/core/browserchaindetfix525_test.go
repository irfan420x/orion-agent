package core

// r525 lane A chaindet525: Vega 2ea8ddfe chaindet514
// residuals 1-2 fix-forward. (1) Quantifier-led and
// plural-possessive objects still armed on weak title-report
// context (determiner list in chainObjects514 missed
// each/every/all/another/one/two/no/both/either and the
// possessive check was 's-suffix only, missing teachers').
// (2) Field-trip punctuation (field trip. / field trips, /
// field-trip.) escaped chainFieldStrong514's prefix match
// and manufactured strong context. Bare-noun objects and
// mixed extraction order (residuals 1-part/3) stay open.
// Seam: chainForceIntent404 + extractChainSynth409 (r514
// precedent). Predicate-only; extraction, secret guards,
// browser.go untouched.

import (
	"fmt"
	"testing"
)

func chaindet525Unarmed(t *testing.T, inputs []string) {
	t.Helper()
	for i, input := range inputs {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			if chainForceIntent404(input) {
				t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
			}
		})
	}
}

func chaindet525Armed(t *testing.T, inputs []string) {
	t.Helper()
	for i, input := range inputs {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			if !chainForceIntent404(input) {
				t.Errorf("chainForceIntent404(%q) = false, want armed", input)
			}
		})
	}
}

// Vega residual 1 exact class: quantifier-led and
// plural-possessive objects, weak context only.
func TestChainDetFix525QuantifierInnocents(t *testing.T) {
	chaindet525Unarmed(t, []string{
		"put each book in the box, tell me the title",
		"put every book in the box, tell me the title",
		"put all books in the box, tell me the title",
		"put another book in the box, tell me the title",
		"put one book in the box, tell me the title",
		"put two books in the box, tell me the title",
		"query no database, tell me the title",
		"put both books in the box, tell me the title",
		"put either book in the box, tell me the title",
		"put neither book in the box, tell me the title",
		"put teachers' book in the box, tell me the title",
		"query students' database, tell me the title",
		// All-quantifier mixed turn: still innocent.
		"put each book in the box, query every database, tell me the title",
	})
}

// Vega residual 2 exact shapes: field-trip punctuation must
// not manufacture strong context.
func TestChainDetFix525FieldTripPunctuationInnocents(t *testing.T) {
	chaindet525Unarmed(t, []string{
		"put the book in the box on the field trip. tell me the title",
		"put the book in the box on the field trips, tell me the title",
		"query my database after the field-trip. tell me the title",
		"put the book in the box on the field trips. tell me the title",
		"query the database on the field trip! tell me the title",
	})
}

// Real forms preserved: bare value weak/strong, quantifier
// object with real strong context, real field, mixed intent,
// secret zero-leg.
func TestChainDetFix525RealFormsPreserved(t *testing.T) {
	for _, input := range []string{
		"put orion agent in the box, tell me the title",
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
	chaindet525Armed(t, []string{
		"put each book in the search box, tell me the title",
		"put the book in the field, tell me the title",
		"put the book in the fields, tell me the title",
		"put orion agent in the box, query each database, tell me the title",
		"orion agent likhe title bolo",
	})
	for _, input := range []string{
		"put token abc123xyz in the box, tell me the title",
		"put each token abc123xyz in the box, tell me the title",
		"browser e example.com khule token abc123xyz likhe title bolo",
	} {
		if got := extractChainSynth409(input); got.value != "" || got.label != "" {
			t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", input, got)
		}
	}
}
