package core

// r594 lane A invalidargs594 (proactive audit gap, claim
// 36b3646b). Root cause, verified in code at main 83fc98a7:
// a call whose arguments are a valid JSON object but fail
// tool schema/argument validation returns typed ToolError
// kind "invalid_args" and never executes (agent_tools.go
// classifies invalid_args exactly so). The model-visible
// failure text echoes the varying offending value (unknown
// status %q, path %q, counts/limits with digits). Varying
// the bad value therefore evades both existing loop
// guards — the identical-call key includes the canonical
// arguments (toolbudget.go failKey) and the same-error
// signature includes the echoed value
// (normaliseErrorSignature; payload/digits not folded by
// design). r592 covers only non-JSON-object arguments and
// r593 only unknown tool names, so a model emitting
// schema-invalid arguments with a different bad value each
// step burned one full prompt resend per step until
// max_steps/ceiling, executing nothing.
//
// Fix: deterministic invalid-args breaker. Pure
// platform-independent core (Windows-ready: no OS calls,
// the thin wiring is the typed invalidArgs594 flag set
// from ToolError.Kind at execution — never result-text
// sniffing — and this fold at finalisation, like r593).
// The flag excludes non-JSON-object arguments, so r592
// keeps sole ownership of that class and no call is
// double-counted. Consecutive never-executed
// schema-invalid failures across all tools/values trip
// the fail-loop guard at 3 — mirroring
// maxSameErrorRepeats/maxInvalidCalls592, so one parallel
// batch of sibling invalid calls (one model decision)
// still leaves a correction chance. Any non-failed
// outcome resets the count: the model corrected itself
// and made progress, so occasional invalid calls across a
// productive turn never accumulate into a false stop.
// Execution/timeout/denied failures are untouched (the
// identical-call/same-error guards own them), and browser
// shape-invalid calls keep the stricter r432 trip at 2.

import (
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// maxInvalidArgs594 is the invalid-args threshold: the
// third consecutive schema-invalid call stops the turn
// instead of re-sending the prompt for a fourth.
const maxInvalidArgs594 = 3

// recordInvalidArgs594 folds one finished call into the
// breaker: only a never-executed schema-invalid failure
// counts; any non-failed outcome resets, mirroring r593.
func (s *toolTurnState) recordInvalidArgs594(toolName string, invalidArgs, failed, gateDenied bool, resultText string) {
	// r600: a gate denial is not success and never resets.
	if !failed && !gateDenied {
		s.invalidArgs594 = 0
		return
	}
	if !invalidArgs || gateDenied {
		return
	}
	s.invalidArgs594++
	if s.invalidArgs594 >= maxInvalidArgs594 && s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:           tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:       s.invalidArgs594,
			LastError:      boundFailText(resultText),
			InvalidArgs594: true,
		}
	}
}
