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
	// r874: roman listen-ask verbs (want-to-listen / will-listen).
	mediaListen874 = regexp.MustCompile(`\b(?:shunte\s+chai|shunbo|shunmu)\b`)
)

// r672 media672: negation/how/mention/multi-intent guard.
// Root cause: mediaPlayIntent580 armed the deterministic chain
// (armMediaChain583 -> mediafinal623 final ends the turn) on
// any play-verb+media-noun, so "don't play a song", "how to
// play a song on youtube" and "play a song and set a reminder"
// hijacked the turn / dropped the second leg — the false-arm
// class Vega 8f625cf4 FIX2 caught in weather663. Pure core.
// Verb-specific negation: "gan chalao, bondho korio na" still
// plays; Banglish urging "chalao na" is pleading, not negation
// (negation is chalio/korio na), so bare "na" never disarms.
// r678 media678: Vega 5260c25e FIX1-3 — the 672 form-list let
// same-class variants arm: curly don’t, koro/koris-na, BN
// প্লে করো না, >2-word negation spans, how should/would, BN
// কেমন করে, split ki vabe, non-initial did-you, BN অ্যালার্ম
// and generic second legs (and set a timer / tell me the
// time / ar khobor bolo). Negation span widens to 5 words; a
// comma breaks it, so "never mind, play..." stays armed.
// Multi-leg now guards control too (same dropped-leg class).
// Weather-song collocation is stripped before the multi
// check so "play the weather song" arms (672 residual).
// r685 media685: Vega 4eb0d19d FIX1-3 — >5-word negation spans
// and korish/korisna, colloquial kemne/কেমনে/কী করে, when-will
// and translate/said/quoted mention, then/tarpor/তারপর second
// legs and BN আর…বলো leg (whitespace-আর so আরেকটা still arms).
// Span widens to 12 words; a comma still breaks it.
var (
	mediaNegPlay672     = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:play|chalao|bajao|lagao|shunao)\b|\bno\s+(?:song|songs|music|gan)\b|\b(?:chalio|bajio|lagio|shunio)\s+na\b|\b(?:play|chalao|bajao|lagao|shunao)\s+(?:koro|koris|korish|korio)\s+na\b|\b(?:play|chalao|bajao|lagao|shunao)\s+(?:korisna|korishna)\b|\b(?:shunte|play|chalate|bajate)\s+(?:korte\s+)?chai\s+na\b`)
	mediaNegControl672  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:pause|stop|mute|resume|bondho|thamau|thamao)\b|\b(?:bondho|pause|stop|thamau|thamao|mute|resume)\s+(?:koro|koris|korish|korio)\s+na\b|\b(?:bondho|pause|stop|thamau|thamao|mute|resume)\s+(?:korisna|korishna)\b|\b(?:thamau|thamao|bondho)\s+na\b`)
	mediaHow672         = regexp.MustCompile(`\bhow\s+(?:to|do|does|can|should|would|could|shall)\b|\b(?:kivabe|kibhabe|ki\s+vabe|ki\s+bhabe|kemon\s+kore|kemon\s+vabe|kemne|kemone|ki\s+kore)\b|\bwhat\s+does\b.*\bmean\b|\bmeaning\s+of\b|\b(?:did|have)\s+you\b|\bwhy\s+did\s+you\b|\bwhen\s+(?:will|would|can|could|do|does|did)\s+you\b|\btranslate\b|\b(?:he|she|they)\s+said\b|["“][^"”]*(?:play|chalao|bajao)[^"”]*["”]`)
	mediaMulti672       = regexp.MustCompile(`\b(?:reminder|remind|alarm|weather|download|timer|message|khobor|news|email)\b|\btell\s+me\b|\b(?:and|ar)\s+(?:set|send|tell|show|call|text|search|open|write|read|check|bolo|dao|deo|pathao|likho|dekhao|janio|janau)\b|\b(?:then|tarpor|tar\s+pore|erpor|er\s+pore)\b|এবং[^,]*?(?:দাও|বলো|পাঠাও|জানাও|করো)|(?:^|\s)আর\s[^,]*?(?:দাও|বলো|পাঠাও|জানাও|করো|দেখাও)`)
	mediaWeatherSong678 = regexp.MustCompile(`\bweather\s+(?:song|songs|music|video|gan)\b`)
)

// mediaDisarm672 reports whether a media-shaped ask must keep
// the model path instead of the deterministic chain/steer.
func mediaDisarm672(s string, play bool) bool {
	s = strings.ReplaceAll(s, "’", "'")
	sMulti := mediaWeatherSong678.ReplaceAllString(s, "")
	sMulti = strings.ReplaceAll(sMulti, "আবহাওয়ার গান", "")
	if mediaHow672.MatchString(s) || mediaMulti672.MatchString(sMulti) ||
		containsAny379(sMulti, "কীভাবে", "কিভাবে", "কেমন করে", "কেমনভাবে",
			"কেমনে", "কী করে", "কি করে", "অনুবাদ", "তারপর",
			"মানে কি", "রিমাইন্ডার", "অ্যালার্ম", "টাইমার", "খবর", "মেসেজ",
			"মনে করিয়ে", "mone koriye", "mone korie", "আবহাওয়া",
			"abhawa", "ডাউনলোড") {
		return true
	}
	if play {
		return mediaNegPlay672.MatchString(s) ||
			containsAny379(s, "চালিও না", "বাজিও না", "চালাতে হবে না",
				"বাজাতে হবে না", "শুনতে চাই না", "গান চাই না",
				"প্লে করো না", "প্লে কোরো না", "প্লে করিস না")
	}
	return mediaNegControl672.MatchString(s) ||
		containsAny379(s, "বন্ধ করো না", "থামিও না", "বন্ধ কোরো না",
			"থামাও না", "বন্ধ করিস না", "পজ করো না")
}

// mediaPlayIntent580 reports whether input asks to play media
// (a song/music/video, typically on YouTube), as opposed to
// asking about, writing, or downloading it. Narrow on purpose:
// a false positive costs four tool definitions plus the steer;
// a false negative keeps today's tool_search path.
func mediaPlayIntent580(input string) bool {
	s := strings.ToLower(input)
	if containsAny379(s, "lyrics", "লিরিক") || mediaDisarm672(s, true) {
		return false
	}
	// r887 mediaspeed887: a playback-speed follow-up with a
	// play verb ("video ta 1.5x speed e chalao") is a control
	// turn on the playing media, not a new play — disarm so
	// the deterministic chain never restart-searches the
	// speed words and the control steer owns the turn.
	if mediaSpeedArm887(s) {
		return false
	}
	// r874 medialisten874: the natural listen ask ("gan shunte
	// chai", "গান শুনতে চাই", "gan shunbo") carried no play verb
	// and never armed. Negation ("shunte chai na" / "শুনতে চাই
	// না") is already disarmed above; how/multi guards apply.
	verb := mediaVerb580.MatchString(s) || mediaListen874.MatchString(s) ||
		containsAny379(s, "চালাও", "বাজাও", "লাগাও", "শোনাও", "প্লে কর",
			"শুনতে চাই", "শুনবো", "শুনব")
	if !verb {
		return false
	}
	if mediaNoun580.MatchString(s) ||
		containsAny379(s, "গান", "মিউজিক", "ভিডিও") {
		return true
	}
	// "youtube e eta chalao" — platform plus play verb is
	// enough even with no media noun. r878: Spotify is the
	// same platform class ("spotify e eta chalao").
	return strings.Contains(s, "youtube") || strings.Contains(s, "ইউটিউব") ||
		mediaSpotify878(s)
}

// r878 spotifyplay878: explicit Spotify mention. The media
// lane's platform model was YouTube-only, so "spotify e ekta
// bangla gan chalao" armed the deterministic YouTube chain
// (query even searched "spotify bangla") and rode the YouTube
// steer — the turn could end with a YouTube verdict for a
// Spotify ask. Spotify asks keep the pre-reveal, disarm the
// chain (mediachain583.go) and ride the Spotify steer below.
// Pure core (regexp/strings only — Windows-ready).
var mediaSpotifyWord878 = regexp.MustCompile(`\bspotify\b`)

func mediaSpotify878(input string) bool {
	s := strings.ToLower(input)
	return mediaSpotifyWord878.MatchString(s) ||
		strings.Contains(s, "স্পটিফাই")
}

// mediaPlaySteer878 picks the first-action steer for a
// media-play turn: Spotify asks get the Spotify steer, every
// other ask keeps the r580 YouTube steer byte-identical.
func mediaPlaySteer878(input string) string {
	if mediaSpotify878(input) {
		return mediaPlaySpotifySteer878
	}
	return mediaPlayFirstActionSteer580
}

const mediaPlaySpotifySteer878 = "Media task (Spotify): the browser, launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not probe or start programs with shell_exec or search with web_search first. The owner asked for Spotify, not YouTube: make your first tool call ONE browser navigate to Spotify search for the requested song, then snapshot and click the matching track's play control. Verify the track title/artist and that playback actually started before answering; if Spotify asks to log in, follow the account/login path instead of switching to YouTube. If the browser path is unavailable, launch the browser/app, ground to see its elements, then input snapshot click/type on what ground showed."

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
