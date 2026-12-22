package core

import "testing"

// r886 mediaqual886: video-quality follow-ups ("youtube video
// ta 720p te koro", "set the video quality to 1080p",
// "ভিডিওটা ৭২০পি তে করো") armed no pre-reveal intent at main
// 91dae80b — mediacontrol581 had no quality/resolution class,
// mediaplay580 needs a play verb, browserIntent379 needs an
// open/click/type verb, computerUseIntent561 needs desktop
// ctx — so step 1 offered neither browser nor
// input/ground/launch. ("video quality barhao" already armed
// via barhao+video; the gap is resolution/quality-set shapes.)
func TestMedia886QualityArms(t *testing.T) {
	yes := []string{
		"youtube video ta 720p te koro",
		"video ta 1080p koro",
		"video quality ta 480p koro",
		"set the video quality to 1080p",
		"change the youtube quality to 720p",
		"music video ta 360p koro",
		"video ta hd koro",
		"ভিডিওটা ৭২০পি তে করো",
		"ভিডিও কোয়ালিটি ৪৮০পি করো",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
	}
	no := []string{
		"720p te koro",
		"quality ta barhao",
		"photo quality ta 720p koro",
		"camera quality 1080p koro",
		"video ta 720p koro na",
		"don't change the video quality",
		"never set the song quality to 720p",
		"how to change video quality on youtube",
		"ভিডিও কোয়ালিটি করো না",
		"ভিডিওটা ৭২০পি তে করো না",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	// Earlier legs stay: play arms play, pause/fullscreen arm
	// control.
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("youtube video ta fullscreen koro") {
		t.Error("r883 fullscreen leg regressed")
	}
}
