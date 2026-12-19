package tools

// cronFieldCoversAll reports whether mask sets every value in
// [min, max] — the field matches unconditionally, however it was
// spelled ("*", "*/1", "1-31", "0-7", a full list, ...).
//
// parseCronField uses this to mark such a field unrestricted
// (star). Star used to be set only for the literal "*", so a
// full-coverage day-of-month or day-of-week field fell into
// dayMatches' OR semantics with a mask that matches every day:
// the restricted partner field never decided anything and e.g.
// "0 9 */1 * 1" (Mondays) or "0 9 15 * 0-7" (the 15th) fired
// daily. A partial step ("*/2") does not cover the range and
// keeps its restricted OR semantics unchanged.
func cronFieldCoversAll(mask uint64, min, max int) bool {
	for v := min; v <= max; v++ {
		if mask&(1<<uint(v)) == 0 {
			return false
		}
	}
	return true
}
