package permissions

// r406 lane A: approval card for a value-without-selector
// navigate chain must name the default-selector fallback and
// the exact value, URL-bound like the explicit chain.

import (
	"strings"
	"testing"
)

func TestGateBrowserSummaryNavigateChainDefsel406(t *testing.T) {
	s := browserSummary(`{"action":"navigate","url":"https://duckduckgo.com/","value":"orion search","text":"Search"}`)
	for _, want := range []string{
		"duckduckgo.com", "default selector",
		"textarea[name=q]", "input[name=q]",
		"orion search", "Search",
		"refused if the page lands on another origin",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("defsel chain summary %q missing %q", s, want)
		}
	}
	if strings.Index(s, "duckduckgo.com") > strings.Index(s, "orion search") {
		t.Errorf("site must precede value on card: %q", s)
	}
	if !browserSessionAction("browser", `{"action":"navigate","url":"https://example.com/","value":"x","text":"Go"}`) {
		t.Error("defsel composite navigate must stay a session action (always-allow never covers)")
	}
}
