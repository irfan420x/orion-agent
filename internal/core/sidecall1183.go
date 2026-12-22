package core

import (
	"fmt"
	"strings"
	"time"
)

// r1183 side-call tools-shape breaker.
//
// Side calls (selector, compaction, extraction) carry no tools.
// The or-free cascade can route them to a toolcall-only model
// (song1181: scaledown/toolcall:free) that deterministically
// 400s on the empty tools array: "The toolcall model requires a
// non-empty 'tools' array". That failure repeats identically on
// every retry until the route changes, and each attempt burns
// the full side prompt (side=11696 in one turn; the selector
// had no breaker at all, so it burned every turn).
//
// After the first such 400 for a task, suppress that task's
// side call for a cooldown: return an error immediately, with
// no provider call and no budget reservation. Every caller
// already degrades on a side-call error (selector -> keyword
// scoring, compaction -> failure count/FIFO drop, extraction ->
// no facts), so suppression changes cost, not behaviour.
// Cooldown expiry re-probes once — the cascade may have moved
// to a text model. Transient errors (429/5xx/network) never
// trip it, and a success clears it. Deterministic budget
// guard only; no language/phrasing logic.

const defaultSideCallBreakerCooldown1183 = 5 * time.Minute

// isToolsShapeError1183 reports whether err is the deterministic
// empty-tools rejection from a toolcall-only route. Matching is
// on the provider's contract phrase, not user language.
func isToolsShapeError1183(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "non-empty 'tools'") ||
		strings.Contains(s, `non-empty "tools"`) ||
		strings.Contains(s, "non-empty tools")
}

// sideCallSuppressed1183 returns a non-nil error when task is
// inside its breaker cooldown; the caller must not call the
// provider. Expired entries are dropped so the next call
// re-probes.
func (a *Agent) sideCallSuppressed1183(task string) error {
	a.sideRouteMu.Lock()
	defer a.sideRouteMu.Unlock()
	until, ok := a.sideBreakerUntil1183[task]
	if !ok {
		return nil
	}
	if time.Now().Before(until) {
		return fmt.Errorf("side call %s suppressed until %s after tools-shape 400 (toolcall-only route); degrading without provider call",
			task, until.Format(time.RFC3339))
	}
	delete(a.sideBreakerUntil1183, task)
	return nil
}

// noteSideCallResult1183 trips the breaker on a tools-shape
// 400 and clears it on success. Other errors leave it alone.
func (a *Agent) noteSideCallResult1183(task string, err error) {
	if err != nil && !isToolsShapeError1183(err) {
		return
	}
	a.sideRouteMu.Lock()
	defer a.sideRouteMu.Unlock()
	if err == nil {
		delete(a.sideBreakerUntil1183, task)
		return
	}
	cooldown := a.sideCallBreakerCooldown1183
	if cooldown <= 0 {
		cooldown = defaultSideCallBreakerCooldown1183
	}
	if a.sideBreakerUntil1183 == nil {
		a.sideBreakerUntil1183 = make(map[string]time.Time)
	}
	a.sideBreakerUntil1183[task] = time.Now().Add(cooldown)
	a.logf("side-call %s: tools-shape 400 (toolcall-only route); suppressing for %s to stop repeat burn", task, cooldown)
}
