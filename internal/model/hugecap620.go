package model

// r620 lane A hugecap620 (proactive audit gap, claim a6f4872f;
// Vega negusage609 verdict 94f5fbb9 residual 1).
// Root cause, verified in code at main 4bc4d77f: estimateUsage
// clamps negative reported counts (negusage609) and floors an
// under-split total (totalfloor612), but a huge POSITIVE report
// passed through verbatim. prompt=MaxInt with total=0 derived
// the total by addition and overflowed negative
// (-9223372036854775759 in the red run), so
// budget.RecordUsageForModel rejected the whole turn uncharged
// — the same symptom negusage609 fixed, a different trigger —
// and a merely huge report (2^40) charged as-is, blowing the
// daily budget on one malformed aggregator reply. The largest
// context window in context_window.go is ~1M tokens, so a
// single-turn field above 10M (10x headroom for future models)
// is malformed data, not a measurement.
//
// Fix: a reported count above the cap becomes 0 (unreported) at
// estimateUsage entry, mirroring negusage609, so the existing
// zero-fill, Source and total-derivation logic treats it as
// missing. At-or-below-cap reports stay verbatim. After the
// cap, prompt+completion <= 20M, so no derivation can overflow
// on any int size. Pure platform-independent core
// (Windows-ready: no OS calls); the thin wiring is one call in
// estimateUsage. Residual: anthropic promptTokens() sums its
// components before estimateUsage, so component overflow there
// can still wrap before this cap sees the result.

// hugeUsageCap620 is the largest plausible single-turn token
// count for one reported field: 10x the largest context window
// in context_window.go (~1M).
const hugeUsageCap620 = 10_000_000

// clampHugeUsage620 returns u with every reported token count
// above hugeUsageCap620 reset to 0 (unreported) — except
// TotalTokens, whose cap is twice that, since a legitimate
// total is prompt+completion and each side may sit at the cap.
// Counts at or below their cap, the cache-reported flag and
// all other fields are unchanged.
func clampHugeUsage620(u Usage) Usage {
	if u.PromptTokens > hugeUsageCap620 {
		u.PromptTokens = 0
	}
	if u.CompletionTokens > hugeUsageCap620 {
		u.CompletionTokens = 0
	}
	if u.TotalTokens > 2*hugeUsageCap620 {
		u.TotalTokens = 0
	}
	if u.PromptCacheHitTokens > hugeUsageCap620 {
		u.PromptCacheHitTokens = 0
	}
	if u.PromptCacheMissTokens > hugeUsageCap620 {
		u.PromptCacheMissTokens = 0
	}
	return u
}
