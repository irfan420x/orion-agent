package permissions

import (
	"strings"
	"testing"
)

// r650: verify is read-only — ordinary in full access like
// snapshot (no card stall at the final step); when a card does
// show, it names origin + expected state.
func TestVerify650Gate(t *testing.T) {
	args := `{"action":"verify","expect_origin":"https://www.spotify.com","text":"Spotify Free"}`
	if !ordinaryBrowser561("browser", args) {
		t.Fatal("verify not ordinary read-only")
	}
	s := browserSummary(args)
	if !strings.Contains(s, "https://www.spotify.com") ||
		!strings.Contains(s, "Spotify Free") {
		t.Fatalf("summary = %q", s)
	}
	// Innocents: mutating actions stay non-ordinary.
	for _, mut := range []string{
		`{"action":"click","expect_origin":"https://www.spotify.com","text":"Cancel"}`,
		`{"action":"accept_dialog","expect_origin":"https://www.spotify.com","text":"Cancel?"}`,
		`{"action":"enter_code","expect_origin":"https://www.spotify.com","selector":"#code"}`,
	} {
		if ordinaryBrowser561("browser", mut) {
			t.Fatalf("mutating action ordinary: %s", mut)
		}
	}
}
