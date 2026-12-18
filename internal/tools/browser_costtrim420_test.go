package tools

// r420 lane A costtrim420: Atlas 97b1942c DDG chain+title PASS
// at 28,274 tok (over 25k). The chain result carried verdict +
// full snapshot (default 8,000 chars text + up to 100 elements),
// resent in history on the final step. Default chain snapshot
// is capped (2,000 chars / 25 elements, truncation named);
// explicit max_chars is honoured byte-identically. Exact core
// tool_search must reveal (escape when core defs are narrowed
// post-browser in core).

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

func bigChainSnap420() string {
	var b strings.Builder
	b.WriteString(`{"title":"orion agent at DuckDuckGo","url":"https://example.com/results","text":"`)
	b.WriteString(strings.Repeat("result snippet text ", 350)) // 7,000 chars + marker, within explicit 8,000
	b.WriteString(`TAILMARKER","elements":[`)
	for i := 0; i < 60; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"tag":"a","text":"Result %d","selector":"#r%d","href":"https://example.com/%d"}`, i, i, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

func runChain420(t *testing.T, args browserargs.Args) string {
	t.Helper()
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":true,"tag":"input","selector":"#q","verified":true,"held":11,"expected":11}`,
			`{"ok":true,"tag":"button","selector":"#go","text":"Search"}`,
			`{"u":"https://example.com/results","r":"complete"}`,
			`{"u":"https://example.com/results","r":"complete"}`,
			bigChainSnap420(),
		},
	}
	out, err := tool.browserNavigateChain379b(context.Background(), conn, args, func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	return out
}

func TestChainSnapshotDefaultCapped420(t *testing.T) {
	out := runChain420(t, chainArgs379b()) // MaxChars 8000, not explicit
	if !strings.Contains(out, "Title: orion agent at DuckDuckGo") {
		t.Errorf("title lost:\n%.400s", out)
	}
	if strings.Contains(out, "TAILMARKER") {
		t.Errorf("default chain snapshot kept full 8k text (%d chars)", len(out))
	}
	if !strings.Contains(out, "elements truncated: showing 25 of 60") {
		t.Errorf("elements truncation note missing:\n%.600s", out)
	}
	if strings.Contains(out, "selector=#r59") {
		t.Errorf("default chain snapshot kept 60 elements")
	}
	if len(out) > 4500 {
		t.Errorf("default chain result = %d chars, want <=4500 (was ~13k)", len(out))
	}
	t.Logf("default chain result chars=%d", len(out))
}

func TestChainSnapshotExplicitMaxCharsHonoured420(t *testing.T) {
	args, err := browserargs.Parse([]byte(`{"action":"navigate","url":"https://example.com/","selector":"#q","value":"orion agent","text":"Search","max_chars":8000}`))
	if err != nil {
		t.Fatal(err)
	}
	out := runChain420(t, args)
	if !strings.Contains(out, "TAILMARKER") || !strings.Contains(out, "selector=#r59") {
		t.Errorf("explicit max_chars=8000 not honoured (%d chars)", len(out))
	}
}

func TestSearchDeferredExactCoreReveals420(t *testing.T) {
	reg := fullTestRegistry(t)
	found := reg.SearchDeferred("web_search", 5)
	if len(found) != 1 || found[0].Name() != "web_search" {
		t.Errorf("SearchDeferred(web_search) = %v, want exactly [web_search] (reveal escape)", toolNames(found))
	}
}
