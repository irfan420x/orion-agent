package tools

// r374 lane B browser-frameload374b: Page.frameStartedLoading /
// Page.frameStoppedLoading had zero handling; a frame still
// loading at extraction time was invisible in the result.
// Seam: the recorder + scoped wiring pin (one onEventSync
// closure).

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBrowserFrameLoad374bRecordDrain(t *testing.T) {
	var r cdpFrameLoad374b
	if got := r.drain(); got != "" {
		t.Fatalf("innocent drain = %q, want empty", got)
	}
	// Stop without start is a no-op.
	if r.stopped("", json.RawMessage(`{"frameId":"M"}`)) {
		t.Fatal("stop-without-start recorded, want ignored")
	}
	// Child session ignored.
	if r.started("CHILD1", json.RawMessage(`{"frameId":"F"}`)) {
		t.Fatal("child-session start recorded, want ignored")
	}
	// Malformed / id-less params record nothing.
	if r.started("", json.RawMessage(`{`)) {
		t.Fatal("malformed params recorded, want ignored")
	}
	if r.started("", json.RawMessage(`{}`)) {
		t.Fatal("id-less params recorded, want ignored")
	}
	if got := r.drain(); got != "" {
		t.Fatalf("drain after ignored events = %q, want empty", got)
	}
	// Started then stopped: innocent, byte-identical.
	if !r.started("", json.RawMessage(`{"frameId":"M"}`)) {
		t.Fatal("main-frame start not recorded")
	}
	if !r.stopped("", json.RawMessage(`{"frameId":"M"}`)) {
		t.Fatal("main-frame stop not recorded")
	}
	if got := r.drain(); got != "" {
		t.Fatalf("drain after start+stop = %q, want empty", got)
	}
	// Still loading at drain: evidence, id never echoed.
	if !r.started("", json.RawMessage(`{"frameId":"SECRETID"}`)) {
		t.Fatal("still-loading start not recorded")
	}
	// Re-start of the same frame is idempotent, not double-counted.
	if !r.started("", json.RawMessage(`{"frameId":"SECRETID"}`)) {
		t.Fatal("re-start not recorded")
	}
	got := r.drain()
	if !strings.Contains(got, "still loading") || strings.Contains(got, "SECRETID") {
		t.Fatalf("drain = %q, want still-loading evidence without frame id", got)
	}
	if strings.Contains(got, "2 frames") {
		t.Fatalf("drain = %q, re-start double-counted", got)
	}
	if !r.started("", json.RawMessage(`{"frameId":"F2"}`)) {
		t.Fatal("second still-loading start not recorded")
	}
	if got := r.drain(); !strings.Contains(got, "2 frames") {
		t.Fatalf("drain = %q, want count 2 evidence", got)
	}
	// Stopping one leaves the other.
	if !r.stopped("", json.RawMessage(`{"frameId":"F2"}`)) {
		t.Fatal("second stop not recorded")
	}
	if got := r.drain(); !strings.Contains(got, "still loading") || strings.Contains(got, "2 frames") {
		t.Fatalf("drain = %q, want single still-loading evidence", got)
	}
}

func TestBrowserFrameLoad374bWiringPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if n := strings.Count(s, "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go has %d client.onEventSync assignments, want exactly 1", n)
	}
	start := strings.Index(s, "client.onEventSync =")
	end := strings.Index(s[start:], "client.onOverflow")
	if end < 0 {
		t.Fatal("browser.go missing client.onOverflow after onEventSync closure")
	}
	closure := s[start : start+end]
	for _, want := range []string{
		`case "Page.frameStartedLoading":`,
		`case "Page.frameStoppedLoading":`,
		"frameLoad374b.started(sessionID, params)",
		"frameLoad374b.stopped(sessionID, params)",
		`case "Page.frameAttached":`,
		`case "Page.frameNavigated":`,
		`case "Page.navigatedWithinDocument":`,
		`case "Page.interstitialShown":`,
	} {
		if !strings.Contains(closure, want) {
			t.Fatalf("onEventSync closure missing leg %q (dropped by promotion?)", want)
		}
	}
	for _, ev := range []string{`case "Page.frameStartedLoading":`, `case "Page.frameStoppedLoading":`} {
		if n := strings.Count(s, ev); n != 2 {
			t.Fatalf("browser.go has %d %s cases, want 2 (async fallback + onEventSync)", n, ev)
		}
	}
	if n := strings.Count(s, "frameLoad374b.drain()"); n != 2 {
		t.Fatalf("browser.go has %d frameLoad374b.drain() calls, want 2 (success + evaluate-error)", n)
	}
	if !strings.Contains(s, "var frameLoad374b cdpFrameLoad374b") {
		t.Fatal("browser.go missing frameLoad374b var")
	}
}
