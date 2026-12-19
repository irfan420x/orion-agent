package permissions

import (
	"strings"
	"testing"
)

// r648: the accept_dialog card names origin + exact dialog text
// + one-shot bound, and the call is never ordinary full-access
// browsing (it always prompts; it also cannot ride the r647
// grant, which only covers click/type/chained-navigate).
func TestDialogAccept648Card(t *testing.T) {
	args := `{"action":"accept_dialog","expect_origin":"https://www.spotify.com","text":"Cancel your subscription?"}`
	s := browserSummary(args)
	for _, want := range []string{"https://www.spotify.com", `"Cancel your subscription?"`, "accept", "once"} {
		if !strings.Contains(s, want) {
			t.Fatalf("card %q missing %q", s, want)
		}
	}
	if ordinaryBrowser561("browser", args) {
		t.Fatal("accept_dialog must never be ordinary (always prompts)")
	}
	if !browserSessionAction("browser", args) {
		t.Fatal("accept_dialog is a session action (always-allow never covers)")
	}
}
