package tools

// r329 lane A: HTTP auth challenge on the Firefox BiDi session
// must be cancelled (never credentials) with sanitized evidence,
// mirroring CDP authcancel327b on the leg it named as residual.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const bidiAuthFixture329 = `{"context":"ctx-1","isBlocked":true,"request":{"request":"req-7","url":"https://user:SECRET@example.com/private?token=SECRET2"},"response":{"status":401,"authChallenges":[{"scheme":"basic","realm":"Members\nArea"}]}}`

func TestBrowserBiDiAuth329CancelWithEvidence(t *testing.T) {
	var gotMethod string
	var gotParams map[string]any
	call := func(_ context.Context, method string, params map[string]any) error {
		gotMethod, gotParams = method, params
		return nil
	}
	ev, ok := handleBiDiAuth329(context.Background(), json.RawMessage(bidiAuthFixture329), call)
	if !ok {
		t.Fatal("well-formed blocked auth event must be answerable")
	}
	if gotMethod != "network.continueWithAuth" || gotParams["request"] != "req-7" || gotParams["action"] != "cancel" {
		t.Fatalf("verdict = %q %v (must cancel, never credentials)", gotMethod, gotParams)
	}
	if _, has := gotParams["credentials"]; has {
		t.Fatalf("credentials must never be sent: %v", gotParams)
	}
	if !strings.Contains(ev, "basic") || !strings.Contains(ev, "https://example.com") || !strings.Contains(ev, "cancelled") {
		t.Fatalf("evidence = %q", ev)
	}
	for _, leak := range []string{"SECRET", "private", "token", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaked %q: %q", leak, ev)
		}
	}
}

func TestBrowserBiDiAuth329MalformedNotAnswerable(t *testing.T) {
	called := false
	call := func(context.Context, string, map[string]any) error { called = true; return nil }
	if _, ok := handleBiDiAuth329(context.Background(), json.RawMessage(`{bad`), call); ok || called {
		t.Fatalf("malformed must be unanswerable (caller poisons), ok=%v called=%v", ok, called)
	}
	if _, ok := handleBiDiAuth329(context.Background(),
		json.RawMessage(`{"isBlocked":true,"request":{},"response":{"authChallenges":[{"scheme":"basic"}]}}`), call); ok || called {
		t.Fatalf("missing request id must be unanswerable, ok=%v called=%v", ok, called)
	}
}

func TestBrowserBiDiAuth329NotBlockedEvidenceOnly(t *testing.T) {
	called := false
	call := func(context.Context, string, map[string]any) error { called = true; return nil }
	ev, ok := handleBiDiAuth329(context.Background(),
		json.RawMessage(`{"isBlocked":false,"request":{"request":"r9","url":"https://example.com/x"},"response":{"status":407,"authChallenges":[{"scheme":"basic","realm":"proxy"}]}}`), call)
	if !ok || called {
		t.Fatalf("not-blocked: ok=%v called=%v (no verdict may be claimed)", ok, called)
	}
	if !strings.Contains(ev, "not intercepted") || strings.Contains(ev, "cancelled (") {
		t.Fatalf("evidence must not claim cancel: %q", ev)
	}
}

func TestBrowserBiDiAuth329CancelFailureRecorded(t *testing.T) {
	call := func(context.Context, string, map[string]any) error { return errors.New("request already gone") }
	ev, ok := handleBiDiAuth329(context.Background(), json.RawMessage(bidiAuthFixture329), call)
	if !ok || !strings.Contains(ev, "cancel failed") {
		t.Fatalf("ev=%q ok=%v", ev, ok)
	}
}

func TestBrowserBiDiAuth329OverflowCancels(t *testing.T) {
	cmd, params, ok := overflowVerdict("network.authRequired", json.RawMessage(bidiAuthFixture329))
	if !ok || cmd != "network.continueWithAuth" {
		t.Fatalf("overflow = %q %v %v", cmd, params, ok)
	}
	m, _ := params.(map[string]any)
	if m["request"] != "req-7" || m["action"] != "cancel" {
		t.Fatalf("overflow params = %v", m)
	}
	if _, _, ok := overflowVerdict("network.authRequired", json.RawMessage(`{bad`)); ok {
		t.Fatal("malformed overflow must not claim handled (caller poisons)")
	}
	if _, _, ok := overflowVerdict("network.authRequired",
		json.RawMessage(`{"isBlocked":false,"request":{"request":"r9"}}`)); ok {
		t.Fatal("not-blocked overflow needs no verdict")
	}
}
