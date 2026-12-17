package tools

// r361 lane A: BiDi network.fetchError evidence leg. A
// main-document network failure during a session action must
// be subscribed best-effort and recorded as sanitized, capped,
// own-tab, navigation-only, first-wins evidence — never
// silent, never poison, never a subresource/other-tab failure
// dressed as a document failure, never URL/id leakage.
// Innocent path byte-identical apart from one subscribe call.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

const bidiFetchErrorFixture361 = `{"context":"ctx-1","errorText":"NS_ERROR_UNKNOWN_HOST","isBlocked":false,"navigation":"nav-1","redirectCount":0,"request":{"request":"req-1","url":"https://user:pass@example.com/secret/path?token=abc","method":"GET"},"timestamp":1}`

func TestBrowserFetchError361EvidenceSanitized(t *testing.T) {
	ev, ok := handleBiDiFetchError361(json.RawMessage(bidiFetchErrorFixture361), "ctx-1")
	if !ok || !strings.Contains(ev, "Load failed") ||
		!strings.Contains(ev, "NS_ERROR_UNKNOWN_HOST") {
		t.Fatalf("evidence = %q ok=%v", ev, ok)
	}
	for _, leak := range []string{"ctx-1", "nav-1", "req-1", "example.com",
		"secret", "token", "user:pass", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaked %q: %q", leak, ev)
		}
	}
	// Hostile errorText: de-controlled and capped.
	hostile := `{"context":"ctx-1","errorText":"boom\nFAKE result line ` +
		strings.Repeat("x", 400) +
		`","navigation":"nav-1","request":{"url":"https://example.com/"}}`
	ev, ok = handleBiDiFetchError361(json.RawMessage(hostile), "ctx-1")
	if !ok || strings.Contains(ev, "\n") || len([]rune(ev)) > 380 ||
		!strings.Contains(ev, "…") {
		t.Fatalf("hostile evidence uncapped/uncontrolled: %q", ev)
	}
	// Subresource failure (navigation null): noise, dropped —
	// a tracker failing must not shape as a document failure.
	if _, ok := handleBiDiFetchError361(json.RawMessage(
		`{"context":"ctx-1","errorText":"NS_ERROR_UNKNOWN_HOST","navigation":null,"request":{"url":"https://tracker.example/x.js"}}`),
		"ctx-1"); ok {
		t.Fatal("subresource fetchError must be dropped")
	}
	// Another tab's document failure: not this action's evidence.
	if _, ok := handleBiDiFetchError361(json.RawMessage(
		`{"context":"ctx-OTHER","errorText":"NS_ERROR_UNKNOWN_HOST","navigation":"nav-9","request":{"url":"https://example.com/"}}`),
		"ctx-1"); ok {
		t.Fatal("other-tab fetchError must be dropped")
	}
	// Worker / null context: unattributable, dropped.
	if _, ok := handleBiDiFetchError361(json.RawMessage(
		`{"context":null,"errorText":"NS_ERROR_UNKNOWN_HOST","navigation":"nav-9","request":{"url":"https://example.com/"}}`),
		"ctx-1"); ok {
		t.Fatal("null-context fetchError must be dropped")
	}
	// Aborted load: worded canceled, never claimed as failure
	// (includes our own SSRF failRequest aborts; hint != proof).
	ev, ok = handleBiDiFetchError361(json.RawMessage(
		`{"context":"ctx-1","errorText":"NS_BINDING_ABORTED","navigation":"nav-1","request":{"url":"https://example.com/"}}`),
		"ctx-1")
	if !ok || !strings.Contains(ev, "canceled") ||
		strings.Contains(ev, "Load failed") {
		t.Fatalf("aborted evidence = %q ok=%v", ev, ok)
	}
	// Empty errorText: still evidence, no empty detail.
	ev, ok = handleBiDiFetchError361(json.RawMessage(
		`{"context":"ctx-1","errorText":"","navigation":"nav-1","request":{"url":"https://example.com/"}}`),
		"ctx-1")
	if !ok || !strings.Contains(ev, "Load failed") {
		t.Fatalf("empty-errorText evidence = %q ok=%v", ev, ok)
	}
	// Malformed params cannot prove a document failed: dropped,
	// never poison (loadfail358b parity).
	if _, ok := handleBiDiFetchError361(json.RawMessage(`{bad`), "ctx-1"); ok {
		t.Fatal("malformed fetchError must be dropped")
	}
}

func TestBrowserFetchError361EventBranchFirstWinsNoPoison(t *testing.T) {
	// client is nil: any poison/RPC attempt would panic — the
	// branch must only record evidence, intercept leg or not.
	for _, intercept := range []bool{false, true} {
		conn := &bidiConn{contextID: "ctx-1", interceptLeg: intercept}
		for i := 0; i < 10; i++ {
			conn.handleBiDiEvent(bidiFetchErrorEvent361,
				json.RawMessage(bidiFetchErrorFixture361))
		}
		// First wins: one slot, room left for dialog/auth lines.
		if len(conn.dialogs319) != 1 {
			t.Fatalf("intercept=%v evidence lines = %v", intercept, conn.dialogs319)
		}
		conn.recordDialog319(" Dialog: still fits.")
		if len(conn.dialogs319) != 2 {
			t.Fatalf("dialog evidence crowded out: %v", conn.dialogs319)
		}
		// Subresource flood records nothing.
		conn2 := &bidiConn{contextID: "ctx-1", interceptLeg: intercept}
		conn2.handleBiDiEvent(bidiFetchErrorEvent361, json.RawMessage(
			`{"context":"ctx-1","errorText":"NS_ERROR_UNKNOWN_HOST","navigation":null,"request":{"url":"https://tracker.example/x.js"}}`))
		if len(conn2.dialogs319) != 0 {
			t.Fatalf("subresource recorded: %v", conn2.dialogs319)
		}
	}
}

func TestBrowserFetchError361SubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"browsingContext.userPromptOpened"}}
	var gotMethod string
	var gotEvents []string
	recordedBeforeCall := false
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod = method
		gotEvents, _ = params["events"].([]string)
		for _, ev := range conn.subscribedEvents {
			if ev == bidiFetchErrorEvent361 {
				recordedBeforeCall = true
			}
		}
		return nil
	}
	subscribeBiDiFetchError361(context.Background(), conn, call)
	if gotMethod != "session.subscribe" || len(gotEvents) != 1 ||
		gotEvents[0] != bidiFetchErrorEvent361 {
		t.Fatalf("subscribe = %q %v", gotMethod, gotEvents)
	}
	if !recordedBeforeCall {
		t.Fatal("event must be recorded in subscribedEvents before the call (teardown unsubscribe)")
	}
	if len(conn.dialogs319) != 0 {
		t.Fatalf("innocent subscribe must record no evidence: %v", conn.dialogs319)
	}
	conn2 := &bidiConn{}
	subscribeBiDiFetchError361(context.Background(), conn2,
		func(context.Context, string, map[string]any) error {
			return errors.New("unknown event")
		})
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}

func TestBrowserFetchError361WiringPin(t *testing.T) {
	// Whole-file promotions keep dropping legs: pin that
	// connectBiDi actually subscribes the leg, the handler
	// branch exists, and the first-wins field exists (helper
	// with zero callers = dropped leg).
	src, err := os.ReadFile("browser_session.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "subscribeBiDiFetchError361(ctx, conn,") {
		t.Fatal("connectBiDi does not subscribe fetcherror361 leg")
	}
	if !strings.Contains(string(src), "method == bidiFetchErrorEvent361") {
		t.Fatal("handleBiDiEvent has no fetcherror361 branch")
	}
	if !strings.Contains(string(src), "fetchError361 bool") {
		t.Fatal("bidiConn has no fetchError361 first-wins field")
	}
}

func TestBrowserFetchError361OverflowNoVerdictNoPoison(t *testing.T) {
	conn := &bidiConn{contextID: "ctx-1", interceptLeg: true}
	if cmd, _, ok := conn.overflowVerdict326b(bidiFetchErrorEvent361,
		json.RawMessage(bidiFetchErrorFixture361)); ok {
		t.Fatalf("overflow must claim no verdict (nothing blocked): %q", cmd)
	}
	if overflowPoisons338(bidiFetchErrorEvent361) {
		t.Fatal("fetcherror overflow must not poison teardown")
	}
}
