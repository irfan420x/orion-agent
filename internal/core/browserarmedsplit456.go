package core

// r456 lane B armedsplit456: Vega armedbudget434 FIX-NEEDED
// 30b469e0 — split-leg success defeats the invariant.
// recordChainOutcome416 set cf.chainDone on ANY successful leg
// call, so standalone type-ok with the click leg still undone
// was treated as chain-complete everywhere chainDone is read:
// the r416 reserve continuation exemption was lost, synth409 /
// repair432 deterministic completion refused, and detfinal454
// could deliver the deterministic final with a leg undone
// (red proof: type-ok + click-fail ended at 2 provider calls
// with a "Verified" final, click never retried). On the r434
// tree the same hole also released the 25k budget (128,000 /
// 131,072 burn); r439 whole-turn binding bounded that half,
// but chainDone semantics stayed split-blind.
//
// Fix: per-leg completion against the extracted legs.
// cf.typeDone456 / cf.clickDone456 record which legs have
// succeeded; cf.chainDone is set only when every extracted
// leg (cs.value -> type, cs.label -> click) is done. Gate
// denial stays terminal (chainDone + chainDenied, never
// re-prompt a denied chain), and turns with no extracted legs
// (secret/login/unarmed) keep legacy any-leg-success
// chainDone, so r289 grace and synth terminality there are
// unchanged. A failed leg marks nothing.
//
// r521 lane A legcontent521: Vega armedsplit456 verdict
// 59e785bf residuals 1-2 — leg identity was content-blind:
// a wrong-value type + wrong-label click still set
// chainDone, and an empty type counted as the type leg, so
// the turn could end chain-complete (Verified final) with
// the owner's actual legs never done. A leg now counts only
// when its content matches the extracted owner intent
// (normalized, containment either way, so cased/spaced/
// expanded forms still count). Empty content never counts.
// A selector-only click (no text) still counts — a known
// selector is a legitimate click whose label is unknowable
// here; a click carrying a WRONG text does not count even
// with a selector. No extracted leg on that side keeps
// legacy non-empty-content counting.

import (
	"encoding/json"
	"strings"
)

// normLeg521 normalizes leg content for comparison:
// casefolded, whitespace collapsed.
func normLeg521(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// legContentMatches521 reports whether call content counts
// as the extracted leg: content must be non-empty, and when
// a leg was extracted it must contain or be contained by it
// (normalized), so " Orion  Agent review " counts for
// extracted "orion agent" but "weather dhaka" never does.
func legContentMatches521(content, extracted string) bool {
	c := normLeg521(content)
	if c == "" {
		return false
	}
	e := normLeg521(extracted)
	if e == "" {
		return true
	}
	return strings.Contains(c, e) || strings.Contains(e, c)
}

// chainLegs456 reports which chain legs one browser call
// carries, content-checked against the extracted intent
// (r521): a type action is the type leg only when its value
// matches cs.value, a click action the click leg only when
// its text matches cs.label (or it is selector-only), and a
// navigate carries the type leg via value and/or the click
// leg via text (the synth409 chain shape). Malformed
// arguments carry no legs.
func (s *toolTurnState) chainLegs456(arguments string) (typeLeg, clickLeg bool) {
	var parsed struct {
		Action   string `json:"action"`
		Value    string `json:"value"`
		Text     string `json:"text"`
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Action)) {
	case "type":
		return legContentMatches521(parsed.Value, s.cs.value), false
	case "click":
		if strings.TrimSpace(parsed.Text) == "" {
			// Selector-only click: legitimate known-selector
			// click; an empty click carries no leg.
			return false, strings.TrimSpace(parsed.Selector) != ""
		}
		return false, legContentMatches521(parsed.Text, s.cs.label)
	case "navigate":
		return legContentMatches521(parsed.Value, s.cs.value),
			legContentMatches521(parsed.Text, s.cs.label)
	}
	return false, false
}

// chainLegShape521 reports whether a browser call is
// leg-shaped (type/click/navigate action) regardless of
// content match — used so gate denial stays terminal (r521).
func chainLegShape521(arguments string) bool {
	var parsed struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Action)) {
	case "type", "click", "navigate":
		return true
	}
	return false
}

// chainLegsComplete456 reports whether every extracted leg
// has succeeded. No extracted legs: complete on any leg
// success (legacy chainDone semantics for secret/login and
// unarmed turns, where extraction is empty by design).
func (s *toolTurnState) chainLegsComplete456() bool {
	if s.cs.value == "" && s.cs.label == "" {
		return s.cf.typeDone456 || s.cf.clickDone456
	}
	if s.cs.value != "" && !s.cf.typeDone456 {
		return false
	}
	if s.cs.label != "" && !s.cf.clickDone456 {
		return false
	}
	return true
}
