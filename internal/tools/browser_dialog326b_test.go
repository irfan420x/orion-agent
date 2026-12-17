package tools

// r326 lane B: snapshot/scroll dialog leg (dialog319 residual).
// Read-only session actions must subscribe userPromptOpened
// (dialog-only, no network intercept), dismiss dialogs raised
// during evaluate (never auto-accept), drain the evidence into
// the result, and unsubscribe exactly what they subscribed —
// without importing the intercept teardown that neutralises
// the tab. Intercept actions keep both events + addIntercept.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserSnapDialog326bSnapshotDismissesWithEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	f.dialogMessage = "Leave page?"
	tool := sessionTool(f.port(t))
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"snapshot","wait_ms":0}`))
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if !strings.Contains(res, "Dialog:") || !strings.Contains(res, "Leave page?") ||
		!strings.Contains(res, "dismissed") {
		t.Fatalf("snapshot result missing dialog evidence: %q", res)
	}
	if strings.Contains(res, "SECRETDEFAULT") {
		t.Fatalf("defaultValue leaked: %q", res)
	}
	joined := f.joined()
	for _, want := range []string{"session.subscribe", "browsingContext.handleUserPrompt", "session.unsubscribe"} {
		if !strings.Contains(joined, want) {
			t.Errorf("calls %q missing %s", joined, want)
		}
	}
	if strings.Contains(joined, "network.addIntercept") {
		t.Errorf("snapshot must not add network intercept: %q", joined)
	}
	params := f.allParams()
	if !strings.Contains(params, "browsingContext.userPromptOpened") {
		t.Errorf("subscribe params missing userPromptOpened: %q", params)
	}
	if strings.Contains(params, "network.beforeRequestSent") {
		t.Errorf("snapshot subscribe must be dialog-only, got network event: %q", params)
	}
	if !strings.Contains(params, `"accept":false`) {
		t.Errorf("dialog must be dismissed accept=false: %q", params)
	}
}

func TestBrowserSnapDialog326bScrollDismissesWithEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	f.dialogMessage = "Scroll trap?"
	f.evalReply = `{"ok":true,"scrollY":600,"scrollHeight":2000}`
	tool := sessionTool(f.port(t))
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"scroll","direction":"down","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if !strings.Contains(res, "Dialog:") || !strings.Contains(res, "Scroll trap?") {
		t.Fatalf("scroll result missing dialog evidence: %q", res)
	}
	// r345b: scroll is an intercept action now (lazy-load /
	// scroll-handler requests); dialog evidence above must
	// still drain. Snapshot above stays dialog-only.
	if !strings.Contains(f.joined(), "network.addIntercept") {
		t.Errorf("scroll must add network intercept (r345b): %q", f.joined())
	}
	if !strings.Contains(f.allParams(), "network.beforeRequestSent") {
		t.Errorf("scroll subscribe must include network event (r345b): %q", f.allParams())
	}
}

func TestBrowserSnapDialog326bOverflowDismisses(t *testing.T) {
	conn := &bidiConn{contextID: "ctx-own"}
	cmd, params, ok := conn.overflowVerdict326b("browsingContext.userPromptOpened",
		json.RawMessage(`{"context":"ctx-2","type":"alert","message":"hi"}`))
	if !ok || cmd != "browsingContext.handleUserPrompt" {
		t.Fatalf("overflow dialog verdict = %q %v %v", cmd, params, ok)
	}
	p, _ := params.(map[string]any)
	if p["context"] != "ctx-2" || p["accept"] != false {
		t.Fatalf("overflow dismiss params = %v, want ctx-2 accept=false", p)
	}
	// Malformed params still dismiss the session's own context.
	_, params, ok = conn.overflowVerdict326b("browsingContext.userPromptOpened",
		json.RawMessage(`{bad`))
	p, _ = params.(map[string]any)
	if !ok || p["context"] != "ctx-own" || p["accept"] != false {
		t.Fatalf("malformed overflow verdict = %v %v", params, ok)
	}
	// Network leg delegates unchanged.
	cmd, _, ok = conn.overflowVerdict326b("network.beforeRequestSent",
		json.RawMessage(`{"isBlocked":true,"request":{"request":"req-1"}}`))
	if !ok || cmd != "network.failRequest" {
		t.Fatalf("network overflow delegation = %q %v", cmd, ok)
	}
	// Subscribe lists: dialog-only vs intercept.
	if got := browserSubscribeEvents326b(false); len(got) != 1 ||
		got[0] != "browsingContext.userPromptOpened" {
		t.Fatalf("dialog-only events = %v", got)
	}
	if got := browserSubscribeEvents326b(true); len(got) != 2 {
		t.Fatalf("intercept events = %v", got)
	}
}

func TestBrowserSnapDialog326bNavigateKeepsInterceptLeg(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	if _, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"navigate","url":"https://example.com/","wait_ms":0}`)); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	params := f.allParams()
	if !strings.Contains(params, "network.beforeRequestSent") ||
		!strings.Contains(params, "browsingContext.userPromptOpened") {
		t.Errorf("navigate subscribe must keep both events: %q", params)
	}
	if !strings.Contains(f.joined(), "network.addIntercept") {
		t.Errorf("navigate must keep addIntercept: %q", f.joined())
	}
}
