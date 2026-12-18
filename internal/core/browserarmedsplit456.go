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

import (
	"encoding/json"
	"strings"
)

// chainLegs456 reports which chain legs one browser call
// carries: a type action is the type leg, a click action the
// click leg, and a navigate carries the type leg via value
// and/or the click leg via text (the synth409 chain shape).
// Malformed arguments carry no legs.
func chainLegs456(arguments string) (typeLeg, clickLeg bool) {
	var parsed struct {
		Action string `json:"action"`
		Value  string `json:"value"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Action)) {
	case "type":
		return true, false
	case "click":
		return false, true
	case "navigate":
		return strings.TrimSpace(parsed.Value) != "",
			strings.TrimSpace(parsed.Text) != ""
	}
	return false, false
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
