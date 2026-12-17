package tools

// r327 lane B: HTTP auth challenge handling for the Chromium CDP
// extract path.
//
// Before: drivePage's Fetch.enable sent only patterns (no
// handleAuthRequests) and its event switch had no
// Fetch.authRequired case; child targets were the same. A 401/407
// challenge (main frame or subresource) had no cancel leg and no
// evidence: browser-default handling decided, extraction could
// return the 401 body as an ordinary page or burn the nav
// timeout, and the model could not tell a login wall from
// content. JS-dialog handling (r319/r325/r326b) does not cover
// HTTP auth. URL credentials are already refused by the guard,
// so supplying credentials is never correct here.
//
// Now: Fetch.enable sets handleAuthRequests on main and child
// targets, Fetch.authRequired is answered on its own session
// with CancelAuth (never username/password), and sanitized
// evidence (scheme + origin + capped realm; request URL never
// decoded, so embedded secrets cannot leak) is appended to the
// shaped result. Cancel failure is recorded, not hidden. An
// auth event arriving while handler capacity is exhausted gets
// a fire-and-forget CancelAuth via overflowVerdict; a malformed
// event (no requestId to answer) poisons teardown like an
// unanswerable paused request. Residuals: Firefox BiDi session
// auth (network.authRequired) is the same class on a separate
// leg; live Chromium proof is named in the r327b status note.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

type cdpAuthCall327b func(ctx context.Context, sessionID, method string, params map[string]any) error

// handleCDPAuth327b cancels one Fetch.authRequired challenge and
// returns its evidence line. ok=false means the event carried no
// requestId to answer (malformed): the caller must poison
// teardown, since a paused request we cannot answer must not be
// released unseen when interception is removed.
func handleCDPAuth327b(ctx context.Context, sessionID string, params json.RawMessage, call cdpAuthCall327b) (string, bool) {
	var p struct {
		RequestID     string `json:"requestId"`
		AuthChallenge struct {
			Origin string `json:"origin"`
			Scheme string `json:"scheme"`
			Realm  string `json:"realm"`
		} `json:"authChallenge"`
		// request deliberately not decoded: its URL may carry
		// embedded credentials and is never echoed.
	}
	if err := json.Unmarshal(params, &p); err != nil || p.RequestID == "" {
		return "", false
	}
	scheme := sanitizeSessionField(p.AuthChallenge.Scheme, 32)
	if scheme == "" {
		scheme = "unknown"
	}
	origin := sanitizeSessionField(stripURLSecrets(p.AuthChallenge.Origin), 200)
	realm := sanitizeSessionField(p.AuthChallenge.Realm, 100)
	where := origin
	if realm != "" {
		where = fmt.Sprintf("%s realm %q", origin, realm)
	}
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := call(callCtx, sessionID, "Fetch.continueWithAuth", map[string]any{
		"requestId": p.RequestID,
		"authChallengeResponse": map[string]any{
			"response": "CancelAuth",
		},
	})
	if err != nil {
		return fmt.Sprintf(" Auth: %s challenge from %s cancel failed (%s); the challenge may still block the page.",
			scheme, where, sanitizeSessionField(err.Error(), 200)), true
	}
	return fmt.Sprintf(" Auth: %s challenge from %s cancelled (no credentials supplied; login-walled content is not readable this way).",
		scheme, where), true
}

// cdpAuthRecorder327b caps retained evidence lines (same shape
// as r325): an auth-spamming page must not grow the result
// unboundedly; overflow is counted, not silent.
type cdpAuthRecorder327b struct {
	mu    sync.Mutex
	lines []string
}

func (r *cdpAuthRecorder327b) record(evidence string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) >= 5 {
		r.lines[4] = " Auth: further auth challenges cancelled (evidence capped)."
		return
	}
	r.lines = append(r.lines, evidence)
}

func (r *cdpAuthRecorder327b) drain() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := strings.Join(r.lines, "")
	r.lines = nil
	return out
}
