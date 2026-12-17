package tools

// r336 lane B: child-target resume fail-closed on the extract path.
//
// Before: handleAttachedTarget discarded the result of
// Runtime.runIfWaitingForDebugger (`_, _ =`) while its sibling
// Fetch.enable leg failed closed (poison + Target.closeTarget).
// Child targets start paused (Target.setAutoAttach
// waitForDebuggerOnStart=true), so a refused/timed-out resume
// (session died, target crashed between attach and resume) left
// the popup/worker/OOPIF paused forever: no poison, no close, no
// evidence. A main page awaiting it stalled to nav timeout and
// returned partial text with zero cause — the silent-hang class
// of contfail328b/download334, in disjoint code.
//
// Now: resume refusal takes the same fail-closed leg as
// Fetch.enable refusal — poison (teardown must not release
// interception unseen) and close the child target when its id is
// known, unblocking the main page. Innocent path is the identical
// single resume call, no extra RPC. No URL/page content is read
// or reported (go-security-audit).
// Residuals: no user-visible evidence line (needs drivePage drain
// plumbing, cdpevidence335b area); Page.enable on the child stays
// documented best-effort; live Chromium proof UNVERIFIED.

import "context"

type cdpSessionCall336b func(ctx context.Context, sessionID, method string, params map[string]any) error
type cdpCall336b func(ctx context.Context, method string, params map[string]any) error

func resumeChildTarget336b(ctx context.Context, sessionCall cdpSessionCall336b, call cdpCall336b, poison func(), sessionID, targetID string) {
	if err := sessionCall(ctx, sessionID, "Runtime.runIfWaitingForDebugger", map[string]any{}); err != nil {
		poison()
		if targetID != "" {
			_ = call(ctx, "Target.closeTarget", map[string]any{"targetId": targetID})
		}
	}
}
