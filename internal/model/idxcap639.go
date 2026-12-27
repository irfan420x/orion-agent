package model

// r639 lane A idxcap639 (proactive audit gap, claim f81654a3).
// Root cause, verified in code at main 339e859d: stream delta
// indices are server-controlled and were used as slice positions
// with unbounded padding in both streaming providers. One SSE line
// with tool_calls index=200000 padded the accumulator to 200001
// entries (red run; index=100M is an OOM), and an anthropic
// content_block index of -1 panicked the daemon (blockAt:
// len(blocks) <= -1 is false, then blocks[-1]). Non-streaming
// bodies are capped at maxResponseBytes and scanner lines at
// 1MiB, but the index itself was never validated — a buggy or
// malicious upstream behind the local or-free aggregator could
// kill the bot with a single event.
//
// Fix: indices outside [0, maxStreamIndex639) are dropped — the
// delta/block event is skipped whole (anthropic: not emitted
// either, so returned content never diverges from what the
// callback saw). 1024 is far above any legit response (content
// blocks / tool calls per turn are dozens; executed tool calls
// cap at 8 per step) while bounding padding to ~1024 entries.
// The openai negative-index clamp to 0 is pre-existing behaviour
// and stays. Pure platform-independent core (Windows-ready: no
// OS calls); wiring is one guard in the F31 stream accumulator and one
// nil return from anthropic's blockAt.

// maxStreamIndex639 bounds a server-supplied stream delta index
// (openai tool_calls[].index, anthropic content_block index).
const maxStreamIndex639 = 1024

// validStreamIndex639 reports whether idx may address a stream
// accumulator slot.
func validStreamIndex639(idx int) bool {
	return idx >= 0 && idx < maxStreamIndex639
}
