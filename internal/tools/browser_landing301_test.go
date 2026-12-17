package tools

// r301 lane B: post-action landing evidence for click/type/scroll.
// After ok:true+settle the tab landing is re-read once: readable
// landing is evidence (Origin line), unreadable/non-public landing
// is terminal-unknown (effect did land, verified=no, do not repeat
// blindly) — never silent success, never plain denied, never a
// stale pre-action origin assertion.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type stubLandingConn301 struct {
	loc string
	err error
}

func (c *stubLandingConn301) engine() string  { return "firefox" }
func (c *stubLandingConn301) pageURL() string { return c.loc }
func (c *stubLandingConn301) currentURL(context.Context) (string, error) {
	return c.loc, c.err
}
func (c *stubLandingConn301) navigate(context.Context, string) error { return nil }
func (c *stubLandingConn301) evaluate(context.Context, string) (string, error) {
	return "", nil
}
func (c *stubLandingConn301) close() {}

func TestBrowserLanding301ReadableEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	ev, err := tool.browserPostActionLanding301(context.Background(),
		&stubLandingConn301{loc: "https://example.com/after?token=SECRET"}, "click")
	if err != nil {
		t.Fatalf("landing: %v", err)
	}
	if !strings.Contains(ev, "Origin: https://example.com") {
		t.Errorf("evidence = %q, want landed Origin line", ev)
	}
	if strings.Contains(ev, "SECRET") || strings.Contains(ev, "/after") {
		t.Errorf("evidence leaks path/query: %q", ev)
	}
}

func TestBrowserLanding301UnreadableIsTerminalUnknown(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	_, err := tool.browserPostActionLanding301(context.Background(),
		&stubLandingConn301{err: errors.New("connection lost")}, "click")
	if err == nil {
		t.Fatal("unreadable landing returned success evidence")
	}
	for _, want := range []string{"terminal state: unknown", "verified=no", "do not repeat", "snapshot"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want %q", err, want)
		}
	}
	var te *ToolError
	if !errors.As(err, &te) || te.Kind == "denied" {
		t.Errorf("err kind = %v, must not read as a plain refusal (denied)", err)
	}
}

func TestBrowserLanding301NonPublicIsTerminalUnknownNoLeak(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	_, err := tool.browserPostActionLanding301(context.Background(),
		&stubLandingConn301{loc: "http://127.0.0.1:8080/admin"}, "type")
	if err == nil {
		t.Fatal("non-public landing returned success evidence")
	}
	for _, want := range []string{"terminal state: unknown", "verified=no", "do not repeat", "non-public"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "admin") {
		t.Errorf("err leaks non-public landing URL: %v", err)
	}
	var te *ToolError
	if !errors.As(err, &te) || te.Kind == "denied" {
		t.Errorf("err kind = %v, must not read as a plain refusal (denied)", err)
	}
}

func TestBrowserLanding301AboutBlankStated(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	ev, err := tool.browserPostActionLanding301(context.Background(),
		&stubLandingConn301{loc: "about:blank"}, "scroll")
	if err != nil {
		t.Fatalf("about:blank landing: %v", err)
	}
	if !strings.Contains(ev, "about:blank") {
		t.Errorf("evidence = %q, want about:blank stated", ev)
	}
}

// Integration at the executeSession seam: type/scroll successes now
// carry the landed Origin evidence (previously only a stale
// pre-action origin assertion); click keeps its Origin line.
func TestBrowserLanding301TypeScrollClickCarryOriginEvidence(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"input","selector":"#q"}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"type","selector":"#q","value":"hello","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("type: %v", err)
	}
	if !strings.Contains(out, "Origin: https://example.com") {
		t.Errorf("type out = %q, want landed Origin evidence", out)
	}
	if strings.Contains(out, "hello") {
		t.Errorf("type out echoes value: %q", out)
	}

	f2 := newFakeBiDi(t)
	f2.evalReply = `{"ok":true,"scrollY":1200,"scrollHeight":4000}`
	tool2 := sessionTool(f2.port(t))
	out, err = tool2.Execute(context.Background(), json.RawMessage(
		`{"action":"scroll","direction":"down","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("scroll: %v", err)
	}
	if !strings.Contains(out, "Origin: https://example.com") {
		t.Errorf("scroll out = %q, want landed Origin evidence", out)
	}

	f3 := newFakeBiDi(t)
	f3.evalReply = `{"ok":true,"tag":"button","text":"Save","selector":"#save"}`
	tool3 := sessionTool(f3.port(t))
	out, err = tool3.Execute(context.Background(), json.RawMessage(
		`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("click: %v", err)
	}
	if !strings.Contains(out, "Origin: https://example.com") {
		t.Errorf("click out = %q, want landed Origin evidence", out)
	}
}
