package core

import "testing"

// r887 mediaspeed887: playback-speed follow-ups ("gan ta slow
// koro", "set the video speed to 1.5x") armed no pre-reveal
// intent at main 91dae80b — mediacontrol581 had no
// speed/rate/slow class, mediaplay580 needs a play verb,
// browserIntent379 needs an open/click/type verb,
// computerUseIntent561 needs desktop ctx — so step 1 offered
// neither browser nor input/ground/launch. Worse, the chalao
// shapes ("video ta 1.5x speed e chalao", "ভিডিওটা ২x
// স্পিডে চালাও") armed mediaPlayIntent580 + the deterministic
// chain (query "1.5x speed"): a speed adjustment on the
// playing video became a restart search. Speed follow-ups
// must arm control and disarm play; normal play (incl. the
// adjective shape "ekta slow gan chalao") stays armed.
func TestMedia887SpeedArms(t *testing.T) {
	yes := []string{
		"video ta 1.5x speed e chalao",
		"gan ta slow koro",
		"ভিডিওটা ২x স্পিডে চালাও",
		"set the video speed to 1.5x",
		"video ta 2x speed koro",
		"slow down the song",
		"gan ta faster koro",
		"set the video playback rate to 1.5",
		"গানটা স্লো করো",
		"ভিডিও স্পিড বাড়াও",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		if mediaPlayIntent580(s) {
			t.Errorf("speed follow-up must not arm play: %q", s)
		}
	}
	no := []string{
		"speed ta barhao",
		"slow koro",
		"internet speed ta barhao",
		"video download speed barhao",
		"don't change the video speed",
		"never slow down the song",
		"gan ta slow koro na",
		"ভিডিওটা স্পিডে চালিও না",
		"how to change video speed on youtube",
		"ekta slow gan chalao",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	// Earlier legs stay: play arms play (incl. slow as an
	// adjective), pause/seek/repeat/fullscreen arm control.
	// Subtitle/pip/quality legs live on staging 884/885/886,
	// not this main base — union must keep their pins.
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaPlayIntent580("ekta slow gan chalao") {
		t.Error("slow-adjective play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("gan ta skip koro") {
		t.Error("r880 seek leg regressed")
	}
	if !mediaControlIntent581("gan ta repeat koro") {
		t.Error("r882 repeat leg regressed")
	}
	if !mediaControlIntent581("youtube video ta fullscreen koro") {
		t.Error("r883 fullscreen leg regressed")
	}
}
