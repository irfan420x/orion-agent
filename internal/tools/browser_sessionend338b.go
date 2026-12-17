package tools

// r338 lane B: BiDi session.end verdict on teardown.
//
// Before: bidiConn.close() discarded the result of the
// own-session session.end (`_, _ =`), a single 2s attempt,
// while its own comment documents the consequence of the end
// not landing: Firefox keeps the session alive after the socket
// closes and refuses every later session.new with "Maximum
// number of active sessions" (live-proven 2026-12-14; the next
// snapshot could not connect until the browser was restarted).
// A transient refusal/timeout on a loaded Firefox therefore
// silently broke the NEXT browser call — the discarded-verdict
// class of contfail328b/download334/removeintercept337b, in a
// disjoint leg of close().
//
// Now: a refused/timed-out end is retried once with a fresh
// bounded ctx. If the first end actually landed server-side
// but its reply was lost, the retry's refusal is harmless (the
// session is already gone) and still bounded. Innocent path is
// the identical single call, params unchanged. Reused sessions
// (ownSession=false) are still never ended — the guard in
// close() is untouched. No URL/page content is read or
// reported (go-security-audit).
// Residuals: close() has no return channel, so a double
// refusal still has no user-visible evidence line; live
// Firefox proof UNVERIFIED (no browser in VM).

import (
	"context"
	"time"
)

type bidiCall338b func(ctx context.Context, method string, params map[string]any) error

func endBiDiSession338b(timeout time.Duration, call bidiCall338b) {
	for attempt := 0; attempt < 2; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		err := call(ctx, "session.end", map[string]any{})
		cancel()
		if err == nil {
			return
		}
	}
}
