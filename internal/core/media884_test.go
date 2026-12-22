package core

import "testing"

// r884 mediasub884: subtitle/caption toggle follow-ups after a
// video plays ("video te subtitle on koro", "turn on subtitles
// for the video", "ভিডিওতে সাবটাইটেল অন করো") armed no
// pre-reveal intent at main cbf6b323 — mediaControlVerb581 had
// no subtitle/caption class, browserIntent379 needs an
// open/click/type verb — so step 1 offered neither browser nor
// input/ground/launch.
func TestMedia884SubtitleCaptionArms(t *testing.T) {
	yes := []string{
		"video te subtitle on koro",
		"gan tar subtitle off koro",
		"youtube video te captions on koro",
		"turn on subtitles for the video",
		"turn off captions on the song video",
		"spotify video te subtitle dao",
		"ভিডিওতে সাবটাইটেল অন করো",
		"গানটায় সাবটাইটেল চালু করো",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
	}
	no := []string{
		"subtitle on koro",
		"video te subtitle on koro na",
		"don't turn on subtitles for the video",
		"never enable captions on the video",
		"how to turn on subtitles on a youtube video",
		"video tar subtitle file download koro",
		"ভিডিওতে সাবটাইটেল অন করো না",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("gan ta repeat koro") {
		t.Error("r882 repeat leg regressed")
	}
}
