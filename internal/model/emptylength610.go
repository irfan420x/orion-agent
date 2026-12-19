package model

import "strings"

// r610 lane A emptylength610 (proactive audit gap, claim dee0c6e3).
// Root cause, verified in code at main 314ecf89: empty content with a
// length finish — a reasoning model spending its whole output budget
// before any visible text, common on or-free — died as a generic
// empty-response provider fault at every layer. OpenAI Chat's empty
// guard ignored finish_reason "length", Anthropic's two empty guards
// exempted only refusal (anthrefusal605), not stop_reason
// "max_tokens", Ollama's ignored done_reason "length", and each
// Stream empty fallback burned a second Chat call into the same
// guard. Core's lengthfinish599 truncation notice therefore never
// reached the owner; the turn just failed misdiagnosed.
//
// Fix: a length finish is a delivered (truncated) answer, not a
// provider fault — exempt it from the provider empty guards and the
// stream fallbacks, like anthrefusal605 did for refusals. Core
// exempts it from its empty guard and delivers the truncation
// notice alone. Every non-length empty response keeps the existing
// error/fallback guards. Pure platform-independent helper
// (Windows-ready: no OS calls); thin wiring at each guard.

// isLengthFinish610 reports whether a provider finish/stop/done
// reason means the output limit cut the response off.
func isLengthFinish610(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens":
		return true
	default:
		return false
	}
}
