package core

// F18 capture-denial anti-bypass (stability FIX-PLAN 2026-12-26).
//
// The r549 screenshot word-steer is gone: input words no longer
// pre-reveal screenshot, inject a screenshot-first instruction, or
// arm a detour guard (a quoted/translated/negated mention armed
// all three). The provider decides whether capture is needed and
// discovers the deferred screenshot tool via tool_search; the
// tool's own description carries the capability and refusal rules.
//
// What stays is the safety rule, rekeyed on state instead of
// words: if the model proposed screenshot/ground this turn and
// the owner denied it at the permission gate, later shell/code
// own-capture attempts are refused for the rest of the turn — a
// denial must not be bypassed through a different tool (the
// system prompt states the same rule; this enforces it for the
// capture route, which would also skip the screenshot tool's
// sensitive-window refusal). First refusal is a steering stub; a
// further own-capture attempt trips the typed loop error and ends
// the turn (r290/r400 pattern). Unrelated shell/code work, and
// turns with no denied capture proposal, are untouched.

import (
	"regexp"

	"github.com/irfan/orion/internal/permissions"
)

// captureDenialState18 is the per-turn denied-capture state,
// embedded in toolTurnState.
type captureDenialState18 struct {
	denied   bool // owner denied a screenshot/ground proposal this turn
	refusals int  // own-capture attempts refused this turn
}

// captureAttempt18 matches own-capture routes inside
// shell_exec/code_exec arguments: desktop capture binaries and
// capture APIs. The bare word "screenshot" is deliberately not a
// pattern — file operations on an existing screenshot file stay
// legal.
var captureAttempt18 = regexp.MustCompile(`(?i)gnome-screenshot|portal-screenshot|org\.freedesktop\.portal\.screenshot|\b(?:spectacle|grim|scrot|maim|flameshot|shutter|ksnip|xwd|screencapture)\b|imagegrab|pyautogui|x11grab|kmsgrab|import\s+-window`)

func isCaptureAttempt18(toolName, arguments string) bool {
	switch permissions.NormalizeToolName(toolName) {
	case "shell_exec", "code_exec":
	default:
		return false
	}
	return captureAttempt18.MatchString(arguments)
}

// recordCaptureOutcome18 folds one executed call outcome: a gate
// denial of a model-proposed screenshot/ground arms the
// own-capture block for the rest of the turn. Nothing else does —
// in particular, no input text is read here.
func (s *toolTurnState) recordCaptureOutcome18(toolName string, gateDenied bool) {
	if !gateDenied {
		return
	}
	switch permissions.NormalizeToolName(toolName) {
	case "screenshot", "ground":
		s.captureDenial18.denied = true
	}
}

// checkCaptureDenial18 decides one call in the decision phase,
// before the gate and execution. Returns (stub, loopErr): stub
// refuses this call with a steering result (deduped bookkeeping);
// loopErr trips the turn (repeat own-capture after the stub).
func (s *toolTurnState) checkCaptureDenial18(toolName, arguments string) (bool, *FailLoopError) {
	if !s.captureDenial18.denied || !isCaptureAttempt18(toolName, arguments) {
		return false, nil
	}
	s.captureDenial18.refusals++
	if s.captureDenial18.refusals > 1 {
		if s.tripped == nil {
			s.tripped = &FailLoopError{
				Tool:            permissions.NormalizeToolName(toolName),
				Attempts:        s.captureDenial18.refusals,
				CaptureDenial18: true,
			}
		}
		return false, s.tripped
	}
	return true, nil
}

// captureDenialStub18 refuses an own-capture attempt after a
// denied capture proposal. No argument echo.
func captureDenialStub18() string {
	return "[own-capture refused: the owner denied a screenshot/ground capture this turn, and shell/code screen capture would bypass that denial and the screenshot approval and sensitive-window checks. Do not capture the screen another way — report the denial to the owner or continue without a capture.]"
}
