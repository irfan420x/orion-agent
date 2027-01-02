package core

import (
	"crypto/sha256"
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
//
// Progress extension (Irfan 2027-01-01): the BUILT-IN default
// ceiling is a checkpoint, not a mid-work stop — a turn whose
// tool steps provide new evidence auto-extends it by one base ceiling
// per progress-earned extension (live case: stopped after 3
// files at 54,382/65,536). It still hard-stops when no progress
// was made since the last extension (varied failures earn
// nothing), repeated identical failure stops via the fail-loop
// guard (toolbudget.go), and max_steps bounds the loop. An
// explicit owner ceiling (config > 0) is never extended — its
// exact hard-stop semantics are preserved; a negative config
// still disables the ceiling entirely.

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
	return model.StripReasoningContent(stripSoftBudgetNotices(e.Messages))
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
// token bound with the r384 hard budget stop binding before it. An explicit owner ceiling (config > 0) is respected
// exactly, grace or not; a disabled ceiling stays disabled;
// non-interactive turns keep the base ceiling exactly.
func (a *Agent) effectiveTurnCeiling(flowActive bool) int {
	return a.effectiveTurnCeilingExt(flowActive, 0)
}

// ceilingIsDefault reports whether the enforced ceiling is the
// built-in default (no explicit owner value). Only the default
// is progress-extendable; explicit and disabled ceilings are not.
func (a *Agent) ceilingIsDefault() bool {
	return a == nil || a.cfg == nil || a.cfg.PerTurnTokenCeiling == 0
}

// effectiveTurnCeilingExt adds progress-earned extensions (one
// base ceiling each, default ceiling only) on top of the flow
// grace. Extensions never apply to an explicit/disabled ceiling.
func (a *Agent) effectiveTurnCeilingExt(flowActive bool, extensions int) int {
	ceiling := a.perTurnCeiling()
	if ceiling <= 0 {
		return ceiling
	}
	if a != nil && a.cfg != nil && a.cfg.PerTurnTokenCeiling > 0 {
		return ceiling // explicit owner ceiling: no grace, no extension
	}
	if flowActive {
		ceiling = saturatingAdd(ceiling, ceiling)
	}
	for i := 0; i < extensions; i++ {
		ceiling = saturatingAdd(ceiling, config.DefaultPerTurnTokenCeiling)
	}
	return ceiling
}

// ceilingProgressState is the turn-scoped progress-extension
// ledger: progressed means at least one tool call succeeded
// since the last extension (or turn start); extensions counts
// base ceilings already granted. One progress earns at most one
// extension — the next extension needs new successful work.
type ceilingProgressState struct {
	extensions int
	progressed bool
	seen       map[[32]byte]struct{}
}

// Count only new evidence from a successful, actually dispatched call.
// Keep fixed-size fingerprints for this one bounded turn. Replaying the
// same result, including an A-B-A loop, cannot renew the budget.
func (s *ceilingProgressState) observe(name, args, result string) {
	if s == nil {
		return
	}
	if s.seen == nil {
		s.seen = make(map[[32]byte]struct{})
	}
	key := sha256.Sum256([]byte(name + "\x00" + CanonicalToolArguments(args) + "\x00" + result))
	if _, seen := s.seen[key]; seen {
		return
	}
	s.seen[key] = struct{}{}
	s.progressed = true
}

// tryExtend grants one extension when the default ceiling is in
// force and progress was made since the last grant.
func (s *ceilingProgressState) tryExtend(a *Agent) bool {
	if s == nil || !s.progressed || !a.ceilingIsDefault() {
		return false
	}
	s.extensions++
	s.progressed = false
	return true
}

// ceilingExtensionNotice steers the model at an extension: the
// checkpoint was crossed while progressing, so work continues —
// finish the task, no new subtasks, wrap up when done/blocked.
func ceilingExtensionNotice(used, ceiling int) string {
	return fmt.Sprintf("%s — not from the user] This turn has used ~%d tokens, past its previous ceiling checkpoint, "+
		"but tool steps are succeeding, so the ceiling is extended to %d and work continues. "+
		"Finish the current task only — no new subtasks — and wrap up as soon as it is done or clearly blocked.",
		softBudgetNoticeMarker, used, ceiling)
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
	return a.checkTurnCeilingExt(usage, messages, flowActive, 0)
}

func (a *Agent) checkTurnCeilingExt(usage model.Usage, messages []model.Message, flowActive bool, extensions int) error {
	ceiling := a.effectiveTurnCeilingExt(flowActive, extensions)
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
		Messages: model.StripReasoningContent(messages), // F30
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

// ceilingHardStop is the pre-step hard budget stop (round 384,
// Atlas fail2: DDG click+type ran to 112,313 tokens, 171% of the
// base ceiling, budget reserve failed). Root causes it closes:
// the r222 projection reserved one prompt and then SPENT another
// prompt on a tool-free forced final that itself crossed the
// ceiling (delivered per the final-answer rule), and it projected
// from the last reported prompt only, ignoring tool results
// appended since (a browser snapshot grows the next prompt past
// the last one). Now, before a provider call, the projected cost
// is cumulative usage plus the next prompt estimate — the larger
// of the last reported prompt and the history+tool-catalogue
// estimate of the exact trimmed request, appended tool results
// included. When the projection reaches the effective ceiling
// (or usage already has), the turn stops BEFORE any further
// spend with a TurnCeilingError terminal carrying partial
// findings; no extra model call is made after crossing. A
// disabled ceiling never stops; an unreported prompt with an
// empty estimate stays inert and the post-response check remains
// the backstop. The estimate is computed on every step (round
// 483, Vega lean385 FIX-NEEDED a31a03d6): the original half-gate
// (estimate only when used+lastPrompt reached half the ceiling)
// let a huge result appended since the last prompt escape the
// projection entirely below half the ceiling — explicit small
// ceilings worst — and the next call was spent past the ceiling.
func (a *Agent) ceilingHardStop(usage model.Usage, messages []model.Message, lastPromptTokens int, flowActive bool) (stop bool, used, ceiling, nextEst int) {
	return a.ceilingHardStopExt(usage, messages, lastPromptTokens, flowActive, 0, a.toolDefinitions())
}

func (a *Agent) ceilingHardStopExt(usage model.Usage, messages []model.Message, lastPromptTokens int, flowActive bool, extensions int, defs []model.ToolDefinition) (stop bool, used, ceiling, nextEst int) {
	ceiling = a.effectiveTurnCeilingExt(flowActive, extensions)
	if ceiling <= 0 {
		return false, 0, ceiling, 0
	}
	used = a.ceilingUsedSoFar(usage)
	nextEst = lastPromptTokens
	if used >= ceiling {
		return true, used, ceiling, nextEst
	}
	trimmed := messages
	if t, _ := trimHistoryToBudget(messages, a.maxHistoryTokens()); t != nil {
		trimmed = t
	}
	if est := estimateTurnPlan(evictOldScreenshotImages(trimmed), defs, 0, 0).EstPromptTokens; est > nextEst {
		nextEst = est
	}
	if nextEst <= 0 {
		return false, used, ceiling, nextEst
	}
	return saturatingAdd(used, nextEst) >= ceiling, used, ceiling, nextEst
}
