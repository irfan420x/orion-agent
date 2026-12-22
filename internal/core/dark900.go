package core

// r900 Lane A dark900: dark-mode / night-light toggle
// planning gap (claim 6c259429). "dark mode on koro" /
// "night light chalu koro" / "ডার্ক মোড চালু করো" fell
// through every pre-reveal intent at main 834f8e43:
//   - dark/night-light/ডার্ক/নাইট লাইট appear in no
//     pre-reveal intent under internal/core (night is
//     weather663 part-of-day only).
//   - bright894: needs a brightness/alo noun.
//   - applaunch582/appinput588: need a named-app noun
//     plus a launch/click verb.
//   - winclose585/winstate587: noun sets have no
//     dark/night-light.
//   - computerUseIntent561: needs desktop/app/screen ctx
//     plus a click/open verb.
//   - mediacontrol581: needs a media noun; browser379
//     needs browser/web ctx.
// launch/ground/input are deferred, so step 1 offered none
// of them and the first steps were tool_search/skill/shell
// detours — a shell route risks gsettings/kde-config
// guessing at the wrong desktop. The safe path already
// exists: ground finds the quick-settings/settings
// appearance toggle, input acts on the grounded element,
// ground verifies.
//
// Fix, same pattern as r379/r549/r561/r580/r582/r585/r588/
// r894/r899: a pure dark-toggle intent core (strings/regexp
// only — Windows-ready, no OS layer) plus thin wiring in
// agent.go before the bright894 block (nettoggle899's
// pending agent.go hunk sits after bright894, disjoint).
// A toggle turn pre-reveals launch+ground+input before
// step 1 and rides ONE first-action steer. How-to,
// negations, statements ("dark mode on ache"),
// weather-night, settings-open and media shapes keep
// today's path. Non-toggle turns are byte-identical: no
// reveal, no steer.

import (
	"regexp"
	"strings"
)

// Latin nouns/verbs match on word boundaries so prose like
// "darkmode" never arms on a substring; Bengali forms match
// as substrings. The toggle verb needs an action word, so
// statements ("dark mode on ache") never arm.
var (
	darkNoun900 = regexp.MustCompile(`\b(?:dark|light)\s+mode\b|\bnight\s+light\b|\bdark\s+theme\b`)
	darkVerb900 = regexp.MustCompile(`\b(?:turn|switch)\s+(?:on|off)\b|\b(?:enable|disable)\b|\b(?:on|off|bondho|chalu)\s+(?:koro|kor|dao|de|kore)\b`)
	darkNeg900  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,6}?(?:turn|switch|enable|disable|bondho|chalu)\b|\b(?:bondho|chalu|on|off)\s+(?:koro|koris|korish|korio)\s+na\b`)
)

// darkIntent900 reports whether input asks to switch dark
// mode, light mode or night light on or off, as opposed to
// asking how, stating a fact, or controlling media. Narrow
// on purpose: a false positive costs three tool definitions
// plus the steer; a false negative keeps today's
// tool_search path.
func darkIntent900(input string) bool {
	s := strings.ToLower(input)
	if darkNeg900.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "বন্ধ করো না", "চালু করো না",
			"বন্ধ করিস না", "চালু করিস না") {
		return false
	}
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"download", "install", "uninstall",
		"gan", "song", "music", "video", "youtube",
		"গান", "ভিডিও", "screenshot", "স্ক্রিনশট",
		"kholo", "খোলো") {
		return false
	}
	noun := darkNoun900.MatchString(s) ||
		containsAny379(s, "ডার্ক মোড", "লাইট মোড", "নাইট লাইট")
	if !noun {
		return false
	}
	return darkVerb900.MatchString(s) ||
		containsAny379(s, "বন্ধ কর", "চালু কর", "অন কর", "অফ কর")
}

// darkFirstActionSteer900 rides after the history on a
// dark-mode/night-light toggle turn only. It names the
// exact first moves (ground, then input on the grounded
// toggle) and the unsafe detours to skip.
const darkFirstActionSteer900 = "Dark mode task: the launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not toggle anything with shell_exec (no gsettings/kde-config guessing). Make your first tool call ground to identify the quick-settings or settings appearance dark-mode/night-light toggle; if ground shows no toggle, launch settings, then ground again. Then input snapshot click on the grounded toggle only, to the state asked, then ground again to verify the toggle shows that state. If ground shows no such toggle, say so instead of guessing a coordinate. Report only what ground showed."

// preRevealDark900 reveals launch+ground+input for this
// session when the turn is a dark-mode/night-light toggle
// task and the tools are registered and skill-allowed, so
// step 1 already offers them. Returns true when at least
// one tool was revealed (the steer may ride, subject to the
// steers above it in agent.go).
func (a *Agent) preRevealDark900(input string) bool {
	if !darkIntent900(input) {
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
