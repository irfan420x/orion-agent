package model

import "strings"

// r604 lane A refusal604 (proactive audit gap, claim 3f5f03f6).
// Root cause, verified in code at main 85afb539: no provider wire
// type read the OpenAI-compatible refusal field. A safety refusal
// arrives as message.refusal with content null and finish_reason
// "stop" (streaming: delta.refusal fragments) — the documented
// OpenAI shape, passed through by aggregators. Chat therefore hit
// its empty check and failed the whole turn with "response
// contained no content or tool calls"; Stream emitted nothing and
// fell back to Chat, same error. The refusal text was lost and a
// legitimate refusal was misdiagnosed as a provider fault.
// filterfinish602/603 covers the Anthropic shape (finish_reason
// "content_filter"/"refusal") in core's final branch; this is the
// disjoint OpenAI wire shape core cannot see.
//
// Fix: parse Refusal on message and delta, merge it into the
// delivered content, and mark the finish "refusal" so core's
// filter notice composes once filterfinish603 is promoted.
// Streaming fragments emit live like content. Pure
// platform-independent helper (Windows-ready: no OS calls); the
// thin wiring is two call sites in openai.go. A stronger finish
// (length, content_filter, tool_calls) is never overwritten.

// applyRefusal604 merges a provider refusal into the answer text
// and finish reason. No refusal: both unchanged. Refusal only:
// the refusal is the answer. Both present (some aggregators send
// both): neither is dropped. The finish becomes "refusal" only
// when it was empty or a plain "stop".
func applyRefusal604(content, refusal, finishReason string) (string, string) {
	if strings.TrimSpace(refusal) == "" {
		return content, finishReason
	}
	switch strings.TrimSpace(content) {
	case "":
		content = refusal
	default:
		content = content + "\n\n" + refusal
	}
	if f := strings.ToLower(strings.TrimSpace(finishReason)); f == "" || f == "stop" {
		finishReason = "refusal"
	}
	return content, finishReason
}
