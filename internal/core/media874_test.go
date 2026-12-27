package core

import "testing"

// r874 medialisten874: the natural Bengali listen ask
// ("gan shunte chai" / "গান শুনতে চাই" / "gan shunbo") carried
// no mediaVerb580 verb, so the deterministic chain never armed
// and step 1 detoured like the pre-580 song fail. Listen asks
// arm the media pre-reveal/steer; negation/how/multi stay disarmed.
// F19: no deterministic chain/query is armed from these words.
func TestMedia874ListenAskArms(t *testing.T) {
	yes := []string{
		"ami ekta bangla gan shunte chai",
		"ekta gan shunte chai",
		"gan shunbo",
		"ami arijit singh er gan shunte chai",
		"একটা বাংলা গান শুনতে চাই",
		"আমি গান শুনবো",
		"youtube e gan shunte chai",
	}
	for _, in := range yes {
		if !mediaPlayIntent580(in) {
			t.Errorf("%q listen ask not armed", in)
		}
	}
	no := []string{
		"ami gan shunte chai na",
		"গান শুনতে চাই না",
		"kemne gan shunte chai",
		"gan shunte chai ar khobor bolo",
		"shunte chai", // no media noun, no platform
	}
	for _, in := range no {
		if mediaPlayIntent580(in) {
			t.Errorf("%q armed media-play, want model path", in)
		}
	}
}
