package tools

// cronDowUnrestricted reports whether a day-of-week mask matches
// every weekday, counting bit 7 as its Sunday alias (bit 0).
//
// cronstar614 marked a day field unrestricted when its mask
// covered the whole field range, but day-of-week bounds are 0-7
// precisely because 7 aliases Sunday. The canonical full-week
// spellings "0-6" and "1-7" (and full lists) therefore missed
// bit 7 / bit 0, kept dowStar=false, and dayMatches OR semantics
// let the every-day dow swallow the restricted day-of-month:
// "0 9 15 * 0-6" fired daily instead of on the 15th.
// parseCronExpression re-checks unrestricted-ness with this
// helper after folding 7 onto 0. A partial dow ("1-5", "0,7"
// Sunday-only) does not cover 0-6 and stays restricted.
func cronDowUnrestricted(mask uint64) bool {
	if mask&(1<<7) != 0 {
		mask |= 1 << 0
	}
	return cronFieldCoversAll(mask, 0, 6)
}
