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
	// r895 volspell895: baraw/komaw spellings (bright894
	// residual) — "volume baraw" armed nothing at main
	// e79afaaf, only barhao/komao matched. Negation for the
	// volume-verb class: mediaNegControl672 never covered
	// barhao/komao either, so the neg regex covers all
	// four spellings. Bare "baraw na" is pleading, not
	// negation (media672 chalao-na rule), so it still arms.
	mediaControlVerb581 = regexp.MustCompile(`\b(?:pause|stop|mute|unmute|resume|bondho|thamau|thamao|barhao|baraw|komao|komaw|next|porer|previous)\b`)
	mediaControlNoun581 = regexp.MustCompile(`\b(?:gan|song|songs|music|video|volume|sound|youtube|spotify|playlist)\b`)
	mediaVolNeg895      = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:barhao|baraw|komao|komaw)\b|\b(?:barhao|baraw|komao|komaw)\s+(?:koro|koris|korish|korio)\s+na\b`)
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
	// r884 mediasub884: subtitle/caption toggle follow-ups
	// ("video te subtitle on koro", "turn on subtitles for
	// the video") armed nothing at main cbf6b323 — no
	// subtitle/caption class existed in any pre-reveal
	// intent. Bare "cc" excluded (email ambiguity).
	// Negation mirrors seek880.
	mediaSubVerb884 = regexp.MustCompile(`\b(?:subtitles?|captions?)\b`)
	mediaSubNeg884  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:subtitles?|captions?)\b|\b(?:subtitles?|captions?)(?:\s+\w+){0,3}?\s+(?:koro|koris|korish|korio)\s+na\b`)
	// r885 mediapip885: picture-in-picture / miniplayer
	// follow-ups ("youtube video ta miniplayer e nao",
	// "ভিডিওটা মিনিপ্লেয়ারে নাও") armed nothing at main
	// 91dae80b — no pip/miniplayer class existed in any
	// pre-reveal intent. Negation mirrors seek880; BN
	// নাও না / করো না shapes are in the containsAny list.
	mediaPipVerb885 = regexp.MustCompile(`\b(?:mini[\s-]?player|picture[\s-]+in[\s-]+picture|pip)\b`)
	mediaPipNeg885  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:mini[\s-]?player|picture[\s-]+in[\s-]+picture|pip)\b|\b(?:mini[\s-]?player|picture[\s-]+in[\s-]+picture|pip)\s+(?:e\s+)?(?:nao|dao|koro|koris|korish|korio)\s+na\b`)
	// r886 mediaqual886: video-quality follow-ups ("youtube
	// video ta 720p te koro", "set the video quality to
	// 1080p", "ভিডিওটা ৭২০পি তে করো") armed nothing at main
	// 91dae80b — no quality/resolution class existed in any
	// pre-reveal intent. Media noun still required, so bare
	// "720p te koro" / photo/camera quality keep today's
	// path. Negation mirrors seek880.
	mediaQualVerb886 = regexp.MustCompile(`\b(?:quality|\d{3,4}p|4k|full[\s-]?hd|hd)\b`)
	mediaQualNeg886  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:quality|\d{3,4}p|4k|hd)\b|\b(?:quality|\d{3,4}p|4k|hd)(?:\s+\w+){0,3}?\s+(?:koro|koris|korish|korio)\s+na\b|(?:১৪৪|২৪০|৩৬০|৪৮০|৭২০|১০৮০)পি(?:\s+\S+){0,2}?\s+করো না`)
	// r887 mediaspeed887: playback-speed follow-ups ("gan ta
	// slow koro", "set the video speed to 1.5x", "ভিডিওটা
	// ২x স্পিডে চালাও") armed nothing at main 91dae80b — no
	// speed/rate/slow class existed in any pre-reveal intent,
	// and the chalao shapes armed mediaPlayIntent580 + the
	// deterministic chain instead (restart search). Bare
	// "slow" is excluded (adjective: "ekta slow gan chalao"
	// stays a play ask); slow needs down/kor* next to it.
	// Media noun still required, so internet/download speed
	// keep today's path. Negation mirrors seek880.
	mediaSpeedVerb887 = regexp.MustCompile(`\b(?:speed|playback\s+rate|slow\s+down|slower|faster|slow\s+(?:koro|kor|kore|korte))\b`)
	mediaSpeedNeg887  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:speed|slow|faster|slower)\b|\b(?:speed|slow|faster|slower)(?:\s+\w+){0,3}?\s+(?:koro|koris|korish|korio|chalio)\s+na\b`)
	// r891 medialib891: library follow-ups ("gan ta like
	// koro", "gan ta playlist e save koro", "queue the
	// song", "গানটা লাইক করো") armed nothing at main
	// 7808bc0e — no like/save/queue class existed in any
	// pre-reveal intent. Bare "like koro" (no media noun)
	// and file saves (no playlist/queue/watch-later
	// target) keep today's path; statements ("i like this
	// song") and negations never arm.
	mediaLibVerb891 = regexp.MustCompile(`\blike\s+(?:koro|kor|dao|de|button|the|this|that)\b|\bqueue\s+(?:the|this|that|koro|kor|te)\b|\b(?:save|add)\b[^.]{0,40}?\b(?:playlist|queue|watch\s+later)\b|\b(?:playlist|queue|watch\s+later)\b[^.]{0,30}?\b(?:save|add)\b`)
	mediaLibNeg891  = regexp.MustCompile(`\b(?:i|we|they|he|she|you)\s+(?:really\s+|also\s+)?like\b|\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:like|save|add|queue)\b|\b(?:like|save|add|queue)(?:\s+\w+){0,4}?\s+(?:koro|koris|korish|korio)\s+na\b`)
	// r898 mediaengage898: engage follow-ups ("channel ta
	// subscribe koro", "video te comment lekho", "gan ta
	// share koro", "চ্যানেলটা সাবস্ক্রাইব করো") armed
	// nothing at main e2e96d12 — no subscribe/comment/
	// share class existed in any pre-reveal intent and
	// the noun set had no channel. The verb needs an
	// action word after it, so statements ("i subscribed
	// to the channel", "comments gula dekhao", "share
	// price") never arm; a media noun or channel is
	// required, so bare verbs and file shares keep
	// today's path. Unsubscribe is not media-engage (F18: no
	// account word-steer owns it either; provider decides):
	// \bsubscribe cannot match inside "unsubscribe".
	mediaEngageVerb898 = regexp.MustCompile(`\b(?:subscribe|comment|share)\s+(?:koro|kor|dao|de|lekho|likho|to|on|the|this|that)\b`)
	mediaEngageNoun898 = regexp.MustCompile(`\b(?:gan|song|songs|music|video|youtube|spotify|playlist|channel)\b`)
	mediaEngageNeg898  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,12}?(?:subscribe|comment|share)\b|\b(?:subscribe|comment|share)(?:\s+\w+){0,4}?\s+(?:koro|koris|korish|korio)\s+na\b`)
)

// mediaLibArm891 reports whether lowercased s is a library
// follow-up (like / save-or-add to playlist, queue or
// watch-later / queue) on named media or a named library
// target. Statement and negated shapes return false.
func mediaLibArm891(s string) bool {
	verb := mediaLibVerb891.MatchString(s) ||
		containsAny379(s, "লাইক কর", "লাইক দা", "প্লেলিস্টে সেভ",
			"প্লেলিস্টে যোগ", "প্লেলিস্টে অ্যাড", "কিউতে যোগ",
			"কিউতে অ্যাড", "ওয়াচ লেটারে সেভ", "ওয়াচ লেটারে যোগ")
	if !verb {
		return false
	}
	if mediaLibNeg891.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "লাইক করো না", "লাইক কোরো না",
			"সেভ করো না", "যোগ করো না") {
		return false
	}
	return mediaControlNoun581.MatchString(s) ||
		containsAny379(s, "গান", "মিউজিক", "ভিডিও", "ভলিউম",
			"ইউটিউব", "স্পটিফাই", "প্লেলিস্ট", "কিউ",
			"queue", "watch later")
}

// mediaEngageArm898 reports whether lowercased s is an
// engage follow-up (subscribe / comment / share) on named
// media or a named channel. Statement and negated shapes
// return false.
func mediaEngageArm898(s string) bool {
	verb := mediaEngageVerb898.MatchString(s) ||
		containsAny379(s, "সাবস্ক্রাইব কর", "কমেন্ট কর",
			"কমেন্ট লেখ", "শেয়ার কর")
	if !verb {
		return false
	}
	if mediaEngageNeg898.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "সাবস্ক্রাইব করো না", "কমেন্ট করো না",
			"শেয়ার করো না") {
		return false
	}
	return mediaEngageNoun898.MatchString(s) ||
		containsAny379(s, "গান", "মিউজিক", "ভিডিও",
			"ইউটিউব", "স্পটিফাই", "চ্যানেল")
}

// mediaSpeedArm887 reports whether lowercased s is a
// playback-speed follow-up on named media. It also disarms
// mediaPlayIntent580 (mediaplay580.go) so the chalao shapes
// ride the control steer, not the play chain. Negated speed
// asks return false, leaving a following play ask armed.
func mediaSpeedArm887(s string) bool {
	verb := mediaSpeedVerb887.MatchString(s) ||
		containsAny379(s, "স্পিড", "স্লো কর", "ধীরে কর")
	if !verb {
		return false
	}
	if mediaSpeedNeg887.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "স্পিডে চালিও না", "স্পিড করো না",
			"স্লো করো না", "স্পিড বাড়িও না", "ধীরে করো না") {
		return false
	}
	return mediaControlNoun581.MatchString(s) ||
		containsAny379(s, "গান", "মিউজিক", "ভিডিও", "ভলিউম", "ইউটিউব", "স্পটিফাই", "প্লেলিস্ট")
}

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
	if mediaVolNeg895.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaSeekNeg880.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaRepeatNeg882.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaFullNeg883.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaSubNeg884.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaPipNeg885.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaQualNeg886.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		mediaSpeedNeg887.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "এগিও না", "পিছিও না", "স্কিপ করো না",
			"রিপিট করো না", "শাফল করো না", "লুপ করো না",
			"ফুলস্ক্রিন করো না", "ফুল স্ক্রিন করো না",
			"সাবটাইটেল অন করো না", "সাবটাইটেল চালু করো না",
			"সাবটাইটেল অফ করো না", "মিনিপ্লেয়ারে নাও না", "মিনিপ্লেয়ার করো না",
			"পিকচার ইন পিকচার করো না", "কোয়ালিটি করো না", "কোয়ালিটি বদলিও না",
			"স্পিডে চালিও না", "স্পিড করো না", "স্লো করো না",
			"স্পিড বাড়িও না", "ধীরে করো না") {
		return false
	}
	verb := mediaControlVerb581.MatchString(s) || mediaSeekVerb880.MatchString(s) ||
		mediaRepeatVerb882.MatchString(s) || mediaFullVerb883.MatchString(s) ||
		mediaSubVerb884.MatchString(s) || mediaPipVerb885.MatchString(s) ||
		mediaQualVerb886.MatchString(s) || mediaSpeedArm887(s) ||
		mediaLibArm891(s) || mediaEngageArm898(s) ||
		containsAny379(s, "থামাও", "বন্ধ কর", "পরের", "ভলিউম বাড়া", "ভলিউম কমা", "শব্দ বাড়া", "শব্দ কমা",
			"এগাও", "পিছাও", "স্কিপ কর", "রিপিট কর", "লুপ কর", "শাফল কর",
			"ফুলস্ক্রিন", "ফুল স্ক্রিন",
			"সাবটাইটেল অন", "সাবটাইটেল চালু", "সাবটাইটেল অফ",
			"ক্যাপশন অন", "ক্যাপশন চালু", "ক্যাপশন অফ",
			"মিনিপ্লেয়ার", "পিকচার ইন পিকচার",
			"কোয়ালিটি", "১৪৪পি", "২৪০পি", "৩৬০পি", "৪৮০পি", "৭২০পি", "১০৮০পি")
	if !verb {
		return false
	}
	// r891: the library arm already required a media noun
	// or a playlist/queue/watch-later target, so it does
	// not need the noun check below ("save this to watch
	// later" carries no media noun). r898: the engage arm
	// likewise already required a media noun or channel.
	if mediaLibArm891(s) || mediaEngageArm898(s) {
		return true
	}
	return mediaControlNoun581.MatchString(s) ||
		containsAny379(s, "গান", "মিউজিক", "ভিডিও", "ভলিউম", "ইউটিউব", "স্পটিফাই", "প্লেলিস্ট")
}

// mediaControlFirstActionSteer581 rides after the history on a
// media-control turn only. It names the exact first move (act
// on the already-playing page/window) and the detours to skip.
const mediaControlFirstActionSteer581 = "Media control task: the browser, launch, ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not probe with shell_exec first. Make your first tool call the control action itself on the already-playing page or window (browser snapshot/click the pause, next, volume, seek/skip, repeat/loop/shuffle, fullscreen, subtitle/caption, miniplayer/picture-in-picture, quality/resolution, playback-speed, like/save-to-playlist-queue-watch-later or subscribe/comment/share control, or ground then input snapshot click/key on what ground showed) — do not restart the song or open a new search unless asked. For a comment, type only the text the owner gave; if no comment text was given, ask instead of inventing one. Verify the new playback state (paused/stopped/volume/next track/seek position/repeat-loop-shuffle/fullscreen/subtitle-caption/miniplayer-pip/quality-resolution/playback speed/liked-saved-queued/subscribed-commented-shared) before answering."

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
