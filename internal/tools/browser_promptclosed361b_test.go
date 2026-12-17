package tools

// r361 lane B: BiDi dialog-accepted evidence leg. Orion only ever
// dismisses dialogs (accept=false); a confirm/prompt/beforeunload
// closed with accepted=true was accepted by the owner/another
// client and must not read as "dismissed". accepted=false and
// alert closures are silent (indistinguishable/ambiguous), so the
// innocent path stays byte-identical.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestBrowserPromptClosed361bAcceptedEvidenceSanitized(t *testing.T) {
	for _, kind := range []string{"confirm", "prompt", "beforeunload"} {
		params := `{"context":"ctx-1","accepted":true,"type":"` + kind + `","userText":"secret-typed"}`
		ev, ok := handleBiDiPromptClosed361b(json.RawMessage(params), "ctx-1")
		if !ok || !strings.Contains(ev, "ACCEPTED") || !strings.Contains(ev, kind) ||
			!strings.Contains(ev, "never accepts") {
			t.Fatalf("%s evidence = %q ok=%v", kind, ev, ok)
		}
		for _, leak := range []string{"ctx-1", "secret-typed", "\n"} {
			if strings.Contains(ev, leak) {
				t.Fatalf("%s evidence leaked %q: %q", kind, leak, ev)
			}
		}
	}
}

func TestBrowserPromptClosed361bSilentCases(t *testing.T) {
	cases := map[string]string{
		// Ours or owner's dismiss: indistinguishable, already
		// evidenced by the opened leg; recording duplicates.
		"dismissed confirm": `{"context":"ctx-1","accepted":false,"type":"confirm"}`,
		// Alert accept has no effect, always acknowledged:
		// accepted flag ambiguous, never attribute.
		"accepted alert": `{"context":"ctx-1","accepted":true,"type":"alert"}`,
		// Another tab's dialog is not this action's evidence.
		"other tab": `{"context":"ctx-OTHER","accepted":true,"type":"confirm"}`,
	}
	for name, params := range cases {
		if ev, ok := handleBiDiPromptClosed361b(json.RawMessage(params), "ctx-1"); ok {
			t.Fatalf("%s must be silent, got %q", name, ev)
		}
	}
	// Malformed params: generic evidence, never a poison verdict.
	ev, ok := handleBiDiPromptClosed361b(json.RawMessage(`{bad`), "ctx-1")
	if !ok || !strings.Contains(ev, "Dialog") {
		t.Fatalf("malformed evidence = %q ok=%v", ev, ok)
	}
}

func TestBrowserPromptClosed361bEventBranchNoPoison(t *testing.T) {
	// client is nil: any poison/RPC attempt would panic — the
	// branch must only record evidence, intercept leg or not.
	for _, intercept := range []bool{false, true} {
		conn := &bidiConn{contextID: "ctx-1", interceptLeg: intercept}
		conn.handleBiDiEvent(bidiPromptClosedEvent361b,
			json.RawMessage(`{"context":"ctx-1","accepted":true,"type":"confirm"}`))
		conn.handleBiDiEvent(bidiPromptClosedEvent361b,
			json.RawMessage(`{"context":"ctx-1","accepted":false,"type":"confirm"}`))
		if len(conn.dialogs319) != 1 {
			t.Fatalf("intercept=%v evidence lines = %v", intercept, conn.dialogs319)
		}
	}
}

func TestBrowserPromptClosed361bSubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"browsingContext.userPromptOpened"}}
	var gotMethod string
	var gotEvents []string
	recordedBeforeCall := false
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod = method
		gotEvents, _ = params["events"].([]string)
		for _, ev := range conn.subscribedEvents {
			if ev == bidiPromptClosedEvent361b {
				recordedBeforeCall = true
			}
		}
		return nil
	}
	subscribeBiDiPromptClosed361b(context.Background(), conn, call)
	if gotMethod != "session.subscribe" || len(gotEvents) != 1 ||
		gotEvents[0] != bidiPromptClosedEvent361b {
		t.Fatalf("subscribe = %q %v", gotMethod, gotEvents)
	}
	if !recordedBeforeCall {
		t.Fatal("event must be recorded in subscribedEvents before the call (teardown unsubscribe)")
	}
	if len(conn.dialogs319) != 0 {
		t.Fatalf("innocent subscribe must record no evidence: %v", conn.dialogs319)
	}
	conn2 := &bidiConn{}
	subscribeBiDiPromptClosed361b(context.Background(), conn2,
		func(context.Context, string, map[string]any) error {
			return errors.New("unknown event")
		})
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}

func TestBrowserPromptClosed361bWiringPin(t *testing.T) {
	src, err := os.ReadFile("browser_session.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "subscribeBiDiPromptClosed361b(ctx, conn,") {
		t.Fatal("connectBiDi does not subscribe promptclosed361b leg")
	}
	if !strings.Contains(string(src), "handleBiDiPromptClosed361b(params, c.contextID)") {
		t.Fatal("handleBiDiEvent does not branch promptclosed361b leg")
	}
}

func TestBrowserPromptClosed361bOverflowNoVerdictNoPoison(t *testing.T) {
	conn := &bidiConn{contextID: "ctx-1", interceptLeg: true}
	if cmd, _, ok := conn.overflowVerdict326b(bidiPromptClosedEvent361b,
		json.RawMessage(`{"context":"ctx-1","accepted":true,"type":"confirm"}`)); ok {
		t.Fatalf("overflow must claim no verdict (nothing blocked): %q", cmd)
	}
	if overflowPoisons338(bidiPromptClosedEvent361b) {
		t.Fatal("promptclosed overflow must not poison teardown")
	}
}
