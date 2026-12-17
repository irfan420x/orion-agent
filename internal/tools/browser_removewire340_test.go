package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// r340 lane A: teardownIntercept337b (per-leg budgets, removal
// verdict feeds neutralise, r337b) lost its production wiring in
// the 3fecc914 sessionend whole-file promotion — close() reverted
// to one shared 2s ctx with both results discarded. A hanging /
// refused removeIntercept then leaks the intercept into a reused
// session with no neutralise. Behaviour seam: removal hangs
// server-side; close() must still unsubscribe AND blank the
// blocked context (fail-closed neutralise leg).
func TestBrowserRemoveWire340HangBlanksAndUnsubscribes(t *testing.T) {
	old := teardownLegTimeout337b
	teardownLegTimeout337b = 100 * time.Millisecond
	defer func() { teardownLegTimeout337b = old }()
	f := newFakeBiDi(t)
	f.hangOn = "network.removeIntercept"
	ws, err := dialCDPWebSocket(context.Background(),
		fmt.Sprintf("ws://127.0.0.1:%d/session", f.port(t)))
	if err != nil {
		t.Fatal(err)
	}
	client := newCDPClient(ws, func(string, json.RawMessage, string) {})
	conn := &bidiConn{
		client: client, contextID: "ctx-own", interceptID: "int-1",
		subscribed: true, subscribedEvents: []string{"network.beforeRequestSent"},
		blockedCtx: map[string]bool{"ctx-blocked": true},
	}
	conn.close()
	calls := f.joined()
	if !strings.Contains(calls, "network.removeIntercept") {
		t.Fatalf("removeIntercept never sent; calls=%q", calls)
	}
	if !strings.Contains(calls, "session.unsubscribe") {
		t.Fatalf("unsubscribe starved by hanging removal; calls=%q", calls)
	}
	if !strings.Contains(calls, "browsingContext.navigate") ||
		!strings.Contains(f.allParams(), "about:blank") ||
		!strings.Contains(f.allParams(), `"context":"ctx-blocked"`) {
		t.Fatalf("failed removal must blank blocked context (neutralise); calls=%q params=%q", calls, f.allParams())
	}
}

// Innocent leg: removal + unsubscribe succeed — no blanking.
func TestBrowserRemoveWire340InnocentNoBlank(t *testing.T) {
	f := newFakeBiDi(t)
	ws, err := dialCDPWebSocket(context.Background(),
		fmt.Sprintf("ws://127.0.0.1:%d/session", f.port(t)))
	if err != nil {
		t.Fatal(err)
	}
	client := newCDPClient(ws, func(string, json.RawMessage, string) {})
	conn := &bidiConn{
		client: client, contextID: "ctx-own", interceptID: "int-1",
		subscribed: true, subscribedEvents: []string{"network.beforeRequestSent"},
		blockedCtx: map[string]bool{"ctx-blocked": true},
	}
	conn.close()
	calls := f.joined()
	if !strings.Contains(calls, "network.removeIntercept") ||
		!strings.Contains(calls, "session.unsubscribe") {
		t.Fatalf("innocent teardown calls=%q, want remove+unsubscribe", calls)
	}
	if strings.Contains(calls, "browsingContext.navigate") {
		t.Fatalf("innocent teardown must not blank; calls=%q", calls)
	}
}
