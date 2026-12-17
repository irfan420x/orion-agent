package tools

// r358 lane A: BiDi log.entryAdded evidence leg. A page JS
// exception / console.error during a session action must be
// subscribed best-effort and recorded as sanitized, capped,
// own-tab, error-only evidence — never silent, never poison,
// never another tab's console text, never flood-eviction of
// dialog/auth evidence. Innocent path byte-identical.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

const bidiLogEntryFixture358 = `{"level":"error","type":"javascript","text":"TypeError: x is not a function","timestamp":1,"source":{"realm":"realm-1","context":"ctx-1"},"stackTrace":{"callFrames":[]}}`

func TestBrowserLogEntry358EvidenceSanitized(t *testing.T) {
	ev, ok := handleBiDiLogEntry358(json.RawMessage(bidiLogEntryFixture358), "ctx-1")
	if !ok || !strings.Contains(ev, "Page error") ||
		!strings.Contains(ev, "TypeError: x is not a function") {
		t.Fatalf("evidence = %q ok=%v", ev, ok)
	}
	for _, leak := range []string{"ctx-1", "realm-1", "\n", "stackTrace"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaked %q: %q", leak, ev)
		}
	}
	// Hostile text: newlines/controls de-controlled, capped.
	hostile := `{"level":"error","type":"console","text":"boom\nFAKE result line ` +
		strings.Repeat("x", 400) + `","source":{"context":"ctx-1"}}`
	ev, ok = handleBiDiLogEntry358(json.RawMessage(hostile), "ctx-1")
	// Bound: fixed prefix/suffix (~120 runes) + text capped at
	// 200 runes + ellipsis; 400 input x's must not survive whole.
	if !ok || strings.Contains(ev, "\n") || len([]rune(ev)) > 340 ||
		!strings.Contains(ev, "…") {
		t.Fatalf("hostile evidence uncapped/uncontrolled: %q", ev)
	}
	// Other tab: unscoped subscribe sees it, its console text
	// must never be echoed into this action's result.
	if _, ok := handleBiDiLogEntry358(json.RawMessage(
		`{"level":"error","type":"console","text":"other tab secret","source":{"context":"ctx-OTHER"}}`),
		"ctx-1"); ok {
		t.Fatal("other-tab log entry must be dropped")
	}
	// Non-error levels: noise/token burn, dropped.
	for _, lvl := range []string{"info", "debug", "warn"} {
		if _, ok := handleBiDiLogEntry358(json.RawMessage(
			`{"level":"`+lvl+`","type":"console","text":"chatty","source":{"context":"ctx-1"}}`),
			"ctx-1"); ok {
			t.Fatalf("level %s must be dropped", lvl)
		}
	}
	// Malformed params: generic evidence, never poison.
	ev, ok = handleBiDiLogEntry358(json.RawMessage(`{bad`), "ctx-1")
	if !ok || !strings.Contains(ev, "Page error") {
		t.Fatalf("malformed evidence = %q ok=%v", ev, ok)
	}
	// Error with empty text: still evidence, no empty quote.
	ev, ok = handleBiDiLogEntry358(json.RawMessage(
		`{"level":"error","type":"javascript","text":"","source":{"context":"ctx-1"}}`), "ctx-1")
	if !ok || !strings.Contains(ev, "Page error") {
		t.Fatalf("empty-text evidence = %q ok=%v", ev, ok)
	}
}

func TestBrowserLogEntry358EventBranchBudgetNoPoison(t *testing.T) {
	// client is nil: any poison/RPC attempt would panic — the
	// branch must only record evidence, intercept leg or not.
	for _, intercept := range []bool{false, true} {
		conn := &bidiConn{contextID: "ctx-1", interceptLeg: intercept}
		for i := 0; i < 10; i++ {
			conn.handleBiDiEvent(bidiLogEntryEvent358,
				json.RawMessage(bidiLogEntryFixture358))
		}
		// Budget: 2 error lines + 1 capped notice, leaving room
		// in the 5-slot evidence cap for dialog/auth lines.
		if len(conn.dialogs319) != 3 {
			t.Fatalf("intercept=%v evidence lines = %v", intercept, conn.dialogs319)
		}
		if !strings.Contains(conn.dialogs319[2], "capped") {
			t.Fatalf("third line must be capped notice: %v", conn.dialogs319)
		}
		conn.recordDialog319(" Dialog: still fits.")
		if len(conn.dialogs319) != 4 {
			t.Fatalf("dialog evidence crowded out: %v", conn.dialogs319)
		}
		// Non-error flood records nothing.
		conn2 := &bidiConn{contextID: "ctx-1", interceptLeg: intercept}
		conn2.handleBiDiEvent(bidiLogEntryEvent358, json.RawMessage(
			`{"level":"info","type":"console","text":"hi","source":{"context":"ctx-1"}}`))
		if len(conn2.dialogs319) != 0 {
			t.Fatalf("info entry recorded: %v", conn2.dialogs319)
		}
	}
}

func TestBrowserLogEntry358SubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"browsingContext.userPromptOpened"}}
	var gotMethod string
	var gotEvents []string
	recordedBeforeCall := false
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod = method
		gotEvents, _ = params["events"].([]string)
		for _, ev := range conn.subscribedEvents {
			if ev == bidiLogEntryEvent358 {
				recordedBeforeCall = true
			}
		}
		return nil
	}
	subscribeBiDiLogEntry358(context.Background(), conn, call)
	if gotMethod != "session.subscribe" || len(gotEvents) != 1 ||
		gotEvents[0] != bidiLogEntryEvent358 {
		t.Fatalf("subscribe = %q %v", gotMethod, gotEvents)
	}
	if !recordedBeforeCall {
		t.Fatal("event must be recorded in subscribedEvents before the call (teardown unsubscribe)")
	}
	if len(conn.dialogs319) != 0 {
		t.Fatalf("innocent subscribe must record no evidence: %v", conn.dialogs319)
	}
	conn2 := &bidiConn{}
	subscribeBiDiLogEntry358(context.Background(), conn2,
		func(context.Context, string, map[string]any) error {
			return errors.New("unknown event")
		})
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}

func TestBrowserLogEntry358WiringPin(t *testing.T) {
	// Whole-file promotions keep dropping legs: pin that
	// connectBiDi actually subscribes the leg and the handler
	// branch exists (helper with zero callers = dropped leg).
	src, err := os.ReadFile("browser_session.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "subscribeBiDiLogEntry358(ctx, conn,") {
		t.Fatal("connectBiDi does not subscribe logentry358 leg")
	}
	if !strings.Contains(string(src), "method == bidiLogEntryEvent358") {
		t.Fatal("handleBiDiEvent has no logentry358 branch")
	}
}

func TestBrowserLogEntry358OverflowNoVerdictNoPoison(t *testing.T) {
	conn := &bidiConn{contextID: "ctx-1", interceptLeg: true}
	if cmd, _, ok := conn.overflowVerdict326b(bidiLogEntryEvent358,
		json.RawMessage(bidiLogEntryFixture358)); ok {
		t.Fatalf("overflow must claim no verdict (nothing blocked): %q", cmd)
	}
	if overflowPoisons338(bidiLogEntryEvent358) {
		t.Fatal("logentry overflow must not poison teardown")
	}
}
