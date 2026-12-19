package model

// r612 lane A totalfloor612 (proactive audit gap, claim 1d258221).
// Root cause, verified in code at main a85ded1e: estimateUsage
// only derives TotalTokens when it is 0, or when the heuristic
// filled the prompt and the reported total cannot include one
// (total <= reported completion). A provider/aggregator reporting
// a positive total BELOW prompt+completion (prompt=1000,
// completion=500, total=1200) therefore passed through verbatim —
// the same malformed-report class negusage609 fixed for negative
// counts. Downstream, budget.RecordUsageForModel charges
// TotalTokens as the meter, so the turn under-charged and the
// daily budget/footer understated spend, while cost.Estimate
// priced the full split (a negative remainder prices as zero
// extra): budget and cost disagreed on the same turn.
// Anthropic/Ollama construct total = prompt+completion; only the
// OpenAI-compatible wire total can arrive inconsistent, and all
// six provider call sites funnel through estimateUsage.
//
// Fix: floor TotalTokens at prompt+completion after zero-fill.
// A total ABOVE the split stays verbatim — cost remainder
// pricing (F-A5-P2-23) owns real spend outside the split. Pure
// platform-independent helper (Windows-ready: no OS calls); the
// thin wiring is one call in estimateUsage, file-disjoint from
// emptyfilter611's openai.go guards.

// floorTotal612 returns u with TotalTokens raised to
// prompt+completion when the reported total is below the split.
// Every other field is unchanged.
func floorTotal612(u Usage) Usage {
	if sum := u.PromptTokens + u.CompletionTokens; u.TotalTokens < sum {
		u.TotalTokens = sum
	}
	return u
}
