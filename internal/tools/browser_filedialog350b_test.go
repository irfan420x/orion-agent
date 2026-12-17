package tools

// r350 lane B: BiDi file-picker evidence leg. A click handler
// that opens the native file picker must not return silent
// success: input.fileDialogOpened is subscribed best-effort on
// every session action and recorded as sanitized evidence.
// Orion never chooses files (no input.setFiles), never poisons
// (nothing of ours is blocked), innocent path byte-identical.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const bidiFileDialogFixture350b = `{"context":"ctx-1","element":{"type":"node","sharedId":"SECRET-SHARED-ID"},"multiple":true}`

func TestBrowserFileDialog350bEvidenceSanitized(t *testing.T) {
	ev := handleBiDiFileDialog350b(json.RawMessage(bidiFileDialogFixture350b), "ctx-1")
	if !strings.Contains(ev, "File picker") || !strings.Contains(ev, "multiple") ||
		!strings.Contains(ev, "cannot choose") {
		t.Fatalf("evidence = %q", ev)
	}
	for _, leak := range []string{"SECRET", "sharedId", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaked %q: %q", leak, ev)
		}
	}
	// Other tab: unscoped subscribe sees it, wording must not
	// claim the acted-on tab opened it.
	ev = handleBiDiFileDialog350b(
		json.RawMessage(`{"context":"ctx-OTHER","multiple":false}`), "ctx-1")
	if !strings.Contains(ev, "another tab") {
		t.Fatalf("other-tab evidence = %q", ev)
	}
	// Malformed params: generic evidence, never a poison verdict.
	ev = handleBiDiFileDialog350b(json.RawMessage(`{bad`), "ctx-1")
	if !strings.Contains(ev, "File picker") {
		t.Fatalf("malformed evidence = %q", ev)
	}
}

func TestBrowserFileDialog350bEventBranchNoPoison(t *testing.T) {
	// client is nil: any poison/RPC attempt would panic — the
	// branch must only record evidence, intercept leg or not.
	for _, intercept := range []bool{false, true} {
		conn := &bidiConn{contextID: "ctx-1", interceptLeg: intercept}
		conn.handleBiDiEvent(bidiFileDialogEvent350b,
			json.RawMessage(bidiFileDialogFixture350b))
		conn.handleBiDiEvent(bidiFileDialogEvent350b, json.RawMessage(`{bad`))
		if len(conn.dialogs319) != 2 {
			t.Fatalf("intercept=%v evidence lines = %v", intercept, conn.dialogs319)
		}
	}
}

func TestBrowserFileDialog350bSubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"browsingContext.userPromptOpened"}}
	var gotMethod string
	var gotEvents []string
	recordedBeforeCall := false
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod = method
		gotEvents, _ = params["events"].([]string)
		for _, ev := range conn.subscribedEvents {
			if ev == bidiFileDialogEvent350b {
				recordedBeforeCall = true
			}
		}
		return nil
	}
	subscribeBiDiFileDialog350b(context.Background(), conn, call)
	if gotMethod != "session.subscribe" || len(gotEvents) != 1 ||
		gotEvents[0] != bidiFileDialogEvent350b {
		t.Fatalf("subscribe = %q %v", gotMethod, gotEvents)
	}
	if !recordedBeforeCall {
		t.Fatal("event must be recorded in subscribedEvents before the call (teardown unsubscribe)")
	}
	if len(conn.dialogs319) != 0 {
		t.Fatalf("innocent subscribe must record no evidence: %v", conn.dialogs319)
	}
	// Failure: recorded evidence, no error escapes (old Firefox
	// without the event must not regress any action).
	conn2 := &bidiConn{}
	subscribeBiDiFileDialog350b(context.Background(), conn2,
		func(context.Context, string, map[string]any) error {
			return errors.New("unknown event")
		})
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}

func TestBrowserFileDialog350bOverflowNoVerdictNoPoison(t *testing.T) {
	conn := &bidiConn{contextID: "ctx-1", interceptLeg: true}
	if cmd, _, ok := conn.overflowVerdict326b(bidiFileDialogEvent350b,
		json.RawMessage(bidiFileDialogFixture350b)); ok {
		t.Fatalf("overflow must claim no verdict (nothing blocked): %q", cmd)
	}
	if overflowPoisons338(bidiFileDialogEvent350b) {
		t.Fatal("file picker overflow must not poison teardown")
	}
}
