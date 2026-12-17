package tools

// r345 lane B: scroll joins the intercept actions (bidiauth329
// residual). Scroll causes requests (lazy-load, scroll-handler
// fetch/navigation), so it gets the same SSRF/auth intercept leg
// as navigate/click/type; snapshot stays dialog-only read-only.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserScrollIntercept345bActionTable(t *testing.T) {
	for action, want := range map[string]bool{
		"navigate": true, "click": true, "type": true,
		"scroll": true, "snapshot": false, "extract": false,
		"auto": false, "": false,
	} {
		if got := browserInterceptAction345b(action); got != want {
			t.Errorf("browserInterceptAction345b(%q) = %v, want %v", action, got, want)
		}
	}
}

func TestBrowserScrollIntercept345bScrollInstallsIntercept(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"scrollY":600,"scrollHeight":2000}`
	tool := sessionTool(f.port(t))
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"scroll","direction":"down","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if !strings.Contains(res, "scrolled") {
		t.Fatalf("scroll result = %q", res)
	}
	joined := f.joined()
	for _, want := range []string{"session.subscribe", "network.addIntercept", "network.removeIntercept", "session.unsubscribe"} {
		if !strings.Contains(joined, want) {
			t.Errorf("scroll calls %q missing %s (intercept leg not installed/torn down)", joined, want)
		}
	}
	params := f.allParams()
	for _, want := range []string{"network.beforeRequestSent", "browsingContext.userPromptOpened", "network.authRequired"} {
		if !strings.Contains(params, want) {
			t.Errorf("scroll subscribe params missing %s: %q", want, params)
		}
	}
}
