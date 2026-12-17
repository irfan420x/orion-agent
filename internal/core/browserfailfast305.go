package core

// Round 305 Lane B browser-first (Atlas groq fail 16739f58, recipe
// da0a4724): fail-fast after the desktop-open path dies, and in-band
// failure reasons reaching the log.
//
// Census (browser-failfast-305/census-rootcause.md): the identical-
// fail guard needs x2 per tool, the same-error stop needs identical
// text, and r290 covers observation successes only — so launch fail
// x1 + browser fail x1 armed nothing and screenshot retries burned
// the turn (89,943 tokens live). And an in-band failure (err==nil,
// ToolResult.Failed: screenshot aux-vision describe failed / no
// vision route) logged nothing, so errors.log had no screenshot
// entry and the reason was lost; typed ToolErrors already log.
//
// Guard: once launch AND browser have both failed this turn (a
// success of either clears its leg — progress), screenshot/ground
// are refused in the decision phase: first a steering stub carrying
// both failure reasons verbatim and an honest unknown (recipe: one
// attempt, then honest unknown, no screenshot retries), a further
// observation request trips FailLoopError{DesktopFailFast} and ends
// the turn. Non-observation tools are untouched: the model can still
// answer or change approach.

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// desktopFailFastState is the per-turn launch+browser failure state,
// embedded in toolTurnState and only touched from the run loop's
// sequential phases.
type desktopFailFastState struct {
	launchFail  string // bounded verbatim reason; "" = leg not down
	browserFail string
	refused     bool // steering stub already given
}

func (s *desktopFailFastState) armed() bool {
	return s.launchFail != "" && s.browserFail != ""
}

// recordDesktopOutcome folds one finished call into the guard, from
// recordOutcome. Only launch/browser legs matter; a success clears
// its leg. Gate denials count as failures here exactly as they do
// for the fail-loop guard (recordOutcome's countAsFailure).
func (s *toolTurnState) recordDesktopOutcome(toolName string, countAsFailure bool, resultText string) {
	switch permissions.NormalizeToolName(toolName) {
	case "launch":
		if countAsFailure {
			s.ff.launchFail = boundFailText(resultText)
		} else {
			s.ff.launchFail = ""
			s.ff.refused = false
		}
	case "browser":
		if countAsFailure {
			s.ff.browserFail = boundFailText(resultText)
		} else {
			s.ff.browserFail = ""
			s.ff.refused = false
		}
	}
}

// checkDesktopFailFast decides one observation call in the decision
// phase, before the gate and execution. stub=true answers with
// desktopFailFastStubResult without executing; a non-nil error is
// the tripped guard. Non-observation tools are never decided here.
func (s *toolTurnState) checkDesktopFailFast(toolName string) (stub bool, loopErr *FailLoopError) {
	if !observationTool(toolName) || !s.ff.armed() {
		return false, nil
	}
	if !s.ff.refused {
		s.ff.refused = true
		return true, nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:            tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:        2,
			LastError:       boundFailText("launch: " + s.ff.launchFail + "; browser: " + s.ff.browserFail),
			DesktopFailFast: true,
		}
	}
	return false, s.tripped
}

// desktopFailFastStubResult steers to the honest unknown, carrying
// both failure reasons verbatim so the owner report names them
// instead of paraphrasing a lost reason.
func (s *toolTurnState) desktopFailFastStubResult(toolName string) string {
	return fmt.Sprintf("[desktop fail-fast: %s was not executed — launch and browser both already failed this turn, so observing the screen again cannot open the page and only burns tokens. Whether the page opened is unknown. Report that honestly to the owner with these exact failure reasons — launch: %s | browser: %s — or change the approach with a non-observation tool. Do not retry screenshot/ground; a further observation request stops the turn.]",
		tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
		s.ff.launchFail, s.ff.browserFail)
}

// inBandFailureReason extracts the bounded verbatim reason from an
// in-band failed result (err==nil, Failed=true) for the log line
// that reaches errors.log. Screenshot's summary JSON carries the
// reason in description_error/media_error as the LAST fields, so a
// head-bound of the raw text would cut exactly the reason; prefer
// the named fields, else the bounded text itself.
func inBandFailureReason(resultText string) string {
	var fields map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(resultText)), &fields); err == nil {
		for _, key := range []string{"description_error", "media_error", "error"} {
			if v, ok := fields[key].(string); ok && strings.TrimSpace(v) != "" {
				return boundFailText(v)
			}
		}
		if v, ok := fields["vision_route"].(string); ok && v == "none" {
			return "no vision route: the model never saw the screen (vision_route none)"
		}
	}
	return boundFailText(resultText)
}
