package core

import (
	"context"
	"testing"
)

// r581 mediacontrol581: after the acceptance song plays, the
// control follow-ups (bondho/pause/volume) fell through
// browserIntent379, computerUseIntent561 and mediaPlayIntent580
// verb lists, so step 1 offered neither browser nor
// input/ground/launch.
func TestMediaControl581IntentTable(t *testing.T) {
	yes := []string{
		"gan ta bondho koro",
		"গানটা থামাও",
		"pause the song",
		"youtube e gan ta pause koro",
		"video ta thamau",
		"stop the music",
		"volume barhao",
		"gan er sound komao",
		"mute the video",
		"next song",
		"porer gan ta dao",
	}
	no := []string{
		"ekta bangla gan chalao",
		"play a Bengali song on youtube",
		"stop",
		"bondho koro",
		"who sang this song?",
		"gan er lyrics dao",
		"download this song",
		"what is 17*23+5?",
		"explain how music streaming works",
	}
	for _, s := range yes {
		if !mediaControlIntent581(s) {
			t.Errorf("want media-control intent: %q", s)
		}
		// The gap this slice closes: no earlier intent arms.
		if browserIntent379(s) || computerUseIntent561(s) || mediaPlayIntent580(s) {
			t.Errorf("control phrase already armed an earlier intent: %q", s)
		}
	}
	for _, s := range no {
		if mediaControlIntent581(s) {
			t.Errorf("want no media-control intent: %q", s)
		}
	}
}

func TestMediaControl581NonControlTurnUnchanged(t *testing.T) {
	a := deferralTestAgent(t)
	if _, err := a.Run(context.Background(), "who sang this song?"); err != nil {
		t.Fatal(err)
	}
	defs := defNameSet(a.toolDefinitions())
	for _, name := range []string{"browser", "input", "ground", "launch"} {
		if defs[name] {
			t.Fatalf("non-control turn must not pre-reveal %s", name)
		}
	}
}
