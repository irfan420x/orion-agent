package core

// r596 lane A deniedcall596 (proactive audit gap, claim
// 461ef7f7). Root cause, verified in code at main 83fc98a7 +
// union595 8e97d3ca: agent_tools.go classifies exactly three
// typed ToolError kinds as never-executed decisions
// (ranAndFailed=false): "denied", "unknown_tool" and
// "invalid_args". r593 covers unknown_tool, r594 covers
// invalid_args and r592 covers non-JSON-object arguments, so
// "denied" was the only uncovered never-executed class:
// security-denylist / policy refusals (shell denylist,
// web_fetch active-tab refusal, browser click/type/scroll
// refusals) echo the varying command/URL/selector in the
// model-visible failure text ("Error executing tool %q:
// %v"). Varying the denied payload therefore evades both
// existing loop guards — the identical-call key includes the
// canonical arguments (toolbudget.go failKey) and the
// same-error signature includes the echoed payload
// (normaliseErrorSignature; payload not folded by design).
// A model retrying denied actions with a different payload
// each step burned one full prompt resend per step until
// max_steps/ceiling, executing nothing. Owner gate denial
// (p.gateDenied) is a separate prepare-phase path and never
// sets this flag, so an owner refusal is not counted here.
//
// Fix: deterministic denied-call breaker. Pure
// platform-independent core (Windows-ready: no OS calls, the
// thin wiring is the typed denied596 flag set from
// ToolError.Kind at execution — never result-text sniffing —
// and this fold at finalisation, like r593/r594).
// Consecutive denied failures across all tools/payloads trip
// the fail-loop guard at 3 — mirroring
// maxSameErrorRepeats/maxInvalidCalls592, so one parallel
// batch of sibling denied calls (one model decision) still
// leaves a correction chance. Any non-failed outcome resets
// the count: the model found a permitted path and made
// progress, so occasional denials across a productive turn
// never accumulate into a false stop. Execution/timeout/
// unknown/invalid failures are untouched (their own guards
// own them).

import (
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// maxDeniedCalls596 is the denied-call threshold: the third
// consecutive denied call stops the turn instead of
// re-sending the prompt for a fourth.
const maxDeniedCalls596 = 3

// recordDeniedCall596 folds one finished call into the
// breaker: only a typed denied failure counts; any
// non-failed outcome resets, mirroring r593/r594.
func (s *toolTurnState) recordDeniedCall596(toolName string, denied, failed, gateDenied bool, resultText string) {
	// r600: a gate denial is not success and never resets.
	if !failed && !gateDenied {
		s.deniedCalls596 = 0
		return
	}
	if !denied || gateDenied {
		return
	}
	s.deniedCalls596++
	if s.deniedCalls596 >= maxDeniedCalls596 && s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:          tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:      s.deniedCalls596,
			LastError:     boundFailText(resultText),
			DeniedCall596: true,
		}
	}
}
