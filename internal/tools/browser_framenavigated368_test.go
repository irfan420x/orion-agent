package tools

// r368 lane A browser-framenavigated368: Page.frameNavigated
// main-frame re-navigation evidence (see
// browser_framenavigated368.go root-cause header).

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const frameNav368Main = `{"frame":{"id":"F1","url":"https://example.com/secret?token=abc","securityOrigin":"https://example.com"}}`
const frameNav368Child = `{"frame":{"id":"F2","parentId":"F1","url":"https://ads.example/secret"}}`

func TestBrowserFrameNavigated368InitialOnlySilent(t *testing.T) {
	var r cdpFrameNav368
	if !r.record("", json.RawMessage(frameNav368Main)) {
		t.Fatal("initial main-frame navigation must record")
	}
	if ev := r.drain(); ev != "" {
		t.Fatalf("initial navigation alone must be silent (innocent path), got %q", ev)
	}
}

func TestBrowserFrameNavigated368RenavigationEvidence(t *testing.T) {
	var r cdpFrameNav368
	r.record("", json.RawMessage(frameNav368Main))
	r.record("", json.RawMessage(frameNav368Main))
	ev := r.drain()
	if !strings.Contains(ev, "navigated") || !strings.Contains(ev, "again") {
		t.Fatalf("re-navigation evidence = %q", ev)
	}
	// Browser-supplied url/id/origin never echoed.
	for _, leak := range []string{"example.com", "secret", "token", "F1"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaks %q: %q", leak, ev)
		}
	}
	r.record("", json.RawMessage(frameNav368Main))
	if ev := r.drain(); !strings.Contains(ev, "3") {
		t.Fatalf("third navigation evidence must carry count, got %q", ev)
	}
}

func TestBrowserFrameNavigated368ChildAndMalformedIgnored(t *testing.T) {
	var r cdpFrameNav368
	r.record("", json.RawMessage(frameNav368Main))
	if r.record("", json.RawMessage(frameNav368Child)) {
		t.Fatal("child frame navigation must not record")
	}
	if r.record("child-sess", json.RawMessage(frameNav368Main)) {
		t.Fatal("child session navigation must not record")
	}
	if r.record("", json.RawMessage(`{not json`)) {
		t.Fatal("malformed params cannot be attributed to main frame, must not record")
	}
	if r.record("", json.RawMessage(`{}`)) {
		t.Fatal("missing frame cannot be attributed to main frame, must not record")
	}
	if ev := r.drain(); ev != "" {
		t.Fatalf("child/malformed noise must stay silent, got %q", ev)
	}
}

// Wiring pin: dropped-wiring promotions must fail a test, not
// silently return the recorder to zero prod callers. Exactly
// one onEventSync assignment is the union guard with
// interstitialorder366/redirectorder365.
func TestBrowserFrameNavigated368WiringPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if n := strings.Count(s, "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go has %d client.onEventSync assignments, want exactly 1 (merge cases into the same closure)", n)
	}
	if n := strings.Count(s, `case "Page.frameNavigated":`); n != 2 {
		t.Fatalf("browser.go has %d Page.frameNavigated cases, want 2 (async fallback + onEventSync)", n)
	}
	for _, want := range []string{
		"var frameNav368 cdpFrameNav368",
		"frameNav368.record(sessionID, params)",
		"windowOpen364b.drain() + frameNav368.drain()",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("browser.go missing r368 wiring %q", want)
		}
	}
	if n := strings.Count(s, "frameNav368.drain()"); n != 2 {
		t.Fatalf("browser.go has %d frameNav368.drain() calls, want 2 (success + evaluate-error)", n)
	}
}
