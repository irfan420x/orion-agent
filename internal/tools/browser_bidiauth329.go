package tools

// r329 lane A: HTTP auth challenge handling for the Firefox BiDi
// session, closing the residual named in browser_auth327b.go.
//
// Before: connectBiDi subscribed only network.beforeRequestSent
// (+ userPromptOpened r319/r326b), addIntercept phases were
// ["beforeRequestSent"] only, and handleBiDiEvent ignored every
// other method. A 401/407 challenge on navigate/click/type got
// browser-default handling — native prompt/hang to the session
// timeout, or the 401 body read as an ordinary page — with zero
// evidence, exactly what r327b closed for Chromium CDP. URL
// credentials are guard-refused, so supplying credentials is
// never correct here.
//
// Now (intercept actions only; read-only snapshot/scroll keep
// their r326b dialog-only leg): network.authRequired is
// subscribed and the authRequired intercept phase is added, a
// blocked challenge is answered network.continueWithAuth
// action=cancel (never credentials), and sanitized evidence
// (scheme + origin-only + capped realm; request path/query/
// userinfo never echoed) drains via the dialogs319 evidence
// seam into the action result. Cancel failure is recorded, not
// hidden. Malformed/no-request-id poisons teardown like an
// unanswerable paused request. Overflow gets a fire-and-forget
// cancel via overflowVerdict. A Firefox without the auth event/
// phase degrades to recorded evidence + the pre-329 legs, never
// a regressed SSRF/dialog leg. Residuals: read-only-action auth
// (no intercept to answer on), renderer crash, download-deny,
// scroll intercept, live Firefox 401 proof UNVERIFIED.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"
)

// bidiAuthEvent329 / phases: single source so subscribe,
// addIntercept and teardown (recorded subscribedEvents) agree.
const bidiAuthEvent329 = "network.authRequired"

var bidiInterceptPhases329 = []string{"beforeRequestSent", "authRequired"}

type bidiAuthCall329 func(ctx context.Context, method string, params map[string]any) error

// bidiAuthOrigin329 renders scheme://host only — path, query and
// userinfo (possible embedded secrets) are never echoed.
func bidiAuthOrigin329(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "unknown origin"
	}
	return sanitizeSessionField(u.Scheme+"://"+u.Host, 200)
}

// handleBiDiAuth329 answers one network.authRequired event and
// returns its evidence line. ok=false means malformed / no
// request id to answer: the caller must poison teardown, since
// a blocked request we cannot answer must not be released
// unseen when interception is removed. A not-blocked challenge
// (auth intercept unavailable fallback) yields evidence only —
// no verdict is claimed (hint!=proof).
func handleBiDiAuth329(ctx context.Context, params json.RawMessage, call bidiAuthCall329) (string, bool) {
	var p struct {
		IsBlocked bool `json:"isBlocked"`
		Request   struct {
			Request string `json:"request"`
			URL     string `json:"url"`
		} `json:"request"`
		Response struct {
			AuthChallenges []struct {
				Scheme string `json:"scheme"`
				Realm  string `json:"realm"`
			} `json:"authChallenges"`
		} `json:"response"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.Request.Request == "" {
		return "", false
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
	if !p.IsBlocked {
		return fmt.Sprintf(" Auth: %s challenge from %s observed but not intercepted (no credentials supplied; login-walled content is not readable this way).",
			scheme, where), true
	}
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := call(callCtx, "network.continueWithAuth", map[string]any{
		"request": p.Request.Request, "action": "cancel",
	})
	if err != nil {
		return fmt.Sprintf(" Auth: %s challenge from %s cancel failed (%s); the challenge may still block the page.",
			scheme, where, sanitizeSessionField(err.Error(), 200)), true
	}
	return fmt.Sprintf(" Auth: %s challenge from %s cancelled (no credentials supplied; login-walled content is not readable this way).",
		scheme, where), true
}
