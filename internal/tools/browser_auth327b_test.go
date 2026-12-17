package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// r327b: HTTP auth challenge on CDP extract must be cancelled
// (never credentials) with sanitized evidence, not left to
// browser-default handling with no evidence.

func TestBrowserAuth327bCancelWithEvidence(t *testing.T) {
	var gotSession, gotMethod string
	var gotParams map[string]any
	call := func(_ context.Context, sessionID, method string, params map[string]any) error {
		gotSession, gotMethod, gotParams = sessionID, method, params
		return nil
	}
	ev, ok := handleCDPAuth327b(context.Background(), "sess-9",
		json.RawMessage(`{"requestId":"r1","request":{"url":"https://user:SECRET@example.com/x"},"authChallenge":{"source":"Server","origin":"https://example.com","scheme":"basic","realm":"Members\nArea"}}`), call)
	if !ok {
		t.Fatal("well-formed auth event must be answerable")
	}
	if gotMethod != "Fetch.continueWithAuth" || gotSession != "sess-9" {
		t.Fatalf("method/session = %q/%q", gotMethod, gotSession)
	}
	if gotParams["requestId"] != "r1" {
		t.Fatalf("requestId = %v", gotParams)
	}
	resp, _ := gotParams["authChallengeResponse"].(map[string]any)
	if resp["response"] != "CancelAuth" {
		t.Fatalf("must cancel, never supply credentials: %v", resp)
	}
	if _, has := resp["username"]; has {
		t.Fatalf("username must never be sent: %v", resp)
	}
	if !strings.Contains(ev, "basic") || !strings.Contains(ev, "example.com") || !strings.Contains(ev, "cancelled") {
		t.Fatalf("evidence = %q", ev)
	}
	if strings.Contains(ev, "SECRET") || strings.Contains(ev, "\n") {
		t.Fatalf("evidence leaked secret/newline: %q", ev)
	}
}

func TestBrowserAuth327bMalformedNotAnswerable(t *testing.T) {
	called := false
	call := func(context.Context, string, string, map[string]any) error { called = true; return nil }
	if _, ok := handleCDPAuth327b(context.Background(), "", json.RawMessage(`{bad`), call); ok || called {
		t.Fatalf("malformed must be unanswerable (caller poisons), ok=%v called=%v", ok, called)
	}
	if _, ok := handleCDPAuth327b(context.Background(), "", json.RawMessage(`{"authChallenge":{"scheme":"digest"}}`), call); ok || called {
		t.Fatalf("missing requestId must be unanswerable, ok=%v called=%v", ok, called)
	}
}

func TestBrowserAuth327bCancelFailureRecorded(t *testing.T) {
	call := func(context.Context, string, string, map[string]any) error {
		return errors.New("request already gone")
	}
	ev, ok := handleCDPAuth327b(context.Background(), "",
		json.RawMessage(`{"requestId":"r2","authChallenge":{"origin":"https://a.example","scheme":"basic","realm":"x"}}`), call)
	if !ok || !strings.Contains(ev, "cancel failed") {
		t.Fatalf("ev=%q ok=%v", ev, ok)
	}
}

func TestBrowserAuth327bRecorderCapsAndDrains(t *testing.T) {
	var r cdpAuthRecorder327b
	for i := 0; i < 9; i++ {
		r.record(" Auth: basic challenge cancelled.")
	}
	out := r.drain()
	if !strings.Contains(out, "evidence capped") || strings.Count(out, "Auth:") > 5 {
		t.Fatalf("out = %q", out)
	}
	if r.drain() != "" {
		t.Fatal("second drain must be empty")
	}
}

func TestBrowserAuth327bOverflowCancels(t *testing.T) {
	cmd, params, ok := overflowVerdict("Fetch.authRequired",
		json.RawMessage(`{"requestId":"r3","authChallenge":{"scheme":"basic"}}`))
	if !ok || cmd != "Fetch.continueWithAuth" {
		t.Fatalf("overflow = %q %v %v", cmd, params, ok)
	}
	m, _ := params.(map[string]any)
	resp, _ := m["authChallengeResponse"].(map[string]any)
	if m["requestId"] != "r3" || resp["response"] != "CancelAuth" {
		t.Fatalf("overflow params = %v", m)
	}
	if _, _, ok := overflowVerdict("Fetch.authRequired", json.RawMessage(`{bad`)); ok {
		t.Fatal("malformed overflow must not claim handled (caller poisons)")
	}
}

func TestBrowserAuth327bShapeIncludesEvidence(t *testing.T) {
	page := &browserPage{URL: "https://example.com/", Title: "401", Text: "denied",
		Auth327b: " Auth: basic challenge from https://example.com cancelled (no credentials supplied)."}
	out := shapeBrowserResult(page, 1000, false)
	if !strings.Contains(out, "Auth: basic challenge") {
		t.Fatalf("shaped result missing auth evidence:\n%s", out)
	}
}
