package model

// r609 lane A negusage609 (proactive audit gap, claim cbbf4282).
// Root cause, verified in code at main f4949e75: estimateUsage
// only zero-fills counts a provider left at 0 and clamps cache
// fields only when CacheReported, so a provider/aggregator
// reporting NEGATIVE usage counts passed through untouched —
// all six provider call sites (openai/anthropic/ollama Chat and
// Stream) funnel through estimateUsage, so none sanitised it.
// Downstream, budget.RecordUsageForModel rejects any negative
// count wholesale, so the whole turn's usage went uncharged,
// cost.Estimate returned unknown, and the footer would show
// negative tokens. A negative count is malformed data, not a
// measurement.
//
// Fix: clamp negative reported counts to 0 at estimateUsage
// entry, so the existing zero-fill and Source logic treats them
// as unreported (estimated/mixed) and a negative total is
// re-derived from a positive split. Positive reports stay
// verbatim. Pure platform-independent core (Windows-ready: no
// OS calls); the thin wiring is one call at estimateUsage entry.

// clampNegativeUsage609 returns u with every negative token
// count clamped to 0 (unreported). Non-negative counts, the
// cache-reported flag and all other fields are unchanged.
func clampNegativeUsage609(u Usage) Usage {
	if u.PromptTokens < 0 {
		u.PromptTokens = 0
	}
	if u.CompletionTokens < 0 {
		u.CompletionTokens = 0
	}
	if u.TotalTokens < 0 {
		u.TotalTokens = 0
	}
	if u.PromptCacheHitTokens < 0 {
		u.PromptCacheHitTokens = 0
	}
	if u.PromptCacheMissTokens < 0 {
		u.PromptCacheMissTokens = 0
	}
	return u
}
