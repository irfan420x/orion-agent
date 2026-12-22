package core

// r894 Lane A bright894: display-brightness planning gap
// (claim a9703059). "brightness baraw" / "screen er alo
// komao" / "ব্রাইটনেস বাড়াও" fell through every pre-reveal
// intent at main e79afaaf:
//   - mediacontrol581: volume/sound + barhao/komao, but its
//     noun set has no brightness/alo.
//   - computerUseIntent561: ctx has screen, but its verb set
//     (click/type/open/kholo/launch/press/scroll) has no
//     baraw/komao/increase/decrease.
//   - applaunch582/appinput588/winclose585/winstate587: no
//     brightness noun or verb shape.
//   - shot549: explicitly excludes brightness/settings talk;
//     browser379 needs browser/web ctx.
// ground/input/launch are deferred, so step 1 offered none
// of them and the first steps were tool_search/skill/shell
// detours — a shell route risks brightnessctl/xrandr
// guessing at the wrong display. The safe path already
// exists: ground finds the quick-settings/settings
// brightness slider, input acts on the grounded element,
// ground verifies.
//
// Fix, same pattern as r379/r549/r561/r580/r582/r585/r588: a
// pure brightness intent core (strings/regexp only —
// Windows-ready, no OS layer) plus thin wiring in agent.go.
// A brightness turn pre-reveals launch+ground+input before
// step 1 and rides ONE first-action steer. Volume/media
// stays mediacontrol581-owned, settings-open stays
// applaunch582-owned, how-to/negations/bare alo (room light)
// and statements keep today's path. Non-brightness turns are
// byte-identical: no reveal, no steer.

import (
	"regexp"
	"strings"
)

// Latin nouns/verbs match on word boundaries so prose like
// "brightly" never arms on a substring; Bengali forms match
// as substrings.
var (
	brightNoun894   = regexp.MustCompile(`\bbrightness\b`)
	brightVerb894   = regexp.MustCompile(`\b(?:baraw|barhao|barao|komaw|komao|increase|decrease|raise|lower|full|maximum|max|minimum|min)\b`)
	brightPct894    = regexp.MustCompile(`\b\d{1,3}\s*(?:%|percent\b)`)
	brightNeg894    = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,6}?(?:increase|decrease|raise|lower|baraw|barhao|komaw|komao)\b|\b(?:baraw|barhao|komaw|komao|increase|decrease)\s+(?:koro|koris|korish|korio)\s+na\b|\b(?:baraw|barhao|komaw|komao)\s+na\b`)
	brightAloCtx894 = regexp.MustCompile(`\b(?:screen|display|laptop)\b`)
	brightAlo894    = regexp.MustCompile(`\balo\b`)
)

// brightnessIntent894 reports whether input asks to change
// the display brightness, as opposed to volume/media,
// opening settings, asking how, or stating a fact. Narrow on
// purpose: a false positive costs three tool definitions
// plus the steer; a false negative keeps today's tool_search
// path.
func brightnessIntent894(input string) bool {
	s := strings.ToLower(input)
	if brightNeg894.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "বাড়াও না", "কমাও না") {
		return false
	}
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"download", "install", "uninstall",
		"volume", "sound", "gan", "song", "music", "video",
		"youtube", "গান", "ভিডিও", "screenshot", "স্ক্রিনশট",
		"kholo", "খোলো", "bondho", "close") {
		return false
	}
	noun := brightNoun894.MatchString(s) ||
		containsAny379(s, "ব্রাইটনেস") ||
		((brightAloCtx894.MatchString(s) ||
			containsAny379(s, "স্ক্রিন", "ডিসপ্লে")) &&
			(brightAlo894.MatchString(s) || containsAny379(s, "আলো")))
	if !noun {
		return false
	}
	return brightVerb894.MatchString(s) ||
		brightPct894.MatchString(s) ||
		containsAny379(s, "বাড়াও", "বাড়া", "কমাও", "কমা", "ফুল")
}

// brightnessFirstActionSteer894 rides after the history on a
// brightness turn only. It names the exact first moves
// (ground, then input on the grounded slider) and the unsafe
// detours to skip.
const brightnessFirstActionSteer894 = "Brightness task: the launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not change brightness with shell_exec (no brightnessctl/xrandr/ddcutil guessing). Make your first tool call ground to identify the quick-settings or settings brightness slider; if ground shows no slider, launch settings, then ground again. Then input snapshot click/drag/key on the grounded slider only, to the level asked (or one step up/down when no level was named), then ground again to verify the slider moved. If ground shows no brightness control, say so instead of guessing a coordinate. Report only what ground showed."

// preRevealBrightness894 reveals launch+ground+input for this
// session when the turn is a brightness task and the tools
// are registered and skill-allowed, so step 1 already offers
// them. Returns true when at least one tool was revealed
// (the steer may ride, subject to the steers above it in
// agent.go).
func (a *Agent) preRevealBrightness894(input string) bool {
	if !brightnessIntent894(input) {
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
