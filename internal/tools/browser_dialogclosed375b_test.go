package tools

// r375 lane B browser-dialogclosed375b: Page.javascriptDialogClosed
// had zero handling; a dialog closed as accepted (not by our r325
// dismiss) was invisible in the extract result. Seam: the recorder
// + scoped wiring pin (one onEventSync closure).

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBrowserDialogClosed375bRecordDrain(t *testing.T) {
	var r cdpDialogClosed375b
	if got := r.drain(); got != "" {
		t.Fatalf("innocent drain = %q, want empty", got)
	}
	// Child session ignored.
	if r.record("CHILD1", json.RawMessage(`{"result":true}`)) {
		t.Fatal("child-session close recorded, want ignored")
	}
	// Malformed / result-less params record nothing: a missing
	// result must not decode as dismissed.
	if r.record("", json.RawMessage(`{`)) {
		t.Fatal("malformed params recorded, want ignored")
	}
	if r.record("", json.RawMessage(`{"userInput":"x"}`)) {
		t.Fatal("result-less params recorded, want ignored")
	}
	if r.record("", json.RawMessage(`{"result":"yes"}`)) {
		t.Fatal("non-bool result recorded, want ignored")
	}
	if got := r.drain(); got != "" {
		t.Fatalf("drain after ignored events = %q, want empty", got)
	}
	// Dismissed close: evidence, userInput never echoed.
	if !r.record("", json.RawMessage(`{"result":false,"userInput":"SECRETINPUT"}`)) {
		t.Fatal("dismissed close not recorded")
	}
	got := r.drain()
	if !strings.Contains(got, "closed as dismissed") || strings.Contains(got, "SECRETINPUT") {
		t.Fatalf("drain = %q, want dismissed evidence without userInput", got)
	}
	if strings.Contains(got, "accepted") {
		t.Fatalf("drain = %q, dismissed-only must not claim accepted", got)
	}
	// Accepted close is the security-relevant leg.
	if !r.record("", json.RawMessage(`{"result":true,"userInput":"SECRETINPUT"}`)) {
		t.Fatal("accepted close not recorded")
	}
	got = r.drain()
	if !strings.Contains(got, "closed as accepted") || strings.Contains(got, "SECRETINPUT") {
		t.Fatalf("drain = %q, want accepted evidence without userInput", got)
	}
	// Counts accumulate per outcome.
	if !r.record("", json.RawMessage(`{"result":true}`)) {
		t.Fatal("second accepted close not recorded")
	}
	if got := r.drain(); !strings.Contains(got, "2 dialogs closed as accepted") {
		t.Fatalf("drain = %q, want count 2 accepted evidence", got)
	}
}

func TestBrowserDialogClosed375bWiringPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	if n := strings.Count(s, "client.onEventSync ="); n != 1 {
		t.Fatalf("browser.go has %d client.onEventSync assignments, want exactly 1", n)
	}
	start := strings.Index(s, "client.onEventSync =")
	end := strings.Index(s[start:], "client.onOverflow")
	if end < 0 {
		t.Fatal("browser.go missing client.onOverflow after onEventSync closure")
	}
	closure := s[start : start+end]
	for _, want := range []string{
		`case "Page.javascriptDialogClosed":`,
		"dialogClosed375b.record(sessionID, params)",
		`method == "Network.responseReceived"`,
		`case "Page.interstitialShown":`,
		`case "Page.frameNavigated":`,
		`case "Page.navigatedWithinDocument":`,
	} {
		if !strings.Contains(closure, want) {
			t.Fatalf("onEventSync closure missing leg %q (dropped by promotion?)", want)
		}
	}
	if n := strings.Count(s, `case "Page.javascriptDialogClosed":`); n != 2 {
		t.Fatalf("browser.go has %d Page.javascriptDialogClosed cases, want 2 (async fallback + onEventSync)", n)
	}
	if n := strings.Count(s, "dialogClosed375b.record(sessionID, params)"); n != 2 {
		t.Fatalf("browser.go has %d dialogClosed375b.record calls, want 2", n)
	}
	if n := strings.Count(s, "dialogClosed375b.drain()"); n != 2 {
		t.Fatalf("browser.go has %d dialogClosed375b.drain() calls, want 2 (success + evaluate-error)", n)
	}
	if !strings.Contains(s, "var dialogClosed375b cdpDialogClosed375b") {
		t.Fatal("browser.go missing dialogClosed375b var")
	}
}
