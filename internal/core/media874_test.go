package core

import "testing"

// r874 medialisten874: the natural Bengali listen ask
// ("gan shunte chai" / "গান শুনতে চাই" / "gan shunbo") carried
// no mediaVerb580 verb, so the deterministic chain never armed
// and step 1 detoured like the pre-580 song fail. Listen asks
// arm with a clean query; negation/how/multi stay disarmed.
func TestMedia874ListenAskArms(t *testing.T) {
	yes := map[string]string{
		"ami ekta bangla gan shunte chai":     "bangla song",
		"ekta gan shunte chai":                "song",
		"gan shunbo":                          "song",
		"ami arijit singh er gan shunte chai": "arijit singh er",
		"একটা বাংলা গান শুনতে চাই":  "বাংলা গান",
		"আমি গান শুনবো":             "song",
		"youtube e gan shunte chai": "song",
	}
	for in, wantQ := range yes {
		if !mediaPlayIntent580(in) {
			t.Errorf("%q listen ask not armed", in)
		}
		s := &toolTurnState{}
		s.armMediaChain583(in)
		if s.mc583.query != wantQ {
			t.Errorf("%q chain query=%q, want %q", in, s.mc583.query, wantQ)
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
		s := &toolTurnState{}
		s.armMediaChain583(in)
		if s.mc583.query != "" {
			t.Errorf("%q armed chain query=%q, want disarmed", in, s.mc583.query)
		}
	}
}
