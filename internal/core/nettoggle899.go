package core

// r899 Lane A nettoggle899: wifi/bluetooth toggle planning
// gap (claim 675f92cf). "wifi bondho koro" / "bluetooth on
// koro" / "ওয়াইফাই বন্ধ করো" fell through every pre-reveal
// intent at main e2e96d12:
//   - the words wifi/bluetooth/ওয়াইফাই/ব্লুটুথ appear in
//     no production file under internal/core at all.
//   - applaunch582/appinput588: need a named-app noun
//     (settings) plus a launch/click verb.
//   - winclose585: noun set has no wifi/bluetooth.
//   - computerUseIntent561: needs desktop/app/screen ctx
//     plus a click/open verb.
//   - mediacontrol581: needs a media noun; bright894
//     needs brightness/alo; browser379 needs browser/web
//     ctx.
// launch/ground/input are deferred, so step 1 offered none
// of them and the first steps were tool_search/skill/shell
// detours — a shell route risks nmcli/rfkill/bluetoothctl
// guessing, and wifi-off can cut the very connection the
// task arrived on without any proof. The safe path already
// exists: ground finds the quick-settings/settings toggle,
// input acts on the grounded element, ground verifies.
//
// Fix, same pattern as r379/r549/r561/r580/r582/r585/r588/
// r894: a pure net-toggle intent core (strings/regexp only
// — Windows-ready, no OS layer) plus thin wiring in
// agent.go. A toggle turn pre-reveals launch+ground+input
// before step 1 and rides ONE first-action steer. How-to,
// negations, statements ("wifi on ache", "wifi kaj korche
// na"), password/settings-open and media shapes keep
// today's path. Non-toggle turns are byte-identical: no
// reveal, no steer.

import (
	"regexp"
	"strings"
)

// Latin nouns/verbs match on word boundaries so prose like
// "bluetoothspeaker" never arms on a substring; Bengali
// forms match as substrings. The toggle verb needs an
// action word, so statements ("wifi on ache") never arm.
var (
	netToggleNoun899 = regexp.MustCompile(`\b(?:wi-?fi|bluetooth)\b`)
	netToggleVerb899 = regexp.MustCompile(`\b(?:turn|switch)\s+(?:on|off)\b|\b(?:enable|disable)\b|\b(?:on|off|bondho|chalu)\s+(?:koro|kor|dao|de|kore)\b`)
	netToggleNeg899  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,6}?(?:turn|switch|enable|disable|bondho|chalu)\b|\b(?:bondho|chalu|on|off)\s+(?:koro|koris|korish|korio)\s+na\b`)
)

// netToggleIntent899 reports whether input asks to switch
// wifi or bluetooth on or off, as opposed to asking how,
// stating a fact, or controlling media. Narrow on purpose:
// a false positive costs three tool definitions plus the
// steer; a false negative keeps today's tool_search path.
func netToggleIntent899(input string) bool {
	s := strings.ToLower(input)
	if netToggleNeg899.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "বন্ধ করো না", "চালু করো না",
			"বন্ধ করিস না", "চালু করিস না") {
		return false
	}
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"password", "পাসওয়ার্ড",
		"download", "install", "uninstall",
		"gan", "song", "music", "video", "youtube",
		"গান", "ভিডিও", "screenshot", "স্ক্রিনশট") {
		return false
	}
	noun := netToggleNoun899.MatchString(s) ||
		containsAny379(s, "ওয়াইফাই", "ব্লুটুথ")
	if !noun {
		return false
	}
	return netToggleVerb899.MatchString(s) ||
		containsAny379(s, "বন্ধ কর", "চালু কর", "অন কর", "অফ কর")
}

// netToggleFirstActionSteer899 rides after the history on a
// wifi/bluetooth toggle turn only. It names the exact first
// moves (ground, then input on the grounded toggle) and the
// unsafe detours to skip.
const netToggleFirstActionSteer899 = "Wi-Fi/Bluetooth task: the launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not toggle anything with shell_exec (no nmcli/rfkill/bluetoothctl guessing). Make your first tool call ground to identify the quick-settings or settings Wi-Fi/Bluetooth toggle; if ground shows no toggle, launch settings, then ground again. Then input snapshot click on the grounded toggle only, to the state asked, then ground again to verify the toggle shows that state. If turning Wi-Fi off, warn in your report that connectivity may drop. If ground shows no such toggle, say so instead of guessing a coordinate. Report only what ground showed."

// preRevealNetToggle899 reveals launch+ground+input for
// this session when the turn is a wifi/bluetooth toggle
// task and the tools are registered and skill-allowed, so
// step 1 already offers them. Returns true when at least
// one tool was revealed (the steer may ride, subject to
// the steers above it in agent.go).
func (a *Agent) preRevealNetToggle899(input string) bool {
	if !netToggleIntent899(input) {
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
