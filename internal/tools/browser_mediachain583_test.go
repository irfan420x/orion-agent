package tools

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r583 mediachain583 executor: results navigate already landed;
// extract first video href in-page, navigate watch, verify title,
// compact verdict, NO snapshot evaluate, NO click script.
type stubMediaConn583 struct {
	loc     string
	replies []string
	exprs   []string
	navURLs []string
}

func (c *stubMediaConn583) engine() string  { return "firefox" }
func (c *stubMediaConn583) pageURL() string { return c.loc }
func (c *stubMediaConn583) currentURL(context.Context) (string, error) {
	return c.loc, nil
}
func (c *stubMediaConn583) navigate(_ context.Context, u string) error {
	c.navURLs = append(c.navURLs, u)
	c.loc = u
	return nil
}
func (c *stubMediaConn583) evaluate(_ context.Context, expr string) (string, error) {
	c.exprs = append(c.exprs, expr)
	if len(c.replies) == 0 {
		return "", nil
	}
	r := c.replies[0]
	c.replies = c.replies[1:]
	return r, nil
}
func (c *stubMediaConn583) close() {}

func mediaArgs583() browserargs.Args {
	return browserargs.Args{
		Action:   "navigate",
		URL:      "https://www.youtube.com/results?search_query=bangla+song",
		Selector: browserargs.MediaFirstVideoSelector583,
		MaxChars: 8000, WaitMs: 2000,
	}
}

func TestBrowserMediaChain583ExtractWatchTitleNoSnapshot(t *testing.T) {
	swapResolver(t, fakeResolver{"www.youtube.com": {net.ParseIP("142.250.72.14")}})
	tool := sessionTool(1)
	conn := &stubMediaConn583{
		loc: "https://www.youtube.com/results?search_query=bangla+song",
		replies: []string{
			`{"ok":true,"href":"https://www.youtube.com/watch?v=abc123XYZ","title":"Bangla Song One"}`,
			`{"title":"Bangla Song One - YouTube","url":"https://www.youtube.com/watch?v=abc123XYZ"}`,
		},
	}
	out, err := tool.browserNavigateChain379b(context.Background(), conn, mediaArgs583(), func() error { return nil })
	if err != nil {
		t.Fatalf("media chain: %v", err)
	}
	if len(conn.navURLs) != 1 || conn.navURLs[0] != "https://www.youtube.com/watch?v=abc123XYZ" {
		t.Errorf("watch navigates = %v", conn.navURLs)
	}
	if len(conn.exprs) != 2 {
		t.Fatalf("evaluates = %d, want extract+title only (no snapshot/click)", len(conn.exprs))
	}
	for _, e := range conn.exprs {
		if strings.Contains(e, "titleExempt389") || strings.Contains(e, "find306") {
			t.Errorf("snapshot/click script ran: %.80q", e)
		}
	}
	for _, want := range []string{"Bangla Song One", "watch?v=abc123XYZ", "title verified"} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if len(out) > 600 {
		t.Errorf("verdict not compact (%d bytes):\n%s", len(out), out)
	}
}

func TestBrowserMediaChain583NoResultCompactVerdict(t *testing.T) {
	swapResolver(t, fakeResolver{"www.youtube.com": {net.ParseIP("142.250.72.14")}})
	tool := sessionTool(1)
	conn := &stubMediaConn583{
		loc:     "https://www.youtube.com/results?search_query=bangla+song",
		replies: []string{`{"ok":false,"error":"no video result"}`},
	}
	out, err := tool.browserNavigateChain379b(context.Background(), conn, mediaArgs583(), func() error { return nil })
	if err != nil {
		t.Fatalf("media chain: %v", err)
	}
	if len(conn.navURLs) != 0 {
		t.Errorf("navigated despite no result: %v", conn.navURLs)
	}
	if !strings.Contains(out, "NOT opened") {
		t.Errorf("out must state not opened:\n%s", out)
	}
}
