package tools

// r332 lane A: dialog/auth evidence drain race. Evidence is
// recorded only after the dismiss/cancel RPC returns, but
// dismissing unblocks page JS, so the action result can be
// built (and evidence drained) before the handler goroutine
// records it — evidence silently lost (r331 union331
// TestBrowser-all FAIL on the 326b snapshot test). The drain
// seam must wait (bounded) for in-flight event handlers.

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBrowserDialogRace332DrainWaitsForInflightHandler(t *testing.T) {
	conn := &bidiConn{}
	client := &cdpClient{onEvent: func(method string, params json.RawMessage, sessionID string) {
		// Simulate the dismiss RPC still in flight while the
		// evaluate reply has already returned.
		time.Sleep(150 * time.Millisecond)
		conn.recordDialog319(" Dialog: confirm \"Leave page?\" dismissed (never auto-accepted).")
	}}
	conn.client = client
	client.dispatchEvent("browsingContext.userPromptOpened", json.RawMessage(`{}`))
	got := conn.drainDialogs319()
	if !strings.Contains(got, "Leave page?") || !strings.Contains(got, "dismissed") {
		t.Fatalf("drain lost in-flight dialog evidence: %q", got)
	}
	// Second drain is empty (evidence drained exactly once).
	if got := conn.drainDialogs319(); got != "" {
		t.Fatalf("second drain = %q, want empty", got)
	}
}

func TestBrowserDialogRace332DrainInnocentImmediate(t *testing.T) {
	// No client / no handlers: byte-identical empty drain, no wait.
	conn := &bidiConn{}
	start := time.Now()
	if got := conn.drainDialogs319(); got != "" {
		t.Fatalf("innocent drain = %q, want empty", got)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("innocent drain waited %v", elapsed)
	}
	conn2 := &bidiConn{client: &cdpClient{}}
	if got := conn2.drainDialogs319(); got != "" {
		t.Fatalf("idle-client drain = %q, want empty", got)
	}
}

func TestBrowserDialogRace332DrainBoundedOnStuckHandler(t *testing.T) {
	old := browserDialogDrainWait332
	browserDialogDrainWait332 = 100 * time.Millisecond
	defer func() { browserDialogDrainWait332 = old }()
	release := make(chan struct{})
	conn := &bidiConn{}
	client := &cdpClient{onEvent: func(method string, params json.RawMessage, sessionID string) {
		<-release
		conn.recordDialog319(" Dialog: alert \"late\" dismissed (never auto-accepted).")
	}}
	conn.client = client
	client.dispatchEvent("browsingContext.userPromptOpened", json.RawMessage(`{}`))
	start := time.Now()
	got := conn.drainDialogs319()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("stuck-handler drain waited %v, want bounded", elapsed)
	}
	if got != "" {
		t.Fatalf("stuck-handler drain = %q, want empty (evidence past bound is lost, disclosed)", got)
	}
	close(release)
	if !client.waitInflightEvents332(2 * time.Second) {
		t.Fatal("handler did not finish after release")
	}
}
