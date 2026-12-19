package core

// r592 lane A invalidcall592 (non-steer gap audit, claim
// 6e434bd9). Root cause, verified in code at main 8656d73f:
// a tool call whose arguments are not a JSON object never
// executes (agent_tools.go prepareToolCall/parseToolArguments)
// and its error text echoes the sanitised raw arguments.
// Varying the garbage payload therefore evades both existing
// loop guards — the identical-call key includes the canonical
// arguments (toolbudget.go failKey) and the same-error
// signature includes the echoed payload
// (normaliseErrorSignature; payload not folded by design).
// A model emitting malformed arguments with a different
// payload each step burned one full prompt resend per step
// until max_steps/ceiling, for every tool; only browser
// shape-invalid calls had a breaker (r432).
//
// Fix: deterministic invalid-call breaker. Pure
// platform-independent core (Windows-ready: no OS calls, the
// thin wiring is recordOutcome's failure/success fold).
// Consecutive never-executed invalid-argument failures across
// all tools trip the fail-loop guard at 3 — mirroring
// maxSameErrorRepeats, so one parallel batch of sibling
// malformed calls (one model decision) still leaves a
// correction chance. Any success resets the count: the model
// corrected itself and made progress, so occasional malformed
// calls across a productive turn never accumulate into a
// false stop. Valid-argument failures are untouched (the
// identical-call/same-error guards own them), and browser
// shape-invalid calls keep the stricter r432 trip at 2.

import (
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// maxInvalidCalls592 is the invalid-call threshold: the third
// consecutive malformed-argument call stops the turn instead
// of re-sending the prompt for a fourth.
const maxInvalidCalls592 = 3

// invalidArguments592 reports whether arguments are not a JSON
// object under the exact validity prepareToolCall enforces
// (empty/null map to {} and are valid).
func invalidArguments592(arguments string) bool {
	_, ok := parseToolArguments(model.ToolCall{Arguments: arguments})
	return !ok
}

// recordInvalidCall592 folds one failed call into the breaker:
// only a never-executed invalid-argument failure counts.
func (s *toolTurnState) recordInvalidCall592(toolName, arguments, resultText string) {
	if !invalidArguments592(arguments) {
		return
	}
	s.invalidCalls592++
	if s.invalidCalls592 >= maxInvalidCalls592 && s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:           tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:       s.invalidCalls592,
			LastError:      boundFailText(resultText),
			InvalidCall592: true,
		}
	}
}
