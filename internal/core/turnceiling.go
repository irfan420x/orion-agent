package core

import (
	"fmt"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// Per-turn token ceiling (Atlas assignment 2026-12-16; token
// contract D1 value). Root cause it closes: the only hard stops
// were max_steps (40) and the opt-in per-chat daily budget (the
// CLI path installs none), so one runaway turn could burn
// hundreds of thousands of tokens re-sending a growing prompt
// (the 515k-token Firefox turn) while reporting ok. The ceiling
// binds the turn's cumulative reported usage (main loop +
// side-channel, the same total the footer and daily budget see)
// on every channel. It is checked after each provider response,
// before any further spend: pending tool calls are not executed
// and no next provider call is made. A final answer that itself
// crosses the ceiling is still delivered — that spend is already
// done and refusing the answer would only waste it. Overshoot is
// therefore bounded by one step's response, never by the loop.
//
// This is contract item C1c (per-turn aggregate), which the token
// contract labelled OUT; the 2026-12-16 assignment explicitly
// orders it, so it lands here and the deviation is recorded in
// the slice report. The D1 derived-history cap (65,536) lands
// alongside it in maxHistoryTokens.

// TurnCeilingError stops a turn whose cumulative usage reached
// the per-turn ceiling with work still pending. It carries the
// transcript so callers can deliver partial findings exactly
// like a max-steps stop (PartialSummary), never a bare error
// that throws the turn's work away, and never a fake ok.
type TurnCeilingError struct {
	Ceiling  int
	Used     int
	Messages []model.Message
}

func (e *TurnCeilingError) Error() string {
	return fmt.Sprintf("core: per-turn token ceiling reached: used %d tokens, ceiling %d — turn stopped before further spend; say 'continue' to resume in a new turn, or raise per_turn_token_ceiling in config", e.Used, e.Ceiling)
}

// Transcript returns the turn's messages without the in-flight
// soft-budget notices, like MaxStepsError.Transcript.
func (e *TurnCeilingError) Transcript() []model.Message {
	return stripSoftBudgetNotices(e.Messages)
}

// PartialSummary renders the partial findings of a ceiling-stopped
// turn, same extraction and bounds as the max-steps summary.
func (e *TurnCeilingError) PartialSummary() string {
	if e == nil {
		return ""
	}
	return partialSummary(e.Transcript())
}

// perTurnCeiling resolves the effective ceiling: negative config
// disables it (0 returned), 0 means the D1 default, a positive
// value is the owner's explicit ceiling.
func (a *Agent) perTurnCeiling() int {
	if a == nil || a.cfg == nil {
		return config.DefaultPerTurnTokenCeiling
	}
	switch {
	case a.cfg.PerTurnTokenCeiling < 0:
		return 0
	case a.cfg.PerTurnTokenCeiling > 0:
		return a.cfg.PerTurnTokenCeiling
	default:
		return config.DefaultPerTurnTokenCeiling
	}
}

// interactiveFlowTool reports whether a tool drives a live
// screen/session whose steps cannot be batched — each step
// depends on the previous screen (browser login, grounding,
// input). Round 289 root cause: the flow-blind default ceiling
// plus the pre-step projection stripped tools after ~3-4 steps
// at a realistic prompt, mid-login, before submit/verify, while
// max_steps (40), the soft budget (8) and the capture budget
// (15/turn) all assume longer computer-use turns. Round 309
// (Vega FIX-NEEDED e24cc924): match the folded identity —
// execution folds the model-supplied name via
// permissions.NormalizeToolName in prepareToolCall, so
// "BROWSER"/" browser " drive the real browser tool and must
// get the same grace, never a mid-login ceiling death.
func interactiveFlowTool(name string) bool {
	switch permissions.NormalizeToolName(name) {
	case "browser", "ground", "screenshot", "input":
		return true
	}
	return false
}

// effectiveTurnCeiling is the ceiling actually enforced this
// step. Inside an active interactive flow (the last executed
// batch, or the pending calls, drive a live screen/session) the
// BUILT-IN default ceiling doubles once — 65,536 -> 131,072,
// enough for a ~6-8 step login at a 15-20k prompt, still a hard
// token bound with the projection forcing a tool-free final
// before it. An explicit owner ceiling (config > 0) is respected
// exactly, grace or not; a disabled ceiling stays disabled;
// non-interactive turns keep the base ceiling exactly.
func (a *Agent) effectiveTurnCeiling(flowActive bool) int {
	ceiling := a.perTurnCeiling()
	if !flowActive || ceiling <= 0 {
		return ceiling
	}
	if a != nil && a.cfg != nil && a.cfg.PerTurnTokenCeiling > 0 {
		return ceiling // explicit owner ceiling: no grace
	}
	return saturatingAdd(ceiling, ceiling)
}

// ceilingGraceNotice is the one in-flight notice when a flow
// crosses the base ceiling inside the grace window. It carries
// the soft-budget marker, so transcript copies strip it.
func ceilingGraceNotice(used, base, grace int) string {
	return fmt.Sprintf("%s — not from the user] This turn has used ~%d tokens, past its %d base ceiling, "+
		"but a browser/computer flow is mid-flight, so the ceiling is extended once to %d to finish it. "+
		"Finish the current browser/computer flow only — no new subtasks — and wrap up as soon as it is done or clearly blocked.",
		softBudgetNoticeMarker, used, base, grace)
}

// checkTurnCeiling reports a TurnCeilingError when the turn's
// cumulative usage (main loop plus side-channel so far, folded
// saturating like finishTurn) has reached the ceiling. The
// caller decides delivery: it is only consulted when the model
// wants more work (tool calls pending), never to suppress a
// final answer already paid for.
func (a *Agent) checkTurnCeiling(usage model.Usage, messages []model.Message, flowActive bool) error {
	ceiling := a.effectiveTurnCeiling(flowActive)
	if ceiling <= 0 {
		return nil
	}
	used := a.ceilingUsedSoFar(usage)
	if used < ceiling {
		return nil
	}
	return &TurnCeilingError{
		Ceiling:  ceiling,
		Used:     used,
		Messages: append([]model.Message(nil), messages...),
	}
}

// ceilingUsedSoFar folds every leg the turn total will carry —
// main loop, side-channel, and subagent tokens (round 222: the
// subagent leg was finishTurn-only) — into one cumulative total
// for ceiling decisions, saturating like finishTurn.
func (a *Agent) ceilingUsedSoFar(usage model.Usage) int {
	addUsageSaturating(&usage, a.sideChannelUsageSoFar())
	return saturatingAdd(usage.TotalTokens, a.subagentUsageSoFar())
}

// ceilingProjectionForcesFinal is the pre-step projection (round
// 222 root cause: the ceiling was checked only AFTER a response,
// and the step-count soft budget fires at step 9, past the
// ceiling at any prompt above ~7.3k — so a simple ~14k/step turn
// died at 75,486 with pending calls discarded and no answer).
// Before a provider call, project cumulative usage plus the last
// step's reported prompt size (the next prompt is at least that
// large; tool results only grow it). When the projection reaches
// the ceiling, the caller makes this step tool-free so the model
// answers from evidence in hand — delivered even if it crosses,
// per the final-answer rule — instead of paying the same prompt
// for pending calls the ceiling would discard. A disabled
// ceiling or an unreported last prompt (0) never forces: the
// post-response check remains the backstop, exactly as before.
func (a *Agent) ceilingProjectionForcesFinal(usage model.Usage, lastPromptTokens int, flowActive bool) (force bool, used, ceiling int) {
	ceiling = a.effectiveTurnCeiling(flowActive)
	if ceiling <= 0 || lastPromptTokens <= 0 {
		return false, 0, ceiling
	}
	used = a.ceilingUsedSoFar(usage)
	return saturatingAdd(used, lastPromptTokens) >= ceiling, used, ceiling
}

// ceilingFinalNotice is the one in-flight wrap-up notice riding
// the forced-final step. It carries the soft-budget marker, so
// every transcript copy strips it exactly like the M-H7 notice.
func ceilingFinalNotice(used, ceiling, lastPromptTokens int) string {
	return fmt.Sprintf("%s — not from the user] This turn has used ~%d of its %d token ceiling, "+
		"and the next prompt alone is ~%d tokens, so no further tool calls are available this turn. "+
		"Answer now from the evidence already gathered above; if something is still unknown, say so plainly instead of guessing.",
		softBudgetNoticeMarker, used, ceiling, lastPromptTokens)
}
