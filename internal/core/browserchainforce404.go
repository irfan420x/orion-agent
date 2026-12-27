package core

// F19 (formerly r404 chainforce): the first-plain-navigate
// refusal is removed. A plain navigate executes exactly as the
// provider proposed it; Orion never demands or synthesizes a
// one-call type/click chain. What survives is turn bookkeeping
// only: whether the turn carries type/click intent (evidence
// withholding, detfinal459) and whether explicit legs completed
// or were gate-denied (terminal for deterministic retry).

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// chainForceState is the per-turn armed/leg bookkeeping state,
// embedded in toolTurnState.
type chainForceState struct {
	armed bool // type/click-intent browser turn
	// secretTurn439: typed-secret/login turn, exempt from the
	// armed 25k budget (browserarmedbudget434.go).
	secretTurn439 bool
	// chainDone (r416): an explicit type/click leg executed
	// successfully, or the owner denied a leg at the gate
	// (terminal for deterministic retry — never re-prompt a
	// denied leg).
	chainDone bool
	// chainDenied: the gate-denied half of chainDone.
	chainDenied bool
	// typeDone456 / clickDone456: per-leg completion of the
	// provider's explicit legs (browserarmedsplit456.go).
	typeDone456  bool
	clickDone456 bool
}

// chainForceIntent404 reports whether input asks to type/click in
// a browser (the chain case), as opposed to open/read-only. Narrow:
// a false positive costs one refusal round-trip with an executing
// escape hatch; a false negative keeps today's steer/dedup path.
// chainForceVerb416 matches the extraction-supported verbs the
// r404 substring list missed (r416 arming gap: Atlas deefc590
// class — "open duckduckgo.com, search orion agent" was never
// armed, so no synth/refusal and reserve-final ate type/click).
// Word-boundary so "research"/"center"/"writer" do not arm.
var chainForceVerb416 = regexp.MustCompile(`\b(?:search|searching|enter|entering|write|writing)\b`)

func chainForceIntent404(input string) bool {
	// r441: pure put/input/query/likhe/find/value-before-field
	// forms arm too (chainArm441, context-gated), even with no
	// click/search/type word for browserIntent379 to see.
	if chainArm441(input) {
		return true
	}
	if !browserIntent379(input) {
		return false
	}
	s := strings.ToLower(input)
	if containsAny379(s, "type", "click", "fill", "submit", "press",
		"টাইপ", "ক্লিক", "খুঁজ", "সার্চ", "খোঁজ") {
		return true
	}
	return chainForceVerb416.MatchString(s)
}

// browserChainLegs416 reports whether a browser call carries
// type/click legs: a click/type action, or a navigate with a
// non-empty value/text leg. Malformed arguments carry no legs.
func browserChainLegs416(arguments string) bool {
	var parsed struct {
		Action string `json:"action"`
		Value  string `json:"value"`
		Text   string `json:"text"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(parsed.Action)) {
	case "click", "type":
		return true
	case "navigate":
		return strings.TrimSpace(parsed.Value) != "" ||
			strings.TrimSpace(parsed.Text) != ""
	}
	return false
}

// recordChainOutcome416 folds one executed browser call into
// cf.chainDone: explicit legs done on success, and terminally
// done on gate denial so no deterministic retry re-prompts a
// leg the owner refused. An execution failure leaves legs
// undone — the reserve may still grant the provider a retry
// with the failure evidence in hand. Success marks only the
// legs this call carried; chainDone requires both leg kinds
// (split type-ok / click-undone is not chain-complete).
func (s *toolTurnState) recordChainOutcome416(toolName, arguments string, failed, gateDenied bool) {
	if permissions.NormalizeToolName(toolName) != "browser" {
		return
	}
	typeLeg, clickLeg := s.chainLegs456(arguments)
	if gateDenied {
		if typeLeg || clickLeg || chainLegShape521(arguments) {
			s.cf.chainDone = true
			s.cf.chainDenied = true
		}
		return
	}
	if !typeLeg && !clickLeg {
		return
	}
	if failed {
		return
	}
	if typeLeg {
		s.cf.typeDone456 = true
	}
	if clickLeg {
		s.cf.clickDone456 = true
	}
	if s.chainLegsComplete456() {
		s.cf.chainDone = true
	}
}

// onlyBrowserToolDefs404 narrows a step's definitions to the
// browser tool only (folded identity, r309). Nil stays nil.
func onlyBrowserToolDefs404(defs []model.ToolDefinition) []model.ToolDefinition {
	if defs == nil {
		return nil
	}
	out := defs[:0:0]
	for _, d := range defs {
		if permissions.NormalizeToolName(d.Name) == "browser" {
			out = append(out, d)
		}
	}
	return out
}
