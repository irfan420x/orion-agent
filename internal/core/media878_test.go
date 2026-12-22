package core

import (
	"strings"
	"testing"
)

// r878 spotifyplay878: an explicit Spotify play ask armed the
// deterministic YouTube chain (armMediaChain583) and rode the
// YouTube-results steer, so the turn could end with a YouTube
// verdict for a Spotify ask. Platform-only Spotify play/control
// asks never armed at all (platform lists were youtube-only).
// Spotify asks keep the pre-reveal, disarm the chain, and ride
// a Spotify steer; YouTube/bare asks stay byte-identical.
func TestMedia878SpotifyPlayNotYouTubeChain(t *testing.T) {
	spotify := []string{
		"spotify e ekta bangla gan chalao",
		"play a song on spotify",
		"স্পটিফাইয়ে গান চালাও",
		"spotify e eta chalao", // platform only, no media noun
	}
	for _, in := range spotify {
		if !mediaPlayIntent580(in) {
			t.Errorf("%q spotify play ask not armed for pre-reveal", in)
		}
		s := &toolTurnState{}
		s.armMediaChain583(in)
		if s.mc583.query != "" {
			t.Errorf("%q armed YouTube chain query=%q, want disarmed", in, s.mc583.query)
		}
		if steer := mediaPlaySteer878(in); !strings.Contains(steer, "Spotify") ||
			strings.Contains(steer, "youtube.com/results") {
			t.Errorf("%q steer is not the Spotify steer: %q", in, steer)
		}
	}
	// YouTube and bare asks keep the deterministic chain + steer.
	for in, wantQ := range map[string]string{
		"youtube e ekta bangla gan chalao": "bangla song",
		"ekta bangla gan chalao":           "bangla song",
	} {
		s := &toolTurnState{}
		s.armMediaChain583(in)
		if s.mc583.query != wantQ {
			t.Errorf("%q chain query=%q, want %q", in, s.mc583.query, wantQ)
		}
		if steer := mediaPlaySteer878(in); steer != mediaPlayFirstActionSteer580 {
			t.Errorf("%q steer changed from the r580 YouTube steer", in)
		}
	}
	// Guards still disarm Spotify asks entirely.
	for _, in := range []string{
		"don't play a song on spotify",
		"how to play a song on spotify",
		"spotify e gan chalao ar khobor bolo",
	} {
		if mediaPlayIntent580(in) {
			t.Errorf("%q armed media-play, want model path", in)
		}
	}
	// Same platform class in control: platform-only pause arms.
	if !mediaControlIntent581("spotify pause koro") {
		t.Errorf("%q spotify control ask not armed", "spotify pause koro")
	}
	if mediaControlIntent581("spotify pause koro na") {
		t.Errorf("%q negated control armed, want model path", "spotify pause koro na")
	}
}
