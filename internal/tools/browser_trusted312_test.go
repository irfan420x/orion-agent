package tools

// r312 lane B: trusted BiDi pointer click (Vega P0-2). Fake BiDi
// only; no real browser, no visible window.

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/accessmode"
)

func TestBrowserTrusted312ClickUsesPerformActions(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save","trustedProbe312":true,"x":120.5,"y":240,"vw":1280,"vh":800}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("trusted click: %v", err)
	}
	if !strings.Contains(out, "trusted input") || !strings.Contains(out, "Origin: https://example.com") {
		t.Fatalf("out = %q, want trusted-input label + landing Origin", out)
	}
	if n := strings.Count(f.joined(), "input.performActions"); n != 1 {
		t.Fatalf("performActions calls = %d, want exactly 1 (calls=%q)", n, f.joined())
	}
	params := f.allParams()
	for _, want := range []string{`"pointerMove"`, `"pointerDown"`, `"pointerUp"`, `"pointerType":"mouse"`, "120.5", "240"} {
		if !strings.Contains(params, want) {
			t.Errorf("performActions params missing %s:\n%s", want, params)
		}
	}
	// The probe script must not DOM-click: activation is the
	// trusted press only, exactly once.
	if strings.Contains(params, ".click()") {
		t.Errorf("probe script contains DOM .click():\n%s", params)
	}
	if !strings.Contains(params, "trusted312-probe") {
		t.Errorf("probe marker missing from evaluate params")
	}
}

func TestBrowserTrusted312PerformErrorTerminalUnknownNoFallback(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save","selector":"#save","trustedProbe312":true,"x":10,"y":10,"vw":800,"vh":600}`
	f.hangOn = "input.performActions" // dispatched, reply lost
	old := browserSessionTimeout
	browserSessionTimeout = 400 * time.Millisecond
	t.Cleanup(func() { browserSessionTimeout = old })
	tool := sessionTool(f.port(t))
	_, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err == nil {
		t.Fatal("lost performActions reply: want terminal-unknown error")
	}
	for _, want := range []string{"terminal", "unknown", "do not repeat"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err %q missing %q", err, want)
		}
	}
	if n := strings.Count(f.joined(), "input.performActions"); n != 1 {
		t.Fatalf("performActions calls = %d, want 1 (no retry)", n)
	}
	if strings.Contains(f.allParams(), ".click()") {
		t.Errorf("DOM click fallback after dispatch (double activation risk)")
	}
}

func TestBrowserTrusted312ProbeRefusalDeniedNoDispatch(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":false,"error":"element is covered by another element at its centre"}`
	tool := sessionTool(f.port(t))
	_, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "covered") {
		t.Fatalf("err = %v, want probe refusal surfaced", err)
	}
	if strings.Contains(f.joined(), "input.performActions") {
		t.Fatalf("dispatched trusted input after probe refusal (calls=%q)", f.joined())
	}
}

func TestBrowserTrusted312NoCoordsFallsBackToDOMPreDispatch(t *testing.T) {
	// Probe ok but no usable coords (nothing dispatched yet):
	// the legacy DOM script re-validates fully and clicks once.
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save"}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"click","text":"Save changes","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("fallback click: %v", err)
	}
	if strings.Contains(out, "trusted input") {
		t.Fatalf("out = %q, DOM fallback must not claim trusted input", out)
	}
	if strings.Contains(f.joined(), "input.performActions") {
		t.Fatalf("performActions called without coords (calls=%q)", f.joined())
	}
	if !strings.Contains(f.allParams(), ".click()") {
		t.Errorf("legacy DOM click script never sent")
	}
}

func TestBrowserTrusted312ProbeScriptShape(t *testing.T) {
	probe := browserClickProbeScript312(accessmode.Default, "#save", "", "https://example.com", nil)
	for _, want := range []string{"trusted312-probe", "gate306(found.el)", "waitStable308", "passwordGuard", "originGuard"} {
		if !strings.Contains(probe, want) {
			t.Errorf("probe script missing %q", want)
		}
	}
	if strings.Contains(probe, ".click()") {
		t.Errorf("probe script must not DOM-click")
	}
	legacy := browserClickScriptBound297(accessmode.Default, "#save", "", "https://example.com", nil)
	if !strings.Contains(legacy, "found.el.click()") || strings.Contains(legacy, "trusted312-probe") {
		t.Errorf("legacy click script changed shape")
	}
	// Guard order in probe: gate before stable before final gate
	// before coords return (union invariant).
	iGate := strings.Index(probe, "gate306(found.el)")
	iStable := strings.Index(probe, "waitStable308(found.el)")
	iProbe := strings.Index(probe, "trusted312-probe")
	if !(iGate >= 0 && iGate < iStable && iStable < iProbe) {
		t.Errorf("probe guard order broken: gate=%d stable=%d probe=%d", iGate, iStable, iProbe)
	}
}

func TestBrowserTrusted312CoordsValidation(t *testing.T) {
	ok := browserClickResult312{X: 10, Y: 20, VW: 800, VH: 600}
	if !ok.coordsValid312() {
		t.Fatal("valid coords rejected")
	}
	for name, r := range map[string]browserClickResult312{
		"zero viewport": {X: 10, Y: 20},
		"negative":      {X: -1, Y: 20, VW: 800, VH: 600},
		"outside":       {X: 900, Y: 20, VW: 800, VH: 600},
		"nan":           {X: math.NaN(), Y: 20, VW: 800, VH: 600},
		"inf":           {X: 10, Y: math.Inf(1), VW: 800, VH: 600},
	} {
		if r.coordsValid312() {
			t.Errorf("%s: coords accepted, want invalid", name)
		}
	}
}
