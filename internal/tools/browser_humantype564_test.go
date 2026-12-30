package tools

// r564 humantype564: paced trusted type (Atlas r562 verdict
// fa86a616, claim d2ff7298). Fake BiDi only; no real browser.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/accessmode"
)

func TestBrowserHumanType564UsesPerformActions(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"input","selector":"#q","trustedProbe564":true,"verified":true,"held":11,"expected":11}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"type","selector":"#q","value":"hello world","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("trusted type: %v", err)
	}
	if !strings.Contains(out, "trusted input") {
		t.Fatalf("out = %q, want trusted-input label", out)
	}
	if n := strings.Count(f.joined(), "input.performActions"); n != 11 {
		t.Fatalf("performActions calls = %d, want exactly 11 (calls=%q)", n, f.joined())
	}
	params := f.allParams()
	for _, want := range []string{`"keyDown"`, `"keyUp"`, `"pause"`, `"value":"h"`, `"value":" "`, "humantype564-probe"} {
		if !strings.Contains(params, want) {
			t.Errorf("params missing %s:\n%s", want, params)
		}
	}
	if n := strings.Count(params, `"keyDown"`); n != 11 {
		t.Errorf("keyDown count = %d, want 11 (one per character)", n)
	}
	// Trusted path must not DOM-set the value or fire synthetic
	// input/change events: real key events only.
	for _, banned := range []string{"setter.set.call", `dispatchEvent(new Event("input"`} {
		if strings.Contains(params, banned) {
			t.Errorf("trusted type params contain DOM-setter marker %q", banned)
		}
	}
}

func TestBrowserHumanType564PerformErrorTerminalUnknownNoFallback(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"input","selector":"#q","trustedProbe564":true}`
	f.hangOn = "input.performActions" // dispatched, reply lost
	old := browserSessionTimeout
	browserSessionTimeout = 400 * time.Millisecond
	t.Cleanup(func() { browserSessionTimeout = old })
	tool := sessionTool(f.port(t))
	_, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"type","selector":"#q","value":"hello","expect_origin":"https://example.com","wait_ms":0}`))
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
	if strings.Contains(f.allParams(), "setter.set.call") {
		t.Errorf("DOM setter fallback after dispatch (double-fill risk)")
	}
}

func TestBrowserHumanType564ProbeRefusalDeniedNoDispatch(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":false,"error":"element is covered by another element at its centre"}`
	tool := sessionTool(f.port(t))
	_, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"type","selector":"#q","value":"hello","expect_origin":"https://example.com","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "covered") {
		t.Fatalf("err = %v, want probe refusal surfaced", err)
	}
	if strings.Contains(f.joined(), "input.performActions") {
		t.Fatalf("dispatched trusted input after probe refusal (calls=%q)", f.joined())
	}
}

func TestBrowserHumanType564IneligibleFallsBackToDOMPreDispatch(t *testing.T) {
	// Probe ok but element ineligible (e.g. select): nothing
	// dispatched yet, legacy DOM script re-validates and fills.
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"select","selector":"#s","verified":true,"held":1,"expected":1}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"type","selector":"#s","value":"x","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("fallback type: %v", err)
	}
	if strings.Contains(out, "trusted input") {
		t.Fatalf("out = %q, DOM fallback must not claim trusted input", out)
	}
	if strings.Contains(f.joined(), "input.performActions") {
		t.Fatalf("performActions called for ineligible element (calls=%q)", f.joined())
	}
	if !strings.Contains(f.allParams(), "setter.set.call") {
		t.Errorf("legacy DOM type script never sent")
	}
}

func TestBrowserHumanType564NonASCIILegacyDirect(t *testing.T) {
	// Bengali-script value: key-event leg is ASCII-bounded, so
	// the legacy setter runs directly with no probe at all.
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"input","selector":"#q","verified":true,"held":9,"expected":9}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"type","selector":"#q","value":"বাংলা গান","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("legacy type: %v", err)
	}
	if strings.Contains(out, "trusted input") {
		t.Fatalf("out = %q, legacy type must not claim trusted input", out)
	}
	if strings.Contains(f.joined(), "input.performActions") {
		t.Fatalf("performActions called for non-ASCII value (calls=%q)", f.joined())
	}
	if strings.Contains(f.allParams(), "humantype564-probe") {
		t.Errorf("probe sent for non-ASCII value; want legacy direct")
	}
	if !strings.Contains(f.allParams(), "setter.set.call") {
		t.Errorf("legacy DOM type script never sent")
	}
}

func TestBrowserHumanType564ProbeScriptShape(t *testing.T) {
	probe := browserTypeProbeScript564(accessmode.Default, "#q", "https://example.com", nil)
	for _, want := range []string{"humantype564-probe", "gate306(found.el)", "waitStable308", "passwordGuard", "originGuard", "trustedProbe564"} {
		if !strings.Contains(probe, want) {
			t.Errorf("probe script missing %q", want)
		}
	}
	if strings.Contains(probe, "setter.set.call") {
		t.Errorf("probe script must not DOM-set the value")
	}
	legacy := browserTypeScriptBound297(accessmode.Default, "#q", "x", "https://example.com", nil)
	if !strings.Contains(legacy, "setter.set.call") || strings.Contains(legacy, "humantype564-probe") {
		t.Errorf("legacy type script changed shape")
	}
	iGate := strings.Index(probe, "gate306(found.el)")
	iStable := strings.Index(probe, "waitStable308(found.el)")
	iProbe := strings.Index(probe, "humantype564-probe")
	if !(iGate >= 0 && iGate < iStable && iStable < iProbe) {
		t.Errorf("probe guard order broken: gate=%d stable=%d probe=%d", iGate, iStable, iProbe)
	}
}

func TestBrowserHumanType564EligibilityAndKeyActions(t *testing.T) {
	for value, want := range map[string]bool{
		"hello world":           true,
		"a":                     true,
		"":                      false,
		strings.Repeat("a", 80): true,
		strings.Repeat("a", 81): false,
		"বাংলা":                 false,
		"line\nbreak":           false,
		"tab\there":             false,
		"query: song (live) 2!": true,
	} {
		if got := humanTypeEligible564(value); got != want {
			t.Errorf("humanTypeEligible564(%q) = %v, want %v", value, got, want)
		}
	}
	actions := humanKeyActions564("a b", func(space bool) int {
		if space {
			return 150
		}
		return 80
	}, func() int { return 50 })
	// Per char: keyDown, hold pause, keyUp; inter-key pause
	// between chars (longer after space), none after last.
	wantTypes := []string{"keyDown", "pause", "keyUp", "pause",
		"keyDown", "pause", "keyUp", "pause",
		"keyDown", "pause", "keyUp"}
	if len(actions) != len(wantTypes) {
		t.Fatalf("actions = %d, want %d: %v", len(actions), len(wantTypes), actions)
	}
	for i, want := range wantTypes {
		if actions[i]["type"] != want {
			t.Errorf("action %d type = %v, want %s", i, actions[i]["type"], want)
		}
	}
	if actions[0]["value"] != "a" || actions[4]["value"] != " " || actions[8]["value"] != "b" {
		t.Errorf("key values wrong: %v", actions)
	}
	if actions[3]["duration"] != 80 || actions[7]["duration"] != 150 {
		t.Errorf("inter-key pauses wrong: %v %v", actions[3], actions[7])
	}
	if actions[1]["duration"] != 50 {
		t.Errorf("hold pause wrong: %v", actions[1])
	}
	// Jitter bounds: inter-key 45-130ms, after-space 90-190ms,
	// hold 30-70ms.
	for i := 0; i < 200; i++ {
		if p := nextHumanKeyPause564(false); p < 45 || p > 130 {
			t.Fatalf("pause %d outside 45-130", p)
		}
		if p := nextHumanKeyPause564(true); p < 90 || p > 190 {
			t.Fatalf("space pause %d outside 90-190", p)
		}
		if h := nextHumanKeyHold564(); h < 30 || h > 70 {
			t.Fatalf("hold %d outside 30-70", h)
		}
	}
}
