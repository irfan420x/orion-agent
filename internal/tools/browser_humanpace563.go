package tools

// r563 humanpace563: pacing / human-like timing ON for the
// owner-session trusted click (Atlas r562 verdict fa86a616,
// claim a914ad1f).
//
// Root cause: performPointerClick312 (browser_trusted312.go)
// dispatched pointerMove+pointerDown+pointerUp in one BiDi
// input.performActions with no durations or pauses — instant
// teleport to the element centre, zero hover, zero press
// hold, on the owner's real logged-in Firefox profile.
//
// Fix: the same single performActions sequence, paced. The
// pointerMove carries a duration (the browser interpolates
// from the real cursor position to the probed centre), then a
// hover pause, pointerDown, a press-hold pause, pointerUp.
// Durations are jittered inside fixed bounds so no two clicks
// are metronome-identical, and total added time stays under
// a second (440-900ms) so real tasks do not crawl.
//
// Scope guards (Atlas verdict): owner session only — this
// path only runs for the session click on the owner's own
// profile behind the existing probe/guard stack. No bulk or
// automated-abuse mode, no captcha handling, no credential
// surface, no typo-delete. Probe, gate306 hit-target,
// terminal-unknown on dispatch error and the no-fallback
// rule are unchanged; exactly one press is dispatched.

import "math/rand/v2"

// humanPace563 is one click's pacing, milliseconds.
type humanPace563 struct {
	MoveMS  int // pointerMove duration to the element centre
	HoverMS int // pause over the element before pressing
	HoldMS  int // pause between press and release
}

// nextHumanPace563 draws one jittered pacing inside the
// claim-note bounds: move 260-460ms, hover 120-300ms,
// hold 60-140ms. math/rand/v2 top-level functions are
// auto-seeded and safe for concurrent use.
func nextHumanPace563() humanPace563 {
	return humanPace563{
		MoveMS:  260 + rand.IntN(201),
		HoverMS: 120 + rand.IntN(181),
		HoldMS:  60 + rand.IntN(81),
	}
}

// humanPointerActions563 builds the paced pointer action
// sequence for one trusted press at viewport coords (x, y):
// move with duration ending exactly at the probed centre,
// hover pause, down (button 0), hold pause, up.
func humanPointerActions563(x, y float64, p humanPace563) []map[string]any {
	return []map[string]any{
		{"type": "pointerMove", "x": x, "y": y, "duration": p.MoveMS},
		{"type": "pause", "duration": p.HoverMS},
		{"type": "pointerDown", "button": 0},
		{"type": "pause", "duration": p.HoldMS},
		{"type": "pointerUp", "button": 0},
	}
}
