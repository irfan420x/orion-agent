package tools

// r566 beziermove566: curved approach for the owner-session
// trusted click (Atlas r562 verdict fa86a616 pacing/human
// timing ON, Irfan Bezier advice relay 69bf7807, claim
// ed8dfa20).
//
// Root cause: humanpace563 paced the timing but the move was
// ONE pointerMove with duration — the browser interpolates a
// straight line from the cursor to the element centre, so the
// path shape stayed machine-straight on the owner's real
// logged-in profile.
//
// Fix: same single BiDi input.performActions, same total move
// time, but the approach curves through two jittered
// waypoints in one quadrant (far, then near) before the final
// move ends exactly at the probed centre. Start position is
// unknown to us, so waypoints are offsets from the target;
// the first segment still interpolates from the real cursor.
// Near the viewport origin the offset flips inside so no
// negative coordinate is dispatched. Hover, press hold,
// exactly one press, probe/gate306/terminal-unknown and the
// no-fallback rule are unchanged.
//
// Scope guards (Atlas verdict): owner session only, no bulk
// or automated-abuse mode, no captcha handling, no credential
// surface.

import (
	"math"
	"math/rand/v2"
)

// humanCurve566 is one click's waypoint offsets from the
// target centre, CSS pixels. DX2/DY2 share DX1/DY1 signs and
// are strictly closer, so the approach converges.
type humanCurve566 struct {
	DX1, DY1 float64 // far waypoint
	DX2, DY2 float64 // near waypoint
}

// nextHumanCurve566 draws one jittered curve inside the claim
// bounds: far x36-84/y20-52, near x10-28/y6-18.
func nextHumanCurve566() humanCurve566 {
	sx, sy := 1.0, 1.0
	if rand.IntN(2) == 0 {
		sx = -1
	}
	if rand.IntN(2) == 0 {
		sy = -1
	}
	return humanCurve566{
		DX1: sx * float64(36+rand.IntN(49)),
		DY1: sy * float64(20+rand.IntN(33)),
		DX2: sx * float64(10+rand.IntN(19)),
		DY2: sy * float64(6+rand.IntN(13)),
	}
}

// clampWaypoint574 keeps one waypoint coordinate inside
// [0, max] when max is a known viewport bound (finite, >0);
// unknown bounds keep the legacy origin-only behaviour.
// Platform-independent core (Windows-ready): pure float64
// math, no OS calls; the BiDi layer only passes numbers in.
func clampWaypoint574(v, max float64) float64 {
	if v < 0 {
		v = 0
	}
	if max > 0 && !math.IsNaN(max) && !math.IsInf(max, 0) && v > max {
		v = max
	}
	return v
}

// humanCurvedActions566 builds the paced, curved pointer
// sequence for one trusted press at viewport coords (x, y)
// inside viewport (vw, vh): far waypoint, near waypoint,
// exact centre, hover pause, down (button 0), hold pause,
// up. Move durations split 55/25/remainder of p.MoveMS and
// sum to it exactly.
//
// r574 viewportclamp574 (Vega R1, 93fbb790): offsets flip
// inside at the right/bottom edge exactly like the origin
// edge, and waypoints clamp into the viewport so a tiny
// viewport cannot dispatch outside it. The final move is
// never clamped: exact gated centre. Unknown bounds
// (non-finite or <=0) keep legacy origin-flip only.
func humanCurvedActions566(x, y, vw, vh float64, p humanPace563, c humanCurve566) []map[string]any {
	dx1, dy1, dx2, dy2 := c.DX1, c.DY1, c.DX2, c.DY2
	if x+dx1 < 0 || (vw > 0 && !math.IsNaN(vw) && !math.IsInf(vw, 0) && x+dx1 > vw) {
		dx1, dx2 = -dx1, -dx2
	}
	if y+dy1 < 0 || (vh > 0 && !math.IsNaN(vh) && !math.IsInf(vh, 0) && y+dy1 > vh) {
		dy1, dy2 = -dy1, -dy2
	}
	d1 := p.MoveMS * 55 / 100
	d2 := p.MoveMS * 25 / 100
	d3 := p.MoveMS - d1 - d2
	return []map[string]any{
		{"type": "pointerMove", "x": clampWaypoint574(x+dx1, vw), "y": clampWaypoint574(y+dy1, vh), "duration": d1},
		{"type": "pointerMove", "x": clampWaypoint574(x+dx2, vw), "y": clampWaypoint574(y+dy2, vh), "duration": d2},
		{"type": "pointerMove", "x": x, "y": y, "duration": d3},
		{"type": "pause", "duration": p.HoverMS},
		{"type": "pointerDown", "button": 0},
		{"type": "pause", "duration": p.HoldMS},
		{"type": "pointerUp", "button": 0},
	}
}
