package core

// r580 Lane A mediaplay580: media-play planning gap (claim
// c8d6aa82). The Bengali-song acceptance shape fell through both
// pre-reveal intents at main b76f27d7:
//   - browserIntent379: youtube is webCtx, but its verb list has
//     no play/chalao/bajao/চালাও, so "youtube e gan chalao" and
//     "play a Bengali song on youtube" are false.
//   - computerUseIntent561: ctx needs app/window/screen/desktop/
//     laptop/firefox/chromium/chrome, so "ekta bangla gan chalao"
//     and "একটা বাংলা গান চালাও" are false.
// Step 1 therefore offered neither browser nor input/ground/
// launch, and the first steps were tool_search/skill/shell
// detours by construction (Irfan's real song task: 9 steps,
// 64,731 tokens, GNOME input fail, approval stall).
//
// Fix, same pattern as r379/r549/r561: a pure media-play intent
// core (strings/regexp only — Windows-ready, no OS layer) plus
// thin wiring in agent.go. A media turn pre-reveals browser and
// the desktop bundle (launch/ground/input fallback) before
// step 1 and rides ONE first-action steer naming the right tool
// first. Non-media turns are byte-identical: no reveal, no
// steer. Questions about a song, lyrics and download-only asks
// keep today's path (no play verb, or the lyrics exclusion).

import (
	"regexp"
	"strings"
)

// Latin media nouns/verbs match on word boundaries so "gandhi"
// or "display" never arm; Bengali forms match as substrings.
var (
	mediaNoun580 = regexp.MustCompile(`\b(?:gan|song|songs|music|video)\b`)
	mediaVerb580 = regexp.MustCompile(`\b(?:chalao|chalaw|bajao|bajaw|lagao|shunao|shonaw|play)\b`)
)

// mediaPlayIntent580 reports whether input asks to play media
// (a song/music/video, typically on YouTube), as opposed to
// asking about, writing, or downloading it. Narrow on purpose:
// a false positive costs four tool definitions plus the steer;
// a false negative keeps today's tool_search path.
func mediaPlayIntent580(input string) bool {
	s := strings.ToLower(input)
	if containsAny379(s, "lyrics", "লিরিক") {
		return false
	}
	verb := mediaVerb580.MatchString(s) ||
		containsAny379(s, "চালাও", "বাজাও", "লাগাও", "শোনাও", "প্লে কর")
	if !verb {
		return false
	}
	if mediaNoun580.MatchString(s) ||
		containsAny379(s, "গান", "মিউজিক", "ভিডিও") {
		return true
	}
	// "youtube e eta chalao" — platform plus play verb is
	// enough even with no media noun.
	return strings.Contains(s, "youtube") || strings.Contains(s, "ইউটিউব")
}

// mediaPlayFirstActionSteer580 rides after the history on a
// media-play turn only. It names the exact first move (browser
// YouTube search, then play the first matching result) and the
// detours that burned the real song task's steps, with the
// desktop bundle as the fallback path.
const mediaPlayFirstActionSteer580 = "Media task: the browser, launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not probe or start programs with shell_exec or search with web_search first. Make your first tool call ONE browser navigate to the YouTube results URL for the requested song (https://www.youtube.com/results?search_query=<song>): the system deterministically opens the first video result and verifies its title — do not snapshot, do not click a result yourself. Answer from the compact verdict it returns. If the browser path is unavailable, launch the browser/app, ground to see its elements, then input snapshot click/type on what ground showed."

// preRevealMediaPlay580 reveals browser+input+ground+launch for
// this session when the turn is a media-play task and the tools
// are registered and skill-allowed, so step 1 already offers
// the right tool and its fallback. Returns true when at least
// one tool was revealed (the steer may ride).
func (a *Agent) preRevealMediaPlay580(input string) bool {
	if !mediaPlayIntent580(input) {
		return false
	}
	var names []string
	for _, name := range []string{"browser", "input", "ground", "launch"} {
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
