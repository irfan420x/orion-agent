package tools

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// r375 lane A: a refused WebSocket upgrade (non-101 handshake
// response) during CDP extraction must surface as evidence,
// not silent success. websocket365b evidences creation only,
// wsframeerr371b frame errors only.

func TestBrowserWSHandshakeResp375Refused(t *testing.T) {
	var r cdpWSHandshakeResp375
	params := json.RawMessage(`{"requestId":"req375","timestamp":1.5,"response":{"status":403,"statusText":"Forbidden","headers":{"Set-Cookie":"sess=SECRET375"},"headersText":"HTTP/1.1 403\r\nSet-Cookie: sess=SECRET375\r\n\r\n"}}`)
	if !r.record("", params) {
		t.Fatal("main-session non-101 handshake must record")
	}
	ev := r.drain()
	if !strings.Contains(ev, "WebSocket") || !strings.Contains(ev, "403") || !strings.Contains(ev, "refused") {
		t.Fatalf("evidence = %q", ev)
	}
	for _, leak := range []string{"SECRET375", "Set-Cookie", "req375", "Forbidden", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaks %q: %q", leak, ev)
		}
	}
	// First refusal wins.
	if r.record("", json.RawMessage(`{"response":{"status":500}}`)) {
		t.Fatal("second refusal must not re-record")
	}
	if r.drain() != ev {
		t.Fatal("evidence changed on second refusal")
	}
}

func TestBrowserWSHandshakeResp375Innocent(t *testing.T) {
	var r cdpWSHandshakeResp375
	// 101 Switching Protocols is the innocent success shape.
	if r.record("", json.RawMessage(`{"response":{"status":101,"statusText":"Switching Protocols"}}`)) {
		t.Fatal("101 handshake must not record")
	}
	// Child session never taints the main extract.
	if r.record("child-sess", json.RawMessage(`{"response":{"status":403}}`)) {
		t.Fatal("child-session refusal must not record")
	}
	// Malformed / missing / out-of-range: hint != proof.
	for _, p := range []string{`not-json`, `{}`, `{"response":{}}`,
		`{"response":{"status":0}}`, `{"response":{"status":99}}`,
		`{"response":{"status":600}}`, `{"response":{"status":"403"}}`} {
		if r.record("", json.RawMessage(p)) {
			t.Fatalf("params %s must not record", p)
		}
	}
	if r.drain() != "" {
		t.Fatalf("innocent drain = %q, want empty (byte-identical)", r.drain())
	}
	page := &browserPage{Title: "T", URL: "https://example.com/", Text: "hi"}
	if strings.Contains(shapeBrowserResult(page, 1000, false), "WebSocket") {
		t.Fatal("innocent result must not mention WebSocket")
	}
	// Evidence-only event: overflow drop owes no verdict/poison.
	if _, _, ok := overflowVerdict("Network.webSocketHandshakeResponseReceived", json.RawMessage(`{}`)); ok {
		t.Fatal("handshake response must have no overflow verdict")
	}
}

func TestBrowserWSHandshakeResp375WiringPin(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{
		"var wsHandshakeResp375 cdpWSHandshakeResp375",
		`case "Network.webSocketHandshakeResponseReceived":`,
		"wsHandshakeResp375.record(sessionID, params)",
	} {
		if !strings.Contains(string(src), pin) {
			t.Fatalf("browser.go missing wiring pin %q", pin)
		}
	}
	if n := strings.Count(string(src), "wsHandshakeResp375.drain()"); n < 2 {
		t.Fatalf("browser.go wsHandshakeResp375.drain() sites = %d, want >= 2 (success + evaluate-error)", n)
	}
	if n := strings.Count(string(src), "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go onEventSync assignments = %d, want exactly 1", n)
	}
}
