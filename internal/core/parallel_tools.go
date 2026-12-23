package core

// M-H3 parallel tool calls. One model step may request several
// tool calls; independent calls now execute in that step instead
// of serialising through re-planning round-trips (the largest
// measured step-count loss: every extra step re-sends the whole
// prompt). The scheduler is deliberately conservative — beyond a
// plain Promise.all:
//
//   - Only an explicit allowlist of read/compute/network-read
//     tools (parallelSafeTools) may overlap. Every other call —
//     mutating, stateful (skill activation, tool_search reveal,
//     plan mode), interactive (ask_user_question), desktop
//     sequence (screenshot/ground/input), spending, MCP (unknown
//     side effects), unknown names — is a serial barrier: it runs
//     alone, in call order, and no sibling crosses it. A batch
//     like [file_write A, file_read A] therefore keeps its order.
//   - Consecutive parallel-safe calls form a wave. Within a wave
//     the decision phase (argument parse, permission gate, hooks,
//     journal lookup, skill/plan restrictions, fetch budget) runs
//     sequentially in call order, so approval cards arrive one at
//     a time, an "always allow" tapped on the first card covers
//     later siblings, journal occurrence indices are deterministic
//     in call order, and no gated call ever executes without its
//     own approval. Only execution overlaps, bounded by
//     maxParallelToolCalls.
//   - Results are appended to history (and recorded, and reported
//     as finished events) in call order regardless of completion
//     order, so tool-result linkage, MEDIA/image order and the
//     terminal card stay deterministic. One call's failure is its
//     own error result; siblings keep theirs.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

const (
	// maxParallelToolCalls bounds how many tool executions overlap
	// inside one wave. Four covers the measured shapes (search +
	// fetches, multi-file reads) without stampeding the network,
	// the disk, or a free provider's rate limits.
	maxParallelToolCalls = 4
	// maxToolCallsPerStep caps how many calls one model step may
	// execute. Excess calls are deferred (the reminder path in
	// run) instead of executed: a runaway batch cannot blow the
	// context with unbounded results in one step, and the model
	// re-plans the rest with results in context.
	maxToolCallsPerStep = 8
)

// parallelSafeTools are the tools whose executions may overlap:
// read-only or compute-only, with no shared mutable state beyond
// mutex-guarded stores (the fetch store, planning store and
// subagent manager all lock internally; the rest are stateless).
// The list is explicit and fail-closed like the gate's
// classification: a tool not listed here is a serial barrier,
// never assumed safe to overlap. web_search/web_fetch are gated
// (ClassNetwork) but read-only; their approvals are still decided
// per call in the sequential decision phase.
var parallelSafeTools = map[string]bool{
	"calculator":      true,
	"cron_list":       true,
	"datetime":        true,
	"file_list":       true,
	"file_read":       true,
	"glob":            true,
	"grep":            true,
	"process_list":    true,
	"subagent_list":   true,
	"subagent_result": true,
	"task_get":        true,
	"task_list":       true,
	"web_fetch":       true,
	"web_search":      true,
	// Location tools are read-only; the shared cache/limiters
	// lock internally and the limiter spaces provider calls
	// even when sibling calls overlap.
	"place_search":    true,
	"place_nearby":    true,
	"geocode":         true,
	"reverse_geocode": true,
	"route":           true,
}

// parallelSafeTool reports whether name (folded) may overlap with
// sibling calls in the same wave.
func parallelSafeTool(name string) bool {
	return parallelSafeTools[permissions.NormalizeToolName(name)]
}

// toolBatchStats accumulates the per-turn counters a batch
// contributes (see TurnStats): calls attempted, gate denials, and
// tool errors (a gate denial is not a tool error).
type toolBatchStats struct {
	calls      int
	gateDenied int
	toolErrors int
	// Turn-log instrumentation: model-visible result text bytes
	// appended by this batch (sum + largest single), and how
	// many success results the registry cap truncated.
	resultBytes    int
	resultMaxBytes int
	capHits        int
	// navDedupOnly reports every call in the batch was an r400
	// repeat-plain-navigate dedup stub: nothing executed, so
	// the batch is not charged as a simple-browser step and
	// one recovery continuation may be re-granted (agent.go).
	navDedupOnly bool
}

// noteResult folds one appended tool result into the batch's
// instrumentation counters.
func (s *toolBatchStats) noteResult(text string, capHit bool) {
	s.resultBytes += len(text)
	if len(text) > s.resultMaxBytes {
		s.resultMaxBytes = len(text)
	}
	if capHit {
		s.capHits++
	}
}

// executeToolBatch executes one step's tool calls (already capped
// to maxToolCallsPerStep by the caller) in waves and appends each
// result via appendResult in call order. fetchCount/searchedUsable
// carry the per-turn web_fetch budget across steps. A cancelled
// context stops execution between waves (and before a wave's
// executions start); calls that never ran still get a cancellation
// result appended, so the assistant message's calls always have
// matching results in history, and the cancellation error is
// returned for the caller to finish the turn with.
func (a *Agent) executeToolBatch(ctx context.Context, step int, toolCalls []model.ToolCall, usage model.Usage, fetchCount *int, searchedUsable *bool, state *toolTurnState, stats *toolBatchStats, appendResult func(model.Message)) error {
	state.beginStep()
	appended := 0
	cancelRemaining := func(err error) error {
		for _, tc := range toolCalls[appended:] {
			content := fmt.Sprintf("Error: tool call %q was not executed: the turn was cancelled", tools.BoundEchoedName(permissions.NormalizeToolName(tc.Name)))
			content, _ = state.admit(permissions.NormalizeToolName(tc.Name), content)
			stats.noteResult(content, false)
			appendResult(model.Message{
				Role:       "tool",
				Content:    content,
				ToolCallID: tc.ID,
			})
			stats.calls++
			// Cancelled calls count as tool errors, consistent
			// with the in-wave cancellation slots (failed=true):
			// the same cancellation must not count differently
			// depending on which wave boundary it hit.
			stats.toolErrors++
			a.noteToolCallExecuted(permissions.NormalizeToolName(tc.Name))
		}
		return fmt.Errorf("core: run cancelled during tool calls at step %d: %w", step, err)
	}

	// refuseRemaining appends a fail-loop refusal result for
	// every not-yet-appended call and returns the typed error.
	// Once the guard trips, no sibling in a later wave executes
	// (P2-3): the turn is stopping, and running more of the
	// batch would only add side effects after the stop decision.
	// Linkage stays complete, exactly like cancelRemaining.
	refuseRemaining := func() error {
		for _, tc := range toolCalls[appended:] {
			content := fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by %s. Do not retry unchanged; report the failure to the owner or change the approach.",
				tools.BoundEchoedName(permissions.NormalizeToolName(tc.Name)), trippedGuardReason(state.tripped))
			content, _ = state.admit(permissions.NormalizeToolName(tc.Name), content)
			stats.noteResult(content, false)
			appendResult(model.Message{
				Role:       "tool",
				Content:    content,
				ToolCallID: tc.ID,
			})
			stats.calls++
			stats.toolErrors++
			a.noteToolCallExecuted(permissions.NormalizeToolName(tc.Name))
		}
		return state.tripped
	}

	for start := 0; start < len(toolCalls); {
		if err := ctx.Err(); err != nil {
			return cancelRemaining(err)
		}
		if state.tripped != nil {
			return refuseRemaining()
		}
		// Wave: a run of consecutive parallel-safe calls, or one
		// serial-barrier call alone. Identical calls (same folded
		// name + canonical arguments) are capped per wave at the
		// fail-loop guard's remaining allowance (P2-2): outcomes
		// are only recorded at finalisation, so without the cap
		// eight identical failing calls in one wave would all
		// execute before the guard could refuse any of them.
		// Capping splits them into successive waves — failures
		// recorded between waves arm/trip the guard exactly as
		// serial steps would, while identical successes (which
		// reset the count) proceed wave after wave unrefused.
		end := start + 1
		if parallelSafeTool(toolCalls[start].Name) {
			inWave := map[string]int{
				waveKey1246(toolCalls[start].Name, toolCalls[start].Arguments): 1,
			}
			for end < len(toolCalls) && parallelSafeTool(toolCalls[end].Name) {
				key := waveKey1246(toolCalls[end].Name, toolCalls[end].Arguments)
				if inWave[key] >= state.identicalAllowance(toolCalls[end].Name, toolCalls[end].Arguments) {
					break
				}
				// Round 221/r1182: identical dedupable or
				// repeat-guard-eligible calls cap at one
				// per wave, so a sibling repeat is decided after
				// the first outcome is recorded and gets the stub
				// instead of executing concurrently.
				if (dedupableTool(toolCalls[end].Name) || repeatSuccessEligible1182(toolCalls[end].Name)) && inWave[key] >= 1 {
					break
				}
				inWave[key]++
				end++
			}
		}
		wave := toolCalls[start:end]
		if err := a.executeToolWave(ctx, step, wave, usage, fetchCount, searchedUsable, state, stats, appendResult); err != nil {
			appended = end
			return cancelRemaining(err)
		}
		appended = end
		start = end
	}
	// P2: a refused identical repeat ends the turn once every
	// result is appended (linkage complete), with the typed
	// fail-loop error — never another provider step re-sending
	// the prompt to retry the same failing call.
	if state.tripped != nil {
		return state.tripped
	}
	return nil
}

// executeToolWave runs one wave: decision phase sequential in call
// order, execution concurrent (bounded), finalisation sequential
// in call order. It returns a non-nil error only for context
// cancellation detected before execution started (results for the
// wave are still appended first); tool failures are results, not
// errors.
func (a *Agent) executeToolWave(ctx context.Context, step int, wave []model.ToolCall, usage model.Usage, fetchCount *int, searchedUsable *bool, state *toolTurnState, stats *toolBatchStats, appendResult func(model.Message)) error {
	prepared := make([]*preparedToolCall, len(wave))
	started := make([]time.Time, len(wave))

	// Decision phase, in call order. Started events fire first for
	// the whole wave (as they did per call before M-H3: the card
	// shows the call while its approval is awaited).
	for i, tc := range wave {
		started[i] = time.Now()
		a.emit(ProgressEvent{Kind: EventToolCallStarted, Step: step, ToolName: tc.Name, Arguments: tc.Arguments, Usage: usage})
	}
	// A web_search anywhere in this wave tightens sibling fetches
	// to the follow-up cap (see the fetch-budget block below).
	waveHasSearch := false
	for _, tc := range wave {
		if permissions.NormalizeToolName(tc.Name) == "web_search" {
			waveHasSearch = true
			break
		}
	}
	for i, tc := range wave {
		// Cancel during the decision phase: no further sibling is
		// decided, so no further approval card is sent after the
		// turn was cancelled. Undecided siblings get cancellation
		// results (linkage stays complete); siblings already
		// decided are converted by the post-decision cancel check
		// below, and nothing in the wave executes.
		if ctx.Err() != nil {
			for j := i; j < len(wave); j++ {
				prepared[j] = &preparedToolCall{
					tc: wave[j], eventName: wave[j].Name,
					result: tools.TextOnly(fmt.Sprintf("Error: tool call %q was not executed: the turn was cancelled", tools.BoundEchoedName(permissions.NormalizeToolName(wave[j].Name)))),
					failed: true,
					done:   true,
				}
			}
			break
		}
		foldedName := permissions.NormalizeToolName(tc.Name)
		// Guard already tripped earlier in this wave's decision
		// phase: siblings after the refused repeat are refused
		// too, without gate or execution (P2-3). Calls decided
		// before the trip keep their normal execution.
		if state.tripped != nil {
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by %s. Do not retry unchanged; report the failure to the owner or change the approach.", tools.BoundEchoedName(foldedName), trippedGuardReason(state.tripped))),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		}
		// r663 weather663: an armed weather turn executes
		// exactly one evidence call (rewritten in agent.go);
		// every other call is stubbed before the gate, so a
		// repeat search/fetch or detour cannot execute or
		// re-prompt. Deduped bookkeeping, not a failure.
		if state.wx663.armed && tc.ID != state.wx663.callID {
			a.logf("step %d: weather663 stubbed extra call of tool %q (single evidence call only)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:  tools.TextOnly("Weather turn: single evidence call only; this extra call was not executed. The system answers deterministically from the evidence already gathered."),
				done:    true,
				deduped: true,
			}
			continue
		}
		// Fail-loop guard (P2): an identical call that already
		// failed maxIdenticalFailures times this turn is refused
		// here, in the decision phase — before the fetch budget,
		// the gate (no repeat approval card) and execution (no
		// repeated side effects). The refusal is a typed tool
		// error result; the batch returns the FailLoopError
		// after appending, stopping the turn honestly.
		if loopErr := state.checkRepeat(tc.Name, tc.Arguments); loopErr != nil {
			a.logf("step %d: fail-loop guard refused identical repeat of tool %q after %d identical failures", step, tools.BoundEchoedName(foldedName), loopErr.Attempts)
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: it already failed %d times this turn with identical arguments. Do not retry it unchanged; report the failure to the owner or change the approach.", tools.BoundEchoedName(foldedName), loopErr.Attempts)),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		}
		// Identical-success dedup (round 221): a read-only bulk
		// call that already succeeded with identical arguments
		// this turn is answered with a short stub pointing at
		// the result above — no re-execution, no second full
		// copy for every later step to re-send, and guidance to
		// act on the result instead of wandering. Not a failure;
		// decided before the fetch budget and the gate, so a
		// repeat fetch spends no budget and re-prompts nobody.
		if state.checkDedup(tc.Name, tc.Arguments) {
			a.logf("step %d: deduped identical repeat of tool %q (already succeeded this turn)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:  tools.TextOnly(dedupStubResult(tc.Name)),
				done:    true,
				deduped: true,
			}
			continue
		}
		// Repeat-success guard (r1182): an eligible tool that
		// already succeeded identically twice this task
		// (same canonical arguments, unchanged result) is
		// stub-steered here, before the gate and execution —
		// no repeat approval card, no repeated side effect,
		// no full prompt resend per loop step. First refusal
		// is a steering stub, not a failure (deduped
		// bookkeeping); a further unchanged request trips
		// the typed loop error and ends the turn.
		if stub, loopErr := state.checkRepeatSuccess1182(tc.Name, tc.Arguments); loopErr != nil {
			a.logf("step %d: repeat-success guard stopped the turn: tool %q requested again after identical-success stub (%d identical successes)", step, tools.BoundEchoedName(foldedName), loopErr.Attempts)
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by the repeat-success guard (identical arguments succeeded %d times with an unchanged result and were requested again after a no-repeat warning). Use the result already gathered or report to the owner.", tools.BoundEchoedName(foldedName), loopErr.Attempts)),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		} else if stub {
			a.logf("step %d: repeat-success guard refused identical repeat of tool %q (unchanged result, task-scoped count)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:  tools.TextOnly(repeatSuccessStubResult1182(tc.Name)),
				done:    true,
				deduped: true,
			}
			continue
		}
		// Desktop fail-fast guard (round 305): launch and browser
		// both failed this turn — screenshot/ground retries cannot
		// open the page and only burn steps. Refused here, before
		// the gate and execution; first refusal is a steering stub
		// with both reasons verbatim (deduped bookkeeping), a
		// further observation request trips and ends the turn.
		if stub, loopErr := state.checkDesktopFailFast(tc.Name); loopErr != nil {
			a.logf("step %d: desktop fail-fast guard stopped the turn: tool %q requested again after launch+browser both failed", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by the desktop fail-fast guard (launch and browser both failed this turn). Whether the page opened is unknown; report the failure to the owner with the exact reasons already above.", tools.BoundEchoedName(foldedName))),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		} else if stub {
			a.logf("step %d: desktop fail-fast guard refused observation tool %q after launch+browser both failed", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:  tools.TextOnly(state.desktopFailFastStubResult(tc.Name)),
				done:    true,
				deduped: true,
			}
			continue
		}
		// Observation-loop guard (round 290): repeated screenshot/
		// ground captures with unchanged evidence and no intervening
		// action are refused here, before the gate (no repeat
		// approval card) and execution (no capture charge, no image
		// tokens). First refusal is a steering stub, not a failure
		// (deduped bookkeeping); a further observation request with
		// still no progress trips the typed loop error and ends the
		// turn after appending, like the fail-loop guard.
		if stub, loopErr := state.checkObservationLoop(tc.Name, tc.Arguments); loopErr != nil {
			a.logf("step %d: observation-loop guard stopped the turn: tool %q requested again after no-progress warning (%d consecutive observations)", step, tools.BoundEchoedName(foldedName), loopErr.Attempts)
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by the observation-loop guard (%d consecutive screenshot/ground captures returned unchanged evidence with no intervening action). Act on the evidence already gathered or report to the owner.", tools.BoundEchoedName(foldedName), loopErr.Attempts)),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		} else if stub {
			a.logf("step %d: observation-loop guard refused no-progress repeat of tool %q (unchanged evidence, no intervening action)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:  tools.TextOnly(observationLoopStubResult(tc.Name)),
				done:    true,
				deduped: true,
			}
			continue
		}
		// Same-verdict action-loop guard (round 310): the identical
		// browser/input action already returned the identical
		// non-progress verdict twice with no intervening progress.
		// Refused here, before the gate (no repeat approval card)
		// and execution (no repeated side effect). First refusal is
		// a steering stub, not a failure (deduped bookkeeping); a
		// further identical request trips the typed loop error.
		if stub, loopErr := state.checkRepeatVerdict(tc.Name, tc.Arguments); loopErr != nil {
			a.logf("step %d: same-verdict action-loop guard stopped the turn: tool %q requested again after identical non-progress verdicts", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by the same-verdict action-loop guard (identical action returned the identical non-progress verdict twice and was requested again unchanged). Snapshot to see the current state or report the verdict to the owner.", tools.BoundEchoedName(foldedName))),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		} else if stub {
			a.logf("step %d: same-verdict action-loop guard refused identical repeat of tool %q (same non-progress verdict, no intervening progress)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:  tools.TextOnly(repeatVerdictStubResult(tc.Name)),
				done:    true,
				deduped: true,
			}
			continue
		}
		// Screenshot-force (r549): on a screenshot-intent turn,
		// shell/code own-capture attempts are refused before the
		// gate (no bypass of the screenshot approval/sensitive
		// union, no ceiling burn — Atlas 0dbd62b9), repeat trips;
		// the first non-capture detour before a capture executed
		// is refused once with an executing escape hatch (r404
		// pattern, deduped bookkeeping).
		if stub, loopErr := state.checkShotForce549(tc.Name, tc.Arguments); loopErr != nil {
			a.logf("step %d: screenshot-force guard stopped the turn: own-capture via tool %q requested again after own-capture block", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by the screenshot own-capture guard (shell/code screen capture requested again after the block on a screenshot task). Use the screenshot tool, or read the screenshot image already delivered and answer from it.", tools.BoundEchoedName(foldedName))),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		} else if stub {
			a.logf("step %d: screenshot-force guard refused tool %q on screenshot task (capture-first / own-capture block)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:  tools.TextOnly(shotForceStubResult549(isCaptureAttempt549(tc.Name, tc.Arguments))),
				done:    true,
				deduped: true,
			}
			continue
		}
		// Chain-force (r404): first plain navigate on a
		// type/click-intent turn is refused before execution,
		// once — the chain is the default, not steer (Atlas
		// 4c9d442d). Stub-only bookkeeping like r400: no
		// simple-step charge, one recovery continuation.
		if state.checkChainForce404(tc.Name, tc.Arguments) {
			a.logf("step %d: chain-force refused first plain navigate of tool %q (type/click task must chain in ONE call)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:       tools.TextOnly(chainForceStubResult404()),
				done:         true,
				deduped:      true,
				navDedupStub: true,
			}
			continue
		}
		// Repeat-plain-navigate dedup (r400): the identical plain
		// navigate already succeeded and the page is open.
		// Refused here, before the gate (no repeat approval card)
		// and execution (no re-navigation). First refusal is a
		// steering stub demanding the one-call chain (deduped
		// bookkeeping, no simple-step charge); a further identical
		// request trips the typed loop error.
		if stub, loopErr := state.checkNavDedup400b(tc.Name, tc.Arguments); loopErr != nil {
			a.logf("step %d: repeat-navigate dedup guard stopped the turn: tool %q requested again after dedup stub", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:      tools.TextOnly(fmt.Sprintf("Error: tool %q was not executed: the turn was stopped by the repeat-navigate dedup guard (identical plain navigate to the already-open page requested again after a dedup warning). Act on the open page or report to the owner.", tools.BoundEchoedName(foldedName))),
				failed:      true,
				done:        true,
				loopRefused: true,
			}
			continue
		} else if stub {
			a.logf("step %d: repeat-navigate dedup guard refused identical plain navigate of tool %q (page already open)", step, tools.BoundEchoedName(foldedName))
			prepared[i] = &preparedToolCall{
				tc: tc, eventName: tc.Name,
				result:       tools.TextOnly(navDedupStubResult400b()),
				done:         true,
				deduped:      true,
				navDedupStub: true,
			}
			continue
		}
		// Fetch budget (P2-9): decided in call order, before the
		// gate — a fetch over budget never prompts and never
		// executes; the model gets the graceful budget result.
		// The attempt still counts as a tool call, exactly like
		// an executed one. searchedUsable only updates after the
		// wave, so a wave containing a web_search must decide its
		// sibling fetches under the follow-up cap directly —
		// otherwise batching [web_search, web_fetch×6] would
		// bypass the cap serial execution enforces (search step,
		// then at most 2 fetches). Reserving against the tighter
		// limit preserves serial semantics; if the search is
		// denied or returns nothing usable the wave may refuse a
		// fetch serial execution would have allowed, which is
		// the safe direction for a cost cap.
		if foldedName == "web_fetch" && !isPagingFetch(tc.Arguments) {
			afterSearch := *searchedUsable || waveHasSearch
			limit := maxDirectFetchesPerTurn
			if afterSearch {
				limit = maxFollowUpFetchesPerTurn
			}
			if *fetchCount >= limit {
				a.logf("step %d: web_fetch budget reached (%d fetches this turn, searchedUsable=%v, waveHasSearch=%v); returning budget result without fetching", step, *fetchCount, *searchedUsable, waveHasSearch)
				// Not failed: the fetch-budget refusal is a
				// graceful cost cap, deliberately not an error
				// result. Whether it should mark the turn
				// degraded is a pending semantics decision
				// (no degraded mechanism exists yet); until
				// then it counts neither as tool error nor
				// gate denial, exactly as before. It IS
				// loopCounted, though: repeating the identical
				// over-budget fetch unchanged is a fail loop,
				// so the refusal arms the P2 guard (and never
				// resets an armed count the way a recorded
				// success would) without touching outcome
				// counting.
				prepared[i] = &preparedToolCall{
					tc: tc, eventName: tc.Name,
					result:      tools.TextOnly(fetchBudgetResult(*fetchCount, afterSearch)),
					done:        true,
					loopCounted: true,
				}
				continue
			}
			*fetchCount++
		}
		// The decision phase gets its own timeout from the parent
		// ctx: approval waits (gate window 90s) must not starve
		// execution, which gets a fresh timeout below.
		decideCtx, decideCancel := context.WithTimeout(ctx, a.timeout())
		prepared[i] = a.prepareToolCall(decideCtx, tc)
		decideCancel()
	}

	// Cancellation between decision and execution: approved calls
	// do not run. Their slots get a cancellation result so history
	// linkage stays complete, and the wave reports the cancel.
	var cancelErr error
	if err := ctx.Err(); err != nil {
		cancelErr = err
		for _, p := range prepared {
			if !p.done {
				p.result = tools.TextOnly(fmt.Sprintf("Error: tool call %q was not executed: the turn was cancelled", tools.BoundEchoedName(p.tc.Name)))
				p.failed = true
				p.done = true
			}
		}
	} else {
		// Execution phase: bounded concurrency. Each goroutine
		// writes only its own prepared slot; shared state touched
		// here (registry, journal, logger, mutex-guarded tool
		// stores) is safe for concurrent use, and serial-barrier
		// tools never enter a multi-call wave.
		sem := make(chan struct{}, maxParallelToolCalls)
		var wg sync.WaitGroup
		for _, p := range prepared {
			if p.done {
				continue
			}
			wg.Add(1)
			go func(p *preparedToolCall) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				// A panicking execution must not crash the
				// daemon from a worker goroutine: the registry
				// already recovers tool panics, this covers the
				// dispatch/journal code around it.
				defer func() {
					if rec := recover(); rec != nil {
						a.logf("tool %q: execution panicked: %v", tools.BoundEchoedName(p.tc.Name), rec)
						p.result = tools.TextOnly(fmt.Sprintf("Error executing tool %q: tool panicked: %v", tools.BoundEchoedName(p.tc.Name), rec))
						p.failed = true
						p.executed = true
						p.done = true
					}
				}()
				execCtx, execCancel := context.WithTimeout(ctx, a.timeout())
				a.executePreparedToolCall(execCtx, p)
				execCancel()
			}(p)
		}
		wg.Wait()
	}

	// Finalisation, in call order: post-tool hooks, counters,
	// finished events, history append. Deterministic regardless of
	// completion order.
	for i, p := range prepared {
		foldedName := permissions.NormalizeToolName(p.tc.Name)
		if p.executed {
			a.postToolHooks(permissions.TransferEgressIdentity(p.approvedCtx, ctx), p.tc.Name, p.args, p.result.Text)
		}
		if foldedName == "web_search" && searchResultUsable(p.result.Text) {
			*searchedUsable = true
		}
		stats.calls++
		if p.gateDenied {
			stats.gateDenied++
		}
		a.noteToolCallExecuted(foldedName)
		// Typed failure counting (outcome-honesty slice 2):
		// p.failed is set by prepare refusals, execution errors
		// and in-band Failed results; p.gateDenied by the gate.
		// Result text is never sniffed — success content can
		// start with "Error" and a failed subagent child's
		// payload does not. A gate denial is counted in
		// gateDenied only, never as a tool error (M-G1).
		var toolErr error
		if p.failed || p.gateDenied {
			toolErr = errors.New(p.result.Text)
			if p.failed && !p.gateDenied {
				stats.toolErrors++
			}
		}
		a.emit(ProgressEvent{Kind: EventToolCallFinished, Step: step, ToolName: p.eventName, Arguments: p.tc.Arguments, Duration: time.Since(started[i]), Err: toolErr, Usage: usage})
		// P2 guard bookkeeping on the typed outcome (never
		// result text); a loop refusal itself is not a new
		// failure of the call. loopCounted (the fetch-budget
		// refusal) counts toward the guard only — toolErrors
		// above stays driven by failed/gateDenied alone.
		if !p.loopRefused && !p.deduped {
			state.recordOutcome(p.tc.Name, p.tc.Arguments, p.failed || p.gateDenied || p.loopCounted, p.failed || p.gateDenied, p.result.Text)
			// r593: fold unknown-tool outcome (typed flag,
			// never text-sniffed) into the unknown-call breaker.
			state.recordUnknownCall593(p.tc.Name, p.unknownTool593, p.failed, p.gateDenied, p.result.Text)
			// r594: fold schema-invalid outcome (typed flag,
			// never text-sniffed) into the invalid-args breaker.
			state.recordInvalidArgs594(p.tc.Name, p.invalidArgs594, p.failed, p.gateDenied, p.result.Text)
			// r596: fold denied outcome (typed flag, never
			// text-sniffed) into the denied-call breaker.
			state.recordDeniedCall596(p.tc.Name, p.denied596, p.failed, p.gateDenied, p.result.Text)
			// r416: fold type/click leg outcome (success or gate
			// denial = legs done/terminal) for synth completion
			// and the reserve chain exemption.
			state.recordChainOutcome416(p.tc.Name, p.tc.Arguments, p.failed, p.gateDenied)
			// r623 mediafinal623: fold the media chain verdict into
			// the deterministic final agent.go delivers before any
			// further provider call (no repeat navigate/final 400).
			state.recordMediaOutcome623(p.tc.Name, p.tc.Arguments, p.failed, p.gateDenied, p.result.Text)
			// r663 weather663: fold the single evidence verdict
			// into the deterministic Bengali final agent.go
			// delivers before any further provider call.
			if !p.deduped {
				state.recordWeatherOutcome663(p.tc.Name, p.failed, p.gateDenied, p.result.Text)
			}
			// r549: fold capture outcome (executed ends forcing;
			// gate denial ends forcing, own-capture block stays).
			state.recordShotOutcome549(p.tc.Name, p.failed, p.gateDenied)
		}
		// P1 aggregate budget at the append seam: the text
		// admitted here is what every later step re-sends.
		// Over-budget text is persisted and previewed; the
		// typed Truncated flag carries the cut (cap_hits).
		if admitted, budgetTruncated := state.admit(foldedName, p.result.Text); budgetTruncated {
			p.result.Text = admitted
			p.result.Truncated = true
		}
		stats.noteResult(p.result.Text, p.result.Truncated)
		appendResult(model.Message{Role: "tool", Content: p.result.Text, ToolCallID: p.tc.ID, Images: p.result.Images})
	}
	// r400: a batch of nothing but repeat-navigate dedup stubs
	// executed nothing — agent.go must not charge it as a
	// simple-browser step. Across waves every wave must qualify.
	navDedupOnly := len(prepared) > 0
	for _, p := range prepared {
		if !p.navDedupStub {
			navDedupOnly = false
			break
		}
	}
	if stats.calls == len(prepared) {
		stats.navDedupOnly = navDedupOnly
	} else {
		stats.navDedupOnly = stats.navDedupOnly && navDedupOnly
	}
	return cancelErr
}
