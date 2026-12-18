package tools

// r406 lane A: navigate chain value without selector resolves
// the default search box in-page (textarea[name=q] else
// input[name=q], exactly one visible match), then the existing
// type script (all guards) fills it. Ambiguous/absent default =
// honest type-NOT-performed verdict, click not attempted.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

func defselArgs406() browserargs.Args {
	return browserargs.Args{
		Action: "navigate", URL: "https://example.com/",
		Value: "orion search", Text: "Search",
		DefaultSelector406: true, MaxChars: 8000,
	}
}

func TestBrowserNavigateChainDefsel406ResolvesThenTypes(t *testing.T) {
	swapResolver(t, publicResolver())
	conn := &stubChainConn379b{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":true,"selector":"input[name=q]"}`,
			`{"ok":true,"tag":"input","selector":"input","verified":true,"held":12,"expected":12}`,
			`{"ok":true,"tag":"button","selector":"#go","text":"Search"}`,
			`{"u":"https://example.com/results","r":"complete"}`,
			`{"u":"https://example.com/results","r":"complete"}`,
			chainSnap379b,
		},
	}
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, defselArgs406(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if len(conn.exprs) != 6 {
		t.Fatalf("evaluates = %d, want resolve+type+click+2 polls+snapshot", len(conn.exprs))
	}
	if !strings.Contains(conn.exprs[0], "defsel406") ||
		!strings.Contains(conn.exprs[0], "textarea[name=q]") ||
		!strings.Contains(conn.exprs[0], "input[name=q]") {
		t.Errorf("first evaluate is not the default-selector resolve: %.120q", conn.exprs[0])
	}
	if !strings.Contains(conn.exprs[1], "orion search") || !strings.Contains(conn.exprs[1], "input[name=q]") {
		t.Errorf("type leg did not fill resolved selector: %.120q", conn.exprs[1])
	}
	for _, want := range []string{"typed", "default selector input[name=q]", "clicked", "Title: Results"} {
		if !strings.Contains(out, want) {
			t.Errorf("verdict missing %q: %q", want, out)
		}
	}
}

func TestBrowserNavigateChainDefsel406AmbiguousRefusesTypeAndClick(t *testing.T) {
	swapResolver(t, publicResolver())
	conn := &stubChainConn379b{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":false,"error":"default selector textarea[name=q] matches 2 visible elements; snapshot and pass selector explicitly"}`,
			chainSnap379b,
		},
	}
	out, err := sessionTool(1).browserNavigateChain379b(context.Background(), conn, defselArgs406(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if len(conn.exprs) != 2 {
		t.Fatalf("evaluates = %d, want resolve+snapshot only (no type/click)", len(conn.exprs))
	}
	for _, want := range []string{"type NOT performed", "click not attempted"} {
		if !strings.Contains(out, want) {
			t.Errorf("verdict missing %q: %q", want, out)
		}
	}
	if strings.Contains(out, "; typed") || strings.Contains(out, "; clicked") {
		t.Errorf("verdict claims legs that did not run: %q", out)
	}
}

func TestBrowserDefsel406ResolveScriptGuards(t *testing.T) {
	s := browserDefsel406ResolveScript("https://example.com")
	for _, want := range []string{
		"defsel406", "originGuard", "pageGuard",
		"textarea[name=q]", "input[name=q]", "vis(",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("resolve script missing %q", want)
		}
	}
	// Textarea is tried before input (Atlas order).
	if strings.Index(s, "textarea[name=q]") > strings.Index(s, "input[name=q]") {
		t.Error("resolve script must try textarea[name=q] before input[name=q]")
	}
}
