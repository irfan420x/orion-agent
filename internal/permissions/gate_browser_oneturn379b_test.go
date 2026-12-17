package permissions

// r379 lane B: the approval card for a composite navigate must
// show the whole chain being approved — url (the bound origin),
// type selector + exact value, click target — like click/type
// cards do. Nothing executes that the card did not name.

import (
	"strings"
	"testing"
)

func TestGateBrowserSummaryNavigateChain379b(t *testing.T) {
	s := browserSummary(`{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion search","text":"Search"}`)
	for _, want := range []string{"navigate", "duckduckgo.com", "input[name=q]", "orion search", "Search"} {
		if !strings.Contains(s, want) {
			t.Errorf("chain summary %q missing %q", s, want)
		}
	}
	if strings.Index(s, "duckduckgo.com") > strings.Index(s, "orion search") {
		t.Errorf("site must precede value on card: %q", s)
	}
	// Plain navigate card unchanged in shape: no chain wording.
	s = browserSummary(`{"action":"navigate","url":"https://example.com/"}`)
	if strings.Contains(s, "then type") || strings.Contains(s, "then click") {
		t.Errorf("plain navigate summary grew chain wording: %q", s)
	}
	if !browserSessionAction("browser", `{"action":"navigate","url":"https://example.com/","selector":"#q","value":"x","text":"Go"}`) {
		t.Error("composite navigate must stay a session action (always-allow never covers)")
	}
}
