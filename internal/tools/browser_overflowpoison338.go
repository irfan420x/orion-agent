package tools

// r338 lane A: unhandled-overflow poison coverage.
//
// dispatchEventSession (cdp.go): at maxInflightEvents handlers an
// event goes to onOverflow -> overflowVerdict /
// overflowVerdict326b -> sendOnlySession fire-and-forget. When
// that verdict is NOT handled (malformed params, or sendOnly
// fails on a dead conn / 2s write timeout), poison() fired only
// for Fetch.requestPaused, network.beforeRequestSent,
// Fetch.authRequired and Target.attachedToTarget. The overflow
// legs also answer three more blocked-event methods —
// network.authRequired (r329 BiDi blocked auth request),
// Page.javascriptDialogOpening (r325 CDP dialog blocking page
// JS) and browsingContext.userPromptOpened (r326b BiDi dialog) —
// and an unhandled overflow for those dropped the blocked event
// unseen with no poison: quiesceEvents reported clean, teardown
// removed interception (releasing the blocked auth request
// unguarded on a reused BiDi session) and skipped fail-closed
// neutralise, and a dialog stayed blocking with no evidence.
// Same fail-closed class as contfail328b/auth327b/dialog325,
// disjoint seam: the poison allowlist in dispatch, not the
// verdicts themselves.
//
// overflowPoisons338 is that allowlist, now covering every
// blocked-event method the overflow verdicts can answer plus
// the paused-target leg. Handled verdicts and non-blocked
// events are unchanged. No page content, URL or credential is
// read here — method names only (go-security-audit).
// Residuals: a handled verdict is still only proven written,
// not applied in-browser (sendOnly semantics, pre-existing);
// live browser proof UNVERIFIED.
func overflowPoisons338(method string) bool {
	switch method {
	case "Fetch.requestPaused",
		"network.beforeRequestSent",
		"Fetch.authRequired",
		"Target.attachedToTarget",
		"network.authRequired",
		"Page.javascriptDialogOpening",
		"browsingContext.userPromptOpened":
		return true
	}
	return false
}
