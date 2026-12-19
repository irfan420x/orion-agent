package core

import "strings"

// r608 lane A streamcut608 (proactive audit gap, claim 8b45c774).
// Providers report finish "stream_truncated" when a streamed
// response ends with a clean EOF and no terminal marker
// (internal/model/streamcut608.go): the connection was cut
// mid-flight, so the text may end mid-sentence. Core's final
// branch only special-cased length (lengthfinish599) and
// content_filter/refusal (filterfinish602), so a cut answer was
// delivered and recorded as if complete.
//
// Fix: when a no-tool-call final answer ends on a stream-cut
// finish, append an explicit cut notice to the delivered and
// recorded text, composing with 599/602 (the finish kinds are
// disjoint). Pure platform-independent core (Windows-ready: no OS
// calls); the thin wiring is one composition call in the agent
// loop's final-answer branch. Tool-call turns are untouched.

// streamCutNotice608 is appended once to a stream-cut final answer.
const streamCutNotice608 = "\n\n[cut off: the provider connection ended mid-response, so this answer may be incomplete — ask me to continue]"

// isStreamCutFinish608 reports whether a provider finish reason
// means the stream ended with no terminal marker.
func isStreamCutFinish608(finishReason string) bool {
	return strings.ToLower(strings.TrimSpace(finishReason)) == "stream_truncated"
}

// finalAnswerText608 returns the text to deliver and record for a
// no-tool-call final answer: unchanged unless the stream was cut,
// in which case the notice is appended once.
func finalAnswerText608(content, finishReason string) string {
	if !isStreamCutFinish608(finishReason) || strings.HasSuffix(content, streamCutNotice608) {
		return content
	}
	return content + streamCutNotice608
}
