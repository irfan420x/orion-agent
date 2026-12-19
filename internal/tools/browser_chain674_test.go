package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r674: Vega chain668 residuals 2+4 — chainWrap668 appended
// the secret-stripped steer to the RAW base error, so an
// engine error embedding a token URL (email-code login)
// reached the model verbatim; nil-Err ToolError printed
// %!w(<nil>).
func TestChain674BaseErrorURLScrubbed(t *testing.T) {
	steps := []browserargs.ChainStep652{
		{Kind: "click_text", Target: "Account"},
		{Kind: "navigate_url", Target: "https://example.com/account/subscription"},
		{Kind: "click_text", Target: "Cancel"},
	}
	base := &ToolError{Tool: "browser", Kind: "execution",
		Err: errors.New("navigate failed: https://user:pw@example.com/login?code=SECRET123#frag timeout")}
	err := chainFail668(base, steps, 1)
	var te *ToolError
	if !errors.As(err, &te) || te.Kind != "execution" || te.Tool != "browser" {
		t.Fatalf("ToolError kind/tool lost: %#v", err)
	}
	msg := err.Error()
	for _, banned := range []string{"SECRET123", "user:pw", "code=", "#frag", "%!w"} {
		if strings.Contains(msg, banned) {
			t.Errorf("base error secret %q leaked:\n%s", banned, msg)
		}
	}
	for _, want := range []string{
		"navigate failed: https://example.com/login",
		"timeout", "Recovery:", "leg 2/3",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("scrubbed error missing %q:\n%s", want, msg)
		}
	}
	// Unknown path scrubs too; may-have-landed sentinel kept.
	landed := browserNavigateMayHaveLandedError("firefox",
		"https://example.com/login?code=SECRET123",
		errors.New("boom https://example.com/cb?token=SECRET456"))
	err = chainUnknown668(landed, steps, 1, 1)
	if !errors.Is(err, errBrowserNavigateMayHaveLanded) {
		t.Errorf("may-have-landed sentinel lost: %v", err)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Errorf("unknown-path secret leaked:\n%v", err)
	}
	// Innocents: no URL / clean URL keep exact base text.
	clean := &ToolError{Tool: "browser", Kind: "execution",
		Err: errors.New("plain boom at https://example.com/account")}
	if got := chainFail668(clean, steps, 1).Error(); !strings.Contains(got,
		"plain boom at https://example.com/account. Recovery:") {
		t.Errorf("clean error text changed:\n%s", got)
	}
	// Residual 2: nil-Err ToolError.
	nilErr := &ToolError{Tool: "browser", Kind: "execution"}
	got := chainFail668(nilErr, steps, 1).Error()
	if strings.Contains(got, "%!w") || !strings.Contains(got, "Recovery:") {
		t.Errorf("nil-Err wrap broken:\n%s", got)
	}
}

// Wiring pin: settle failure carrying a token URL on the
// last leg returns scrubbed terminal steer via
// browserChain652 (same chainWrap668 choke point as the
// click/navigate raw-error returns).
func TestBrowserChain674SettleErrorURLScrubbed(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":true,"tag":"a","selector":"#acct","text":"Account"}`,
			`{"u":"https://example.com/account","r":"complete"}`,
			`{"u":"https://example.com/account","r":"complete"}`,
			`{"u":"https://example.com/account/subscription","r":"complete"}`,
			`{"u":"https://example.com/account/subscription","r":"complete"}`,
			`{"ok":true,"tag":"button","selector":"#cancel","text":"Cancel"}`,
		},
	}
	settles := 0
	_, err := tool.browserChain652(context.Background(), conn,
		chainArgs652(), func() error {
			settles++
			if settles == 3 {
				return errors.New("settle boom https://example.com/cb?code=SECRET789")
			}
			return nil
		})
	if err == nil {
		t.Fatal("last-leg settle failure must error")
	}
	if strings.Contains(err.Error(), "SECRET789") {
		t.Errorf("settle secret leaked:\n%v", err)
	}
	for _, want := range []string{
		"settle boom https://example.com/cb", "leg 3/3",
		"UNKNOWN", "chain is complete", "nothing remains",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("scrubbed settle error missing %q:\n%v", want, err)
		}
	}
}
