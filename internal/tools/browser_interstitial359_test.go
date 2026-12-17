package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// r359 lane A: a Chromium interstitial (TLS cert error, Safe
// Browsing) on the CDP extract path must surface as evidence,
// not shape as requested content or a generic failure.

func TestBrowserInterstitial359MainSessionShown(t *testing.T) {
	var r cdpInterstitial359
	if !r.shown("") {
		t.Fatal("main-session interstitialShown must record")
	}
	ev := r.drain()
	if !strings.Contains(ev, "interstitial") || !strings.Contains(ev, "not the requested content") {
		t.Fatalf("evidence = %q", ev)
	}
	if strings.Contains(ev, "\n") {
		t.Fatalf("evidence newline: %q", ev)
	}
	// Second shown does not replace/duplicate.
	if r.shown("") {
		t.Fatal("second shown must not re-record")
	}
	if r.drain() != ev {
		t.Fatal("evidence changed on second shown")
	}
}

func TestBrowserInterstitial359ChildIgnoredHiddenState(t *testing.T) {
	var r cdpInterstitial359
	if r.shown("child-sess") {
		t.Fatal("child popup interstitial must not taint main extract")
	}
	if r.drain() != "" {
		t.Fatalf("child evidence = %q", r.drain())
	}
	// Hidden without shown: nothing.
	r.hidden("")
	if r.drain() != "" {
		t.Fatalf("hidden-only evidence = %q", r.drain())
	}
	// Shown then hidden: weaker, honest wording.
	r.shown("")
	r.hidden("child-sess") // child hidden must not clear main shown
	if !strings.Contains(r.drain(), "not the requested content") {
		t.Fatalf("child hidden cleared main evidence: %q", r.drain())
	}
	r.hidden("")
	ev := r.drain()
	if !strings.Contains(ev, "interstitial") || !strings.Contains(ev, "later hidden") {
		t.Fatalf("shown+hidden evidence = %q", ev)
	}
}

func TestBrowserInterstitial359InnocentAndOverflow(t *testing.T) {
	var r cdpInterstitial359
	if r.drain() != "" {
		t.Fatal("innocent drain must be empty (byte-identical header)")
	}
	page := &browserPage{Title: "T", URL: "https://example.com/", Text: "hi"}
	if strings.Contains(shapeBrowserResult(page, 1000, false), "interstitial") {
		t.Fatal("innocent result must not mention interstitial")
	}
	page.Interstitial359 = "(browser interstitial shown — the text below may be the interstitial page, not the requested content)"
	out := shapeBrowserResult(page, 1000, false)
	if !strings.Contains(out, "interstitial") || strings.Index(out, "interstitial") > strings.Index(out, "hi") {
		t.Fatalf("header evidence missing/misplaced:\n%s", out)
	}
	// Evidence-only event: overflow drop owes no verdict/poison.
	if _, _, ok := overflowVerdict("Page.interstitialShown", json.RawMessage(`{}`)); ok {
		t.Fatal("interstitialShown must have no overflow verdict")
	}
}

func TestBrowserInterstitial359ExtractEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.interstitial359 = true
	tool, _, _, _ := browserToolForTest(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := tool.Execute(ctx, json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("extract err = %v", err)
	}
	if !strings.Contains(out, "interstitial") || !strings.Contains(out, "not the requested content") {
		t.Fatalf("result missing interstitial evidence:\n%s", out)
	}
}

func TestBrowserInterstitial359WiringPin362(t *testing.T) {
	// r362: ca2fca56 restored loadfail/cdplog by dropping these
	// legs; pin drivePage wiring so the next drop fails loudly.
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"Page.interstitialShown"`, `"Page.interstitialHidden"`, "interstitial359.shown(sessionID)", "interstitial359.hidden(sessionID)", "page.Interstitial359 = interstitial359.drain()", "loadFail358b.record(sessionID, params)", "cdpLog360.record(sessionID, params)"} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("browser.go missing wiring %q", want)
		}
	}
}
