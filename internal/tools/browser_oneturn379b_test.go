package tools

// r379 lane B: navigate+type+click in ONE browser call (Atlas
// d1fb99ee). Stub-conn seam: scripted evaluate replies in order,
// recorded expressions prove leg order; origin is bound from the
// approved navigate URL and re-checked on the landed page before
// any type/click runs.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

type stubChainConn379b struct {
	loc     string
	replies []string
	exprs   []string
}

func (c *stubChainConn379b) engine() string  { return "firefox" }
func (c *stubChainConn379b) pageURL() string { return c.loc }
func (c *stubChainConn379b) currentURL(context.Context) (string, error) {
	return c.loc, nil
}
func (c *stubChainConn379b) navigate(context.Context, string) error { return nil }
func (c *stubChainConn379b) evaluate(_ context.Context, expr string) (string, error) {
	c.exprs = append(c.exprs, expr)
	if len(c.replies) == 0 {
		return "", nil
	}
	r := c.replies[0]
	c.replies = c.replies[1:]
	return r, nil
}
func (c *stubChainConn379b) close() {}

const chainSnap379b = `{"title":"Results","url":"https://example.com/results","text":"Result one","elements":[]}`

func chainArgs379b() browserargs.Args {
	return browserargs.Args{
		Action: "navigate", URL: "https://example.com/",
		Selector: "#q", Value: "orion search", Text: "Search",
		MaxChars: 8000,
	}
}

func TestBrowserNavigateChain379bTypeClickSnapshotOneCall(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":true,"tag":"input","selector":"#q","verified":true,"held":12,"expected":12}`,
			`{"ok":true,"tag":"button","selector":"#go","text":"Search"}`,
			`{"u":"https://example.com/results","r":"complete"}`,
			// r390: changed URL must be stable across 2 polls.
			`{"u":"https://example.com/results","r":"complete"}`,
			chainSnap379b,
		},
	}
	out, err := tool.browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if len(conn.exprs) != 5 {
		t.Fatalf("evaluates = %d, want type+click+2 chainwait polls+snapshot in one call", len(conn.exprs))
	}
	if !strings.Contains(conn.exprs[2], "chainwait383b") {
		t.Errorf("third evaluate is not the chainwait poll: %.80q", conn.exprs[2])
	}
	if !strings.Contains(conn.exprs[0], "orion search") {
		t.Errorf("first evaluate is not the type leg: %.80q", conn.exprs[0])
	}
	if !strings.Contains(conn.exprs[1], `"Search"`) || strings.Contains(conn.exprs[1], "orion search") {
		t.Errorf("second evaluate is not the click leg: %.80q", conn.exprs[1])
	}
	for _, want := range []string{"typed", "clicked", "Title: Results", "Origin: https://example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "orion search") {
		t.Errorf("out echoes typed value:\n%s", out)
	}
}

func TestBrowserNavigateChain379bCrossOriginLandingRefusesActs(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc:     "https://other.example.net/landing",
		replies: []string{`{"title":"Elsewhere","url":"https://other.example.net/landing","text":"hi","elements":[]}`},
	}
	out, err := tool.browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if len(conn.exprs) != 1 {
		t.Fatalf("evaluates = %d, want snapshot only (no type/click on unapproved origin)", len(conn.exprs))
	}
	if !strings.Contains(out, "NOT performed") {
		t.Errorf("out must state type/click not performed:\n%s", out)
	}
}

func TestBrowserNavigateChain379bTypeRefusedSkipsClick(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":false,"error":"no editable element matches selector"}`,
			chainSnap379b,
		},
	}
	out, err := tool.browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if len(conn.exprs) != 2 {
		t.Fatalf("evaluates = %d, want type+snapshot (click skipped after type refusal)", len(conn.exprs))
	}
	for _, want := range []string{"type NOT performed", "click not attempted", "Title: Results"} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
}
