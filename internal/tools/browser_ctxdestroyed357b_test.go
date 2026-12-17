package tools

// r357 lane B: BiDi tab-destroyed evidence leg. If the acted-on
// tab closes/crashes mid-action, browsingContext.contextDestroyed
// must be subscribed best-effort on every session action and
// recorded as sanitized evidence — never silent generic failure,
// never poison (no verdict owed), innocent path byte-identical.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

const bidiCtxDestroyedFixture357b = `{"context":"ctx-1"}`

func TestBrowserCtxDestroyed357bEvidenceSanitized(t *testing.T) {
	ev := handleBiDiCtxDestroyed357b(json.RawMessage(bidiCtxDestroyedFixture357b), "ctx-1")
	if !strings.Contains(ev, "Tab closed") || !strings.Contains(ev, "this tab") ||
		!strings.Contains(ev, "do not retry") {
		t.Fatalf("evidence = %q", ev)
	}
	for _, leak := range []string{"ctx-1", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaked %q: %q", leak, ev)
		}
	}
	// Other tab: unscoped subscribe sees it, wording must not
	// claim the acted-on tab died.
	ev = handleBiDiCtxDestroyed357b(json.RawMessage(`{"context":"ctx-OTHER"}`), "ctx-1")
	if !strings.Contains(ev, "another tab") {
		t.Fatalf("other-tab evidence = %q", ev)
	}
	// Malformed params: generic evidence, never a poison verdict.
	ev = handleBiDiCtxDestroyed357b(json.RawMessage(`{bad`), "ctx-1")
	if !strings.Contains(ev, "Tab closed") {
		t.Fatalf("malformed evidence = %q", ev)
	}
}

func TestBrowserCtxDestroyed357bEventBranchNoPoison(t *testing.T) {
	// client is nil: any poison/RPC attempt would panic — the
	// branch must only record evidence, intercept leg or not.
	for _, intercept := range []bool{false, true} {
		conn := &bidiConn{contextID: "ctx-1", interceptLeg: intercept}
		conn.handleBiDiEvent(bidiCtxDestroyedEvent357b,
			json.RawMessage(bidiCtxDestroyedFixture357b))
		conn.handleBiDiEvent(bidiCtxDestroyedEvent357b, json.RawMessage(`{bad`))
		if len(conn.dialogs319) != 2 {
			t.Fatalf("intercept=%v evidence lines = %v", intercept, conn.dialogs319)
		}
	}
}

func TestBrowserCtxDestroyed357bSubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"browsingContext.userPromptOpened"}}
	var gotMethod string
	var gotEvents []string
	recordedBeforeCall := false
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod = method
		gotEvents, _ = params["events"].([]string)
		for _, ev := range conn.subscribedEvents {
			if ev == bidiCtxDestroyedEvent357b {
				recordedBeforeCall = true
			}
		}
		return nil
	}
	subscribeBiDiCtxDestroyed357b(context.Background(), conn, call)
	if gotMethod != "session.subscribe" || len(gotEvents) != 1 ||
		gotEvents[0] != bidiCtxDestroyedEvent357b {
		t.Fatalf("subscribe = %q %v", gotMethod, gotEvents)
	}
	if !recordedBeforeCall {
		t.Fatal("event must be recorded in subscribedEvents before the call (teardown unsubscribe)")
	}
	if len(conn.dialogs319) != 0 {
		t.Fatalf("innocent subscribe must record no evidence: %v", conn.dialogs319)
	}
	conn2 := &bidiConn{}
	subscribeBiDiCtxDestroyed357b(context.Background(), conn2,
		func(context.Context, string, map[string]any) error {
			return errors.New("unknown event")
		})
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}

func TestBrowserCtxDestroyed357bWiringPin(t *testing.T) {
	// Whole-file promotions keep dropping legs: pin that
	// connectBiDi actually subscribes the leg (a helper with
	// zero callers is the recurring dropped-leg shape).
	src, err := os.ReadFile("browser_session.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "subscribeBiDiCtxDestroyed357b(ctx, conn,") {
		t.Fatal("connectBiDi does not subscribe ctxdestroyed357b leg")
	}
}

func TestBrowserCtxDestroyed357bOverflowNoVerdictNoPoison(t *testing.T) {
	conn := &bidiConn{contextID: "ctx-1", interceptLeg: true}
	if cmd, _, ok := conn.overflowVerdict326b(bidiCtxDestroyedEvent357b,
		json.RawMessage(bidiCtxDestroyedFixture357b)); ok {
		t.Fatalf("overflow must claim no verdict (nothing blocked): %q", cmd)
	}
	if overflowPoisons338(bidiCtxDestroyedEvent357b) {
		t.Fatal("ctxdestroyed overflow must not poison teardown")
	}
}
