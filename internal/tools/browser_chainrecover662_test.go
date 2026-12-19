package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r662 chain leg-failure recovery steer: pure core + wiring pin.
func TestChainResumeSteer662(t *testing.T) {
	steps := chainArgs652().Steps652
	if got := chainResumeSteer662(steps, 3); got != "" {
		t.Errorf("all done steer = %q, want empty", got)
	}
	// 2 remaining -> new chain with only remaining legs.
	got := chainResumeSteer662(steps, 1)
	for _, want := range []string{
		"do NOT repeat", "leg 2/3", "leg 3/3",
		"https://example.com/account/subscription", "Cancel",
		"new chain", "ONLY the remaining",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("steer missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Account\"") {
		t.Errorf("steer restates done leg:\n%s", got)
	}
	// 1 remaining -> single action, not a chain.
	got = chainResumeSteer662(steps, 2)
	for _, want := range []string{"leg 3/3", "Cancel", "single"} {
		if !strings.Contains(got, want) {
			t.Errorf("1-remaining steer missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "new chain") {
		t.Errorf("1-remaining steer must not order a chain:\n%s", got)
	}
	// Navigate secrets stripped.
	secret := []browserargs.ChainStep652{
		{Kind: "navigate_url", Target: "https://example.com/x?token=sekret123"},
		{Kind: "click_text", Target: "Cancel"},
	}
	if got := chainResumeSteer662(secret, 0); strings.Contains(got, "sekret123") {
		t.Errorf("steer leaks URL secret:\n%s", got)
	}
}

// Wiring pin: origin-move stop carries the steer; success does not.
func TestBrowserChain662StopCarriesResumeSteer(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{
		loc:  "https://example.com/",
		locs: []string{"https://example.com/", "https://evil.example.net/x"},
		replies: []string{
			`{"ok":true,"tag":"a","selector":"#acct","text":"Account"}`,
			`{"u":"https://evil.example.net/x","r":"complete"}`,
			`{"u":"https://evil.example.net/x","r":"complete"}`,
		},
	}
	out, err := tool.browserChain652(context.Background(), conn, chainArgs652(), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"do NOT repeat", "ONLY the remaining", "Cancel"} {
		if !strings.Contains(out, want) {
			t.Errorf("stop out missing steer %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "evil.example.net") {
		t.Errorf("out leaks unapproved origin:\n%s", out)
	}
}
