package model

import "strings"

// r611 lane A emptyfilter611 (proactive audit gap, claim d1b3a2b9).
// Root cause, verified in code at main a85ded1e: empty content with
// a safety-filter finish on the OpenAI-compatible path died as a
// generic empty-response provider fault. Chat's empty guard exempted
// only length (emptylength610), not finish_reason "content_filter"
// (the documented filtered shape: content empty/null, no
// message.refusal field for refusal604 to merge) nor a bare
// "refusal" finish with no refusal text; Stream's empty fallback
// burned a second Chat call into the same guard. Core
// filterfinish602's filter notice therefore never reached the
// owner; the turn just failed misdiagnosed. Anthropic refusal
// (anthrefusal605) and length everywhere (emptylength610) were
// already exempt — this was the remaining hole in the same class.
//
// Fix: a filtered finish is a delivered (stopped) answer, not a
// provider fault — exempt it from the OpenAI empty guard and the
// stream fallback. Core already exempts it from its empty guard
// and delivers the filter notice alone. Every non-filtered empty
// response keeps the existing error/fallback guards. Pure
// platform-independent helper (Windows-ready: no OS calls); thin
// wiring at each guard.

// isFilteredFinish611 reports whether a provider finish reason
// means a safety filter or refusal stopped the response.
func isFilteredFinish611(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "content_filter", "refusal":
		return true
	default:
		return false
	}
}
