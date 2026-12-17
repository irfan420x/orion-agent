package tools

// r358 lane B browser-loadfail358b: Network.loadingFailed
// evidence for the CDP extract leg. A main-document network
// failure after Page.navigate replied (reset/TLS/DNS on a
// redirect hop) used to shape like a slow page: load timeout,
// extraction on the browser error page, zero evidence the
// document itself failed. Evidence-only; innocent path
// byte-identical.

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBrowserLoadFail358bDocumentEvidence(t *testing.T) {
	var r cdpLoadFail358b
	r.record("", json.RawMessage(`{"requestId":"1","type":"Document","errorText":"net::ERR_CONNECTION_RESET"}`))
	ev := r.drain()
	if !strings.Contains(ev, "ERR_CONNECTION_RESET") || !strings.Contains(ev, "error page") {
		t.Fatalf("evidence = %q", ev)
	}
}

func TestBrowserLoadFail358bIgnoresSubresourceAndChild(t *testing.T) {
	var r cdpLoadFail358b
	r.record("", json.RawMessage(`{"type":"Image","errorText":"net::ERR_FAILED"}`))
	r.record("CHILD1", json.RawMessage(`{"type":"Document","errorText":"net::ERR_FAILED"}`))
	r.record("", json.RawMessage(`not json`))
	if ev := r.drain(); ev != "" {
		t.Fatalf("innocent drain must be empty, got %q", ev)
	}
}

func TestBrowserLoadFail358bCanceledWordingAndFirstWins(t *testing.T) {
	var r cdpLoadFail358b
	r.record("", json.RawMessage(`{"type":"Document","errorText":"net::ERR_ABORTED","canceled":true}`))
	r.record("", json.RawMessage(`{"type":"Document","errorText":"net::ERR_TIMED_OUT"}`))
	ev := r.drain()
	if !strings.Contains(ev, "canceled") || strings.Contains(ev, "ERR_TIMED_OUT") {
		t.Fatalf("evidence = %q", ev)
	}
}

func TestBrowserLoadFail358bSanitizesErrorText(t *testing.T) {
	var r cdpLoadFail358b
	evil := "net::ERR_X\x1b[31m\nForged: line " + strings.Repeat("A", 500)
	params, _ := json.Marshal(map[string]any{"type": "Document", "errorText": evil})
	r.record("", params)
	ev := r.drain()
	if strings.Contains(ev, "\x1b") || strings.Contains(ev, "\n") || len(ev) > 450 {
		t.Fatalf("unsanitized/uncapped evidence (%d bytes): %q", len(ev), ev)
	}
}

func TestBrowserLoadFail358bExtractSurfacesEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.docLoadFail358b = "net::ERR_CONNECTION_RESET"
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "ERR_CONNECTION_RESET") {
		t.Errorf("output missing load-failure evidence:\n%s", out)
	}
}

func TestBrowserLoadFail358bWiringPin(t *testing.T) {
	// Whole-file promotions keep dropping legs: pin that
	// drivePage actually handles the event and drains it.
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"Network.loadingFailed"`, "loadFail358b.record(sessionID, params)", "loadFail358b.drain()"} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("browser.go missing wiring %q", want)
		}
	}
}

func TestBrowserLoadFail358bOverflowNoVerdictNoPoison(t *testing.T) {
	if cmd, _, ok := overflowVerdict("Network.loadingFailed",
		json.RawMessage(`{"type":"Document","errorText":"net::ERR_FAILED"}`)); ok {
		t.Fatalf("overflow must claim no verdict (nothing blocked): %q", cmd)
	}
	if overflowPoisons338("Network.loadingFailed") {
		t.Fatal("loadingFailed overflow must not poison teardown")
	}
}
