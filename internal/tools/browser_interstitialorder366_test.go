package tools

// r366 lane A browser-interstitialorder366: interstitial
// shown/hidden were recorded from goroutine-per-event async
// dispatch, so record order followed schedule, not wire order
// (redirectorder365 exposure, named there as next gap), and
// the recorder was set-only booleans: shown() never cleared
// hiddenF. Wire S->H recorded H-first dropped the hidden
// (still-shown wording for a hidden interstitial); wire
// S->H->S kept shown+hidden weaker wording while an
// interstitial was up, even recorded in order. Fix: record
// inline on the reader goroutine (onEventSync, composed with
// redirectorder365) and make shown() clear hiddenF so the
// last wire event wins.

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBrowserInterstitialOrder366ReshowStrong(t *testing.T) {
	var r cdpInterstitial359
	if !r.shown("") {
		t.Fatal("first shown must record")
	}
	r.hidden("")
	if ev := r.drain(); !strings.Contains(ev, "later hidden") {
		t.Fatalf("shown+hidden evidence = %q, want weaker wording", ev)
	}
	// Re-shown: strong wording again, state change reported.
	if !r.shown("") {
		t.Fatal("re-shown after hidden must record state change")
	}
	ev := r.drain()
	if !strings.Contains(ev, "not the requested content") || strings.Contains(ev, "later hidden") {
		t.Fatalf("re-shown evidence = %q, want still-shown wording", ev)
	}
	// Repeat shown with no hidden between: no re-record (r359).
	if r.shown("") {
		t.Fatal("repeat shown must not re-record")
	}
	// Hidden again: weaker wording, last event wins.
	r.hidden("")
	if ev := r.drain(); !strings.Contains(ev, "later hidden") {
		t.Fatalf("hidden-again evidence = %q, want weaker wording", ev)
	}
	// Child events never move main state.
	if r.shown("child-sess") {
		t.Fatal("child shown must not record")
	}
	if ev := r.drain(); !strings.Contains(ev, "later hidden") {
		t.Fatalf("child shown moved main evidence: %q", ev)
	}
}

// Wiring pin: dropped-wiring promotions must fail a test, not
// silently return shown/hidden to racy async dispatch. The
// exactly-one-assignment assertion is the union guard with
// redirectorder365: two client.onEventSync assignments mean
// the second overwrote the first and a leg silently died —
// merge both cases into one closure instead.
func TestBrowserInterstitialOrder366WiringPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(src), "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go has %d client.onEventSync assignments, want exactly 1 (merge redirectorder365 Network case into the same closure)", n)
	}
	for _, want := range []string{
		"client.onEventSync = func(method string, params json.RawMessage, sessionID string) bool {",
		`case "Page.interstitialShown":`,
		`case "Page.interstitialHidden":`,
		"interstitial359.shown(sessionID)",
		"interstitial359.hidden(sessionID)",
		"page.Interstitial359 = interstitial359.drain()",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("browser.go missing r366 wiring %q", want)
		}
	}
	cdp, err := os.ReadFile("cdp.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cdp), "c.onEventSync(method, params, sessionID)") {
		t.Fatal("cdp.go missing onEventSync dispatch")
	}
}

func TestBrowserInterstitialOrder366SyncWireOrder(t *testing.T) {
	var rec cdpInterstitial359
	async := make(chan string, 8)
	client := &cdpClient{onEvent: func(method string, params json.RawMessage, sessionID string) {
		async <- method
	}}
	client.cond = sync.NewCond(&client.mu)
	// Same shape as drivePage's registration.
	client.onEventSync = func(method string, params json.RawMessage, sessionID string) bool {
		switch method {
		case "Page.interstitialShown":
			rec.shown(sessionID)
			return true
		case "Page.interstitialHidden":
			rec.hidden(sessionID)
			return true
		}
		return false
	}
	// Wire order S->H->S, plus child noise: sync handling is
	// inline, so state is settled when dispatch returns — no
	// goroutine schedule can reorder it.
	client.dispatchEventSession("Page.interstitialShown", json.RawMessage(`{}`), "")
	client.dispatchEventSession("Page.interstitialHidden", json.RawMessage(`{}`), "")
	client.dispatchEventSession("Page.interstitialShown", json.RawMessage(`{}`), "")
	client.dispatchEventSession("Page.interstitialHidden", json.RawMessage(`{}`), "CHILD1")
	ev := rec.drain()
	if !strings.Contains(ev, "not the requested content") || strings.Contains(ev, "later hidden") {
		t.Fatalf("wire S-H-S evidence = %q, want still-shown wording", ev)
	}
	// Interstitial events never fall through to async (that is
	// the reorder path); other events still dispatch async.
	client.dispatchEventSession("Page.loadEventFired", json.RawMessage(`{}`), "")
	select {
	case m := <-async:
		if m != "Page.loadEventFired" {
			t.Fatalf("async handler got %q, want Page.loadEventFired (interstitial fell through)", m)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("async event never dispatched")
	}
	// Final hidden in wire order: weaker wording.
	client.dispatchEventSession("Page.interstitialHidden", json.RawMessage(`{}`), "")
	if ev := rec.drain(); !strings.Contains(ev, "later hidden") {
		t.Fatalf("final-hidden evidence = %q, want weaker wording", ev)
	}
}
