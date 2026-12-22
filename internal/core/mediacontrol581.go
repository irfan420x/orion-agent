package core

// r581 Lane A mediacontrol581: media-control planning gap
// (claim 6ec417d5). After the acceptance song plays, the
// natural follow-ups fell through every pre-reveal intent at
// mediaplay580 72d45d3b:
//   - browserIntent379: youtube is webCtx, but its verb list
//     has no pause/bondho/thamau, so "youtube e gan ta pause
//     koro" is false.
//   - computerUseIntent561: ctx needs app/window/screen/
//     desktop/laptop/firefox/chromium/chrome, so "gan ta
//     bondho koro" and "volume barhao" are false.
//   - mediaPlayIntent580: verbs are play-only, so control
//     turns never arm the media bundle.
// Step 1 therefore offered neither browser nor input/ground/
// launch for a one-action control turn, and the first steps
// were tool_search detours by construction.
//
// Fix, same pattern as r379/r549/r561/r580: a pure
// media-control intent core (strings/regexp only —
// Windows-ready, no OS layer) plus thin wiring in agent.go.
// A control turn pre-reveals browser and the desktop bundle
// before step 1 and rides ONE first-action steer. A media
// noun/platform is required, so bare "stop" / "bondho koro"
// (task/app control, ambiguous) keep today's path, and play
// turns stay owned by mediaplay580. Non-control turns are
// byte-identical: no reveal, no steer.

import (
	"regexp"
	"strings"
)

// Latin control verbs/nouns match on word boundaries so
// "stopwatch" or "soundtrack" never arm; Bengali forms match
// as substrings.
var (
	mediaControlVerb581 = regexp.MustCompile(`\b(?:pause|stop|mute|unmute|resume|bondho|thamau|thamao|barhao|komao|next|porer|previous)\b`)
	mediaControlNoun581 = regexp.MustCompile(`\b(?:gan|song|songs|music|video|volume|sound|youtube|spotify|playlist)\b`)
	// r880 mediaseek880: seek/skip follow-ups ("gan ta 30
	// second agao", "gan ta skip koro", "rewind the song")
	// armed nothing at main 66ffc788 — no seek/skip class
	// existed in any pre-reveal intent. Bare "forward" is
	// excluded (share/forward ambiguity); "fast forward"
	// and "seek forward" are the seek shapes.
	mediaSeekVerb880 = regexp.MustCompile(`\b(?:seek|rewind|skip|agao|agaw|pichao|pichaw|fast[\s-]+forward)\b`)
	// Negation for the new class only (r672 covers the old
	// verbs): "skip koro na" / "don't skip the song" keep
	// today's path.
	mediaSeekNeg880 = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:seek|rewind|skip|agao|pichao)\b|\b(?:seek|rewind|skip|agao|agaw|pichao|pichaw)\s+(?:koro|koris|korish|korio)\s+na\b|\b(?:agao|pichao)\s+na\b`)
	// r882 mediarepeat882: repeat/loop/shuffle follow-ups
	// ("gan ta repeat koro", "shuffle koro playlist ta")
	// armed nothing at main 9a95914e — no repeat class and
	// no playlist noun existed. Negation mirrors seek880.
	mediaRepeatVerb882 = regexp.MustCompile(`\b(?:repeat|loop|shuffle)\b`)
	mediaRepeatNeg882  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:repeat|loop|shuffle)\b|\b(?:repeat|loop|shuffle)\s+(?:koro|koris|korish|korio)\s+na\b`)
	// r883 mediafull883: media fullscreen follow-ups
	// ("youtube video ta fullscreen koro", "ভিডিওটা
	// ফুলস্ক্রিন করো") armed nothing at main cbf6b323 —
	// winstate587 excludes media nouns claiming this lane
	// owns media fullscreen, but no fullscreen class
	// existed here and browserIntent379 needs an
	// open/click/type verb. Negation mirrors seek880.
	mediaFullVerb883 = regexp.MustCompile(`\b(?:fullscreen|full[\s-]+screen)\b`)
	mediaFullNeg883  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:fullscreen|full[\s-]+screen)\b|\b(?:fullscreen|full[\s-]+screen)\s+(?:koro|koris|korish|korio)\s+na\b`)
)

// mediaControlIntent581 reports whether input asks to control
// playing media (pause/stop/volume/next), as opposed to
// playing, asking about, or downloading it. Narrow on
// purpose: a false positive costs four tool definitions plus
// the steer; a false negative keeps today's tool_search path.
func mediaControlIntent581(input string) bool {
	s := strings.ToLower(input)
	if containsAny379(s, "lyrics", "লিরিক") || mediaDisarm672(s, false) {
		return false
	}
	if mediaSeekNeg880.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaRepeatNeg882.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaFullNeg883.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "এগিও না", "পিছিও না", "স্কিপ করো না",
			"রিপিট করো না", "শাফল করো না", "লুপ করো না",
			"ফুলস্ক্রিন করো না", "ফুল স্ক্রিন করো না") {
		return false
	}
	verb := mediaControlVerb581.MatchString(s) || mediaSeekVerb880.MatchString(s) ||
		mediaRepeatVerb882.MatchString(s) || mediaFullVerb883.MatchString(s) ||
		containsAny379(s, "থামাও", "বন্ধ কর", "পরের", "ভলিউম বাড়া", "ভলিউম কমা", "শব্দ বাড়া", "শব্দ কমা",
			"এগাও", "পিছাও", "স্কিপ কর", "রিপিট কর", "লুপ কর", "শাফল কর",
			"ফুলস্ক্রিন", "ফুল স্ক্রিন")
	if !verb {
		return false
	}
	return mediaControlNoun581.MatchString(s) ||
		containsAny379(s, "গান", "মিউজিক", "ভিডিও", "ভলিউম", "ইউটিউব", "স্পটিফাই", "প্লেলিস্ট")
}

// mediaControlFirstActionSteer581 rides after the history on a
// media-control turn only. It names the exact first move (act
// on the already-playing page/window) and the detours to skip.
const mediaControlFirstActionSteer581 = "Media control task: the browser, launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not probe with shell_exec first. Make your first tool call the control action itself on the already-playing page or window (browser snapshot/click the pause, next, volume, seek/skip, repeat/loop/shuffle or fullscreen control, or ground then input snapshot click/key on what ground showed) — do not restart the song or open a new search unless asked. Verify the new playback state (paused/stopped/volume/next track/seek position/repeat-loop-shuffle on/fullscreen) before answering."

// preRevealMediaControl581 reveals browser+input+ground+launch
// for this session when the turn is a media-control task and
// the tools are registered and skill-allowed, so step 1
// already offers the right tool and its fallback. Returns true
// when at least one tool was revealed (the steer may ride).
func (a *Agent) preRevealMediaControl581(input string) bool {
	if !mediaControlIntent581(input) {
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
