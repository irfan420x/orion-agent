package core

import "testing"

// r882 mediarepeat882: repeat/loop/shuffle follow-ups after a
// song plays ("gan ta repeat koro", "loop e dao gan ta",
// "shuffle koro playlist ta") armed no pre-reveal intent at
// main 9a95914e — mediaControlVerb581 had no repeat class and
// mediaControlNoun581 had no playlist — so step 1 offered
// neither browser nor input/ground/launch.
func TestMedia882RepeatLoopShuffleArms(t *testing.T) {
	yes := []string{
		"gan ta repeat koro",
		"repeat the song",
		"loop e dao gan ta",
		"video ta loop koro",
		"shuffle koro playlist ta",
		"spotify e shuffle on koro",
		"গানটা রিপিট করো",
		"প্লেলিস্টটা শাফল করো",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
	}
	no := []string{
		"repeat koro",
		"gan ta repeat koro na",
		"don't repeat the song",
		"how to repeat a song on youtube",
		"never shuffle the playlist",
		"repeat after me",
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
	// Earlier legs stay byte-identical: plain play still arms
	// play, plain pause still arms control.
	if !mediaPlayIntent580("ekta bangla gan chalao") {
		t.Error("play leg regressed")
	}
	if !mediaControlIntent581("gan ta bondho koro") {
		t.Error("r581 control leg regressed")
	}
	if !mediaControlIntent581("gan ta skip koro") {
		t.Error("r880 seek leg regressed")
	}
}
