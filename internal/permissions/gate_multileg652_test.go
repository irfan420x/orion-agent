package permissions

import (
	"strings"
	"testing"
)

// r652: chain card names origin first + every leg; mutating
// grant origin binds expect_origin; never ordinary.
func TestChain652Gate(t *testing.T) {
	args := `{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"Account"},{"click_text":"Cancel Premium"}]}`
	s := browserSummary(args)
	for _, want := range []string{"chain via firefox", "https://www.spotify.com", `"Account"`, `"Cancel Premium"`, "10 minutes"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary missing %q: %s", want, s)
		}
	}
	if strings.Index(s, "https://www.spotify.com") > strings.Index(s, `"Account"`) {
		t.Errorf("origin must precede legs: %s", s)
	}
	if origin, ok := browserMutatingOrigin647("browser", args); !ok || origin != "https://www.spotify.com" {
		t.Errorf("grant origin = %q,%v", origin, ok)
	}
	if ordinaryBrowser561("browser", args) {
		t.Error("chain must never be ordinary")
	}
}
