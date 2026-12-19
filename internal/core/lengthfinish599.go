package core

import "strings"

// r599 lane A lengthfinish599 (proactive audit gap, claim
// 260f8e7f). Root cause, verified in code at main e42c4bbf:
// internal/core never read resp.FinishReason (zero hits in
// internal/core and cmd), while every provider sets it —
// OpenAI-compatible passes finish_reason through, Anthropic maps
// max_tokens to "length", Ollama passes DoneReason. A final
// answer cut off at the provider output limit therefore reached
// the owner, and history, as if it were complete: a silently
// truncated reply with no indication anything is missing.
//
// Fix: when a no-tool-call final answer ends on a length finish,
// append an explicit truncation notice to the delivered and
// recorded text. Pure platform-independent core (Windows-ready:
// no OS calls); the thin wiring is one call in the agent loop's
// final-answer branch, after the empty-answer guard, preserving
// every existing guard. Tool-call turns are untouched: a
// truncated call list still executes its complete calls and the
// model re-plans from the results, and non-JSON truncated
// arguments are already owned by invalidcall592.

// truncationNotice599 is appended once to a length-truncated
// final answer.
const truncationNotice599 = "\n\n[truncated: the provider stopped at its output limit, so this answer is incomplete — ask me to continue]"

// isLengthFinish599 reports whether a provider finish reason
// means the output limit cut the response off.
func isLengthFinish599(finishReason string) bool {
	switch strings.ToLower(strings.TrimSpace(finishReason)) {
	case "length", "max_tokens":
		return true
	default:
		return false
	}
}

// finalAnswerText599 returns the text to deliver and record for
// a no-tool-call final answer: unchanged unless the provider
// truncated it, in which case the notice is appended once.
func finalAnswerText599(content, finishReason string) string {
	if !isLengthFinish599(finishReason) || strings.HasSuffix(content, truncationNotice599) {
		return content
	}
	// emptylength610: empty content (reasoning ate the output
	// budget) yields the notice alone, no leading blank lines.
	if strings.TrimSpace(content) == "" {
		return strings.TrimSpace(truncationNotice599)
	}
	return content + truncationNotice599
}
