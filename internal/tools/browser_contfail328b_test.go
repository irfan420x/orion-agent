package tools

// r328 lane B: continue-verdict delivery failure (authcancel327b
// residual). A guard-approved public request whose continue
// verdict cannot be delivered must be failed closed in-browser
// (never left blocked for intercept removal to release late),
// with capped evidence in the result — both legs (BiDi session,
// CDP extract). Innocent continue success stays evidence-free.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBrowserContFail328bBiDiFallsBackToFailWithEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	f.pausedURLs = []string{"https://cdn.example/app.js?key=SECRETQUERY"}
	f.contErr328 = true
	tool := sessionTool(f.port(t))
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"navigate","url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	joined := f.joined()
	if !strings.Contains(joined, "network.continueRequest") ||
		!strings.Contains(joined, "network.failRequest") {
		t.Fatalf("continue error must fall back to failRequest, calls=%q", joined)
	}
	if !strings.Contains(res, "Intercept:") || !strings.Contains(res, "failed closed") {
		t.Fatalf("result missing continue-fail evidence: %q", res)
	}
	if strings.Contains(res, "SECRETQUERY") || strings.Contains(res, "cdn.example") {
		t.Fatalf("evidence leaked request URL: %q", res)
	}
	// Fallback succeeded: teardown must NOT neutralise the tab
	// (neutralise = navigate param url about:blank; the snapshot
	// script itself contains the literal, so match the param).
	if strings.Contains(f.allParams(), `"url":"about:blank"`) {
		t.Fatalf("tab neutralised despite successful fallback fail: %q", f.allParams())
	}
	if !strings.Contains(joined, "network.removeIntercept") {
		t.Fatalf("clean teardown must remove intercept, calls=%q", joined)
	}
}

func TestBrowserContFail328bCDPFallsBackToFailWithEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	old := browserNavTimeout
	browserNavTimeout = 2 * time.Second
	t.Cleanup(func() { browserNavTimeout = old })
	f := newFakeCDP(t)
	f.pauseURLs = []string{"https://cdn.example/app.js?key=SECRETQUERY"}
	f.contErr328 = true
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	f.mu.Lock()
	verdict := f.verdicts["req-0"]
	methods := strings.Join(f.methods, ",")
	f.mu.Unlock()
	if verdict != "fail" {
		t.Fatalf("verdict[req-0] = %q, want fallback fail (methods=%q)", verdict, methods)
	}
	if !strings.Contains(out, "Intercept:") || !strings.Contains(out, "failed closed") {
		t.Fatalf("extract missing continue-fail evidence: %q", out)
	}
	if strings.Contains(out, "SECRETQUERY") {
		t.Fatalf("evidence leaked request URL: %q", out)
	}
}

func TestBrowserContFail328bInnocentContinueNoEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	f.pausedURLs = []string{"https://cdn.example/app.js"}
	tool := sessionTool(f.port(t))
	res, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"navigate","url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if strings.Contains(res, "Intercept:") {
		t.Fatalf("innocent continue produced evidence: %q", res)
	}
	if strings.Contains(f.joined(), "network.failRequest") {
		t.Fatalf("innocent continue fell back to fail: %q", f.joined())
	}
}
