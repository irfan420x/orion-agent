package tools

// r574 viewportclamp574: Vega R1 residual (93fbb790) — right/bottom
// edge waypoints must stay inside the viewport. Pure seam only;
// no real browser, no visible window.

import (
	"math"
	"testing"
)

// Vega probe case: target 1910,1070 in 1920x1080, curve +84,+52 /
// +28,+18. Waypoints flip inside per axis; final move exact centre.
func TestViewportClamp574RightBottomFlip(t *testing.T) {
	p := humanPace563{MoveMS: 300, HoverMS: 200, HoldMS: 90}
	c := humanCurve566{DX1: 84, DY1: 52, DX2: 28, DY2: 18}
	acts := humanCurvedActions566(1910, 1070, 1920, 1080, p, c)
	if acts[0]["x"] != float64(1826) || acts[0]["y"] != float64(1018) {
		t.Fatalf("waypoint1=%v,%v want 1826,1018 (flipped inside)", acts[0]["x"], acts[0]["y"])
	}
	if acts[1]["x"] != float64(1882) || acts[1]["y"] != float64(1052) {
		t.Fatalf("waypoint2=%v,%v want 1882,1052", acts[1]["x"], acts[1]["y"])
	}
	if acts[2]["x"] != float64(1910) || acts[2]["y"] != float64(1070) {
		t.Fatalf("final move=%v,%v want exact centre 1910,1070", acts[2]["x"], acts[2]["y"])
	}
	presses := 0
	for _, a := range acts {
		if a["type"] == "pointerDown" {
			presses++
		}
	}
	if presses != 1 {
		t.Fatalf("pointerDown count=%d want exactly 1", presses)
	}
}

// Tiny viewport: flip alone lands negative (vw < 2*|dx1|), so the
// clamp must still guarantee every waypoint inside [0,vw]x[0,vh]
// while the final move stays the exact centre.
func TestViewportClamp574TinyViewport(t *testing.T) {
	p := humanPace563{MoveMS: 260, HoverMS: 120, HoldMS: 60}
	for _, c := range []humanCurve566{
		{DX1: 84, DY1: 52, DX2: 28, DY2: 18},
		{DX1: -84, DY1: -52, DX2: -28, DY2: -18},
		{DX1: 84, DY1: -52, DX2: 28, DY2: -18},
		{DX1: -84, DY1: 52, DX2: -28, DY2: 18},
	} {
		acts := humanCurvedActions566(50, 30, 100, 60, p, c)
		for i := 0; i < 2; i++ {
			x, y := acts[i]["x"].(float64), acts[i]["y"].(float64)
			if x < 0 || x > 100 || y < 0 || y > 60 {
				t.Fatalf("curve %+v waypoint%d=%v,%v outside 100x60", c, i+1, x, y)
			}
		}
		if acts[2]["x"] != float64(50) || acts[2]["y"] != float64(30) {
			t.Fatalf("curve %+v final=%v,%v want exact centre 50,30", c, acts[2]["x"], acts[2]["y"])
		}
	}
}

// Unknown bounds (zero or non-finite): legacy origin flip only, no
// upper clamp invented; in-viewport curve unchanged.
func TestViewportClamp574UnknownBoundsLegacy(t *testing.T) {
	p := humanPace563{MoveMS: 300, HoverMS: 200, HoldMS: 90}
	c := humanCurve566{DX1: 84, DY1: 52, DX2: 28, DY2: 18}
	for _, vw := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		acts := humanCurvedActions566(1910, 1070, vw, vw, p, c)
		if acts[0]["x"] != float64(1994) || acts[0]["y"] != float64(1122) {
			t.Fatalf("vw=%v waypoint1=%v,%v want legacy 1994,1122", vw, acts[0]["x"], acts[0]["y"])
		}
	}
	// Origin flip still applies with known bounds.
	neg := humanCurve566{DX1: -84, DY1: -52, DX2: -28, DY2: -18}
	acts := humanCurvedActions566(10, 5, 1920, 1080, p, neg)
	if acts[0]["x"] != float64(94) || acts[0]["y"] != float64(57) {
		t.Fatalf("origin waypoint1=%v,%v want flipped 94,57", acts[0]["x"], acts[0]["y"])
	}
}
