package tools

// r566 beziermove566: curved waypoint approach for the owner
// trusted click (Atlas fa86a616, claim ed8dfa20). Fake/pure
// only; no real browser, no visible window.

import (
	"math"
	"testing"
)

// Curve offsets are jittered inside fixed bounds and approach
// from one quadrant: waypoint1 x36-84/y20-52, waypoint2
// x10-28/y6-18, signs matching per axis.
func TestHumanCurve566Bounds(t *testing.T) {
	seen := map[humanCurve566]bool{}
	for i := 0; i < 500; i++ {
		c := nextHumanCurve566()
		if a := math.Abs(c.DX1); a < 36 || a > 84 {
			t.Fatalf("DX1=%v outside 36-84 magnitude", c.DX1)
		}
		if a := math.Abs(c.DY1); a < 20 || a > 52 {
			t.Fatalf("DY1=%v outside 20-52 magnitude", c.DY1)
		}
		if a := math.Abs(c.DX2); a < 10 || a > 28 {
			t.Fatalf("DX2=%v outside 10-28 magnitude", c.DX2)
		}
		if a := math.Abs(c.DY2); a < 6 || a > 18 {
			t.Fatalf("DY2=%v outside 6-18 magnitude", c.DY2)
		}
		if (c.DX1 < 0) != (c.DX2 < 0) || (c.DY1 < 0) != (c.DY2 < 0) {
			t.Fatalf("curve signs differ per axis: %+v", c)
		}
		if math.Abs(c.DX2) >= math.Abs(c.DX1) || math.Abs(c.DY2) >= math.Abs(c.DY1) {
			t.Fatalf("waypoint2 not closer than waypoint1: %+v", c)
		}
		seen[c] = true
	}
	if len(seen) < 100 {
		t.Fatalf("curve not jittered: only %d distinct in 500 draws", len(seen))
	}
}

// Shape: three moves (waypoint, waypoint, exact centre),
// hover, down, hold, up. Move durations sum to MoveMS exactly
// so 563 total timing bounds are unchanged.
func TestHumanCurvedActions566Shape(t *testing.T) {
	p := humanPace563{MoveMS: 300, HoverMS: 200, HoldMS: 90}
	c := humanCurve566{DX1: -60, DY1: 40, DX2: -20, DY2: 12}
	acts := humanCurvedActions566(120.5, 240, 1280, 800, p, c)
	if len(acts) != 7 {
		t.Fatalf("actions=%d want 7: %v", len(acts), acts)
	}
	wantTypes := []string{"pointerMove", "pointerMove", "pointerMove", "pause", "pointerDown", "pause", "pointerUp"}
	for i, want := range wantTypes {
		if acts[i]["type"] != want {
			t.Fatalf("action[%d] type=%v want %s (all=%v)", i, acts[i]["type"], want, acts)
		}
	}
	if acts[0]["x"] != 60.5 || acts[0]["y"] != float64(280) {
		t.Fatalf("waypoint1=%v,%v want 60.5,280", acts[0]["x"], acts[0]["y"])
	}
	if acts[1]["x"] != 100.5 || acts[1]["y"] != float64(252) {
		t.Fatalf("waypoint2=%v,%v want 100.5,252", acts[1]["x"], acts[1]["y"])
	}
	if acts[2]["x"] != 120.5 || acts[2]["y"] != float64(240) {
		t.Fatalf("final move=%v,%v want exact centre 120.5,240", acts[2]["x"], acts[2]["y"])
	}
	sum := 0
	for i := 0; i < 3; i++ {
		d, ok := acts[i]["duration"].(int)
		if !ok || d <= 0 {
			t.Fatalf("move[%d] duration=%v want positive int", i, acts[i]["duration"])
		}
		sum += d
	}
	if sum != 300 {
		t.Fatalf("move durations sum=%d want MoveMS 300", sum)
	}
	if acts[3]["duration"] != 200 || acts[5]["duration"] != 90 {
		t.Fatalf("pauses=%v,%v want hover 200 hold 90", acts[3]["duration"], acts[5]["duration"])
	}
	if acts[4]["button"] != 0 {
		t.Fatalf("pointerDown button=%v want 0", acts[4]["button"])
	}
}

// Near the viewport origin the approach flips inside instead
// of dispatching negative coordinates.
func TestHumanCurvedActions566EdgeFlip(t *testing.T) {
	p := humanPace563{MoveMS: 260, HoverMS: 120, HoldMS: 60}
	c := humanCurve566{DX1: -84, DY1: -52, DX2: -28, DY2: -18}
	acts := humanCurvedActions566(10, 5, 1280, 800, p, c)
	for i := 0; i < 3; i++ {
		if x := acts[i]["x"].(float64); x < 0 {
			t.Fatalf("move[%d] x=%v negative", i, x)
		}
		if y := acts[i]["y"].(float64); y < 0 {
			t.Fatalf("move[%d] y=%v negative", i, y)
		}
	}
	if acts[2]["x"] != float64(10) || acts[2]["y"] != float64(5) {
		t.Fatalf("final move=%v,%v want exact centre 10,5", acts[2]["x"], acts[2]["y"])
	}
}
