package tools

// r563 humanpace563: Atlas r562 verdict (fa86a616) pacing /
// human-like timing ON for owner-session trusted click.
// Fake BiDi only; no real browser, no visible window.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Pacing durations are jittered but always inside the fixed
// bounds from the claim note (a914ad1f): move 260-460ms,
// hover 120-300ms, hold 60-140ms.
func TestHumanPace563Bounds(t *testing.T) {
	seen := map[humanPace563]bool{}
	for i := 0; i < 500; i++ {
		p := nextHumanPace563()
		if p.MoveMS < 260 || p.MoveMS > 460 {
			t.Fatalf("MoveMS=%d outside 260-460", p.MoveMS)
		}
		if p.HoverMS < 120 || p.HoverMS > 300 {
			t.Fatalf("HoverMS=%d outside 120-300", p.HoverMS)
		}
		if p.HoldMS < 60 || p.HoldMS > 140 {
			t.Fatalf("HoldMS=%d outside 60-140", p.HoldMS)
		}
		seen[p] = true
	}
	if len(seen) < 50 {
		t.Fatalf("pacing not jittered: only %d distinct values in 500 draws", len(seen))
	}
}

// The single pointer sequence is: move (with duration, ending
// exactly at the probed centre), hover pause, down, hold
// pause, up. Exactly one press, at the gated coords.
func TestHumanPointerActions563Shape(t *testing.T) {
	p := humanPace563{MoveMS: 300, HoverMS: 200, HoldMS: 90}
	acts := humanPointerActions563(120.5, 240, p)
	if len(acts) != 5 {
		t.Fatalf("actions=%d want 5: %v", len(acts), acts)
	}
	wantTypes := []string{"pointerMove", "pause", "pointerDown", "pause", "pointerUp"}
	for i, want := range wantTypes {
		if acts[i]["type"] != want {
			t.Fatalf("action[%d] type=%v want %s (all=%v)", i, acts[i]["type"], want, acts)
		}
	}
	if acts[0]["x"] != 120.5 || acts[0]["y"] != float64(240) {
		t.Fatalf("move target=%v,%v want exact centre 120.5,240", acts[0]["x"], acts[0]["y"])
	}
	if acts[0]["duration"] != 300 {
		t.Fatalf("move duration=%v want 300", acts[0]["duration"])
	}
	if acts[1]["duration"] != 200 || acts[3]["duration"] != 90 {
		t.Fatalf("pause durations=%v,%v want hover 200 hold 90", acts[1]["duration"], acts[3]["duration"])
	}
	if acts[2]["button"] != 0 {
		t.Fatalf("pointerDown button=%v want 0", acts[2]["button"])
	}
}

// End to end on the fake BiDi: one performActions call whose
// params carry the pacing (duration + pauses), still exactly
// one trusted press, no DOM click in the probe.
func TestHumanPace563ClickDispatchCarriesPacing(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save","trustedProbe312":true,"x":120.5,"y":240,"vw":1280,"vh":800}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("paced trusted click: %v", err)
	}
	if !strings.Contains(out, "trusted input") {
		t.Fatalf("out = %q, want trusted-input label", out)
	}
	if n := strings.Count(f.joined(), "input.performActions"); n != 1 {
		t.Fatalf("performActions calls = %d, want exactly 1 (calls=%q)", n, f.joined())
	}
	params := f.allParams()
	for _, want := range []string{`"pointerMove"`, `"pause"`, `"duration"`, `"pointerDown"`, `"pointerUp"`} {
		if !strings.Contains(params, want) {
			t.Errorf("performActions params missing %s:\n%s", want, params)
		}
	}
	if n := strings.Count(params, `"pointerDown"`); n != 1 {
		t.Errorf("pointerDown count=%d want exactly 1", n)
	}
	if strings.Contains(params, ".click()") {
		t.Errorf("probe script contains DOM .click():\n%s", params)
	}
}
