package tools

// r365 lane A browser-redirectorder365: cdpClient dispatched
// every event on its own goroutine, so mainDocStatus300
// last-writer-wins followed goroutine schedule, not wire
// order — a redirect 301 overwrote the final 200 in 5/20
// targeted runs on main b2786d06, and awaitStatus300 polling
// could not recover the overwritten final. The status
// recorder now runs inline on the reader goroutine
// (onEventSync). These pins fail if the sync path or its
// drivePage wiring is dropped by a whole-file promotion.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func docStatusParams365(frame string, status int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(
		`{"frameId":%q,"type":"Document","response":{"status":%d,"url":"https://example.com/"}}`,
		frame, status))
}

func TestCDPSyncEvent365WireOrderFinalStatus(t *testing.T) {
	docStatus := &mainDocStatus300{}
	async := make(chan string, 8)
	client := &cdpClient{onEvent: func(method string, params json.RawMessage, sessionID string) {
		async <- method
	}}
	client.cond = sync.NewCond(&client.mu)
	// Same shape as drivePage's registration.
	client.onEventSync = func(method string, params json.RawMessage, sessionID string) bool {
		if method == "Network.responseReceived" && sessionID == "" {
			docStatus.record(params)
			return true
		}
		return false
	}
	// Wire order: redirect hop, final, subframe, child session.
	client.dispatchEventSession("Network.responseReceived", docStatusParams365("F", 301), "")
	client.dispatchEventSession("Network.responseReceived", docStatusParams365("F", 200), "")
	client.dispatchEventSession("Network.responseReceived", docStatusParams365("SUB", 500), "")
	client.dispatchEventSession("Network.responseReceived", docStatusParams365("F", 503), "CHILD1")
	// Sync handling is inline: final status is already settled
	// when dispatch returns, no polling or scheduling window.
	if got := docStatus.status("F"); got != 200 {
		t.Fatalf("main frame status = %d, want final 200 (301 hop overwrote it)", got)
	}
	// Only the child-session event falls through to async,
	// where drivePage's case ignores it (sessionID != "").
	select {
	case m := <-async:
		if m != "Network.responseReceived" {
			t.Fatalf("async handler got %q, want child Network.responseReceived fallthrough", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("child-session event never fell through to async")
	}
	if got := docStatus.status("F"); got != 200 {
		t.Fatalf("main frame status after child event = %d, want 200", got)
	}
	// Non-sync events still dispatch async (Fetch verdicts must
	// never stall the reader).
	client.dispatchEventSession("Page.loadEventFired", json.RawMessage(`{}`), "")
	select {
	case m := <-async:
		if m != "Page.loadEventFired" {
			t.Fatalf("async handler got %q, want Page.loadEventFired", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("async event never dispatched")
	}
}

// Wiring pin: dropped-wiring promotions must fail a test, not
// silently return the status leg to racy async dispatch.
func TestBrowserRedirectOrder365WiringPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"client.onEventSync = func(method string, params json.RawMessage, sessionID string) bool {",
		`if method == "Network.responseReceived" && sessionID == "" {`,
		"docStatus.record(params)",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("browser.go missing r365 wiring %q", want)
		}
	}
	cdp, err := os.ReadFile("cdp.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cdp), "c.onEventSync(method, params, sessionID)") {
		t.Fatal("cdp.go missing onEventSync dispatch")
	}
}
