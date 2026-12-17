package tools

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// r364 lane B: a page script opening a popup during CDP
// extraction must surface as evidence, not silent success.

func TestBrowserWindowOpen364bMainSessionScriptPopup(t *testing.T) {
	var r cdpWindowOpen364b
	params := json.RawMessage(`{"url":"https://ads.example/pop?token=SECRET364","windowName":"pop364","windowFeatures":["width=400"],"userGesture":false}`)
	if !r.record("", params) {
		t.Fatal("main-session windowOpen must record")
	}
	ev := r.drain()
	if !strings.Contains(ev, "Popup") || !strings.Contains(ev, "not followed") {
		t.Fatalf("evidence = %q", ev)
	}
	if !strings.Contains(ev, "script-initiated") {
		t.Fatalf("userGesture=false wording = %q", ev)
	}
	for _, leak := range []string{"SECRET364", "ads.example", "pop364", "width=400", "\n"} {
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaks %q: %q", leak, ev)
		}
	}
	// First wins: second attempt does not replace/duplicate.
	if r.record("", json.RawMessage(`{"url":"https://x.example/","userGesture":true}`)) {
		t.Fatal("second windowOpen must not re-record")
	}
	if r.drain() != ev {
		t.Fatal("evidence changed on second windowOpen")
	}
}

func TestBrowserWindowOpen364bChildIgnoredGestureMalformed(t *testing.T) {
	var r cdpWindowOpen364b
	if r.record("child-sess", json.RawMessage(`{"userGesture":false}`)) {
		t.Fatal("child-session windowOpen must not taint main extract")
	}
	if r.drain() != "" {
		t.Fatalf("child evidence = %q", r.drain())
	}
	// Malformed params: the event itself proves the attempt.
	if !r.record("", json.RawMessage(`not-json`)) {
		t.Fatal("malformed main-session windowOpen must record generic evidence")
	}
	if ev := r.drain(); !strings.Contains(ev, "Popup") {
		t.Fatalf("malformed evidence = %q", ev)
	}
	// userGesture=true wording must not claim script-initiated.
	var g cdpWindowOpen364b
	g.record("", json.RawMessage(`{"userGesture":true}`))
	if ev := g.drain(); strings.Contains(ev, "script-initiated") || !strings.Contains(ev, "Popup") {
		t.Fatalf("gesture evidence = %q", ev)
	}
}

func TestBrowserWindowOpen364bInnocentAndOverflow(t *testing.T) {
	var r cdpWindowOpen364b
	if r.drain() != "" {
		t.Fatal("innocent drain must be empty (byte-identical header)")
	}
	page := &browserPage{Title: "T", URL: "https://example.com/", Text: "hi"}
	if strings.Contains(shapeBrowserResult(page, 1000, false), "Popup") {
		t.Fatal("innocent result must not mention Popup")
	}
	// Evidence-only event: overflow drop owes no verdict/poison.
	if _, _, ok := overflowVerdict("Page.windowOpen", json.RawMessage(`{}`)); ok {
		t.Fatal("windowOpen must have no overflow verdict")
	}
}

func TestBrowserWindowOpen364bWiringPin(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{
		"var windowOpen364b cdpWindowOpen364b",
		`case "Page.windowOpen":`,
		"windowOpen364b.record(sessionID, params)",
	} {
		if !strings.Contains(string(src), pin) {
			t.Fatalf("browser.go missing wiring pin %q", pin)
		}
	}
	// r367: evidence must drain at BOTH sites (extraction-
	// evaluate error and page.Dialogs325 header); the r365
	// redirectorder promotion dropped all four hunks and a
	// single-drain pin would miss a partial re-drop.
	if n := strings.Count(string(src), "windowOpen364b.drain()"); n < 2 {
		t.Fatalf("browser.go windowOpen364b.drain() sites = %d, want >= 2", n)
	}
}

// r367 behaviour seam: Page.windowOpen on the wire during a
// CDP extract surfaces as popup evidence in the result, with
// the popup URL/name/features never echoed.
func TestBrowserWindowOpenWire367ExtractEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.windowOpen367 = true
	tool, _, _, _ := browserToolForTest(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := tool.Execute(ctx, json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("extract err = %v", err)
	}
	for _, want := range []string{"Popup", "not followed", "script-initiated"} {
		if !strings.Contains(out, want) {
			t.Fatalf("result missing %q evidence:\n%s", want, out)
		}
	}
	for _, leak := range []string{"SECRET367", "ads.example", "pop367", "width=400"} {
		if strings.Contains(out, leak) {
			t.Fatalf("result leaks popup param %q:\n%s", leak, out)
		}
	}
}
