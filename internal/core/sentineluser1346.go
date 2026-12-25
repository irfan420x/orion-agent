package core

// sentineluser1346 false-positive proof: the user typing
// the protocol sentinel itself ("ORION_NEEDS_TOOLS") must
// not trigger tools. Root cause: the token is not a
// direct-lane shape (17 runes, underscores), so the turn
// took the normal lane with tools offered, and a provider
// echoing the user's text back hit sentinelleak1345's
// sentinel-only escape — user text impersonating framework
// protocol, re-planning with tools (RED: 3 provider calls,
// 3 tools offered).
//
// Fix, deterministic protocol guard only: a sentinel-only
// user message is conversational text about the marker,
// never an instruction to act. Its first step offers no
// tools, a sentinel-only reply does not escape, and a
// hallucinated tool-call batch on that step is dropped
// unexecuted. The sentinel still never reaches the user
// (sentinelleak1345 scrubbing unchanged).

// userSentinel1346 reports whether the user's own message
// is nothing but the sentinel (same tolerant shape as a
// sentinel-only reply: case/backticks/punctuation).
func userSentinel1346(input string) bool {
	return sentinelOnly1345(input)
}
