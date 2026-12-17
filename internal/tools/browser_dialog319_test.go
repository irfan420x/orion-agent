package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// r319: JS dialog (alert/confirm/prompt) during navigate/click/type
// must be dismissed (never auto-accepted) with sanitized evidence,
// instead of blocking evaluate to the 30s timeout with no evidence.

func TestBrowserDialog319ConfirmDismissedWithEvidence(t *testing.T) {
	var gotMethod string
	var gotParams map[string]any
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod, gotParams = method, params
		return nil
	}
	ev := handleUserPrompt319(context.Background(), "ctx-1",
		json.RawMessage(`{"context":"ctx-1","type":"confirm","message":"Delete everything?","defaultValue":"SECRETDEFAULT"}`), call)
	if gotMethod != "browsingContext.handleUserPrompt" {
		t.Fatalf("method = %q", gotMethod)
	}
	if gotParams["accept"] != false {
		t.Fatalf("confirm must be dismissed, params = %v", gotParams)
	}
	if gotParams["context"] != "ctx-1" {
		t.Fatalf("context = %v", gotParams["context"])
	}
	if !strings.Contains(ev, "confirm") || !strings.Contains(ev, "Delete everything?") || !strings.Contains(ev, "dismissed") {
		t.Fatalf("evidence = %q", ev)
	}
	if strings.Contains(ev, "SECRETDEFAULT") {
		t.Fatalf("defaultValue leaked in evidence: %q", ev)
	}
}

func TestBrowserDialog319DismissFailureRecorded(t *testing.T) {
	call := func(context.Context, string, map[string]any) error { return errors.New("no such prompt") }
	ev := handleUserPrompt319(context.Background(), "ctx-1",
		json.RawMessage(`{"context":"ctx-1","type":"alert","message":"hi"}`), call)
	if !strings.Contains(ev, "dismiss failed") {
		t.Fatalf("evidence must record dismiss failure: %q", ev)
	}
}

func TestBrowserDialog319MalformedStillDismissesOwnContext(t *testing.T) {
	var gotParams map[string]any
	call := func(_ context.Context, _ string, params map[string]any) error { gotParams = params; return nil }
	ev := handleUserPrompt319(context.Background(), "ctx-9", json.RawMessage(`{bad`), call)
	if gotParams["context"] != "ctx-9" || gotParams["accept"] != false {
		t.Fatalf("malformed event must still dismiss own context: %v", gotParams)
	}
	if !strings.Contains(ev, "unknown") {
		t.Fatalf("evidence = %q", ev)
	}
}

func TestBrowserDialog319SubscribeEventsAndDrain(t *testing.T) {
	joined := strings.Join(browserInterceptEvents319, ",")
	if !strings.Contains(joined, "network.beforeRequestSent") ||
		!strings.Contains(joined, "browsingContext.userPromptOpened") {
		t.Fatalf("subscribe events = %q", joined)
	}
	conn := &bidiConn{}
	conn.recordDialog319(" Dialog: confirm \"x\" dismissed (never auto-accepted).")
	if got := browserDialogEvidence319(conn); !strings.Contains(got, "confirm") {
		t.Fatalf("drain = %q", got)
	}
	if got := browserDialogEvidence319(conn); got != "" {
		t.Fatalf("second drain must be empty, got %q", got)
	}
}
