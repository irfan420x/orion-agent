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

import "math/rand/v2"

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

// humanCurvedActions566 builds the paced, curved pointer
// sequence for one trusted press at viewport coords (x, y):
// far waypoint, near waypoint, exact centre, hover pause,
// down (button 0), hold pause, up. Move durations split
// 55/25/remainder of p.MoveMS and sum to it exactly.
func humanCurvedActions566(x, y float64, p humanPace563, c humanCurve566) []map[string]any {
	dx1, dy1, dx2, dy2 := c.DX1, c.DY1, c.DX2, c.DY2
	if x+dx1 < 0 {
		dx1, dx2 = -dx1, -dx2
	}
	if y+dy1 < 0 {
		dy1, dy2 = -dy1, -dy2
	}
	d1 := p.MoveMS * 55 / 100
	d2 := p.MoveMS * 25 / 100
	d3 := p.MoveMS - d1 - d2
	return []map[string]any{
		{"type": "pointerMove", "x": x + dx1, "y": y + dy1, "duration": d1},
		{"type": "pointerMove", "x": x + dx2, "y": y + dy2, "duration": d2},
		{"type": "pointerMove", "x": x, "y": y, "duration": d3},
		{"type": "pause", "duration": p.HoverMS},
		{"type": "pointerDown", "button": 0},
		{"type": "pause", "duration": p.HoldMS},
		{"type": "pointerUp", "button": 0},
	}
}
