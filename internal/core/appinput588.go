package core

// r588 Lane A appinput588: named-app interact planning gap
// (claim 58763689). "notepad e hello lekho" / "calculator e
// click koro" / "settings e scroll koro" / "terminal e ls
// type koro" / compound "notepad kholo, hello lekho" fell
// through every pre-reveal intent at main f4a27bc3:
//   - applaunch582: launch verbs only, explicitly excludes
//     click/type/scroll/press turns.
//   - computerUseIntent561: ctx needs app/window/screen/
//     desktop/laptop/firefox/chromium/chrome, so a bare named
//     app plus an interact verb has no ctx+verb pair.
//   - winclose585 / winstate587 (in main 647ce3fe): close/
//     minimize and maximize/restore/fullscreen/focus only.
//   - browser379 / mediaplay580 / mediacontrol581 / shot549:
//     browser, media and screenshot only.
// launch+ground+input are deferred, so step 1 offered none of
// them and the first steps were tool_search/skill/shell
// detours — a shell route risks xdotool typing or clicking
// into the wrong window, terminal especially. The safe path
// already exists: ground identifies the named window and its
// target element, input snapshot click/set_text/type/key acts
// on what ground showed, launch opens the app if absent.
// This completes the app lifecycle beside applaunch582,
// winclose585 and winstate587: launch, interact, state, close.
//
// Fix, same pattern as r379/r549/r561/r580/r582/r585: a pure
// named-app interact intent core (strings/regexp only —
// Windows-ready, no OS layer) plus thin wiring in agent.go.
// An interact turn pre-reveals launch+ground+input before
// step 1 and rides ONE first-action steer; the computer steer
// yields to it (guard union hunk-level, never whole-file).
// The intent is disjoint from winstate587 (state verbs
// excluded) and from media/browser/close/launch-only turns.
// r589 union onto main 647ce3fe (Atlas 6e71ee7d): this
// steer yields to winStateSteer587 and the computer steer
// yields to both, guard union hunk-level, never whole-file.
// Non-interact turns are byte-identical: no reveal, no steer.

import (
	"regexp"
	"strings"
)

// Latin nouns/verbs match on word boundaries so prose like
// "prototype" or "calculators" never arms on a substring;
// Bengali forms match as substrings.
var (
	appInputNoun588 = regexp.MustCompile(`\b(?:calculator|terminal|settings|files|file manager|notepad|text editor|vs code|vscode|calendar|clock|photos|camera)\b`)
	appInputVerb588 = regexp.MustCompile(`\b(?:click|type|scroll|press|lekho|likho|write)\b`)
)

// appInputIntent588 reports whether input asks to interact
// with a named desktop app (click/type/scroll/press in it),
// as opposed to launching/closing/state-changing it, driving
// a browser, controlling media, or asking how. Narrow on
// purpose: a false positive costs three tool definitions
// plus the steer; a false negative keeps today's tool_search
// path.
func appInputIntent588(input string) bool {
	// Generic desktop-context turns (laptop/screen/window/app
	// ta + verb) stay owned by computerUseIntent561 and its
	// steer; this slice is only the bare named-app shape that
	// fell through it. Keeps the two intents disjoint.
	if computerUseIntent561(input) {
		return false
	}
	s := strings.ToLower(input)
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"download", "install", "uninstall",
		"gan", "song", "music", "video", "youtube",
		"গান", "ভিডিও", "screenshot", "স্ক্রিনশট",
		"firefox", "chromium", "chrome", "browser", "ব্রাউজার",
		"bondho", "close", "minimize", "minimise",
		"maximize", "maximise", "restore", "fullscreen",
		"full screen", "samne ano", "বন্ধ কর", "ম্যাক্সিমাইজ",
		"ফুলস্ক্রিন", "সামনে আন") {
		return false
	}
	verb := appInputVerb588.MatchString(s) ||
		containsAny379(s, "লেখো", "লিখো", "ক্লিক", "স্ক্রল",
			"টাইপ", "প্রেস")
	if !verb {
		return false
	}
	return appInputNoun588.MatchString(s) ||
		containsAny379(s, "ক্যালকুলেটর", "টার্মিনাল", "সেটিংস",
			"নোটপ্যাড", "ক্যালেন্ডার", "ক্যামেরা")
}

// appInputFirstActionSteer588 rides after the history on a
// named-app interact turn only. It names the exact first
// moves (ground, launch only if absent, input on the grounded
// element) and the unsafe detours to skip.
const appInputFirstActionSteer588 = "App input task: the launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not type, click or scroll with shell_exec (no xdotool/wmctrl). Make your first tool call ground to identify the named app's window and the target element; if ground shows no such window, launch the named app, then ground again. Then input snapshot click/set_text/type/key on the grounded element only — in a terminal, type the text but do not press Enter unless the owner explicitly asked to run it. Verify the result with ground before answering. Report only what ground showed."

// preRevealAppInput588 reveals launch+ground+input for this
// session when the turn is a named-app interact task and the
// tools are registered and skill-allowed, so step 1 already
// offers them. Returns true when at least one tool was
// revealed (the steer may ride, subject to the steers above
// it in agent.go).
func (a *Agent) preRevealAppInput588(input string) bool {
	if !appInputIntent588(input) {
		return false
	}
	var names []string
	for _, name := range []string{"launch", "ground", "input"} {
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
