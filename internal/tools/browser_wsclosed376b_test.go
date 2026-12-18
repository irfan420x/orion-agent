package tools

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// r376 lane B: an abnormally closed WebSocket (live channel
// died mid-extract) during CDP extraction must surface as
// evidence, not silent success. websocket365b evidences
// creation only, wsframeerr371b frame errors only,
// wshandshakeresp375 a refused upgrade only.

func TestBrowserWSClosed376bAbnormal(t *testing.T) {
	var r cdpWSClosed376b
	params := json.RawMessage(`{"requestId":"req376","timestamp":2.5,"code":1006,"reason":"SECRET376 server said bye"}`)
	if !r.record("", params) {
		t.Fatal("main-session abnormal close must record")
	}
	ev := r.drain()
	if !strings.Contains(ev, "WebSocket") || !strings.Contains(ev, "1006") || !strings.Contains(ev, "closed") {
		t.Fatalf("evidence = %q", ev)
	}
	for _, leak := range []string{"SECRET376", "req376", "server said", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaks %q: %q", leak, ev)
		}
	}
	// First abnormal close wins.
	if r.record("", json.RawMessage(`{"code":1011}`)) {
		t.Fatal("second abnormal close must not re-record")
	}
	if r.drain() != ev {
		t.Fatal("evidence changed on second close")
	}
}

func TestBrowserWSClosed376bInnocent(t *testing.T) {
	var r cdpWSClosed376b
	// 1000 normal / 1001 going away are innocent shapes.
	for _, p := range []string{`{"code":1000,"reason":"done"}`, `{"code":1001}`} {
		if r.record("", json.RawMessage(p)) {
			t.Fatalf("params %s must not record", p)
		}
	}
	// Child session never taints the main extract.
	if r.record("child-sess", json.RawMessage(`{"code":1006}`)) {
		t.Fatal("child-session close must not record")
	}
	// Malformed / missing / out-of-range: hint != proof.
	for _, p := range []string{`not-json`, `{}`, `{"code":0}`,
		`{"code":999}`, `{"code":5000}`, `{"code":"1006"}`} {
		if r.record("", json.RawMessage(p)) {
			t.Fatalf("params %s must not record", p)
		}
	}
	if r.drain() != "" {
		t.Fatalf("innocent drain = %q, want empty (byte-identical)", r.drain())
	}
	// Evidence-only event: overflow drop owes no verdict/poison.
	if _, _, ok := overflowVerdict("Network.webSocketClosed", json.RawMessage(`{}`)); ok {
		t.Fatal("webSocketClosed must have no overflow verdict")
	}
}

func TestBrowserWSClosed376bWiringPin(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{
		"var wsClosed376b cdpWSClosed376b",
		`case "Network.webSocketClosed":`,
		"wsClosed376b.record(sessionID, params)",
	} {
		if !strings.Contains(string(src), pin) {
			t.Fatalf("browser.go missing wiring pin %q", pin)
		}
	}
	if n := strings.Count(string(src), "wsClosed376b.drain()"); n < 2 {
		t.Fatalf("browser.go wsClosed376b.drain() sites = %d, want >= 2 (success + evaluate-error)", n)
	}
	if n := strings.Count(string(src), "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go onEventSync assignments = %d, want exactly 1", n)
	}
}
