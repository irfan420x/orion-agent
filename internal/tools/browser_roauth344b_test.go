package tools

// r344 lane B: read-only-action (snapshot/scroll) BiDi auth leg,
// closing the residual named in browser_bidiauth329.go. Every
// session action best-effort subscribes network.authRequired;
// the read-only leg records sanitized evidence only — never
// poison, never continueWithAuth (nothing of ours is blocked),
// never credentials. Intercept leg behaviour is unchanged.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBrowserROAuth344bEvidenceOnlySanitized(t *testing.T) {
	ev := handleBiDiAuthReadOnly344b(json.RawMessage(bidiAuthFixture329))
	if !strings.Contains(ev, "basic") || !strings.Contains(ev, "https://example.com") ||
		!strings.Contains(ev, "read-only") {
		t.Fatalf("evidence = %q", ev)
	}
	if strings.Contains(ev, "cancelled") {
		t.Fatalf("read-only evidence must not claim a cancel: %q", ev)
	}
	for _, leak := range []string{"SECRET", "private", "token", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaked %q: %q", leak, ev)
		}
	}
	// Malformed params: generic evidence, never a poison verdict.
	ev = handleBiDiAuthReadOnly344b(json.RawMessage(`{bad`))
	if !strings.Contains(ev, "Auth:") || !strings.Contains(ev, "read-only") {
		t.Fatalf("malformed evidence = %q", ev)
	}
}

func TestBrowserROAuth344bEventBranchNoPoisonNoCancel(t *testing.T) {
	// client is nil: any poison/cancel attempt would panic —
	// the read-only branch must only record evidence.
	conn := &bidiConn{contextID: "ctx-1"}
	conn.handleBiDiEvent(bidiAuthEvent329, json.RawMessage(bidiAuthFixture329))
	conn.handleBiDiEvent(bidiAuthEvent329, json.RawMessage(`{bad`))
	if len(conn.dialogs319) != 2 {
		t.Fatalf("evidence lines = %v", conn.dialogs319)
	}
}

func TestBrowserROAuth344bSubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"browsingContext.userPromptOpened"}}
	var gotMethod string
	var gotEvents []string
	recordedBeforeCall := false
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod = method
		gotEvents, _ = params["events"].([]string)
		for _, ev := range conn.subscribedEvents {
			if ev == bidiAuthEvent329 {
				recordedBeforeCall = true
			}
		}
		return nil
	}
	subscribeBiDiAuth344b(context.Background(), conn, call)
	if gotMethod != "session.subscribe" || len(gotEvents) != 1 || gotEvents[0] != bidiAuthEvent329 {
		t.Fatalf("subscribe = %q %v", gotMethod, gotEvents)
	}
	if !recordedBeforeCall {
		t.Fatal("event must be recorded in subscribedEvents before the call (teardown unsubscribe)")
	}
	if len(conn.dialogs319) != 0 {
		t.Fatalf("innocent subscribe must record no evidence: %v", conn.dialogs319)
	}
	// Failure: recorded evidence, no error escapes (old Firefox
	// without the event must not regress snapshot/scroll).
	conn2 := &bidiConn{}
	subscribeBiDiAuth344b(context.Background(), conn2,
		func(context.Context, string, map[string]any) error { return errors.New("unknown event") })
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}

func TestBrowserROAuth344bOverflowLegs(t *testing.T) {
	ro := &bidiConn{contextID: "ctx-1"}
	if cmd, _, ok := ro.overflowVerdict326b(bidiAuthEvent329,
		json.RawMessage(bidiAuthFixture329)); ok {
		t.Fatalf("read-only overflow must not cancel a challenge Orion never blocked: %q", cmd)
	}
	intercept := &bidiConn{contextID: "ctx-1", interceptLeg: true}
	cmd, params, ok := intercept.overflowVerdict326b(bidiAuthEvent329,
		json.RawMessage(bidiAuthFixture329))
	if !ok || cmd != "network.continueWithAuth" {
		t.Fatalf("intercept overflow = %q %v %v", cmd, params, ok)
	}
}
