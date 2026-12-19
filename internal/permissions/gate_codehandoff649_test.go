package permissions

import (
	"strings"
	"testing"
)

// r649: enter_code always gets its own card naming origin +
// selector and the hidden-code bound; it never rides or creates
// the r647 grant and is never ordinary auto-allow browsing.
func TestEnterCode649CardAndClassification(t *testing.T) {
	args := `{"action":"enter_code","selector":"#code","expect_origin":"https://accounts.spotify.com"}`
	s := browserSummary(args)
	for _, want := range []string{"enter_code", "via firefox", "https://accounts.spotify.com", `#code`, "one-time code", "hidden"} {
		if !strings.Contains(s, want) {
			t.Fatalf("summary %q missing %q", s, want)
		}
	}
	if strings.Contains(s, "without another card") {
		t.Fatalf("summary must not announce r647 grant: %q", s)
	}
	if ordinaryBrowser561("browser", args) {
		t.Fatal("enter_code must not be ordinary auto-allow")
	}
	if _, mutating := browserMutatingOrigin647("browser", args); mutating {
		t.Fatal("enter_code must not ride/create r647 grant")
	}
	// Innocents: click/type classification unchanged.
	if _, mutating := browserMutatingOrigin647("browser", `{"action":"type","selector":"#q","value":"x","expect_origin":"https://example.com"}`); !mutating {
		t.Fatal("type must stay grant-mutating")
	}
}
