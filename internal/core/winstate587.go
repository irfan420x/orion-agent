package core

// r587 Lane A winstate587: window-state planning gap (claim
// 8d5aa7d7). "calculator ta maximize koro" / "terminal ta
// fullscreen koro" / "settings ta samne ano" fell through
// every pre-reveal intent at main f4a27bc3:
//   - winclose585: verbs bondho/close/minimize only.
//   - applaunch582: launch verbs only.
//   - computerUseIntent561: only generic "window ta ..."
//     shapes; a named app plus a state verb has no ctx pair.
//   - browser379: "firefox ta maximize koro" arms on the
//     firefox word alone and rides the browser steer — the
//     wrong first tool for a window action.
// ground+input are deferred, so step 1 offered neither and
// the first steps were tool_search/skill/shell detours — a
// shell route risks wmctrl/xdotool acting on the wrong
// window. The safe path already exists: ground identifies
// the window and its maximize/restore/fullscreen button or
// titlebar, input snapshot-clicks it. This completes the
// window lifecycle beside applaunch582 and winclose585.
//
// Fix, same pattern as r379/r549/r561/r580/r582/r585: a pure
// window-state intent core (strings/regexp only —
// Windows-ready, no OS layer) plus thin wiring in agent.go.
// A state turn pre-reveals ground+input before step 1 and
// rides ONE first-action steer; browser/appLaunch/winClose/
// computer steers yield to it (guard union hunk-level, never
// whole-file). Media nouns are excluded so mediaplay580/
// mediacontrol581/browser keep owning media fullscreen, and
// how-to, download, close and launch asks keep today's path.
// Non-state turns are byte-identical: no reveal, no steer.

import (
	"regexp"
	"strings"
)

// Latin nouns/verbs match on word boundaries so prose like
// "maximized" or "windowsill" never arms on a substring;
// Bengali forms match as substrings.
var (
	winStateNoun587 = regexp.MustCompile(`\b(?:window|app|application|calculator|terminal|settings|files|file manager|notepad|text editor|vs code|vscode|calendar|clock|photos|camera|browser|firefox|chromium|chrome)\b`)
	winStateVerb587 = regexp.MustCompile(`\b(?:maximi[sz]e|restore|fullscreen|full screen|focus)\b`)
	// r892 winmove892: window move/snap/resize-smaller
	// follow-ups ("terminal ta bam dike nao", "settings ta
	// choto koro", "snap the calculator window to the
	// right") armed nothing at main 7808bc0e — no move class
	// existed in any pre-reveal intent. Bare move/snap need
	// a direction or the window word, so "move files to the
	// other folder" / "move the terminal" keep today's path;
	// resize/shrink/smaller are window-shape verbs. Negation
	// gates the new class only, mirroring mediaseek880.
	winMoveVerb892  = regexp.MustCompile(`\b(?:move|snap|resize|shrink|smaller)\b`)
	winMoveShape892 = regexp.MustCompile(`\b(?:resize|shrink|smaller)\b`)
	winMoveDir892   = regexp.MustCompile(`\b(?:left|right)\b`)
	winMoveNeg892   = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:move|snap|resize|shrink|smaller)\b|\b(?:move|snap|resize|shrink|smaller)(?:\s+\w+){0,3}?\s+(?:koro|koris|korish|korio)\s+na\b`)
)

// winMoveArm892 reports whether lowercased s is a window
// move/snap/resize-smaller follow-up. The shared noun check
// in winStateIntent587 still applies, so a named window/app
// is required.
func winMoveArm892(s string) bool {
	if winMoveNeg892.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "nio na", "nao na", "choto koro na",
			"soriye dio na", "sorio na", "ছোট করো না",
			"বাম দিকে নিও না", "ডান দিকে নিও না",
			"সরিয়ে দিও না", "পাশে নিও না") {
		return false
	}
	if containsAny379(s, "bam dike", "dan dike", "bam pase",
		"dan pase", "choto kor", "soriye dao", "soriye de",
		"side e nao", "বাম দিকে", "ডান দিকে", "বাম পাশে",
		"ডান পাশে", "ছোট কর", "সরিয়ে দাও", "সরিয়ে দে",
		"পাশে নাও") {
		return true
	}
	if !winMoveVerb892.MatchString(s) {
		return false
	}
	if winMoveShape892.MatchString(s) {
		return true
	}
	return winMoveDir892.MatchString(s) ||
		strings.Contains(s, "window") ||
		containsAny379(s, "উইন্ডো")
}

// winStateIntent587 reports whether input asks to maximize,
// restore, fullscreen or bring to front a named window/app,
// as opposed to playing media, closing/launching it, or
// asking how. Narrow on purpose: a false positive costs two
// tool definitions plus the steer; a false negative keeps
// today's tool_search path.
func winStateIntent587(input string) bool {
	s := strings.ToLower(input)
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"download", "install", "uninstall",
		"gan", "song", "music", "video", "youtube",
		"গান", "ভিডিও", "bondho", "close", "minimize", "minimise",
		"kholo", "খোলো", "বন্ধ কর") {
		return false
	}
	verb := winStateVerb587.MatchString(s) || winMoveArm892(s) ||
		containsAny379(s, "samne ano", "samne an", "boro koro",
			"to front", "ম্যাক্সিমাইজ", "ফুলস্ক্রিন", "ফুল স্ক্রিন",
			"সামনে আন", "বড় কর")
	if !verb {
		return false
	}
	return winStateNoun587.MatchString(s) ||
		containsAny379(s, "উইন্ডো", "অ্যাপ", "ক্যালকুলেটর",
			"টার্মিনাল", "সেটিংস", "নোটপ্যাড", "ক্যালেন্ডার",
			"ক্যামেরা")
}

// winStateFirstActionSteer587 rides after the history on a
// window-state turn only. It names the exact first moves
// (ground, then snapshot-click the grounded button/titlebar)
// and the unsafe detours to skip.
const winStateFirstActionSteer587 = "Window state task: the ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not move, resize or focus windows with shell_exec (no wmctrl/xdotool). Make your first tool call ground to identify the named window and its maximize, restore or fullscreen button (or its titlebar for bring-to-front, move/snap to a side, or resize smaller), then input snapshot click/drag that grounded element, then ground again to verify the window state, position or size changed. If ground shows no such button or window, say so instead of guessing a coordinate. Report only what ground showed."

// preRevealWinState587 reveals ground+input for this session
// when the turn is a window-state task and the tools are
// registered and skill-allowed, so step 1 already offers
// them. Returns true when at least one tool was revealed
// (the steer may ride, subject to the media steers above it
// in agent.go).
func (a *Agent) preRevealWinState587(input string) bool {
	if !winStateIntent587(input) {
		return false
	}
	var names []string
	for _, name := range []string{"ground", "input"} {
		if _, ok := a.tools.Get(name); !ok {
			continue
		}
		if allowed, _ := a.skillAllows(name); !allowed {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return false
	}
	a.revealTools(names)
	return true
}
