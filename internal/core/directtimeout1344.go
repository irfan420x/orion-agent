package core

// directtimeout1344 (Flag4 timeout bound): greet1341 made a
// trivial single-token turn direct and foreground — the
// messaging gateway suppresses the 1.5s detach ack for it, so
// the handler and the per-chat lock wait on the provider call.
// That call reused the full per-step bound a.timeout()
// (default 120s), and every failover attempt got a FRESH
// 120s (agent.go step loop: context.WithTimeout per attempt,
// tryFailover gated only on the parent ctx). A hung provider
// chain therefore held the foreground for N x 120s, and on
// expiry the user got the raw "core: provider call cancelled
// at step 1: context deadline exceeded" error.
//
// Fix, deterministic budget only: the direct step gets ONE
// total budget across all failover attempts, derived from the
// existing a.timeout() bound and capped for a trivial
// foreground turn (directBudget1344). The attempt loop derives
// each attempt from that one budget context and failover is
// gated on it, so hops share the budget instead of resetting
// it. When the budget expires (parent ctx still alive — not a
// user /stop), the turn ends with one graceful fallback reply
// recorded like the weather663 deterministic final, instead
// of the raw deadline error. After a sentinel escape the
// normal lane keeps its normal per-step bound; non-direct
// turns are unchanged.

import "time"

// directTurnCap1344 caps the direct step's total budget. A
// one-token conversational reply that has not arrived in 30s
// is a hung provider, not a slow answer; the 120s step bound
// exists for tool-bearing work that detaches to background.
const directTurnCap1344 = 30 * time.Second

// directTimeoutReply1344 is the single graceful reply when
// the direct budget expires. Bilingual, like the weather663
// deterministic final: deterministic code does not classify
// the user's language (no language list), so it answers in
// both of the owner's languages in one short message.
const directTimeoutReply1344 = "⏱ Provider সাড়া দিচ্ছে না — একটু পরে আবার বলো। (Provider timed out — please try again shortly.)"

// directBudget1344 derives the direct step's total budget
// from the existing per-step bound: the configured bound when
// it is smaller, the foreground cap otherwise. Never zero or
// negative for a positive step bound (a.timeout() guarantees
// a positive default).
func directBudget1344(stepTimeout time.Duration) time.Duration {
	if stepTimeout < directTurnCap1344 {
		return stepTimeout
	}
	return directTurnCap1344
}
