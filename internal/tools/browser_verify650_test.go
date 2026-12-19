package tools

import (
	"strings"
	"testing"
)

// r650 gap6: deterministic state-change assertion. The verdict
// is computed from page evidence by the pure core, never the
// model's claim; missing evidence fails closed.
func TestVerifyState650(t *testing.T) {
	snap := "Page: https://www.spotify.com/account\nOrigin: https://www.spotify.com\nTitle: Account\n\nYour plan\nSpotify Free\nManage your plan\n"
	v, ok := verifyState650("Spotify Free", "https://www.spotify.com", snap)
	if !ok || !strings.HasPrefix(v, "VERIFY PASS") ||
		!strings.Contains(v, "https://www.spotify.com") ||
		!strings.Contains(v, "Spotify Free") {
		t.Fatalf("pass verdict = %q ok=%v", v, ok)
	}
	// Case/whitespace normalisation: page renders line breaks.
	if _, ok := verifyState650("spotify   free", "https://www.spotify.com", snap); !ok {
		t.Fatal("normalised match refused")
	}
	// Absent state (still Premium) fails closed with the
	// do-not-claim instruction.
	v, ok = verifyState650("Spotify Free", "https://www.spotify.com",
		"Your plan\nSpotify Premium\nRenews tomorrow\n")
	if ok || !strings.HasPrefix(v, "VERIFY FAIL") ||
		!strings.Contains(v, "NOT verified") ||
		!strings.Contains(v, "do not claim") {
		t.Fatalf("fail verdict = %q ok=%v", v, ok)
	}
	// Empty expected / empty evidence never pass.
	for _, tc := range [][2]string{{"", snap}, {"Free", ""}, {"  ", snap}} {
		if _, ok := verifyState650(tc[0], "https://www.spotify.com", tc[1]); ok {
			t.Fatalf("empty case passed: %q", tc)
		}
	}
	// Innocent: expected text in the Origin/Page header lines
	// alone must not pass — only page body evidence counts.
	headerOnly := "Page: https://www.spotify.com/free\nOrigin: https://www.spotify.com\nTitle: Free\n\nYour plan\nPremium\n"
	if _, ok := verifyState650("Free", "https://www.spotify.com", headerOnly); ok {
		t.Fatal("header-only match passed")
	}
}
