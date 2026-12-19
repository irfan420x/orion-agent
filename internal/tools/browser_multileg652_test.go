package tools

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r652 executor: sequential legs, origin re-check each leg,
// one final snapshot, compact verdict.
type stubChainConn652 struct {
	loc     string
	locs    []string // currentURL sequence; last repeats
	replies []string
	exprs   []string
	navs    []string
}

func (c *stubChainConn652) engine() string  { return "firefox" }
func (c *stubChainConn652) pageURL() string { return c.loc }
func (c *stubChainConn652) currentURL(context.Context) (string, error) {
	if len(c.locs) > 0 {
		c.loc = c.locs[0]
		if len(c.locs) > 1 {
			c.locs = c.locs[1:]
		}
	}
	return c.loc, nil
}
func (c *stubChainConn652) navigate(_ context.Context, u string) error {
	c.navs = append(c.navs, u)
	c.loc = u
	return nil
}
func (c *stubChainConn652) evaluate(_ context.Context, expr string) (string, error) {
	c.exprs = append(c.exprs, expr)
	if len(c.replies) == 0 {
		return "", nil
	}
	r := c.replies[0]
	c.replies = c.replies[1:]
	return r, nil
}
func (c *stubChainConn652) close() {}

func chainArgs652() browserargs.Args {
	return browserargs.Args{
		Action: "chain", ExpectOrigin: "https://example.com", MaxChars: 8000,
		Steps652: []browserargs.ChainStep652{
			{Kind: "click_text", Target: "Account"},
			{Kind: "navigate_url", Target: "https://example.com/account/subscription"},
			{Kind: "click_text", Target: "Cancel"},
		},
	}
}

func TestBrowserChain652LegsOneSnapshot(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":true,"tag":"a","selector":"#acct","text":"Account"}`,                                          // click1
			`{"u":"https://example.com/account","r":"complete"}`,                                                 // wait poll
			`{"u":"https://example.com/account","r":"complete"}`,                                                 // wait stable
			`{"u":"https://example.com/account/subscription","r":"complete"}`,                                    // nav wait
			`{"u":"https://example.com/account/subscription","r":"complete"}`,                                    // nav wait stable
			`{"ok":true,"tag":"button","selector":"#cancel","text":"Cancel"}`,                                    // click2
			`{"u":"https://example.com/account/cancelled","r":"complete"}`,                                       // wait
			`{"u":"https://example.com/account/cancelled","r":"complete"}`,                                       // wait stable
			`{"title":"Done","url":"https://example.com/account/cancelled","text":"Spotify Free","elements":[]}`, // ONE snapshot
		},
	}
	out, err := tool.browserChain652(context.Background(), conn, chainArgs652(), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(conn.navs) != 1 || len(conn.exprs) != 9 {
		t.Fatalf("navs=%v exprs=%d, want 1 nav, 9 evaluates (2 click+6 wait+1 snapshot)", conn.navs, len(conn.exprs))
	}
	for _, want := range []string{"leg 1/3", "leg 2/3", "leg 3/3", "3/3 legs done", "Spotify Free", "Origin: https://example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if strings.Count(out, "Title: Done") != 1 {
		t.Errorf("want exactly one snapshot:\n%s", out)
	}
}

func TestBrowserChain652OriginMoveStopsNoSnapshot(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn652{
		loc: "https://example.com/",
		// leg1 recheck ok; leg2 recheck: moved cross-origin (finish re-read repeats it)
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
	if len(conn.navs) != 0 {
		t.Fatalf("navigate leg ran after origin move: %v", conn.navs)
	}
	for _, want := range []string{"1/3 legs done", "NOT performed", "https://example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "evil.example.net") {
		t.Errorf("out leaks unapproved origin:\n%s", out)
	}
}
