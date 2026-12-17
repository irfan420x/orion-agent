package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// r325: JS dialog on the Chromium CDP extract path must be dismissed
// (never auto-accepted) with sanitized evidence, mirroring r319 BiDi,
// instead of blocking load/evaluate to timeout with no evidence.

func TestBrowserCDPDialog325ConfirmDismissedWithEvidence(t *testing.T) {
	var gotSession, gotMethod string
	var gotParams map[string]any
	call := func(_ context.Context, sessionID, method string, params map[string]any) error {
		gotSession, gotMethod, gotParams = sessionID, method, params
		return nil
	}
	ev := handleCDPDialog325(context.Background(), "sess-1",
		json.RawMessage(`{"url":"https://example.com/","message":"Delete everything?","type":"confirm","defaultPrompt":"SECRETDEFAULT"}`), call)
	if gotMethod != "Page.handleJavaScriptDialog" {
		t.Fatalf("method = %q", gotMethod)
	}
	if gotSession != "sess-1" {
		t.Fatalf("must answer on the event session, got %q", gotSession)
	}
	if gotParams["accept"] != false {
		t.Fatalf("confirm must be dismissed, params = %v", gotParams)
	}
	if _, ok := gotParams["promptText"]; ok {
		t.Fatalf("promptText must never be sent on dismiss: %v", gotParams)
	}
	if !strings.Contains(ev, "confirm") || !strings.Contains(ev, "Delete everything?") || !strings.Contains(ev, "dismissed") {
		t.Fatalf("evidence = %q", ev)
	}
	if strings.Contains(ev, "SECRETDEFAULT") {
		t.Fatalf("defaultPrompt leaked in evidence: %q", ev)
	}
}

func TestBrowserCDPDialog325DismissFailureRecorded(t *testing.T) {
	call := func(context.Context, string, string, map[string]any) error {
		return errors.New("no dialog is showing")
	}
	ev := handleCDPDialog325(context.Background(), "",
		json.RawMessage(`{"message":"hi","type":"alert"}`), call)
	if !strings.Contains(ev, "dismiss failed") {
		t.Fatalf("evidence must record dismiss failure: %q", ev)
	}
}

func TestBrowserCDPDialog325MalformedStillDismisses(t *testing.T) {
	var gotParams map[string]any
	call := func(_ context.Context, _, _ string, params map[string]any) error {
		gotParams = params
		return nil
	}
	ev := handleCDPDialog325(context.Background(), "", json.RawMessage(`{bad`), call)
	if gotParams["accept"] != false {
		t.Fatalf("malformed event must still dismiss: %v", gotParams)
	}
	if !strings.Contains(ev, "unknown") {
		t.Fatalf("evidence = %q", ev)
	}
}

func TestBrowserCDPDialog325RecorderCapsAndDrains(t *testing.T) {
	var r cdpDialogRecorder325
	for i := 0; i < 9; i++ {
		r.record(" Dialog: alert \"x\" dismissed (never auto-accepted).")
	}
	out := r.drain()
	if !strings.Contains(out, "evidence capped") {
		t.Fatalf("overflow must be counted, not silent: %q", out)
	}
	if n := strings.Count(out, "Dialog:"); n > 5 {
		t.Fatalf("evidence lines = %d, want <=5: %q", n, out)
	}
	if got := r.drain(); got != "" {
		t.Fatalf("second drain must be empty, got %q", got)
	}
}

func TestBrowserCDPDialog325OverflowVerdictDismisses(t *testing.T) {
	cmd, params, ok := overflowVerdict("Page.javascriptDialogOpening",
		json.RawMessage(`{"message":"hi","type":"confirm"}`))
	if !ok || cmd != "Page.handleJavaScriptDialog" {
		t.Fatalf("overflow verdict = %q %v %v", cmd, params, ok)
	}
	m, _ := params.(map[string]any)
	if m["accept"] != false {
		t.Fatalf("overflow dismiss must not accept: %v", m)
	}
}
