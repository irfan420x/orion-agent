package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// r680: a trusted-click PROBE failure dispatched nothing (probe
// only scrolls + returns coords), so the chain must resume the
// remaining legs directly instead of terminal-UNKNOWN branching.
// Legacy DOM / trusted dispatch failures may have landed and
// must stay UNKNOWN. finish() stop text must be URL-scrubbed.
type stubChain680Conn struct {
	stubChainConn652
	evalErr   error
	dispatch  int
	dispErr   error
	failFirst bool
}

func (c *stubChain680Conn) evaluate(ctx context.Context, expr string) (string, error) {
	if c.failFirst {
		c.failFirst = false
		c.exprs = append(c.exprs, expr)
		return "", c.evalErr
	}
	return c.stubChainConn652.evaluate(ctx, expr)
}

func (c *stubChain680Conn) performPointerClick312(context.Context, float64, float64, float64, float64) error {
	c.dispatch++
	return c.dispErr
}

func TestBrowserChain680ProbeFailureResumesRemaining(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	// Probe transport failure, error embeds an email-code URL.
	conn := &stubChain680Conn{
		stubChainConn652: stubChainConn652{loc: "https://example.com/"},
		failFirst:        true,
		evalErr:          errors.New("probe boom https://example.com/cb?code=SECRET680"),
	}
	_, err := tool.browserChain652(context.Background(), conn,
		chainArgs652(), func() error { return nil })
	if err == nil {
		t.Fatal("probe failure must error")
	}
	msg := err.Error()
	for _, want := range []string{"probe boom", "ONLY the remaining", "leg 1/3", "leg 3/3", "Cancel"} {
		if !strings.Contains(msg, want) {
			t.Errorf("probe-fail steer missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "UNKNOWN") {
		t.Errorf("probe failure (nothing dispatched) must not be UNKNOWN:\n%s", msg)
	}
	if strings.Contains(msg, "SECRET680") {
		t.Errorf("probe-fail steer leaks URL secret:\n%s", msg)
	}
	if conn.dispatch != 0 {
		t.Errorf("dispatch called %d times on probe failure", conn.dispatch)
	}
	// Undecodable probe reply: also nothing dispatched.
	conn2 := &stubChain680Conn{
		stubChainConn652: stubChainConn652{
			loc:     "https://example.com/",
			replies: []string{"not json"},
		},
	}
	_, err = tool.browserChain652(context.Background(), conn2,
		chainArgs652(), func() error { return nil })
	if err == nil || strings.Contains(err.Error(), "UNKNOWN") ||
		!strings.Contains(err.Error(), "ONLY the remaining") {
		t.Errorf("undecodable probe reply must resume remaining, got: %v", err)
	}
	if conn2.dispatch != 0 {
		t.Errorf("dispatch called %d times on undecodable probe", conn2.dispatch)
	}
}

func TestBrowserChain680LandedUnknownStaysUnknown(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	// Trusted dispatch failure: press may have landed.
	conn := &stubChain680Conn{
		stubChainConn652: stubChainConn652{
			loc: "https://example.com/",
			replies: []string{
				`{"ok":true,"tag":"a","selector":"#acct","text":"Account","trustedProbe312":true,"x":10,"y":10,"vw":800,"vh":600}`,
			},
		},
		dispErr: errors.New("dispatch boom"),
	}
	_, err := tool.browserChain652(context.Background(), conn,
		chainArgs652(), func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "UNKNOWN") ||
		!strings.Contains(err.Error(), "do NOT repeat") {
		t.Errorf("dispatch failure must stay UNKNOWN, got: %v", err)
	}
	if conn.dispatch != 1 {
		t.Errorf("dispatch called %d times, want 1", conn.dispatch)
	}
	// Legacy DOM evaluate failure: click may have landed.
	legacy := &stubChain680LegacyConn{
		stubChainConn652: stubChainConn652{loc: "https://example.com/"},
	}
	_, err = tool.browserChain652(context.Background(), legacy,
		chainArgs652(), func() error { return nil })
	if err == nil || !strings.Contains(err.Error(), "UNKNOWN") {
		t.Errorf("legacy click failure must stay UNKNOWN, got: %v", err)
	}
}

// Legacy conn: no performPointerClick312 seam.
type stubChain680LegacyConn struct {
	stubChainConn652
}

func (c *stubChain680LegacyConn) evaluate(context.Context, string) (string, error) {
	return "", errors.New("legacy boom")
}

func TestBrowserChain680FinishStopScrubbed(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":false,"error":"refused at https://example.com/cb?code=SECRET680"}`,
			`{"title":"T","url":"https://example.com/","text":"hi","elements":[]}`,
		},
	}
	out, err := tool.browserChain652(context.Background(), conn,
		chainArgs652(), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "SECRET680") {
		t.Errorf("finish stop text leaks URL secret:\n%s", out)
	}
	for _, want := range []string{"0/3 legs done", "NOT performed", "ONLY the remaining"} {
		if !strings.Contains(out, want) {
			t.Errorf("finish out missing %q:\n%s", want, out)
		}
	}
}
