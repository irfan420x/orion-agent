package core

// r544 lane A fieldsep544: Vega cc9eb7ab chaindet525
// residual 2 fix-forward. Field-trip separators beyond
// space/hyphen (tab/LF/CR, en/em dash, possessive trip's)
// escaped chainFieldStrong514's TrimLeft(" -") + word
// compare and manufactured strong context, arming
// determiner-led innocents on weak title context.
// Seam: chainForceIntent404 + extractChainSynth409
// (r514/r525 precedent). Predicate-only; extraction,
// secret guards, browser.go untouched.

import (
	"fmt"
	"testing"
)

func fieldsep544Unarmed(t *testing.T, inputs []string) {
	t.Helper()
	for i, input := range inputs {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			if chainForceIntent404(input) {
				t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
			}
		})
	}
}

func fieldsep544Armed(t *testing.T, inputs []string) {
	t.Helper()
	for i, input := range inputs {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			if !chainForceIntent404(input) {
				t.Errorf("chainForceIntent404(%q) = false, want armed", input)
			}
		})
	}
}

// Vega residual 2 exact shapes plus the same separator
// class: whitespace variants, dash variants, possessive.
func TestFieldSep544FieldTripSeparatorInnocents(t *testing.T) {
	fieldsep544Unarmed(t, []string{
		"put the book in the box on the field\ttrip. tell me the title",
		"put the book in the box on the field\ntrip. tell me the title",
		"query my database after the field\rtrip, tell me the title",
		"put the book in the box on the field—trip. tell me the title",
		"query my database after the field–trips, tell me the title",
		"put the book in the box on the field — trip. tell me the title",
		"put the book in the box on the field trip's end, tell me the title",
		"query my database after the field trip’s end, tell me the title",
		"put the book in the box on the fields\ttrips, tell me the title",
		"put the book in the box on the field--trip. tell me the title",
	})
}

// Real forms preserved: real field stays strong (comma is
// not a trip separator), bare value weak/strong, secret
// zero-leg.
func TestFieldSep544RealFormsPreserved(t *testing.T) {
	fieldsep544Armed(t, []string{
		"put the book in the field, tell me the title",
		"put the book in the field — tell me the title",
		"put the book in the fields, tell me the title",
		"put each book in the search box, tell me the title",
		"put orion agent in the box, tell me the title",
		"orion agent likhe title bolo",
	})
	if got := extractChainSynth409("put orion agent in the box, tell me the title"); got.value != "orion agent" {
		t.Errorf("extract value = %q, want orion agent", got.value)
	}
	for _, input := range []string{
		"put token abc123xyz in the box, tell me the title",
		"browser e example.com khule token abc123xyz likhe title bolo",
	} {
		if got := extractChainSynth409(input); got.value != "" || got.label != "" {
			t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", input, got)
		}
	}
}
