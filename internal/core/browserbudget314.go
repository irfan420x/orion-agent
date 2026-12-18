package core

// Round 314 lane B P0-5: enforced <25k simple-browser budget.
// Root cause (muse-notes/browser-budget25k-314b-rootcause.md): the
// per-turn ceiling is flow-kind-blind — a read-only navigate/
// snapshot/extract task gets the same 131,072 interactive grace
// (r289) as a login flow, the 50/75% checkpoint notices designed in
// r289 lane A never landed on main, and nothing stops or steers a
// simple browser task before it burns 26k-69k+ re-sending an 8-15k
// prompt per step. Atlas histcap order: simple turn under 25k.
//
// Simple browser flow = at least one executed browser read-only
// action (extract/auto/navigate/snapshot/scroll, including the
// default extract) and no complex interactive step yet. A browser
// click/type/unknown action, or ground/screenshot/input, is a
// complex flow (login, form, desktop): it exits the simple budget
// and the r289 grace ceiling governs, untouched. Only the built-in
// default ceiling is tightened; an explicit owner ceiling or a
// disabled ceiling is respected exactly (r289 principle).
//
// Enforcement, not just notice:
//   - Reserve-final projection pre-step: used + 2*lastPrompt >=
//     25,000 forces a tool-free final NOW, reserving one prompt for
//     the answer so the total stays under 25k whenever the prompt
//     floor allows (8k floor: 2 tool steps + final = ~24k).
//     r396 exception: after exactly ONE simple step, if one more
//     prompt itself fits (used + lastPrompt < 25,000), exactly one
//     chain-continuation step is granted instead — classification
//     is retrospective, so a navigate-first click/type task would
//     otherwise lose its tools before it can escalate to complex
//     (Atlas 69856cd9). Spent once; overshoot bounded by one prompt.
//   - Already at/over 25,000 pre-step: stop before any provider
//     call with TurnCeilingError{25000} partial findings — zero
//     further spend. Post-response backstop: pending simple-browser
//     calls are not executed once used >= 25,000 (a pending
//     click/type is complex escalation; grace governs).
//   - Checkpoint steering at 50% (12,500) / 75% (18,750), once per
//     tier, tools-available steps only: cheapest evidence first
//     (extract/text > snapshot > screenshot), no blind retry of the
//     same action/evidence, wrap up from evidence in hand. Rides
//     the soft-budget marker, so transcripts strip it.
//   - Cheapest-evidence enforcement at >=75%: screenshot/ground
//     definitions are withheld that step, so expensive observation
//     cannot be chosen; text evidence only.
//
// Honest bound: a 15k prompt floor cannot fit tool+final under 25k
// (2 calls = 30k); enforcement then is one tool step + forced final,
// overshoot bounded by one prompt — never the 65,536/131,072 run.
//
// r418 (Atlas a5ba04bd): the 25k enforcement total is browser work
// only — main loop + subagent (simpleBrowserUsedSoFar), NOT the
// side-channel leg. Live chainfirst416 retest hit ceiling
// 26,699/25,000 with side=13,329: main-loop work was 13,370, but
// mechanical overhead the browser task did not choose and cannot
// shed (memory-selector side-query, auto-compaction summariser,
// background extraction folded in from the previous turn) ate
// over half the budget and stopped the turn before type/click/
// title. Side spend stays fully counted in TurnFinished/footer,
// the daily budget check, and the general per-turn ceiling +
// hard stop (ceilingUsedSoFar unchanged) — only this budget stops
// charging overhead to the browser task. Aux-vision tool usage
// also rides the side leg, but only ground/screenshot produce it
// and both are complex-flow, never inside this budget.

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

const (
	// simpleBrowserBudgetTokens is the enforced simple-browser
	// budget (P0-5): stop/steer before exceeding 25,000.
	simpleBrowserBudgetTokens = 25000
	// Checkpoint tiers at 50% / 75% of the budget.
	simpleBrowserCheckpoint50 = simpleBrowserBudgetTokens / 2
	simpleBrowserCheckpoint75 = simpleBrowserBudgetTokens * 3 / 4
)

// simpleBrowserBudgetActive reports whether the 25k budget binds:
// only under the built-in default ceiling. An explicit owner
// ceiling (config > 0) or a disabled ceiling (< 0) is the owner's
// word and is respected exactly, like the r289 grace.
func (a *Agent) simpleBrowserBudgetActive() bool {
	return a == nil || a.cfg == nil || a.cfg.PerTurnTokenCeiling == 0
}

// simpleBrowserUsedSoFar is the r314 enforcement total: main-loop
// usage plus the subagent leg (delegated work the turn chose),
// saturating like ceilingUsedSoFar. The side-channel leg is
// deliberately excluded (r418, see header): selector/compaction/
// extraction overhead must not eat the browser turn's 25,000
// budget. Every other accounting surface — TurnFinished total
// and SideTokens breakout, daily budget, general ceiling —
// still counts side spend in full.
func (a *Agent) simpleBrowserUsedSoFar(usage model.Usage) int {
	return saturatingAdd(usage.TotalTokens, a.subagentUsageSoFar())
}

// browserActionOf extracts the folded browser action from call
// arguments. No action means the default extract. Malformed
// arguments yield "" (unknown = complex, never simple).
func browserActionOf(arguments string) string {
	var parsed struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return ""
	}
	action := strings.ToLower(strings.TrimSpace(parsed.Action))
	if action == "" {
		return "extract"
	}
	return action
}

// simpleBrowserCall reports whether a call is a read-only browser
// evidence step: extract/auto/navigate/snapshot/scroll on the
// folded browser identity (r309: "BROWSER"/" browser " drive the
// real tool and must classify the same). r416: a navigate
// carrying value/text legs is click/type work, not read-only —
// classifying it simple kept a completed first-call chain inside
// the 25k reserve, which could strip tools on the next step
// (Atlas deefc590 class). Selector-only navigate stays simple.
func simpleBrowserCall(name, arguments string) bool {
	if permissions.NormalizeToolName(name) != "browser" {
		return false
	}
	switch browserActionOf(arguments) {
	case "extract", "auto", "snapshot", "scroll":
		return true
	case "navigate":
		return !browserChainLegs416(arguments)
	}
	return false
}

// complexInteractiveCall reports whether a call drives a live
// screen/session mutably — browser click/type/unknown action, or
// ground/screenshot/input. One such step makes the flow complex
// and exits the simple budget (login flows keep the r289 grace).
func complexInteractiveCall(name, arguments string) bool {
	switch permissions.NormalizeToolName(name) {
	case "ground", "screenshot", "input":
		return true
	case "browser":
		return !simpleBrowserCall(name, arguments)
	}
	return false
}

// simpleBrowserCheckpointTier returns the highest checkpoint tier
// (0, 50 or 75) the used total has crossed.
func simpleBrowserCheckpointTier(used int) int {
	switch {
	case used >= simpleBrowserCheckpoint75:
		return 75
	case used >= simpleBrowserCheckpoint50:
		return 50
	default:
		return 0
	}
}

// simpleBrowserCheckpointNotice is the once-per-tier steering
// notice. It carries the soft-budget marker, so transcript copies
// strip it exactly like the M-H7 notice.
func simpleBrowserCheckpointNotice(tier, used, lastPromptTokens int) string {
	return fmt.Sprintf("%s — not from the user] This simple browser task has used ~%d of its 25,000 token simple browser budget (%d%% checkpoint; last prompt ~%d tokens). "+
		"Use the cheapest evidence first — extract/page text over snapshot, snapshot over screenshot — batch what you can, and do not blindly retry the same action or re-read the same evidence. "+
		"If the evidence in hand answers the task, answer now; if a click/type login step is genuinely required, take it deliberately, otherwise wrap up and report any blocker plainly.",
		softBudgetNoticeMarker, used, tier, lastPromptTokens)
}

// simpleBrowserFinalNotice rides the reserve-final forced step.
func simpleBrowserFinalNotice(used, lastPromptTokens int) string {
	return fmt.Sprintf("%s — not from the user] This simple browser task has used ~%d tokens and the next prompt alone is ~%d, so one more tool step would break its 25,000 token simple browser budget; no further tool calls are available this turn. "+
		"Answer now from the browser evidence already gathered above; if something is still unknown, say so plainly instead of guessing.",
		softBudgetNoticeMarker, used, lastPromptTokens)
}

// simpleBrowserContinuationNotice rides the one chain-continuation
// step (r396): reserve-final would strip tools after a single
// navigate, before a click/type step can execute and latch the
// flow complex (Atlas 69856cd9: 8755 used, 2x8627 >= 25000,
// type/click/title NOT done). Exactly one tools-available step
// is granted when one more prompt itself fits the budget; the
// model must chain the remaining act in ONE call or answer.
func simpleBrowserContinuationNotice(used, lastPromptTokens int) string {
	return fmt.Sprintf("%s — not from the user] This browser task has used ~%d of its 25,000 token simple browser budget and the next prompt alone is ~%d, so this is the last tool step inside the budget. "+
		"If the task still needs typing or clicking, chain it all in ONE browser call now — action=navigate with selector+value+text, or the type/click itself — do not split it across steps and do not print a tool call as text. "+
		"If the evidence in hand already answers the task, answer now instead.",
		softBudgetNoticeMarker, used, lastPromptTokens)
}

// withoutExpensiveObservationTools withholds screenshot/ground
// definitions (cheapest-evidence enforcement at the 75% tier): the
// model cannot spend the step on image observation when text
// evidence must finish the task inside the budget.
func withoutExpensiveObservationTools(defs []model.ToolDefinition) []model.ToolDefinition {
	out := defs[:0:0]
	for _, d := range defs {
		switch permissions.NormalizeToolName(d.Name) {
		case "screenshot", "ground":
			continue
		}
		out = append(out, d)
	}
	return out
}
