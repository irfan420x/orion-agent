package core

// F19 (formerly r432 clickrepair): validity predicates and the
// invalid-browser fail-loop bound survive; argument completion
// does not. A standalone click/type missing selector, text, value
// or expect_origin is never completed from the owner's words or a
// remembered origin — it reaches the browser tool unchanged and
// returns that tool's specific error, so the provider can propose
// a corrected explicit step. Classification counts only
// Parse-valid browser calls: an invalid call neither latches
// complex flow nor claims the interactive grace ceiling, and the
// second invalid browser call in a turn trips the fail-loop guard
// terminally instead of burning further prompts.

import (
	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// validBrowserCall432 reports whether a browser call passes the
// real argument contract (browserargs.Parse) — the same validity
// the gate card and the tool enforce.
func validBrowserCall432(name, arguments string) bool {
	if permissions.NormalizeToolName(name) != "browser" {
		return false
	}
	_, err := browserargs.Parse([]byte(arguments))
	return err == nil
}

// invalidBrowserCall432 reports a browser call the tool can
// never execute as sent.
func invalidBrowserCall432(name, arguments string) bool {
	return permissions.NormalizeToolName(name) == "browser" &&
		!validBrowserCall432(name, arguments)
}

// validComplexCall432 is complexInteractiveCall with validity:
// an invalid browser call is no-progress, not a complex step.
func validComplexCall432(name, arguments string) bool {
	if permissions.NormalizeToolName(name) == "browser" {
		return complexInteractiveCall(name, arguments) &&
			validBrowserCall432(name, arguments)
	}
	return complexInteractiveCall(name, arguments)
}

// validInteractiveCall432 is interactiveFlowTool with validity:
// only a Parse-valid browser call claims the interactive grace
// ceiling; desktop tools are unchanged.
func validInteractiveCall432(name, arguments string) bool {
	if permissions.NormalizeToolName(name) == "browser" {
		return validBrowserCall432(name, arguments)
	}
	return interactiveFlowTool(name)
}

// recordInvalidBrowser432 counts one failed invalid browser
// call; the second in a turn trips the fail-loop guard so a
// malformed-shape loop ends instead of re-sending the prompt
// until the same-error threshold.
func (s *toolTurnState) recordInvalidBrowser432(toolName, arguments, resultText string) {
	if !invalidBrowserCall432(toolName, arguments) {
		return
	}
	s.invalidBrowser432++
	if s.invalidBrowser432 >= 2 && s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:      tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:  s.invalidBrowser432,
			LastError: boundFailText(resultText),
			SameError: true,
		}
	}
}
