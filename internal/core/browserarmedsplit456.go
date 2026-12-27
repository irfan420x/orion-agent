package core

// F19 (formerly r456/r521 armedsplit/legcontent): leg completion
// is read from the provider's explicit proposed call shape only.
// No owner value/label is extracted, so no leg is content-matched
// against synthesized intent: a successful type/click leg (or a
// navigate carrying explicit value/text legs) marks that leg done,
// and a gate denial stays terminal so a denied leg is never
// re-prompted deterministically. This state only withholds a
// deterministic final / reserve exemption; it never adds,
// completes or rewrites a call.

import (
	"encoding/json"
	"strings"
)

// chainLegs456 reports which explicit legs one browser call
// carries: a type action with a value, a click action with text
// or a selector, or a navigate with explicit value/text legs.
// Malformed or empty shapes carry no legs.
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
		return strings.TrimSpace(parsed.Value) != "", false
	case "click":
		return false, strings.TrimSpace(parsed.Text) != "" ||
			strings.TrimSpace(parsed.Selector) != ""
	case "navigate":
		return strings.TrimSpace(parsed.Value) != "",
			strings.TrimSpace(parsed.Text) != ""
	case "chain":
		// An explicit multi-step chain is a complete explicit
		// shape for completion/denial bookkeeping; its steps
		// execute exactly as proposed and approved.
		return true, true
	}
	return false, false
}

// chainLegShape521 reports whether a browser call is leg-shaped
// (type/click/navigate/chain action) regardless of content —
// used so gate denial stays terminal.
func chainLegShape521(arguments string) bool {
	var parsed struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Action)) {
	case "type", "click", "navigate", "chain":
		return true
	}
	return false
}

// chainLegsComplete456 reports whether both explicit leg kinds
// have succeeded. Without extracted intent Orion cannot know a
// split turn is finished after one leg, so one leg alone never
// completes: the reserve retry and evidence withholding stay
// available for the other leg. Gate denial is terminal separately
// (recordChainOutcome416).
func (s *toolTurnState) chainLegsComplete456() bool {
	return s.cf.typeDone456 && s.cf.clickDone456
}
