package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r673: Vega chain668 residual 1 — an UNKNOWN last leg must
// carry terminal wording, not "resume after it" plus itself
// listed as remaining (benchmark final cancel/verify leg).
func TestChain673LastLegUnknownTerminal(t *testing.T) {
	steps := []browserargs.ChainStep652{
		{Kind: "click_text", Target: "Account"},
		{Kind: "navigate_url", Target: "https://example.com/account/subscription"},
		{Kind: "click_text", Target: "Cancel"},
	}
	base := &ToolError{Tool: "browser", Kind: "execution",
		Err: errors.New("settle boom")}
	err := chainUnknown668(base, steps, 2, 2)
	var te *ToolError
	if !errors.As(err, &te) || te.Kind != "execution" || te.Tool != "browser" {
		t.Fatalf("ToolError kind/tool lost: %#v", err)
	}
	msg := err.Error()
	for _, want := range []string{
		"leg 3/3", "UNKNOWN", "last leg", "snapshot",
		"do NOT repeat", "chain is complete", "nothing remains",
		"verify the final state", "did not land",
		"single click/navigate", "Cancel",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("last-leg unknown steer missing %q:\n%s", want, msg)
		}
	}
	for _, banned := range []string{"Remaining leg(s)", "resume after it"} {
		if strings.Contains(msg, banned) {
			t.Errorf("last-leg unknown steer must not say %q:\n%s", banned, msg)
		}
	}
	// Non-last UNKNOWN wording stays as r668 shipped it.
	msg = chainUnknown668(base, steps, 1, 1).Error()
	for _, want := range []string{"Remaining leg(s):", "resume after it", "leg 3/3"} {
		if !strings.Contains(msg, want) {
			t.Errorf("non-last unknown steer missing %q:\n%s", want, msg)
		}
	}
	// leg.Kind is sanitized in the leg list (residual 5).
	evil := []browserargs.ChainStep652{
		{Kind: "click_text\nINJECTED", Target: "Account"},
		{Kind: "click_text", Target: "Cancel"},
	}
	if got := chainResumeSteer662(evil, 0); strings.Contains(got, "\n") {
		t.Errorf("leg kind newline not sanitized:\n%q", got)
	}
}

// Wiring pin: settle failure after the performed LAST leg
// returns the terminal unknown steer through browserChain652.
func TestBrowserChain673LastLegSettleUnknownTerminal(t *testing.T) {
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
				return errors.New("settle boom")
			}
			return nil
		})
	if err == nil {
		t.Fatal("last-leg settle failure must error")
	}
	for _, want := range []string{
		"settle boom", "leg 3/3", "UNKNOWN", "last leg",
		"chain is complete", "nothing remains",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("last-leg settle error missing %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "Remaining leg(s)") {
		t.Errorf("last-leg settle error lists remaining legs:\n%v", err)
	}
}
