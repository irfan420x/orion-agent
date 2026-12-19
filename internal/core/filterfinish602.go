package core

import "strings"

// r602 lane A filterfinish602 (proactive audit gap, claim
// 0e8e5b88). Root cause, verified in code at main e2974dc7:
// providers pass safety-stop finish reasons through verbatim —
// OpenAI-compatible finish_reason "content_filter" reaches core
// unchanged, and Anthropic's mapAnthropicStopReason default
// branch returns unknown reasons unchanged, so "refusal" does
// too. Core's final branch only special-cased length
// (lengthfinish599), so a safety-filtered or refused final
// answer was delivered and recorded as if it were complete, and
// an empty filtered answer hit the generic empty-response
// error, misdiagnosing a filter stop as a provider fault.
//
// Fix: when a no-tool-call final answer ends on a filtered
// finish, append an explicit filter-stopped notice to the
// delivered and recorded text; an empty filtered answer yields
// the notice alone instead of the empty-response error. Pure
// platform-independent core (Windows-ready: no OS calls); the
// thin wiring is the empty guard's filtered exemption plus one
// call in the agent loop's final-answer branch, composing with
// lengthfinish599 (the finish kinds are disjoint). Tool-call
// turns are untouched.

const filterNotice602 = "\n\n[stopped: the provider's safety filter ended this response early, so it may be incomplete — rephrase the request or ask me to continue differently]"

// isFilteredFinish602 reports whether a provider finish reason
// means a safety filter or refusal stopped the response.
func isFilteredFinish602(finishReason string) bool {
	switch strings.ToLower(strings.TrimSpace(finishReason)) {
	case "content_filter", "refusal":
		return true
	default:
		return false
	}
}

// finalAnswerText602 returns the text to deliver and record for
// a no-tool-call final answer: unchanged unless the provider
// stopped it for safety, in which case the notice is appended
// once — or stands alone when the filtered content is empty.
func finalAnswerText602(content, finishReason string) string {
	if !isFilteredFinish602(finishReason) || strings.HasSuffix(content, filterNotice602) {
		return content
	}
	if strings.TrimSpace(content) == "" {
		return strings.TrimSpace(filterNotice602)
	}
	return content + filterNotice602
}
