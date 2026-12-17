package tools

// r369 lane A browser-redirectorder369: the single onEventSync
// closure flip-flopped legs across promotions — r366
// interstitialorder dropped the r365 Network.responseReceived
// sync case (main 2382a3bb), then windowopenwire dropped the
// interstitial sync cases restoring Network (main bdfafbf8).
// Whole-file pins could not catch either drop because the
// async fallback cases carry the same strings. This pin
// scopes assertions to the closure segment itself: BOTH legs
// must live inside the one onEventSync assignment.

import (
	"os"
	"strings"
	"testing"
)

func TestBrowserRedirectOrder369SyncUnionPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if n := strings.Count(s, "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go has %d client.onEventSync assignments, want exactly 1 (union all legs into one closure)", n)
	}
	start := strings.Index(s, "client.onEventSync =")
	end := strings.Index(s[start:], "client.onOverflow")
	if end < 0 {
		t.Fatal("browser.go missing client.onOverflow after onEventSync closure")
	}
	closure := s[start : start+end]
	for _, want := range []string{
		`if method == "Network.responseReceived" && sessionID == "" {`,
		"docStatus.record(params)",
		`case "Page.interstitialShown":`,
		"interstitial359.shown(sessionID)",
		`case "Page.interstitialHidden":`,
		"interstitial359.hidden(sessionID)",
	} {
		if !strings.Contains(closure, want) {
			t.Fatalf("onEventSync closure missing union leg %q (dropped by promotion?)", want)
		}
	}
}
