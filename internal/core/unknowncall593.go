package core

// r593 lane A unknowncall593 (proactive audit gap, claim
// d3870d17). Root cause, verified in code at main 83fc98a7:
// a call to a hallucinated/unknown tool name never executes
// (registry ToolError kind "unknown_tool") and the
// model-visible failure text echoes the supplied name twice
// (agent_tools.go "Error executing tool %q: %v" wrapping
// ToolError "tool %q (unknown_tool): unknown tool"). Varying
// the invented name therefore evades both existing loop
// guards — the identical-call key includes the name
// (toolbudget.go failKey) and the same-error signature
// includes the echoed name (normaliseErrorSignature; payload
// not folded by design). r592 covers only invalid-JSON
// arguments, so a valid-JSON unknown-tool call was untouched:
// a model inventing a new tool name each step burned one full
// prompt resend per step until max_steps/ceiling, executing
// nothing.
//
// Fix: deterministic unknown-call breaker. Pure
// platform-independent core (Windows-ready: no OS calls, the
// thin wiring is the typed unknownTool593 flag set from
// ToolError.Kind at execution — never result-text sniffing —
// and this fold at finalisation, like r416/r549).
// Consecutive never-executed unknown-tool failures across all
// invented names trip the fail-loop guard at 3 — mirroring
// maxSameErrorRepeats/maxInvalidCalls592, so one parallel
// batch of sibling invented calls (one model decision) still
// leaves a correction chance. Any success resets the count:
// the model corrected to a real tool and made progress, so
// occasional invented names across a productive turn never
// accumulate into a false stop. Known-tool failures are
// untouched (the identical-call/same-error guards own them),
// and invalid-argument calls keep the r592 breaker.

import (
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// maxUnknownCalls593 is the unknown-call threshold: the third
// consecutive invented-tool call stops the turn instead of
// re-sending the prompt for a fourth.
const maxUnknownCalls593 = 3

// recordUnknownCall593 folds one finished call into the
// breaker: only a never-executed unknown-tool failure counts;
// any success resets, mirroring recordOutcome's r592 reset.
func (s *toolTurnState) recordUnknownCall593(toolName string, unknown, failed bool, resultText string) {
	if !failed {
		s.unknownCalls593 = 0
		return
	}
	if !unknown {
		return
	}
	s.unknownCalls593++
	if s.unknownCalls593 >= maxUnknownCalls593 && s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:           tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:       s.unknownCalls593,
			LastError:      boundFailText(resultText),
			UnknownCall593: true,
		}
	}
}
