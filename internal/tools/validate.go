// Package tools — central schema validation for tool arguments.
//
// Registry.Execute validates every call against the tool's own
// Definition before the tool runs, and the agent's F17 proposal
// seam calls Registry.Validate with the same check BEFORE the
// permission gate, so approval is only ever asked for a proposal
// that can execute as proposed. Error details name the parameter
// and the expectation, never the supplied value: a sensitive
// argument must not reach logs or correction results. Required
// parameters must be present, and every supplied parameter must
// match its declared JSON type (string, integer, number, boolean,
// object, array) and, when
// the schema declares one, its enum and its numeric/string bounds
// (minimum, maximum, minLength, maxLength, pattern). Validation
// recurses into nested object properties/required and array items,
// so a nested schema (e.g. todo_write's todos[].content/status) is
// enforced here, not only at the top level. A validation failure is
// a clean invalid_args ToolError — never a panic, never a
// half-executed tool — and validation runs before any tool code,
// denylist check, or side effect (in core, before the gate; inside
// Execute, underneath it). A call that fails validation therefore
// cannot bypass the gate or the denylist: it never reaches the
// tool at all.
//
// Schemas are the definitions tools already publish to the model
// (model.ToolDefinition.Parameters, OpenAI-style JSON Schema), so
// there is no second schema to drift: a tool that declares a
// parameter as required or typed gets that enforced for every caller
// — the model, the CLI, and direct registry users alike.
package tools

import (
	"encoding/json"
	"fmt"

	"github.com/irfan/orion/internal/model"
)

func validateArgs(def model.ToolDefinition, args json.RawMessage) error {
	if err := model.ValidateToolArguments(def, args); err != nil {
		return &ToolError{Tool: def.Name, Kind: "invalid_args", Err: err}
	}
	return nil
}

// Validate is the identity+schema half of the F17 proposal seam:
// the folded name must resolve to a registered tool and the
// arguments must satisfy that tool's published schema. It never
// executes anything and never mutates the arguments, so the bytes
// validated here are the bytes approval is asked for and the bytes
// execution receives. Registry.Execute re-runs the same schema
// check underneath (agent-less callers, defence in depth); it is
// the same function, not a second decision path. A nil registry
// validates nothing, matching PlanModeBlocks/BeginTurn.
func (r *Registry) Validate(name string, args json.RawMessage) error {
	if r == nil {
		return nil
	}
	t, ok := r.Get(name)
	if !ok {
		return &ToolError{Tool: name, Kind: "unknown_tool", Err: fmt.Errorf("unknown tool")}
	}
	return validateArgs(t.Definition(), args)
}
