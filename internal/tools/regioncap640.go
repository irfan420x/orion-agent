package tools

// regioncap640 bounds model-supplied capture regions and makes the
// sensitive-window disjoint proof overflow-safe.
//
// Region {x,y,width,height} was validated only for non-negative
// origin / positive size, with no upper bound. The exclusion proof
// computed reg.X+reg.Width in plain int: width=math.MaxInt wraps the
// sum negative, disjoint evaluates true for every window, and a
// sensitive window overlapping the requested region is "proven
// excluded". The same wrap inverts the screenshot crop rectangle and
// the ground element region filter. Helper-supplied window/element
// coords feed the same x+w arithmetic, so the proof itself uses
// int64 (platform-independent; identical on Windows/32-bit).

// maxRegionCoord640 caps each region field. 1<<20 px is far beyond
// any real capture dimension (the raw-pixel cap is 64M, so even a
// 64M-wide 1px strip is impossible) and any multi-monitor span,
// while field sums stay far inside int range everywhere.
const maxRegionCoord640 = 1 << 20

// validRegion640 reports whether r is a usable capture region:
// non-negative origin, positive size, every field within the cap.
func validRegion640(r *region) bool {
	return r != nil &&
		r.X >= 0 && r.Y >= 0 && r.Width > 0 && r.Height > 0 &&
		r.X <= maxRegionCoord640 && r.Y <= maxRegionCoord640 &&
		r.Width <= maxRegionCoord640 && r.Height <= maxRegionCoord640
}

// disjoint640 is boxDisjointRegion's overflow-safe core: touching
// edges are disjoint, and no coordinate sum can wrap.
func disjoint640(x, y, w, h int, reg *region) bool {
	return int64(x)+int64(w) <= int64(reg.X) ||
		int64(reg.X)+int64(reg.Width) <= int64(x) ||
		int64(y)+int64(h) <= int64(reg.Y) ||
		int64(reg.Y)+int64(reg.Height) <= int64(y)
}
