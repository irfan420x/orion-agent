package core

import "testing"

// r672 media672: negation/how/mention/multi-intent asks must
// not arm the deterministic media chain (its final ends the
// turn, dropping any second leg) or the control steer. Same
// false-arm class Vega 8f625cf4 FIX2 caught in weather663.
func TestMedia672DisarmGuards(t *testing.T) {
	playNo := []string{
		"don't play a song",
		"do not play music on youtube",
		"never play that song again",
		"gan chalio na",
		"ekhon gan bajio na please",
		"গান চালিও না",
		"গান চালাতে হবে না",
		"ami gan shunte chai na, gan chalao bolini",
		"how to play a song on youtube",
		"how do i play music in this app",
		"youtube e gan kivabe chalao",
		"কীভাবে গান চালাও",
		"what does play a song mean",
		"did you play a song yesterday",
		"why did you play that song",
		"play a song and set a reminder for 9pm",
		"gan chalao ar mone koriye dio 9 tay",
		"play a song and tell me the weather",
		"download kore gan chalao",
		"no song please, just talk",
	}
	for _, in := range playNo {
		if mediaPlayIntent580(in) {
			t.Errorf("%q armed media-play, want model path", in)
		}
		s := &toolTurnState{}
		s.armMediaChain583(in)
		if s.mc583.query != "" {
			t.Errorf("%q armed chain query=%q, want disarmed", in, s.mc583.query)
		}
	}
	controlNo := []string{
		"don't pause the song",
		"do not stop the music",
		"gan ta bondho korio na",
		"গান বন্ধ করো না",
		"how to pause a youtube video",
		"youtube video kivabe pause korbo, pause song",
	}
	for _, in := range controlNo {
		if mediaControlIntent581(in) {
			t.Errorf("%q armed media-control, want model path", in)
		}
	}
	// Innocents: real asks still arm, incl. Banglish urging
	// "chalao na" (pleading, not negation) and a play ask that
	// merely forbids stopping.
	playYes := []string{
		"ekta bangla gan chalao",
		"gan chalao na please",
		"play a song, not too loud",
		"gan chalao, bondho korio na",
		"never mind, play a sad song",
		"how about a song, play it on youtube",
		"brishti gan chalao",
		"একটা বাংলা গান চালাও",
	}
	for _, in := range playYes {
		if !mediaPlayIntent580(in) {
			t.Errorf("%q real play ask not armed", in)
		}
		s := &toolTurnState{}
		s.armMediaChain583(in)
		if s.mc583.query == "" {
			t.Errorf("%q chain not armed", in)
		}
	}
	controlYes := []string{
		"gan ta pause koro",
		"youtube e gan ta bondho koro",
		"next song please",
	}
	for _, in := range controlYes {
		if !mediaControlIntent581(in) {
			t.Errorf("%q real control ask not armed", in)
		}
	}
}
