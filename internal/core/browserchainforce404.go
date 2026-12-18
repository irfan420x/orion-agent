package core

// r404 lane A chainforce: Atlas 4c9d442d live fail (main a402fcb5
// deployed) — navigate, repeat navigate deduped with chain steer,
// model did not chain, ceiling 30200/25000, type/click/title NOT
// done. Atlas: chain must be forced/default, not steer; cost per
// step too high.
//
// Root cause: the chain is advisory at every layer (tool
// description ONE-CALL ACT, r379/r400 first-action steer, r400
// dedup stub, r396 continuation notice) and the weak model ignored
// all four. Recovery arithmetic cannot fit either: navigate +
// dedup-stub step + chain + final = 4 prompts, and the first plain
// navigate's snapshot rides every later prompt — the 30,200 ceiling
// hit before type/click. The continuation step also offered the
// full catalogue, so the model could detour instead of chaining
// and every definition was re-sent in that prompt.
//
// Enforcement, bounded:
//   - The FIRST plain navigate on a type/click-intent browser turn
//     is refused before execution, once, demanding the one-call
//     chain. The executed navigate + snapshot never enters history.
//     A second plain navigate executes (escape hatch: unknown
//     selectors / model cannot chain — no loop trip, no dead end).
//     Read-only/open-only turns and turns where a browser call
//     already acted are untouched. The stub batch reuses the r400
//     stub-only bookkeeping: no simple-step charge, one recovery
//     continuation at the reserve.
//   - The chain-continuation / recovery step offers ONLY the
//     browser definition (agent.go): browser-or-answer, catalogue
//     cost shed from that prompt. Precedent:
//     withoutExpensiveObservationTools (r314).
//
// Security: intent is read from the owner's own input only; the
// stub echoes no URL or argument text; no new exec/network sink.

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// chainForceState is the per-turn first-plain-navigate refusal
// state, embedded in toolTurnState.
type chainForceState struct {
	armed        bool // type/click-intent browser turn
	stubbed      bool // refusal already given this turn
	browserActed bool // a browser call already executed this turn
	// chainDone (r416): type/click legs executed successfully,
	// or the owner denied the chain at the gate (terminal for
	// deterministic retry — never re-prompt a denied chain).
	// While false on an armed turn, synth completion and the
	// reserve chain exemption stay available.
	chainDone bool
	// chainDenied (r432): the gate-denied half of chainDone,
	// split out so standalone repair never re-prompts a denied
	// leg while a successful split type still allows its click
	// leg to repair (browserclickrepair432.go).
	chainDenied bool
	// typeDone456 / clickDone456 (r456): per-leg completion
	// against the extracted legs; chainDone is set only when
	// every extracted leg succeeded (browserarmedsplit456.go).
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

// checkChainForce404 decides one call in the decision phase,
// before the gate and execution. Only the first plain navigate of
// an armed turn with no prior browser action is refused.
func (s *toolTurnState) checkChainForce404(toolName, arguments string) bool {
	if !s.cf.armed || s.cf.stubbed || s.cf.browserActed {
		return false
	}
	if plainNavigateKey400b(toolName, arguments) == "" {
		return false
	}
	s.cf.stubbed = true
	return true
}

// recordChainForceOutcome404 folds one executed call outcome: any
// valid browser execution (success or failure) means the page
// state is real and later plain navigates are the model's
// informed choice. An invalid call never executed (r432), so it
// must not disarm the first-plain-navigate refusal.
func (s *toolTurnState) recordChainForceOutcome404(toolName, arguments string) {
	if validBrowserCall432(toolName, arguments) {
		s.cf.browserActed = true
	}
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
// cf.chainDone (r416): legs done on success, and terminally
// done on gate denial so deterministic completion never
// re-prompts a chain the owner refused. An execution failure
// leaves legs undone — synth/reserve may still help the model
// retry with the failure evidence in hand. r456: success marks
// only the legs this call carried; chainDone requires every
// extracted leg done (split type-ok / click-undone is not
// chain-complete). r521: legs are content-checked against
// the extracted intent, but gate denial stays terminal for
// any leg-shaped call — a denied wrong-content click must
// never be re-prompted by synth/reserve either.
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

// chainForceStubResult404 refuses the split flow and names the
// exact chain shape. No URL/argument echo.
func chainForceStubResult404() string {
	return "[plain navigate refused: browser was not executed — this task needs typing/clicking, so the chain is the default, not navigate-then-act. Make ONE browser call now: action=navigate with url+selector+value+text (e.g. selector=input[name=q] value=<query> text=Search). If the selectors are genuinely unknown, repeat the plain navigate and it will execute.]"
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
