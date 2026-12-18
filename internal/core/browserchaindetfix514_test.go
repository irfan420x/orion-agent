package core

// r514 lane A chaindet514: Vega 1a5710ab union444fix508
// residuals 1-3 fix-forward. (1) Non-definite determiner/
// possessive-led and quoted physical/system objects on weak
// title-report context still armed and extraction invented
// the object as the type value. (2) Strong context was raw
// substring: research (contains search) and field trip armed
// innocents. (3) r508's definite-object veto was turn-global,
// so mixed intent (real bare value + one definite object)
// under-armed. Seam: chainForceIntent404 +
// extractChainSynth409 (r441/r455/r462/r508 precedent).
// Predicate-only fix in chainArm441; extraction, secret
// guards, browser.go untouched.

import (
	"fmt"
	"testing"
)

func chaindet514Unarmed(t *testing.T, inputs []string) {
	t.Helper()
	for i, input := range inputs {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			if chainForceIntent404(input) {
				t.Errorf("chainForceIntent404(%q) = true, want unarmed innocent", input)
			}
		})
	}
}

func chaindet514Armed(t *testing.T, inputs []string) {
	t.Helper()
	for i, input := range inputs {
		t.Run(fmt.Sprintf("%02d", i), func(t *testing.T) {
			if !chainForceIntent404(input) {
				t.Errorf("chainForceIntent404(%q) = false, want armed", input)
			}
		})
	}
}

// Vega residual 1 exact shapes + determiner/possessive/quoted
// class variants: weak context only stays unarmed.
func TestChainDetFix514NonDefiniteInnocents(t *testing.T) {
	chaindet514Unarmed(t, []string{
		"put this book in the box, tell me the title",
		"put my book in the box, tell me the title",
		"put a book in the box, tell me the title",
		"query a database, tell me the title",
		"query my database, tell me the title",
		"query this database, tell me the title",
		`put "the book" in the box, tell me the title`,
		"put that book in the box, tell me the title",
		"put an apple in the box, tell me the title",
		"query your database, tell me the title",
		"query her server, tell me the title",
		"input my name, tell me the title",
		"put some books in the box, tell me the title",
		"query 'the database', tell me the title",
		"put “the book” in the box, tell me the title",
		"put irfan's book in the box, tell me the title",
		// All-determiner mixed turn: still innocent.
		"put the book in the box, query my database, tell me the title",
	})
}

// Vega residual 2 exact class: substring strong context
// (research/field trip) must not arm innocents.
func TestChainDetFix514StrongSubstringInnocents(t *testing.T) {
	chaindet514Unarmed(t, []string{
		"put the book in the box, research it, tell me the title",
		"query the database, research it, tell me the title",
		"put the book in the box on the field trip, tell me the title",
		"query my database on the field trip, tell me the title",
		"put the book in the box at the battlefield, tell me the title",
		"query the database after the fieldwork, tell me the title",
	})
}

// Vega residual 3 exact shape: one definite object must not
// veto a real bare-value form in the same turn.
func TestChainDetFix514MixedIntentArms(t *testing.T) {
	input := "put orion agent in the box, query the database, tell me the title"
	if !chainForceIntent404(input) {
		t.Errorf("chainForceIntent404(%q) = false, want armed mixed intent", input)
	}
	if got := extractChainSynth409(input); got.value != "orion agent" {
		t.Errorf("extract(%q) value = %q, want orion agent", input, got.value)
	}
	chaindet514Armed(t, []string{
		"query the database, put orion agent in the box, tell me the title",
		"put my book in the box, input orion agent, tell me the title",
	})
}

// Innocent paths preserved: bare/quoted-bare weak forms,
// definite object with real strong context, likhe form,
// secret zero-leg, token-as-topic.
func TestChainDetFix514RealFormsPreserved(t *testing.T) {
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
	chaindet514Armed(t, []string{
		`put "orion agent" in the box, tell me the title`,
		"put the book in the search box, tell me the title",
		"open example.com in the browser, query the database, tell me the title",
		"put the book in the field, tell me the title",
		"put the book in the box, search it, tell me the title",
		"orion agent likhe title bolo",
	})
	for _, input := range []string{
		"put token abc123xyz in the box, tell me the title",
		"query token abc123xyz in the search box, tell me the title",
		"put my token abc123xyz in the box, tell me the title",
		"browser e example.com khule token abc123xyz likhe title bolo",
	} {
		if got := extractChainSynth409(input); got.value != "" || got.label != "" {
			t.Errorf("extract(%q) = %+v, want zero legs, secret never synthesized", input, got)
		}
	}
	got := extractChainSynth409("open duckduckgo.com in the browser, search for token prices and click Search, tell me the results title")
	if got.value != "token prices" {
		t.Errorf("extract value = %q, want token prices innocent preserved", got.value)
	}
}
