package tools

// r432: standalone defsel type resolves the default search box
// with the same exactly-one-visible guard as the navigate chain;
// ambiguous/absent/unexpected resolution refuses before typing.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

func TestBrowserStandaloneTypeDefsel432Resolve(t *testing.T) {
	a := browserargs.Args{
		Action: "type", Value: "orion agent",
		ExpectOrigin: "https://duckduckgo.com", DefaultSelector406: true,
	}
	conn := &stubChainConn379b{
		loc:     "https://duckduckgo.com/",
		replies: []string{`{"ok":true,"selector":"textarea[name=q]"}`},
	}
	sel, err := sessionTool(1).resolveDefselType432(context.Background(), conn, a)
	if err != nil || sel != "textarea[name=q]" {
		t.Fatalf("resolve = %q, %v; want textarea[name=q]", sel, err)
	}
	if len(conn.exprs) != 1 || !strings.Contains(conn.exprs[0], "defsel406") ||
		!strings.Contains(conn.exprs[0], "duckduckgo.com") {
		t.Errorf("resolve expr not origin-bound defsel: %v", conn.exprs)
	}
	// Explicit selector: no resolve evaluate, selector unchanged.
	conn2 := &stubChainConn379b{loc: "https://example.com/"}
	b := browserargs.Args{Action: "type", Selector: "#q", Value: "x", ExpectOrigin: "https://example.com"}
	if sel, err := sessionTool(1).resolveDefselType432(context.Background(), conn2, b); err != nil || sel != "#q" || len(conn2.exprs) != 0 {
		t.Errorf("explicit selector resolve = %q, %v, exprs=%d; want #q untouched", sel, err, len(conn2.exprs))
	}
	// Ambiguous default refuses.
	conn3 := &stubChainConn379b{
		loc:     "https://duckduckgo.com/",
		replies: []string{`{"ok":false,"error":"default selector textarea[name=q] matches 2 visible elements; snapshot and pass selector explicitly"}`},
	}
	if _, err := sessionTool(1).resolveDefselType432(context.Background(), conn3, a); err == nil ||
		!strings.Contains(err.Error(), "matches 2") {
		t.Errorf("ambiguous resolve err = %v, want refusal naming ambiguity", err)
	}
	// Unexpected selector from page refuses (never trust page text).
	conn4 := &stubChainConn379b{
		loc:     "https://duckduckgo.com/",
		replies: []string{`{"ok":true,"selector":"input[type=password]"}`},
	}
	if _, err := sessionTool(1).resolveDefselType432(context.Background(), conn4, a); err == nil {
		t.Error("unexpected resolved selector accepted, want refusal")
	}
}
