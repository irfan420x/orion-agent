package tools

// r370 lane A browser-withindoc370: Page.navigatedWithinDocument
// main-frame same-document navigation evidence (see
// browser_withindoc370.go root-cause header).

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const withinDoc370Main = `{"frameId":"F1","url":"https://example.com/secret?token=abc","navigationType":"historyApi"}`
const withinDoc370Child = `{"frameId":"F2","url":"https://ads.example/secret","navigationType":"historyApi"}`

func TestBrowserWithinDoc370InnocentSilent(t *testing.T) {
	var r cdpWithinDoc370
	r.setMainFrame("F1")
	if ev := r.drain(); ev != "" {
		t.Fatalf("no same-document navigation must be silent (innocent path), got %q", ev)
	}
}

func TestBrowserWithinDoc370EvidenceNoLeak(t *testing.T) {
	var r cdpWithinDoc370
	r.setMainFrame("F1")
	if !r.record("", json.RawMessage(withinDoc370Main)) {
		t.Fatal("main-frame navigatedWithinDocument must record")
	}
	ev := r.drain()
	if !strings.Contains(ev, "same document") || !strings.Contains(ev, "route") {
		t.Fatalf("evidence = %q", ev)
	}
	for _, leak := range []string{"example.com", "secret", "token", "F1", "historyApi"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaks %q: %q", leak, ev)
		}
	}
	r.record("", json.RawMessage(withinDoc370Main))
	if ev := r.drain(); !strings.Contains(ev, "2") {
		t.Fatalf("second navigation evidence must carry count, got %q", ev)
	}
}

func TestBrowserWithinDoc370ChildAndMalformedIgnored(t *testing.T) {
	var r cdpWithinDoc370
	r.setMainFrame("F1")
	if r.record("", json.RawMessage(withinDoc370Child)) {
		t.Fatal("iframe frameId must not record")
	}
	if r.record("child-sess", json.RawMessage(withinDoc370Main)) {
		t.Fatal("child session must not record")
	}
	if r.record("", json.RawMessage(`{not json`)) {
		t.Fatal("malformed params cannot be attributed, must not record")
	}
	if r.record("", json.RawMessage(`{"url":"https://example.com/"}`)) {
		t.Fatal("missing frameId cannot be attributed, must not record")
	}
	if ev := r.drain(); ev != "" {
		t.Fatalf("child/malformed noise must stay silent, got %q", ev)
	}
}

// Events can fire before Page.navigate returns nav.FrameID; they
// are buffered per frameId and only the main frame's are adopted.
func TestBrowserWithinDoc370PreNavigateBuffered(t *testing.T) {
	var r cdpWithinDoc370
	r.record("", json.RawMessage(withinDoc370Child))
	r.record("", json.RawMessage(withinDoc370Main))
	r.record("", json.RawMessage(withinDoc370Main))
	if ev := r.drain(); ev != "" {
		t.Fatalf("unattributed buffered events must not evidence yet, got %q", ev)
	}
	r.setMainFrame("F1")
	if ev := r.drain(); !strings.Contains(ev, "2") {
		t.Fatalf("buffered main-frame events must adopt with count, got %q", ev)
	}
	// Empty main id never adopts.
	var r2 cdpWithinDoc370
	r2.record("", json.RawMessage(withinDoc370Main))
	r2.setMainFrame("")
	if ev := r2.drain(); ev != "" {
		t.Fatalf("empty main frame id must not adopt, got %q", ev)
	}
}

// Wiring pin: a whole-file promotion dropping this leg must fail
// a test, not silently return the recorder to zero prod callers.
// Exactly one onEventSync assignment is the union guard with
// interstitialorder366/redirectorder369/framenavigated368.
func TestBrowserWithinDoc370WiringPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if n := strings.Count(s, "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go has %d client.onEventSync assignments, want exactly 1 (merge cases into the same closure)", n)
	}
	if n := strings.Count(s, `case "Page.navigatedWithinDocument":`); n != 2 {
		t.Fatalf("browser.go has %d Page.navigatedWithinDocument cases, want 2 (async fallback + onEventSync)", n)
	}
	for _, want := range []string{
		"var withinDoc370 cdpWithinDoc370",
		"withinDoc370.setMainFrame(nav.FrameID)",
		"frameNav368.drain() + withinDoc370.drain()",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("browser.go missing r370 wiring %q", want)
		}
	}
	if n := strings.Count(s, "withinDoc370.record(sessionID, params)"); n != 2 {
		t.Fatalf("browser.go has %d withinDoc370.record calls, want 2 (async fallback + onEventSync)", n)
	}
	if n := strings.Count(s, "withinDoc370.drain()"); n != 2 {
		t.Fatalf("browser.go has %d withinDoc370.drain() calls, want 2 (success + evaluate-error)", n)
	}
	// r373 scoped union pin: all four sync legs must live
	// INSIDE the one onEventSync closure — stale-base
	// whole-file promotions keep dropping one leg at a time
	// (r366 Network, r367 interstitial, r369 frameNav,
	// b6a783b9 withinDoc); file-wide string counts cannot
	// tell a sync leg from its async fallback.
	i := strings.Index(s, "client.onEventSync =")
	j := strings.Index(s[i:], "client.onOverflow")
	if i < 0 || j < 0 {
		t.Fatal("browser.go onEventSync closure not found")
	}
	closure := s[i : i+j]
	for _, leg := range []string{
		`method == "Network.responseReceived"`,
		`case "Page.interstitialShown":`,
		`case "Page.interstitialHidden":`,
		`case "Page.frameNavigated":`,
		`case "Page.navigatedWithinDocument":`,
		"withinDoc370.record(sessionID, params)",
	} {
		if !strings.Contains(closure, leg) {
			t.Fatalf("onEventSync closure missing sync leg %q (dropped-wiring restore must union, never whole-file)", leg)
		}
	}
}
