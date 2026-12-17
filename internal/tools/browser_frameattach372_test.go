package tools

// r372 lane A browser-frameattach372: Page.frameAttached had
// zero handling; embedded frames attached during load were
// invisible in the extract result. Seam: the recorder +
// scoped wiring pin (one onEventSync closure).

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBrowserFrameAttach372RecordDrain(t *testing.T) {
	var r cdpFrameAttach372
	if got := r.drain(); got != "" {
		t.Fatalf("innocent drain = %q, want empty", got)
	}
	// Main-frame attach (no parent) is innocent.
	if r.record("", json.RawMessage(`{"frameId":"M"}`)) {
		t.Fatal("main-frame attach recorded, want ignored")
	}
	// Child session ignored.
	if r.record("CHILD1", json.RawMessage(`{"frameId":"F","parentFrameId":"M"}`)) {
		t.Fatal("child-session attach recorded, want ignored")
	}
	// Malformed params record nothing.
	if r.record("", json.RawMessage(`{`)) {
		t.Fatal("malformed params recorded, want ignored")
	}
	if got := r.drain(); got != "" {
		t.Fatalf("drain after ignored events = %q, want empty", got)
	}
	if !r.record("", json.RawMessage(`{"frameId":"SECRETID","parentFrameId":"M"}`)) {
		t.Fatal("embedded attach not recorded")
	}
	got := r.drain()
	if !strings.Contains(got, "embedded frame") || strings.Contains(got, "SECRETID") {
		t.Fatalf("drain = %q, want embedded-frame evidence without frame id", got)
	}
	if !r.record("", json.RawMessage(`{"frameId":"F2","parentFrameId":"M"}`)) {
		t.Fatal("second embedded attach not recorded")
	}
	if got := r.drain(); !strings.Contains(got, "2 embedded frames") {
		t.Fatalf("drain = %q, want count 2 evidence", got)
	}
}

func TestBrowserFrameAttach372WiringPinned(t *testing.T) {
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
	// r374: guard ALL five sync legs inside the closure —
	// 7b306902 dropped frameAttached while restoring
	// Network+withinDoc; the next whole-file promotion
	// dropping any leg must fail here.
	for _, want := range []string{
		`method == "Network.responseReceived"`,
		`case "Page.frameAttached":`,
		"frameAttach372.record(sessionID, params)",
		`case "Page.frameNavigated":`,
		`case "Page.navigatedWithinDocument":`,
		`case "Page.interstitialShown":`,
		`case "Page.interstitialHidden":`,
	} {
		if !strings.Contains(closure, want) {
			t.Fatalf("onEventSync closure missing leg %q (dropped by promotion?)", want)
		}
	}
	if n := strings.Count(s, `case "Page.frameAttached":`); n != 2 {
		t.Fatalf("browser.go has %d Page.frameAttached cases, want 2 (async fallback + onEventSync)", n)
	}
	if n := strings.Count(s, "frameAttach372.record(sessionID, params)"); n != 2 {
		t.Fatalf("browser.go has %d frameAttach372.record calls, want 2", n)
	}
	if n := strings.Count(s, "frameAttach372.drain()"); n != 2 {
		t.Fatalf("browser.go has %d frameAttach372.drain() calls, want 2 (success + evaluate-error)", n)
	}
	if !strings.Contains(s, "var frameAttach372 cdpFrameAttach372") {
		t.Fatal("browser.go missing frameAttach372 var")
	}
	// r376: ae03fb81 dropped this leg while adding
	// wsHandshakeResp375; guard that leg too so the next
	// stale-base promotion cannot drop either side of the
	// union silently.
	if n := strings.Count(s, `case "Network.webSocketHandshakeResponseReceived":`); n != 1 {
		t.Fatalf("browser.go has %d webSocketHandshakeResponseReceived cases, want 1", n)
	}
	if n := strings.Count(s, "wsHandshakeResp375.record(sessionID, params)"); n != 1 {
		t.Fatalf("browser.go has %d wsHandshakeResp375.record calls, want 1", n)
	}
	if n := strings.Count(s, "wsHandshakeResp375.drain()"); n != 2 {
		t.Fatalf("browser.go has %d wsHandshakeResp375.drain() calls, want 2 (success + evaluate-error)", n)
	}
	if !strings.Contains(s, "var wsHandshakeResp375 cdpWSHandshakeResp375") {
		t.Fatal("browser.go missing wsHandshakeResp375 var")
	}
}
