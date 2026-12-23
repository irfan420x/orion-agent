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
//
// r1197: cooldown 5m -> 60m (sidefirst1196 option 1). The trip
// is deterministic for the route, and 5m is shorter than real
// inter-run gaps (23m between CLI turns, 7m42s deploy->turn),
// so the persisted entry (r1193) had always expired before the
// next process and each one re-burned ~12.5k side tokens. The
// in-memory and persisted expiry are the same value and must
// move together: sideCallSuppressed1183 clears the persisted
// entry when the in-memory one expires, so a persisted-only
// longer TTL would be killed by the long-lived daemon. Cost:
// if the cascade moves to a text-capable leg, selector/
// compaction stay on their degraded fallback up to 60m; a
// provider/model route change still clears instantly via the
// r1193 fingerprint.

const defaultSideCallBreakerCooldown1183 = 60 * time.Minute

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
	// r1193: fingerprint before locking (sideCallRoute takes
	// the read lock); persisted state is consulted on an
	// in-memory miss so a fresh process honours a suppression
	// recorded by an earlier one.
	route := a.sideRouteFingerprint1193(task)
	a.sideRouteMu.Lock()
	defer a.sideRouteMu.Unlock()
	until, ok := a.sideBreakerUntil1183[task]
	if ok && !time.Now().Before(until) {
		delete(a.sideBreakerUntil1183, task)
		a.persistSideBreaker1193(task, route, time.Time{})
		ok = false
	}
	if !ok {
		until, ok = a.persistedSuppression1193(task, route)
		if !ok {
			return nil
		}
		if a.sideBreakerUntil1183 == nil {
			a.sideBreakerUntil1183 = make(map[string]time.Time)
		}
		a.sideBreakerUntil1183[task] = until
	}
	return fmt.Errorf("side call %s suppressed until %s after tools-shape 400/unusable empty content (toolcall-only route); degrading without provider call",
		task, until.Format(time.RFC3339))
}

// unusableSideContent1187 reports whether a successful reply
// is unusable for its task in the deterministic empty shape
// the toolcall-only route returns (song1185): selector with
// no parseable JSON array, compaction empty after trim.
// Extraction empty is valid ("nothing durable") and never
// counts; selector hallucinated-names-only parses, so it is
// model quality, not this shape; compaction non-empty-but-
// rejected stays under its own 3-fail breaker.
func unusableSideContent1187(task, content string) bool {
	switch task {
	case SideTaskSelector:
		_, _, err := parseSelectorResponseCounted(content, nil)
		return err != nil
	case SideTaskCompaction:
		return strings.TrimSpace(content) == ""
	default:
		return false
	}
}

// noteSideCallResult1183 trips the breaker on a tools-shape
// 400 or (r1187) unusable-content success, and clears it on
// usable success. Other errors leave it alone. The tripping
// call still returns its response/error as before; only the
// repeat burn stops.
func (a *Agent) noteSideCallResult1183(task, content string, err error) {
	reason := ""
	switch {
	case err != nil && isToolsShapeError1183(err):
		reason = "tools-shape 400 (toolcall-only route)"
	case err != nil:
		return
	case unusableSideContent1187(task, content):
		reason = "unusable empty content (toolcall-only route)"
	}
	route := a.sideRouteFingerprint1193(task)
	a.sideRouteMu.Lock()
	defer a.sideRouteMu.Unlock()
	if reason == "" {
		delete(a.sideBreakerUntil1183, task)
		a.persistSideBreaker1193(task, route, time.Time{})
		return
	}
	cooldown := a.sideCallBreakerCooldown1183
	if cooldown <= 0 {
		cooldown = defaultSideCallBreakerCooldown1183
	}
	if a.sideBreakerUntil1183 == nil {
		a.sideBreakerUntil1183 = make(map[string]time.Time)
	}
	until := time.Now().Add(cooldown)
	a.sideBreakerUntil1183[task] = until
	a.persistSideBreaker1193(task, route, until)
	a.logf("side-call %s: %s; suppressing for %s to stop repeat burn", task, reason, cooldown)
}
