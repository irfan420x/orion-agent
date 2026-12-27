package core

// F17 · one general decision path (stability FIX-PLAN F17,
// Phase 0 f17–f20 summary: STILL-OPEN, substrate present).
//
// Root cause at base 8192ef2f: prepareToolCall consulted the
// permission gate BEFORE any schema/identity/origin validation —
// central schema validation lived inside Registry.Execute and the
// browser origin contract inside the browser tool, both after
// approval. The owner could therefore approve a malformed,
// unknown-tool, skill-restricted or origin-mismatched proposal
// that then failed at execution: proposed ≠ approved ≠ executed
// in meaning, and the correction error only arrived after an
// approval card. The malformed-JSON exit also echoed the raw
// arguments back, sensitive values included.
//
// The seam: every model tool call — batch path and direct
// executeTool alike, both funnel through prepareToolCall — is
// validated here first, in one place, with no phrase/intent
// matching and no argument mutation:
//
//	model proposal → validateProposal17 (identity, schema,
//	origin, skill restriction) → existing permission gate →
//	hooks/journal/plan checks → execution → result
//
// A validation failure is a specific, bounded correction result:
// the existing breakers bound the retry (r592 malformed JSON,
// r593 unknown tool, r594 schema-invalid, r432 invalid browser
// shape — the typed flags below feed exactly those folds, no
// second retry loop is added). Approval is only ever asked for
// a proposal that can execute as proposed, the gate receives the
// proposed name+arguments, and execution receives the same
// bytes: nothing between validation and execution rewrites them.
// Logs carry the tool name and error class only, never argument
// values; correction details name the parameter/expectation,
// never the supplied value (tools.validateArgs).
//
// Out of scope here, by lane: the preReveal steer lanes (F18)
// and the browser/media/weather argument rewrites (F19/F20)
// still sit before this seam on this base and are removed by
// their own slices; this seam guarantees whatever reaches
// approval is validated, unmutated from validation onward, and
// executed exactly as approved. Deferred tools stay callable
// without reveal (deferral.go's deliberate design); identity
// here is "registered tool + skill allows it", not "offered".

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// proposalError17 is one validation-seam rejection: a stable
// error class for logs/results, a specific correction detail for
// the model (parameter/expectation only, never the supplied
// value), and the typed breaker flags finalisation folds.
type proposalError17 struct {
	class       string // unknown_tool | schema_invalid | origin_invalid | origin_mismatch | skill_restricted
	detail      string
	unknownTool bool // r593 fold
	invalidArgs bool // r594 fold (valid JSON object, schema/origin-invalid)
}

// validateProposal17 checks one parsed proposal. tc.Name is
// already folded by prepareToolCall; args is the exact argument
// object that approval and execution will see. It returns nil
// for a proposal that may proceed to the permission gate.
func (a *Agent) validateProposal17(tc model.ToolCall, args json.RawMessage) *proposalError17 {
	// Identity + schema: registered tool, arguments satisfy its
	// published schema (tools.Registry.Validate).
	if err := a.tools.Validate(tc.Name, args); err != nil {
		var toolErr *tools.ToolError
		if errors.As(err, &toolErr) && toolErr.Kind == "unknown_tool" {
			return &proposalError17{
				class:       "unknown_tool",
				detail:      "unknown tool; use tool_search to find an available tool and call it by its exact name",
				unknownTool: true,
			}
		}
		detail := err.Error()
		if errors.As(err, &toolErr) && toolErr.Err != nil {
			detail = toolErr.Err.Error()
		}
		return &proposalError17{class: "schema_invalid", detail: detail, invalidArgs: true}
	}
	// Origin: the browser tool's strict argument contract,
	// including the expect_origin binding and same-origin chain
	// legs, checked before approval instead of inside execution.
	// A cross-origin leg is an origin mismatch, distinct from a
	// malformed origin and from a gate denial.
	if tc.Name == "browser" {
		if _, err := browserargs.Parse(args); err != nil {
			detail := err.Error()
			class := "schema_invalid"
			switch {
			case strings.Contains(detail, "cross-origin"),
				strings.Contains(detail, "must stay on the approved origin"):
				class = "origin_mismatch"
			case strings.Contains(detail, "origin"):
				class = "origin_invalid"
			}
			return &proposalError17{class: class, detail: detail, invalidArgs: true}
		}
	}
	// Skill restriction: identity-level authorisation, decided
	// before approval so the owner is never asked to approve a
	// call the active skill forbids. skill/tool_search keep
	// their existing exemption (the reveal itself is filtered
	// by the restriction in executeToolSearchTool).
	if tc.Name != "skill" && tc.Name != "tool_search" {
		if allowed, reason := a.skillAllows(tc.Name); !allowed {
			return &proposalError17{class: "skill_restricted", detail: reason}
		}
	}
	return nil
}
