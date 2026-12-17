package tools

import (
	"context"
	"time"
)

// r337 lane B: BiDi teardown removal verdict fail-closed.
//
// Before: bidiConn.close() ran network.removeIntercept and
// session.unsubscribe under ONE shared 2s context and discarded
// both results (`_, _ =`). A refused/timed-out removal left the
// intercept installed; quiesced was recomputed only from the
// poison check, so close() skipped the fail-closed
// neutralise(blockedCtx) leg and disconnected silently — on a
// reused session (ownSession=false, never session.end) the leaked
// intercept persisted in the operator's Firefox with no handler
// and later requests paused unanswered. A hanging removal also
// burned the shared budget, so unsubscribe ran on an
// already-cancelled context and never landed.
//
// Now: each leg gets a fresh budget, order and params are
// byte-identical, unsubscribe is still attempted after a removal
// failure, and the removal verdict is returned so close() can
// feed it into the existing neutralise leg. An unsubscribe
// failure alone reports ok: dialog-only teardown must never
// neutralise the tab. No URL/page content is carried anywhere.

// teardownLegTimeout337b is the per-leg teardown budget (was one
// shared 2s for both legs). A var so tests can shrink the hang leg.
var teardownLegTimeout337b = 2 * time.Second

// teardownIntercept337b removes the intercept (when installed) and
// unsubscribes (when subscribed). It reports false only when an
// installed intercept could not be removed.
func teardownIntercept337b(
	call func(ctx context.Context, method string, params map[string]any) error,
	interceptID string, subscribed bool, events []string,
) bool {
	ok := true
	if interceptID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), teardownLegTimeout337b)
		if err := call(ctx, "network.removeIntercept", map[string]any{"intercept": interceptID}); err != nil {
			ok = false
		}
		cancel()
	}
	if subscribed {
		ctx, cancel := context.WithTimeout(context.Background(), teardownLegTimeout337b)
		_ = call(ctx, "session.unsubscribe", map[string]any{
			"events": events,
		})
		cancel()
	}
	return ok
}
