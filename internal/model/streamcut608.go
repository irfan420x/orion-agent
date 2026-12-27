package model

// r608 lane A streamcut608 (proactive audit gap, claim 8b45c774).
// Root cause, verified in code at main ec3c579d: a streamed
// response cut mid-flight with a clean EOF and NO terminal marker
// was reported as a complete "stop" finish by all three providers —
// OpenAI-compatible defaulted an empty finishReason to "stop" when
// neither a finish_reason chunk nor [DONE] arrived, Anthropic
// mapped an absent message_delta stop_reason ("") to "stop", and
// Ollama defaulted to "stop" when no done:true chunk arrived. Core
// only special-cases length (lengthfinish599) and
// content_filter/refusal (filterfinish602) finishes, so a
// proxy/provider cut mid-sentence reached the owner, and history,
// as if complete — the silent-truncation harm 599 fixed for output
// limits, via the transport path instead.
//
// Fix: each Stream path reports finishStreamTruncated608 when its
// terminal marker never arrived. A stream that sent its marker
// (finish_reason or [DONE]; message_delta stop_reason; done:true)
// keeps its exact previous finish, and non-streaming Chat is
// untouched (a complete HTTP body is its own terminal marker).
// Tool-call turns keep executing their complete calls —
// invalidcall592 owns truncated arguments; F31 later stopped
// OpenAI-compatible truncated-stream calls executing at all —
// and core appends its
// cut notice to a no-tool-call final answer
// (internal/core/streamcut608.go). Pure constant, no OS calls:
// platform-independent (Windows-ready), thin wiring per provider.

// finishStreamTruncated608 is the FinishReason for a streamed
// response that ended with no terminal marker: the text may be
// cut mid-flight and must not be treated as complete.
const finishStreamTruncated608 = "stream_truncated"
