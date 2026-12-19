package core

import "testing"

// r685 media685: Vega media678 FIX-NEEDED 4eb0d19d FIX1-3 —
// same false-arm class variants must keep the model path.
func TestMedia685DisarmVariants(t *testing.T) {
	playNo := []string{
		// FIX1 negation: >5-word spans, korish/joined forms.
		"i don't really want you to go and play a song",
		"don't you dare to ever even think to play a song",
		"gan play korish na",
		"gan play korisna",
		// FIX2 how/mention: colloquial how, when, quoted mention.
		"kemne gan chalao",
		"কেমনে গান চালাও",
		"কী করে গান চালাও",
		"when will you play a song",
		`translate "play a song" to bangla`,
		`he said "play a song" yesterday`,
		// FIX3 multi-intent: then/tarpor and BN আর second legs.
		"play a song, then call rahim",
		"play a song then call rahim",
		"gan chalao tarpor amake bolo kemon acho",
		"গান চালাও আর আমাকে সময় বলো",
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
		"gan ta bondho korish na",
		"pause korish na gan ta",
		"kemne gan bondho koro",
		"কেমনে গান বন্ধ করো",
		"pause the song, then call rahim",
	}
	for _, in := range controlNo {
		if mediaControlIntent581(in) {
			t.Errorf("%q armed media-control, want model path", in)
		}
	}
	// Innocents still arm.
	playYes := []string{
		"ekta bangla gan chalao",
		"gan chalao na please",
		"never mind, play a sad song",
		"how about a song, play it on youtube",
		"play the weather song",
		"একটা বাংলা গান চালাও",
		"আরেকটা গান চালাও",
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
		"next song please",
	}
	for _, in := range controlYes {
		if !mediaControlIntent581(in) {
			t.Errorf("%q real control ask not armed", in)
		}
	}
}
