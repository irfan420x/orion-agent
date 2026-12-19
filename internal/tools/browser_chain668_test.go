package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r668: execution-error returns must carry the r662 recovery
// inventory; unknown legs must not be blindly repeated.
func TestChain668DoneZeroSteer(t *testing.T) {
	got := chainResumeSteer662(chainArgs652().Steps652, 0)
	if strings.Contains(got, "1-0") {
		t.Errorf("done=0 steer has nonsense range:\n%s", got)
	}
	for _, want := range []string{"No leg is done yet", "leg 1/3", "leg 3/3", "Cancel"} {
		if !strings.Contains(got, want) {
			t.Errorf("done=0 steer missing %q:\n%s", want, got)
		}
	}
}

func TestChain668UnknownWrapper(t *testing.T) {
	steps := []browserargs.ChainStep652{
		{Kind: "click_text", Target: "Account"},
		{Kind: "navigate_url", Target: "https://example.com/x?token=sekret123"},
		{Kind: "click_text", Target: "Cancel"},
	}
	base := &ToolError{Tool: "browser", Kind: "execution",
		Err: errBrowserNavigateMayHaveLanded}
	err := chainUnknown668(base, steps, 1, 1)
	if !errors.Is(err, errBrowserNavigateMayHaveLanded) {
		t.Errorf("sentinel lost: %v", err)
	}
	var te *ToolError
	if !errors.As(err, &te) || te.Kind != "execution" || te.Tool != "browser" {
		t.Errorf("ToolError kind/tool lost: %#v", err)
	}
	msg := err.Error()
	for _, want := range []string{
		"leg 2/3", "UNKNOWN", "snapshot", "do NOT repeat",
		"leg 3/3", "Cancel",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("unknown steer missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "sekret123") {
		t.Errorf("unknown steer leaks URL secret:\n%s", msg)
	}
	// Known-not-performed wrapper appends resume steer, keeps kind.
	err = chainFail668(&ToolError{Tool: "browser", Kind: "execution",
		Err: errors.New("boom")}, steps, 1)
	if msg = err.Error(); !strings.Contains(msg, "boom") ||
		!strings.Contains(msg, "ONLY the remaining") ||
		!strings.Contains(msg, "leg 3/3") {
		t.Errorf("fail steer wrong:\n%s", msg)
	}
}

// Wiring pin: settle failure after a performed click returns an
// error carrying the unknown-leg steer (not a raw error).
func TestBrowserChain668SettleErrorCarriesSteer(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":true,"tag":"a","selector":"#acct","text":"Account"}`,
		},
	}
	_, err := tool.browserChain652(context.Background(), conn,
		chainArgs652(), func() error { return errors.New("settle boom") })
	if err == nil {
		t.Fatal("settle failure must error")
	}
	for _, want := range []string{
		"settle boom", "leg 1/3", "UNKNOWN", "do NOT repeat", "Cancel",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("settle error missing %q:\n%v", want, err)
		}
	}
}
