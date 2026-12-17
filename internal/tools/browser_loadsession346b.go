package tools

// r346 lane B: main-session-only load signalling for the CDP
// extract path.
//
// Before: drivePage signalled loadCh on any Page.loadEventFired,
// ignoring sessionID. Since r325 handleAttachedTarget enables Page
// on child page/iframe targets, so a popup (window.open /
// target=_blank) or OOPIF child finishing before the main page
// fired loadEventFired on its child session and drivePage treated
// it as the main load — extraction ran against a possibly
// pre-load/partial main DOM while the result reported a completed
// load (loadTimedOut=false). Silent wrong-content success.
//
// Now: only the main session (empty sessionID, the page target
// drivePage connected to) signals load, first-wins and
// non-blocking — byte-identical for the innocent main-load path.
// Child-session load events are ignored, mirroring crash329b's
// main-session-only Inspector.targetCrashed guard. No URL, content
// or credential is read here — session id only
// (go-security-audit). Residuals: a main-session load in a
// same-tab redirect chain still first-wins (pre-existing); live
// Chromium popup-race proof UNVERIFIED (no browser in VM).
func signalMainLoad346b(loadCh chan struct{}, sessionID string) bool {
	if sessionID != "" {
		return false
	}
	select {
	case loadCh <- struct{}{}:
		return true
	default:
		return false
	}
}
