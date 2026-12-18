package permissions

// r432: approval card for standalone defsel type names origin
// first, then the default-selector fallback and exact value;
// session action (always-allow never covers).

import (
	"strings"
	"testing"
)

func TestGateBrowserSummaryStandaloneTypeDefsel432(t *testing.T) {
	s := browserSummary(`{"action":"type","value":"orion agent","expect_origin":"https://duckduckgo.com"}`)
	for _, want := range []string{
		"https://duckduckgo.com", "default selector",
		"textarea[name=q]", "input[name=q]", "orion agent",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("standalone defsel summary %q missing %q", s, want)
		}
	}
	if strings.Index(s, "duckduckgo.com") > strings.Index(s, "orion agent") {
		t.Errorf("origin must precede value on card: %q", s)
	}
	if !browserSessionAction("browser", `{"action":"type","value":"x","expect_origin":"https://example.com"}`) {
		t.Error("standalone defsel type must stay a session action")
	}
}
