package core

// r521 lane A legcontent521: Vega armedsplit456 verdict
// 59e785bf residuals 1-2 — leg identity was content-blind:
// wrong-value type + wrong-label click set chainDone, and an
// empty type counted as the type leg. A leg now counts only
// when its content matches the extracted owner intent
// (cs.value/cs.label), normalized with containment either
// way. Selector-only click still counts; gate denial stays
// terminal; no-extraction legacy unchanged.

import "testing"

func legState521() *toolTurnState {
	s := &toolTurnState{}
	s.cs.value = "orion agent"
	s.cs.label = "Search"
	return s
}

func TestLegContent521WrongContentNeverCompletes(t *testing.T) {
	s := legState521()
	s.recordChainOutcome416("browser",
		`{"action":"type","selector":"textarea[name=q]","value":"weather dhaka"}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"Images"}`, false, false)
	if s.cf.typeDone456 || s.cf.clickDone456 || s.cf.chainDone {
		t.Errorf("wrong legs marked done: type=%v click=%v chain=%v, want all false",
			s.cf.typeDone456, s.cf.clickDone456, s.cf.chainDone)
	}
	// The correct legs afterwards still complete the chain.
	s.recordChainOutcome416("browser",
		`{"action":"type","selector":"textarea[name=q]","value":"orion agent"}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"Search"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("correct legs after wrong ones: chainDone=false, want true")
	}
}

func TestLegContent521EmptyLegsNeverCount(t *testing.T) {
	s := legState521()
	s.recordChainOutcome416("browser",
		`{"action":"type","selector":"textarea[name=q]","value":""}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"type","selector":"textarea[name=q]","value":"   "}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click"}`, false, false)
	if s.cf.typeDone456 || s.cf.clickDone456 || s.cf.chainDone {
		t.Errorf("empty legs marked done: type=%v click=%v chain=%v, want all false",
			s.cf.typeDone456, s.cf.clickDone456, s.cf.chainDone)
	}
}

func TestLegContent521NavigateWrongLegs(t *testing.T) {
	s := legState521()
	s.recordChainOutcome416("browser",
		`{"action":"navigate","url":"https://duckduckgo.com/","value":"weather","text":"Images"}`,
		false, false)
	if s.cf.typeDone456 || s.cf.clickDone456 || s.cf.chainDone {
		t.Errorf("navigate wrong legs marked done: type=%v click=%v chain=%v",
			s.cf.typeDone456, s.cf.clickDone456, s.cf.chainDone)
	}
	s.recordChainOutcome416("browser",
		`{"action":"navigate","url":"https://duckduckgo.com/","value":"orion agent","text":"Search"}`,
		false, false)
	if !s.cf.chainDone {
		t.Errorf("navigate exact legs: chainDone=false, want true")
	}
}

func TestLegContent521Innocents(t *testing.T) {
	// Cased / spaced / expanded forms of the extracted legs.
	s := legState521()
	s.recordChainOutcome416("browser",
		`{"action":"type","value":" Orion  Agent review "}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"search button"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("cased/expanded legs: chainDone=false, want true")
	}

	// Selector-only click (known selector, no text) counts.
	s = legState521()
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"orion agent"}`, false, false)
	s.recordChainOutcome416("browser",
		`{"action":"click","selector":"input[type=submit]"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("selector-only click: chainDone=false, want true")
	}

	// No extraction: legacy any-leg success, content free.
	s = &toolTurnState{}
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"anything"}`, false, false)
	if !s.cf.chainDone {
		t.Errorf("no-extraction legacy: chainDone=false, want true")
	}

	// Gate denial stays terminal even for wrong content.
	s = legState521()
	s.recordChainOutcome416("browser",
		`{"action":"click","text":"Images"}`, false, true)
	if !s.cf.chainDone || !s.cf.chainDenied {
		t.Errorf("gate denial: chain=%v denied=%v, want both true",
			s.cf.chainDone, s.cf.chainDenied)
	}

	// Failed correct leg marks nothing.
	s = legState521()
	s.recordChainOutcome416("browser",
		`{"action":"type","value":"orion agent"}`, true, false)
	if s.cf.typeDone456 || s.cf.chainDone {
		t.Errorf("failed leg marked done: type=%v chain=%v",
			s.cf.typeDone456, s.cf.chainDone)
	}
}
