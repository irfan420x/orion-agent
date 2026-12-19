package tools

// r345 lane B: scroll joins the request-intercept actions,
// closing the "scroll intercept" residual named in
// browser_bidiauth329.go (deferred in authcancel327b to avoid a
// union clash with snapdialog326b, long since on main).
//
// Before: intercept was navigate/click/type only; scroll was
// classed read-only with snapshot. But scroll causes requests —
// lazy-load/infinite-scroll subresources, scroll-handler
// fetch/navigation (landing301 already re-reads where a scroll
// landed, after the fact), auth-walled subresources, download
// triggers. During the scroll evaluate + settle window those ran
// in the operator's logged-in Firefox with no network intercept:
// a scroll-triggered loopback/private request was fetched with
// cookies unguarded, a 401 got browser-default handling with no
// evidence and no intercept to cancel on, and a private
// navigation was only detected post-hoc, already fetched.
//
// Now: browserInterceptAction345b is the single action->intercept
// table; scroll intercepts like click/type, snapshot stays
// dialog-only read-only (its auth evidence is roauth344b's leg).
// Everything downstream already keys off the intercept bool
// (subscribe list, auth leg, addIntercept, teardown
// barrier/remove/neutralise), so no new wire code. Stated
// plainly: a scroll-triggered hostile private request can now
// blank the tab at teardown — the same fail-closed sacrifice
// click/type accept; the r326b never-blank invariant covers
// snapshot only from here. Innocent public scroll result text is
// unchanged. Residuals: snapshot-window page timers still run
// unintercepted (passive, roauth evidence leg); live Firefox
// proof UNVERIFIED.

func browserInterceptAction345b(action string) bool {
	switch action {
	case "navigate", "click", "type", "scroll", "chain":
		return true
	}
	return false
}
