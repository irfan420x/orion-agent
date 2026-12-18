package core

// r527 lane A legmatch527: Vega legcontent521 verdict 6847228a
// residuals 1-2 — substring-loose leg matching ("agent"/"or"
// counted for "orion agent", "ear"/"S"/"Searching" for
// "Search") and punctuation not normalized ("orion-agent"
// rejected for "orion agent"). Token-boundary matching with
// punctuation normalized to spaces.

import "testing"

func TestLegMatch527SubstringNeverCompletes(t *testing.T) {
	for _, v := range []string{"agent", "or", "orion", "agent orion"} {
		s := legState521()
		s.recordChainOutcome416("browser",
			`{"action":"type","value":"`+v+`"}`, false, false)
		if s.cf.typeDone456 || s.cf.chainDone {
			t.Errorf("type %q marked done for extracted %q", v, s.cs.value)
		}
	}
	for _, v := range []string{"ear", "S", "Searching", "searchx"} {
		s := legState521()
		s.recordChainOutcome416("browser",
			`{"action":"click","text":"`+v+`"}`, false, false)
		if s.cf.clickDone456 || s.cf.chainDone {
			t.Errorf("click %q marked done for label %q", v, s.cs.label)
		}
	}
}

func TestLegMatch527PunctuationFormsCount(t *testing.T) {
	for _, v := range []string{"orion-agent", "orion_agent", "Orion.Agent", "orion/agent"} {
		s := legState521()
		s.recordChainOutcome416("browser",
			`{"action":"type","value":"`+v+`"}`, false, false)
		s.recordChainOutcome416("browser",
			`{"action":"click","text":"Search."}`, false, false)
		if !s.cf.chainDone {
			t.Errorf("punctuated legs %q: chainDone=false, want true", v)
		}
	}
}

func TestLegMatch527Innocents(t *testing.T) {
	// Expanded forms still count (extracted tokens inside content).
	s := legState521()
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"the orion agent review"}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"search button"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("expanded legs: chainDone=false, want true")
	}

	// Head-shortened label covering >=half the extracted chars.
	s = legState521()
	s.cs.label = "Search now"
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"orion agent"}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"Search"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("head-shortened label: chainDone=false, want true")
	}

	// Bengali exact legs still count; wrong Bengali does not.
	s = &toolTurnState{}
	s.cs.value = "ঢাকার আবহাওয়া"
	s.cs.label = "খুঁজুন"
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"ঢাকার আবহাওয়া"}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"খুঁজুন"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("Bengali exact legs: chainDone=false, want true")
	}
	s = &toolTurnState{}
	s.cs.value = "ঢাকার আবহাওয়া"
	s.cs.label = "খুঁজুন"
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"চট্টগ্রাম"}`, false, false)
	if s.cf.typeDone456 {
		t.Errorf("wrong Bengali type marked done")
	}

	// Selector-only click and denial-terminal unchanged.
	s = legState521()
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"orion agent"}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","selector":"input[type=submit]"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("selector-only click: chainDone=false, want true")
	}
	s = legState521()
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"ear"}`, false, true)
	if !s.cf.chainDone || !s.cf.chainDenied {
		t.Errorf("gate denial: chain=%v denied=%v, want both true",
			s.cf.chainDone, s.cf.chainDenied)
	}
}
