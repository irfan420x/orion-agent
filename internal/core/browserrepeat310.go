package core

// Round 310 lane B browser-first: same-action + same-verdict
// repetition stop (Lyra 9c5e58cf: observe -> actionability -> act
// once -> verdict -> fail fast; repetition stop).
//
// Census (muse-notes r310 laneB repeatverdict rootcause, main
// c8da46df): a browser/input action that executes and returns
// success-shaped text with a non-progress verdict (verified=no /
// verified=unknown / did-not-move / terminal state: unknown —
// landing301, readback309, scroll303) was recorded as a SUCCESS:
// it cleared the identical-failure count, browser/input are not
// dedupable (side effects), and r290 covers screenshot/ground only.
// The identical click/type/scroll could therefore repeat forever,
// re-executing the side effect (toggle flips back, type reverts,
// no-move scroll re-dispatches) and burning a prompt resend per
// step, despite every verdict text saying do-not-repeat. Nothing
// enforced it in code.
//
// Guard: two identical browser/input calls (folded name + canonical
// arguments) returning the SAME non-progress verdict signature arm
// refusal — one transient retry is allowed, a second identical
// verdict is evidence the repeat is not progress. The next identical
// call is refused in the decision phase, before the gate (no repeat
// approval card) and execution (no repeated side effect): first a
// steering stub (not a failure), a further identical request trips
// FailLoopError{RepeatVerdict} and ends the turn, mirroring r290/r305.
// Any other successful tool resets the state (observe->act flows:
// snapshot/screenshot then retry is legitimate), as does a progress
// verdict (verified=yes, moved scroll) or changed verdict evidence
// (different held length / scrollY = different signature). Failures
// stay with the fail-loop/same-error guards and clear the arm.
// browser/input are serial-barrier tools (not parallelSafeTools), so
// outcomes record before the next identical call is decided.
//
// Security (go-security-audit): verdict text is tool/page output —
// only its hash and a 512-byte bounded excerpt are retained, the
// stub echoes only the bounded folded tool name, and no new input
// sink, exec, or network path is added.

import (
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// maxSameVerdictRepeats arms refusal: this many identical actions
// returning the identical non-progress verdict.
const maxSameVerdictRepeats = 2

// repeatVerdictState is the per-turn same-action/same-verdict state,
// embedded in toolTurnState and only touched from the run loop's
// sequential phases.
type repeatVerdictState struct {
	key     string // failKey of the armed call; "" = disarmed
	sig     string // hash of the non-progress verdict text
	count   int    // identical action+verdict successes in a row
	last    string // bounded verdict excerpt for the stop report
	refused bool   // steering stub already given
}

// verdictActionTool reports whether name is a desktop/browser action
// tool whose repeated side effect a non-progress verdict must stop.
func verdictActionTool(name string) bool {
	switch permissions.NormalizeToolName(name) {
	case "browser", "input":
		return true
	}
	return false
}

// nonProgressVerdict reports whether a successful action result
// carries a verdict that the effect did not verifiably land. The
// markers are the exact verdict spellings the tools emit
// (landing301/navtimeout299 in main; readback309/scroll303 pending
// on staging). A result with verified=yes and no marker is progress.
func nonProgressVerdict(resultText string) bool {
	lower := strings.ToLower(resultText)
	for _, marker := range []string{
		"verified=no",
		"verified=unknown",
		"did not move",
		"did-not-move",
		"terminal state: unknown",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// recordRepeatVerdictSuccess folds one successful call into the
// guard, from recordOutcome's success branch. Any other tool's
// success is intervening progress/observation and resets; a
// progress verdict or changed verdict evidence re-arms from one.
func (s *toolTurnState) recordRepeatVerdictSuccess(toolName, arguments, resultText string) {
	if !verdictActionTool(toolName) || !nonProgressVerdict(resultText) {
		s.rv = repeatVerdictState{}
		return
	}
	key := failKey(toolName, arguments)
	sig := evidenceSignature(resultText)
	if s.rv.key == key && s.rv.sig == sig {
		s.rv.count++
		s.rv.last = boundFailText(resultText)
		return
	}
	s.rv = repeatVerdictState{key: key, sig: sig, count: 1, last: boundFailText(resultText)}
}

// checkRepeatVerdict decides one call in the decision phase, before
// the gate and execution. stub=true answers with
// repeatVerdictStubResult without executing; a non-nil error is the
// tripped guard. Only the armed identical call is decided here.
func (s *toolTurnState) checkRepeatVerdict(toolName, arguments string) (stub bool, loopErr *FailLoopError) {
	if !verdictActionTool(toolName) || s.rv.count < maxSameVerdictRepeats ||
		s.rv.key != failKey(toolName, arguments) {
		return false, nil
	}
	if !s.rv.refused {
		s.rv.refused = true
		return true, nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:          tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:      s.rv.count,
			LastError:     s.rv.last,
			RepeatVerdict: true,
		}
	}
	return false, s.tripped
}

// repeatVerdictStubResult steers tool choice, like the r290 stub:
// observe first, change the action, or report — repeating the
// identical action after the identical non-progress verdict is not
// progress and its side effect must not run again.
func repeatVerdictStubResult(toolName string) string {
	return fmt.Sprintf("[same-verdict action loop: %s was not executed — this identical action already returned the same non-progress verdict (verified=no/unknown, did-not-move or terminal-unknown) twice this turn with no intervening observation or progress, so repeating it unchanged only re-runs its side effect. Snapshot/screenshot to see the current state, change the selector/arguments/approach, or report the verdict to the owner. A further identical request stops the turn.]",
		tools.BoundEchoedName(permissions.NormalizeToolName(toolName)))
}
