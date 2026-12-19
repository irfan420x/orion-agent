package model

import "strings"

// r605 lane A anthrefusal605 (proactive audit gap, claim e165cc3b).
// Root cause, verified in code at main 954fd706: Anthropic
// stop_reason "refusal" passes mapAnthropicStopReason unchanged and
// core filterfinish603 already delivers a filter notice for it —
// but only if a ChatResponse reaches core. Chat errored "response
// contained no content blocks" / "no content or tool calls"
// whenever a refusal carried empty or unusable content, before
// FinishReason was ever returned; Stream with a refusal stop and
// no emitted chunks fell back to Chat (a second paid call), same
// error. An empty Anthropic refusal therefore died as a generic
// provider fault and the notice was never delivered.
//
// Fix: a refusal stop is a delivered answer, not a provider fault:
// Chat returns it with empty content and FinishReason "refusal",
// Stream returns it without the Chat fallback. Every non-refusal
// empty response keeps the existing error/fallback guards. Pure
// platform-independent core (Windows-ready: no OS calls); the thin
// wiring is the refusal exemption on the three empty guards in
// anthropic.go. File-disjoint vs refusal605 (openai.go).

// isAnthropicRefusal605 reports whether an Anthropic stop reason
// means the provider refused the request.
func isAnthropicRefusal605(stopReason string) bool {
	return strings.EqualFold(strings.TrimSpace(stopReason), "refusal")
}
