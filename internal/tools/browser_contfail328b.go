package tools

// r328 lane B: continue-verdict delivery failure (authcancel327b
// residual). Both intercept legs ignored a failed continue
// verdict for a guard-approved public request (`_, _ =`): the
// request stayed paused/blocked with zero evidence — CDP extract
// stalled to the nav timeout claiming only "load timed out", and
// BiDi teardown removed the intercept, releasing the still-blocked
// request AFTER the action ended, unobserved (late form POST /
// subresource with the operator's cookies). The fail verdict
// already poisoned on delivery error; the continue verdict now
// gets the same seriousness: fall back to failing the request
// closed in-browser, poison teardown if that also fails, and
// record capped evidence drained where dialog evidence drains.
// Evidence is generic — no request URL, no raw browser error —
// and claims only what the verdict replies prove.

import (
	"strings"
	"sync"
)

// contFailRecorder328b caps retained evidence lines (same shape
// as the r319/r325 dialog recorders): a page whose every
// subresource continue fails must not grow the result unboundedly.
type contFailRecorder328b struct {
	mu    sync.Mutex
	lines []string
}

func (r *contFailRecorder328b) record(evidence string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) >= 5 {
		r.lines[4] = " Intercept: further continue-verdict failures (evidence capped)."
		return
	}
	r.lines = append(r.lines, evidence)
}

func (r *contFailRecorder328b) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := strings.Join(r.lines, "")
	r.lines = nil
	return out
}

// recordContinueFailed328b records one continue-verdict delivery
// failure on the per-action guard (shared seam of both legs).
// fallbackOK reports whether the fallback fail verdict landed:
// true = request terminated in-browser; false = caller poisons
// teardown so intercept removal cannot release it late.
func (g *browserGuard) recordContinueFailed328b(fallbackOK bool) {
	if fallbackOK {
		g.contFail328b.record(" Intercept: a public request could not be continued (verdict delivery failed) and was failed closed instead; the page may be missing that resource.")
		return
	}
	// r546: the request was guard-approved public, so teardown
	// does not blank the tab for this failure alone
	// (browser_shot546.go); the request may still be released
	// late when interception ends, which is harmless for an
	// approved public request and is stated honestly here.
	g.contFail328b.record(" Intercept: a public request could not be continued and the fallback fail also failed (verdict delivery failed); the approved public request may be released late at teardown, and the tab was not blanked for this failure.")
}

func (g *browserGuard) drainContinueFailed328b() string {
	return g.contFail328b.drain()
}
