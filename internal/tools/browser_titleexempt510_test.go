package tools

// r510 lane A (Vega union390 verdict f7995d78 residual 2): the
// chain title exemption was set from ChainType379b alone, so
// failure-path snapshots (cross-origin landing, type refused)
// exempted the proposed value even though Orion never typed
// it. The exemption must bind only after the type leg actually
// succeeded; success paths keep it (innocent pin).

import (
	"context"
	"strings"
	"testing"
)

func snapshotExpr510(t *testing.T, conn *stubChainConn379b) string {
	t.Helper()
	if len(conn.exprs) == 0 {
		t.Fatal("no evaluates recorded")
	}
	return conn.exprs[len(conn.exprs)-1]
}

func TestBrowserTitleExempt510CrossOriginNoExemption(t *testing.T) {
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
	if !strings.Contains(out, "NOT performed") {
		t.Fatalf("out must state type/click not performed:\n%s", out)
	}
	if expr := snapshotExpr510(t, conn); strings.Contains(expr, `titleExempt389 = "orion search"`) {
		t.Errorf("cross-origin snapshot exempts untyped value from title redaction")
	}
}

func TestBrowserTitleExempt510TypeRefusedNoExemption(t *testing.T) {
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
	if !strings.Contains(out, "type NOT performed") {
		t.Fatalf("out must state type not performed:\n%s", out)
	}
	if expr := snapshotExpr510(t, conn); strings.Contains(expr, `titleExempt389 = "orion search"`) {
		t.Errorf("type-refused snapshot exempts untyped value from title redaction")
	}
}

func TestBrowserTitleExempt510TypedSuccessKeepsExemption(t *testing.T) {
	swapResolver(t, publicResolver())
	tool := sessionTool(1)
	conn := &stubChainConn379b{
		loc: "https://example.com/",
		replies: []string{
			`{"ok":true,"tag":"input","selector":"#q","verified":true,"held":12,"expected":12}`,
			`{"ok":true,"tag":"button","selector":"#go","text":"Search"}`,
			`{"u":"https://example.com/results","r":"complete"}`,
			`{"u":"https://example.com/results","r":"complete"}`,
			chainSnap379b,
		},
	}
	out, err := tool.browserNavigateChain379b(context.Background(), conn, chainArgs379b(), func() error { return nil })
	if err != nil {
		t.Fatalf("chain: %v", err)
	}
	if !strings.Contains(out, "typed") || !strings.Contains(out, "clicked") {
		t.Fatalf("out must state typed+clicked:\n%s", out)
	}
	if expr := snapshotExpr510(t, conn); !strings.Contains(expr, `titleExempt389 = "orion search"`) {
		t.Errorf("success snapshot lost the own-typed title exemption (r389 regression)")
	}
}
