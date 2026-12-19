package core

import "testing"

// r678 media678: Vega media672 FIX-NEEDED 5260c25e FIX1-3 —
// same false-arm class variants must keep the model path.
func TestMedia678DisarmVariants(t *testing.T) {
	playNo := []string{
		// FIX1 negation forms.
		"don’t play a song",
		"gan play koro na",
		"play koris na gan ta",
		"গান প্লে করো না",
		"don't you ever dare play that song",
		"i don't want you to play a song",
		// FIX2 how/mention forms.
		"how should i play a song",
		"how would i play a song on youtube",
		"কেমন করে গান চালাও",
		"ki vabe gan chalao",
		"yesterday did you play a song",
		// FIX3 multi-intent legs.
		"গান চালাও এবং অ্যালার্ম দাও",
		"play a song and set a timer",
		"play a song and send a message to rahim",
		"play a song and tell me the time",
		"gan chalao ar khobor bolo",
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
		"don’t pause the song",
		"gan ta bondho koro na",
		"pause koro na, gan ta",
		"gan thamau na",
		"how should i pause the song",
	}
	for _, in := range controlNo {
		if mediaControlIntent581(in) {
			t.Errorf("%q armed media-control, want model path", in)
		}
	}
	// Innocents still arm, incl. Vega residual weather song.
	playYes := []string{
		"ekta bangla gan chalao",
		"gan chalao na please",
		"gan chalao, bondho korio na",
		"never mind, play a sad song",
		"how about a song, play it on youtube",
		"play the weather song",
		"play a downloaded song",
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
