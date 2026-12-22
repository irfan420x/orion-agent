package core

import "testing"

// r883 mediafull883: media fullscreen follow-ups ("youtube
// video ta fullscreen koro", "ভিডিওটা ফুলস্ক্রিন করো") armed no
// pre-reveal intent at main cbf6b323 — winstate587 excludes
// media nouns claiming mediacontrol581/browser own media
// fullscreen, but mediaControlVerb581 had no fullscreen class
// and browserIntent379 needs an open/click/type verb — so
// step 1 offered neither browser nor input/ground/launch.
func TestMedia883FullscreenArms(t *testing.T) {
	yes := []string{
		"youtube video ta fullscreen koro",
		"video ta full screen koro",
		"fullscreen koro video ta",
		"make the video fullscreen",
		"gan ta fullscreen e dao",
		"spotify e video ta fullscreen koro",
		"ভিডিওটা ফুলস্ক্রিন করো",
		"গানটা ফুল স্ক্রিন করো",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
	}
	no := []string{
		"fullscreen koro",
		"terminal ta fullscreen koro",
		"video ta fullscreen koro na",
		"don't fullscreen the video",
		"don't make the video fullscreen",
		"never fullscreen the song",
		"how to fullscreen a video on youtube",
		"ভিডিওটা ফুলস্ক্রিন করো না",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	// Earlier legs stay: play arms play, pause/repeat arm
	// control, named-app fullscreen stays winstate587's.
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("gan ta repeat koro") {
		t.Error("r882 repeat leg regressed")
	}
	if !winStateIntent587("terminal ta fullscreen koro") {
		t.Error("winstate587 leg regressed")
	}
}
