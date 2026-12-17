package tools

// r344 lane B: read-only-action auth leg for the Firefox BiDi
// session, closing the residual named in browser_bidiauth329.go
// ("read-only-action auth (no intercept to answer on)"), the
// dialog326b decoupling applied to auth.
//
// Before: connectBiDi subscribed network.authRequired only
// inside the intercept leg, so snapshot/scroll never saw a
// 401/407 challenge raised during evaluate (expired session,
// auth-walled subresource): browser-default handling — native
// prompt/hang to the session timeout, or the 401 body read as
// an ordinary page — with zero evidence, exactly what r329
// closed for navigate/click/type. Had the event arrived,
// handleBiDiEvent would have poisoned on malformed params
// (unsubscribe skipped at teardown, subscription leaked on a
// reused session) or cancelled a challenge Orion never blocked
// (possibly another client's intercept); the overflow verdict
// likewise cancelled regardless of leg.
//
// Now: every session action best-effort subscribes the auth
// event (recorded in subscribedEvents before the call so
// teardown unsubscribes exactly what may exist; failure is
// recorded evidence, never a regressed dialog/SSRF leg — a
// Firefox without the event keeps snapshot/scroll working).
// Intercept-leg wire order is unchanged (main subscribe, auth
// subscribe, addIntercept) and the innocent result is
// byte-identical. The read-only leg records sanitized evidence
// only: no poison (nothing of ours is blocked, no verdict is
// owed, the tab is never blanked), no continueWithAuth, never
// credentials. Overflow on the read-only leg claims no verdict.
// Residuals: a challenge already open before connect fires no
// event (all actions, pre-existing); whether Firefox emits
// authRequired without an auth intercept phase is live-proof
// territory — evidence wording claims observation only, never
// a verdict (hint != proof); live Firefox 401 proof UNVERIFIED.

import (
	"context"
	"encoding/json"
	"fmt"
)

// subscribeBiDiAuth344b is the single auth-subscribe leg for
// both intercept and read-only actions, so the two can never
// drift. Best-effort by design (r329): failure degrades to
// recorded evidence, not a failed action.
func subscribeBiDiAuth344b(ctx context.Context, conn *bidiConn, call bidiAuthCall329) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiAuthEvent329)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiAuthEvent329},
	}); err != nil {
		conn.recordDialog319(" Auth: auth-challenge interception unavailable on this browser (subscribe failed); a login wall may block the page without further evidence.")
	}
}

// handleBiDiAuthReadOnly344b renders one network.authRequired
// event observed during a read-only action as sanitized
// evidence (scheme + origin-only + capped realm; request path/
// query/userinfo never echoed). It never answers the challenge:
// Orion installed no intercept for snapshot/scroll, so nothing
// is blocked by us and a cancel could steal another client's
// verdict. Malformed params yield generic evidence, never a
// poison — no verdict is owed on this leg.
func handleBiDiAuthReadOnly344b(params json.RawMessage) string {
	var p struct {
		Request struct {
			URL string `json:"url"`
		} `json:"request"`
		Response struct {
			AuthChallenges []struct {
				Scheme string `json:"scheme"`
				Realm  string `json:"realm"`
			} `json:"authChallenges"`
		} `json:"response"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return " Auth: an auth challenge was observed during this read-only action but its details were unreadable (no credentials supplied; login-walled content is not readable this way)."
	}
	scheme, realm := "unknown", ""
	if len(p.Response.AuthChallenges) > 0 {
		if s := sanitizeSessionField(p.Response.AuthChallenges[0].Scheme, 32); s != "" {
			scheme = s
		}
		realm = sanitizeSessionField(p.Response.AuthChallenges[0].Realm, 100)
	}
	where := bidiAuthOrigin329(p.Request.URL)
	if realm != "" {
		where = fmt.Sprintf("%s realm %q", where, realm)
	}
	return fmt.Sprintf(" Auth: %s challenge from %s observed during this read-only action and not answered by Orion (no intercept is installed for snapshot/scroll; no credentials supplied; login-walled content is not readable this way — navigate explicitly to get the intercepted verdict).",
		scheme, where)
}
