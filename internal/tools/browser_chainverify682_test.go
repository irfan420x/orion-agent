package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r682: assert_text as the chain's last leg folds the separate
// verify650 call into the chain: deterministic VERIFY verdict
// over full evidence, PASS omits the snapshot dump, FAIL keeps
// the capped snapshot, a stopped chain never claims verify.
func chainVerifyArgs682() browserargs.Args {
	return browserargs.Args{
		Action: "chain", ExpectOrigin: "https://example.com", MaxChars: 8000,
		Steps652: []browserargs.ChainStep652{
			{Kind: "click_text", Target: "Account"},
			{Kind: "click_text", Target: "Cancel"},
			{Kind: "assert_text", Target: "Spotify Free"},
		},
	}
}

func chainVerifyReplies682(snapText string) []string {
	return []string{
		`{"ok":true,"tag":"a","selector":"#acct","text":"Account"}`,
		`{"u":"https://example.com/account","r":"complete"}`,
		`{"u":"https://example.com/account","r":"complete"}`,
		`{"ok":true,"tag":"button","selector":"#cancel","text":"Cancel"}`,
		`{"u":"https://example.com/account/cancelled","r":"complete"}`,
		`{"u":"https://example.com/account/cancelled","r":"complete"}`,
		fmt.Sprintf(`{"title":"Done","url":"https://example.com/account/cancelled","text":%q,"elements":[]}`, snapText),
	}
}

func TestBrowserChainVerify682PassOmitsSnapshot(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	// Phrase sits past the 2000-char chain snapshot cap: the
	// verdict must use full evidence, not the capped dump.
	long := strings.Repeat("filler ", 400) + "Your plan: Spotify Free"
	conn := &stubChainConn652{loc: "https://example.com/", replies: chainVerifyReplies682(long)}
	out, err := tool.browserChain652(context.Background(), conn, chainVerifyArgs682(), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"3/3 legs done", "VERIFY PASS", `"Spotify Free"`} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	for _, banned := range []string{"Title: Done", "filler", "Interactive elements"} {
		if strings.Contains(out, banned) {
			t.Errorf("PASS out must omit snapshot dump, found %q:\n%s", banned, out)
		}
	}
}

func TestBrowserChainVerify682FailKeepsSnapshot(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{loc: "https://example.com/", replies: chainVerifyReplies682("Your plan: Premium")}
	out, err := tool.browserChain652(context.Background(), conn, chainVerifyArgs682(), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"3/3 legs done", "VERIFY FAIL", "Title: Done", "Premium"} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "VERIFY PASS") {
		t.Errorf("FAIL out claims PASS:\n%s", out)
	}
}

func TestBrowserChainVerify682StoppedNeverClaimsVerify(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":false,"error":"no such element"}`,
			`{"title":"T","url":"https://example.com/","text":"Spotify Free","elements":[]}`,
		},
	}
	out, err := tool.browserChain652(context.Background(), conn, chainVerifyArgs682(), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "VERIFY PASS") {
		t.Errorf("stopped chain claims verify PASS:\n%s", out)
	}
	for _, want := range []string{"0/3 legs done", "assert_text", "Spotify Free"} {
		if !strings.Contains(out, want) {
			t.Errorf("stopped out missing %q (remaining legs incl verify):\n%s", want, out)
		}
	}
}
