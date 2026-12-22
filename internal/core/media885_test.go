package core

import "testing"

// r885 mediapip885: picture-in-picture / miniplayer
// follow-ups ("youtube video ta miniplayer e nao", "video ta
// picture in picture koro", "ভিডিওটা মিনিপ্লেয়ারে নাও") armed
// no pre-reveal intent at main 91dae80b — mediacontrol581
// classes are pause/stop/volume/next/seek/repeat/fullscreen,
// no pip/miniplayer class existed, browserIntent379 needs an
// open/click/type verb and winstate587 excludes media nouns,
// so step 1 offered neither browser nor input/ground/launch.
func TestMedia885PipArms(t *testing.T) {
	yes := []string{
		"youtube video ta miniplayer e nao",
		"video ta picture in picture koro",
		"video ta pip koro",
		"put the video in picture-in-picture",
		"gan ta mini player e dao",
		"spotify video ta miniplayer koro",
		"ভিডিওটা মিনিপ্লেয়ারে নাও",
		"গানটা পিকচার ইন পিকচার করো",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
	}
	no := []string{
		"miniplayer koro",
		"terminal ta pip koro",
		"video ta miniplayer koro na",
		"don't put the video in picture in picture",
		"never miniplayer the song",
		"how to miniplayer a video on youtube",
		"ভিডিওটা মিনিপ্লেয়ারে নাও না",
		"video ta download kore miniplayer e nao",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	// Earlier legs stay: play arms play, pause/fullscreen arm
	// control, named-app fullscreen stays winstate587's.
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("youtube video ta fullscreen koro") {
		t.Error("r883 fullscreen leg regressed")
	}
	if !winStateIntent587("terminal ta fullscreen koro") {
		t.Error("winstate587 leg regressed")
	}
}
