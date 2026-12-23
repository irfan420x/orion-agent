package core

// r549 Lane A shot549: Atlas 0dbd62b9 shot546 LIVE FAIL (main
// b07eb7b9 deployed) — ceiling 56200 tok, steps7, tools
// tool_search+screenshot+code_exec x2+shell_exec x2. Model ignored
// the screenshot result, tried its own capture, DISPLAY/WAYLAND
// unset in its env, gnome-screenshot failed. Atlas order:
// screenshot intent deterministic like the browser chain — force
// screenshot tool first, image to model, block code_exec/shell
// screenshot attempts, session env for capture.
//
// Root cause: screenshot is a DEFERRED tool and nothing pre-reveals
// it, steers step 1, or refuses detours — unlike browser (r379
// pre-reveal+steer, r404 chainforce refusal, r400 dedup). The
// model burned step 1 on tool_search, then detoured into shell/
// code own-capture attempts that bypass the screenshot tool's
// approval gate and sensitive-window union and cannot work anyway
// (daemon env has no display vars; session-env leg is
// tools/sessionenv549.go). shot546 user-role image_url delivery
// was never exercised live because no image was captured.
//
// Enforcement, bounded (r404 pattern):
//   - Screenshot-intent turn: screenshot pre-revealed before step
//     1 plus a first-action steer (agent.go).
//   - First non-screenshot/ground detour before a capture executed
//     is refused once, demanding the screenshot call; a second
//     detour executes (escape hatch — multi-part tasks, model
//     cannot comply, no dead end).
//   - code_exec/shell_exec own-capture attempts (capture-tool
//     pattern in arguments) are refused on the whole armed turn —
//     before the capture (screenshot tool is the route), after it
//     (image already delivered, read it), and after a gate denial
//     (denial must not be bypassed via shell). First refusal is a
//     steering stub; a further capture attempt trips the typed
//     loop error and ends the turn (r290/r400 pattern).
//   - Gate denial is terminal for forcing (detours free) but not
//     for the capture block.
//
// Security: intent is read from the owner's own input only; stubs
// echo no argument text; no new exec/network sink. Unarmed turns
// are byte-identical.

import (
	"regexp"
	"strings"

	"github.com/irfan/orion/internal/permissions"
)

// shotForceState549 is the per-turn screenshot-forcing state,
// embedded in toolTurnState.
type shotForceState549 struct {
	armed           bool // screenshot-intent turn, tool available
	stubbed         bool // detour refusal already given this turn
	shotDone        bool // screenshot/ground executed this turn
	denied          bool // owner denied the capture at the gate
	captureRefusals int  // own-capture attempts refused this turn
}

// screenshotIntent549 reports whether input asks to see/capture
// the owner's screen. The screenshot noun alone arms (unambiguous);
// screen-show phrases without the noun arm too, unless the turn is
// a strong browser task — browser1222 live FAIL: "do not open any
// visible window on the screen" in an explicit browser navigate
// task armed the guard via the weak "on the screen" phrase, the
// conflicting steer rode, and the browser navigate was detour-
// stubbed, leaving no snapshot/origin for the next call (33,222
// tokens, title unverified). The explicit noun still arms even
// on a browser task. Brightness/settings talk does not.
func screenshotIntent549(input string) bool {
	s := strings.ToLower(input)
	if containsAny379(s, "screenshot", "screen shot", "স্ক্রিনশট", "স্ক্রিন শট") {
		return true
	}
	if containsAny379(s, "on my screen", "on the screen", "show my screen",
		"show me my screen", "show me the screen", "amar screen",
		"capture my screen", "capture the screen",
		"capture my desktop", "screen ta dekhao", "screen dekhao",
		"screen e ki", "স্ক্রিনে কি", "স্ক্রিনে কী", "স্ক্রিন দেখাও") {
		return !browserIntent379(s)
	}
	return false
}

// screenshotFirstActionSteer549 rides after the history on a
// screenshot-intent turn only (r379 pattern). It names the exact
// first move and the detours that burned the 0dbd62b9 steps.
const screenshotFirstActionSteer549 = "Screenshot task: the screenshot tool is already available — do not tool_search for it, and do not use shell_exec or code_exec to capture the screen yourself (they cannot see the display and are blocked on this turn). Make your first tool call the screenshot tool itself; the captured image is delivered to you directly — read the image and answer from what you see."

// armScreenshot549 reveals screenshot for this session when the
// turn is a screenshot task and the tool is registered and
// skill-allowed, so step 1 already offers it. Returns true when
// the turn is armed (steer rides, guard active). A turn whose
// screenshot tool is unavailable stays unarmed: the guard must
// never block shell capture when no sanctioned route exists.
func (a *Agent) armScreenshot549(input string) bool {
	if !screenshotIntent549(input) {
		return false
	}
	if _, ok := a.tools.Get("screenshot"); !ok {
		return false
	}
	if allowed, _ := a.skillAllows("screenshot"); !allowed {
		return false
	}
	a.revealTools([]string{"screenshot"})
	return true
}

// captureAttempt549 matches own-capture routes inside
// shell_exec/code_exec arguments: desktop capture binaries and
// capture APIs. The bare word "screenshot" is deliberately not a
// pattern — file operations on an existing screenshot file stay
// legal on an armed turn.
var captureAttempt549 = regexp.MustCompile(`(?i)gnome-screenshot|portal-screenshot|org\.freedesktop\.portal\.screenshot|\b(?:spectacle|grim|scrot|maim|flameshot|shutter|ksnip|xwd|screencapture)\b|imagegrab|pyautogui|x11grab|kmsgrab|import\s+-window`)

func isCaptureAttempt549(toolName, arguments string) bool {
	switch permissions.NormalizeToolName(toolName) {
	case "shell_exec", "code_exec":
	default:
		return false
	}
	return captureAttempt549.MatchString(arguments)
}

// checkShotForce549 decides one call in the decision phase,
// before the gate and execution. Returns (stub, loopErr): stub
// refuses this call with a steering result (deduped bookkeeping);
// loopErr trips the turn (repeat own-capture after the stub).
func (s *toolTurnState) checkShotForce549(toolName, arguments string) (bool, *FailLoopError) {
	if !s.shot549.armed {
		return false, nil
	}
	if isCaptureAttempt549(toolName, arguments) {
		s.shot549.captureRefusals++
		if s.shot549.captureRefusals > 1 {
			if s.tripped == nil {
				s.tripped = &FailLoopError{
					Tool:           permissions.NormalizeToolName(toolName),
					Attempts:       s.shot549.captureRefusals,
					ShotCapture549: true,
				}
			}
			return false, s.tripped
		}
		return true, nil
	}
	if s.shot549.shotDone || s.shot549.denied || s.shot549.stubbed {
		return false, nil
	}
	switch permissions.NormalizeToolName(toolName) {
	case "screenshot", "ground", "browser":
		// browser1222: browser is sanctioned (own gate/origin
		// proof), not an own-capture bypass; stubbing its
		// navigate breaks the chain state the next call needs.
		return false, nil
	}
	s.shot549.stubbed = true
	return true, nil
}

// recordShotOutcome549 folds one executed call outcome: a capture
// that executed (success or failure) ends forcing — the evidence
// or the failure is in hand; a gate denial ends forcing too
// (never re-prompt a refused capture) but the own-capture block
// stays armed so the denial cannot be bypassed via shell.
func (s *toolTurnState) recordShotOutcome549(toolName string, failed, gateDenied bool) {
	if !s.shot549.armed {
		return
	}
	switch permissions.NormalizeToolName(toolName) {
	case "screenshot", "ground":
	default:
		return
	}
	if gateDenied {
		s.shot549.denied = true
		return
	}
	s.shot549.shotDone = true
}

// shotForceStubResult549 refuses a detour/capture attempt and
// names the exact route. No argument echo. capture distinguishes
// the own-capture block from the first-detour refusal.
func shotForceStubResult549(capture bool) string {
	if capture {
		return "[own-capture refused: shell/code screen capture is blocked on a screenshot task — it cannot see the display and bypasses the screenshot approval and sensitive-window checks. Use the screenshot tool; its image is delivered to you directly. If a screenshot already ran this turn, read that image and answer from it instead of capturing again.]"
	}
	return "[detour refused: this is a screenshot task and no capture has run yet — make the screenshot tool your next call; the image is delivered to you directly. If another tool is genuinely needed first, repeat that call and it will execute.]"
}
