package tools

// r360 lane A browser-cdplog360: CDP Log.entryAdded evidence
// for the extract leg. console.error / browser log errors
// during extraction used to produce zero evidence (except359b
// covers uncaught exceptions only). Evidence-only, error-level
// only, main-session only; innocent path byte-identical.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBrowserCDPLog360ErrorEvidence(t *testing.T) {
	var r cdpLog360
	r.record("", json.RawMessage(`{"entry":{"source":"javascript","level":"error","text":"boom failed","url":"https://x.test/?secret=1","networkRequestId":"42","stackTrace":{"callFrames":[]}}}`))
	ev := r.drain()
	if !strings.Contains(ev, "boom failed") || !strings.Contains(ev, "javascript") {
		t.Fatalf("evidence = %q", ev)
	}
	if strings.Contains(ev, "secret") || strings.Contains(ev, "42") {
		t.Fatalf("url/id echoed: %q", ev)
	}
}

func TestBrowserCDPLog360IgnoresNonErrorAndChild(t *testing.T) {
	var r cdpLog360
	for _, lvl := range []string{"verbose", "info", "warning"} {
		r.record("", json.RawMessage(`{"entry":{"source":"network","level":"`+lvl+`","text":"noise"}}`))
	}
	r.record("CHILD1", json.RawMessage(`{"entry":{"source":"javascript","level":"error","text":"child boom"}}`))
	if ev := r.drain(); ev != "" {
		t.Fatalf("innocent drain must be empty, got %q", ev)
	}
}

func TestBrowserCDPLog360MalformedAndEmptyText(t *testing.T) {
	var r cdpLog360
	r.record("", json.RawMessage(`not json`))
	r.record("", json.RawMessage(`{"entry":{"source":"security","level":"error","text":""}}`))
	ev := r.drain()
	if !strings.Contains(ev, "unreadable") || !strings.Contains(ev, "security") {
		t.Fatalf("evidence = %q", ev)
	}
}

func TestBrowserCDPLog360FloodBudget(t *testing.T) {
	var r cdpLog360
	for i := 0; i < 10; i++ {
		r.record("", json.RawMessage(`{"entry":{"source":"javascript","level":"error","text":"spam"}}`))
	}
	ev := r.drain()
	if strings.Count(ev, "spam") != 2 || !strings.Contains(ev, "capped") {
		t.Fatalf("budget violated: %q", ev)
	}
}

func TestBrowserCDPLog360SanitizesText(t *testing.T) {
	var r cdpLog360
	evil := "bad\x1b[31m\nForged: line " + strings.Repeat("A", 500)
	params, _ := json.Marshal(map[string]any{"entry": map[string]any{
		"source": "javascript", "level": "error", "text": evil,
	}})
	r.record("", params)
	ev := r.drain()
	if strings.Contains(ev, "\x1b") || strings.Contains(ev, "\n") || len(ev) > 450 {
		t.Fatalf("unsanitized/uncapped evidence (%d bytes): %q", len(ev), ev)
	}
}

// Wiring pin: dropped-wiring promotions must fail a test, not
// silently dead-code the leg (logentry358 r360 precedent).
func TestBrowserCDPLog360WiringPinned(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`case "Log.entryAdded":`,
		"cdpLog360.record(sessionID, params)",
		`client.call(ctx, "Log.enable"`,
		"cdpLog360.drain()",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("browser.go missing wiring %q", want)
		}
	}
	sess, err := os.ReadFile("browser_session.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"logEntries358 int",
		"subscribeBiDiLogEntry358(ctx, conn,",
		"handleBiDiLogEntry358(params, c.contextID)",
	} {
		if !strings.Contains(string(sess), want) {
			t.Fatalf("browser_session.go missing restored logentry358 wiring %q", want)
		}
	}
}
