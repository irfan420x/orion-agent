package core

// r582 Lane A applaunch582: named-app launch planning gap
// (claim 6bd42c88). "calculator kholo" / "terminal kholo" /
// "ক্যালকুলেটর খোলো" fell through every pre-reveal intent at
// main b748e014:
//   - browserIntent379: needs browser/firefox/chromium/webCtx.
//   - computerUseIntent561: ctx needs app/window/screen/
//     desktop/laptop/firefox/chromium/chrome, so a bare named
//     app with a launch verb is false ("firefox kholo" is the
//     only named-app shape it catches).
//   - mediaPlayIntent580 / shot549: play and screenshot only.
// launch/input/ground are deferred, so step 1 offered neither
// launch nor its ground/input fallback, and the first steps
// were tool_search/skill/shell detours by construction (a
// shell launch also risks a visible-app surprise).
//
// Fix, same pattern as r379/r549/r561/r580: a pure named-app
// launch intent core (strings/regexp only — Windows-ready, no
// OS layer; app names are platform-neutral) plus thin wiring
// in agent.go. A launch turn pre-reveals launch+ground+input
// before step 1 and rides ONE first-action steer. How-to,
// download/install and close asks keep today's path, browser
// apps stay owned by r379/r561, and bare "kholo" is
// unchanged. Non-launch turns are byte-identical: no reveal,
// no steer.

import (
	"regexp"
	"strings"
)

// Latin app nouns/verbs match on word boundaries so
// "calculators" or "settings page" prose never arms on a
// substring; Bengali forms match as substrings.
var (
	appLaunchNoun582 = regexp.MustCompile(`\b(?:calculator|terminal|settings|files|file manager|notepad|text editor|vs code|vscode|calendar|clock|photos|camera)\b`)
	appLaunchVerb582 = regexp.MustCompile(`\b(?:kholo|khulo|khule|open|launch|start|chalu)\b`)
	// r893 apprestart893: named-app restart/reopen
	// follow-ups ("calculator ta restart koro", "reopen
	// notepad", "terminal ta bondho kore abar kholo",
	// "close the terminal and open it again",
	// "ক্যালকুলেটরটা রিস্টার্ট করো") armed nothing at main
	// e79afaaf — the verb set above has no restart/reopen/
	// relaunch (word-boundary open does not match reopen)
	// and the blanket bondho/close exclusion below kills
	// the close-then-reopen shape, while winclose585
	// excludes kholo and no other intent has a named-app
	// restart class. Named app noun still required, so
	// bare "restart koro", laptop/computer restart, media
	// restart and browser restart keep today's path.
	appRestartVerb893 = regexp.MustCompile(`\b(?:restart|reopen|relaunch)\b|\b(?:bondho|close)\b[^.]{0,30}?\b(?:abar|again)\b[^.]{0,20}?\b(?:kholo|khulo|open|chalu|launch|start)\b|\b(?:bondho|close)\b[^.]{0,40}?\b(?:kholo|khulo|open)\b[^.]{0,20}?\bagain\b`)
	appRestartNeg893  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:restart|reopen|relaunch|bondho|close)\b|\b(?:restart|reopen|relaunch)(?:\s+\w+){0,3}?\s+(?:koro|koris|korish|korio)\s+na\b`)
)

// appRestartArm893 reports whether lowercased s is a
// restart/reopen ask on a named app. It inherits the
// how/download/install/browser/interact/media exclusions
// of the launch intent but not bondho/close, which is
// half of the close-then-reopen shape itself. Negated
// asks return false.
func appRestartArm893(s string) bool {
	verb := appRestartVerb893.MatchString(s) ||
		containsAny379(s, "রিস্টার্ট", "বন্ধ করে আবার খোল",
			"বন্ধ করে আবার চালু")
	if !verb {
		return false
	}
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"download", "install", "uninstall",
		"firefox", "chromium", "chrome", "browser",
		"gan", "song", "music", "video", "youtube", "spotify",
		"গান", "ভিডিও",
		"click", "type", "scroll", "press", "ক্লিক", "টাইপ") {
		return false
	}
	if appRestartNeg893.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "রিস্টার্ট করো না", "রিস্টার্ট কোরো না",
			"আবার খোলো না", "আবার খুলো না") {
		return false
	}
	return appLaunchNoun582.MatchString(s) ||
		containsAny379(s, "ক্যালকুলেটর", "টার্মিনাল", "সেটিংস",
			"নোটপ্যাড", "ক্যালেন্ডার", "ক্যামেরা")
}

// appLaunchIntent582 reports whether input asks to open a
// named desktop app, as opposed to asking how, downloading/
// installing it, or closing it. Narrow on purpose: a false
// positive costs three tool definitions plus the steer; a
// false negative keeps today's tool_search path.
func appLaunchIntent582(input string) bool {
	s := strings.ToLower(input)
	// r893: restart/reopen class arms here (its bondho/
	// close half would die on the exclusion below); a
	// negated restart vetoes the whole intent so the BN
	// close-then-reopen shape cannot re-arm via খোলো+noun.
	if appRestartArm893(s) {
		return true
	}
	if (appRestartVerb893.MatchString(s) ||
		containsAny379(s, "রিস্টার্ট", "বন্ধ করে আবার")) &&
		(appRestartNeg893.MatchString(strings.ReplaceAll(s, "’", "'")) ||
			containsAny379(s, "রিস্টার্ট করো না", "রিস্টার্ট কোরো না",
				"আবার খোলো না", "আবার খুলো না")) {
		return false
	}
	// Compound launch+interact turns (kholo, tarpor click/type)
	// stay owned by computerUseIntent561, whose steer covers
	// the ground/input sequence; this slice is pure launch.
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"download", "install", "uninstall", "bondho", "close",
		"firefox", "chromium", "chrome", "browser",
		"click", "type", "scroll", "press", "ক্লিক", "টাইপ") {
		return false
	}
	verb := appLaunchVerb582.MatchString(s) ||
		containsAny379(s, "খোলো", "খুলো", "খুলে", "চালু কর")
	if !verb {
		return false
	}
	return appLaunchNoun582.MatchString(s) ||
		containsAny379(s, "ক্যালকুলেটর", "টার্মিনাল", "সেটিংস",
			"নোটপ্যাড", "ক্যালেন্ডার", "ক্যামেরা")
}

// appLaunchFirstActionSteer582 rides after the history on a
// named-app launch turn only. It names the exact first move
// (launch the named app) and the detours to skip.
const appLaunchFirstActionSteer582 = "App launch task: the launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not probe or start the app with shell_exec. Make your first tool call launch with the named app itself, then ground to verify its window appeared (input snapshot click/type on what ground showed if it needs interaction). If the owner asked to restart or reopen it and ground shows it already open, input snapshot click its grounded close button first, then launch it again and ground to verify the new window — never kill or pkill it with shell_exec. Report only what ground showed."

// preRevealAppLaunch582 reveals launch+ground+input for this
// session when the turn is a named-app launch task and the
// tools are registered and skill-allowed, so step 1 already
// offers them. Returns true when at least one tool was
// revealed (the steer may ride, subject to the steers above
// it in agent.go).
func (a *Agent) preRevealAppLaunch582(input string) bool {
	if !appLaunchIntent582(input) {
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
