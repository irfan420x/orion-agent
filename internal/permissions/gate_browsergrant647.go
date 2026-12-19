package permissions

// r647: task-scoped same-origin browser approval grant (Atlas
// benchmark 4df03ca7: login email-code -> account -> cancel ->
// verify Free). ordinaryBrowser561 auto-allows read-only work in
// full access, but every click/type/chained-navigate still
// prompted a fresh card, so a real multi-step task stalled on
// 8-12 approval cards (90s window each) even seconds after the
// owner approved the same origin. Click/type already carry a
// required expect_origin the tool re-checks against the tab
// before acting, so origin is a proven binding.
//
// Now: in full access only, when the owner approves a mutating
// browser call in a chat, further mutating calls on the SAME
// origin in the SAME chat auto-allow for browserGrant647TTL,
// at most browserGrant647Uses times, recorded with source
// "browser-grant647". The first card announces the grant
// (browserSummary). Deny rules (checked before this leg),
// unattended turns, tool-less turns, child policy, cross-origin
// calls, other chats, chatless turns (F-25: no chat, no grant),
// default mode and expired/exhausted grants all behave exactly
// as before. A decline revokes any grant for that origin.
// Residual, named: subsequent type values on the granted origin
// are not card-shown; bounded by origin+chat+TTL+uses+full-only.
// Platform-independent: no OS wiring, same core on any surface.

import (
	"strings"
	"time"

	"github.com/irfan/orion/internal/browserargs"
)

const (
	browserGrant647TTL  = 10 * time.Minute
	browserGrant647Uses = 20
)

type browserGrant647Key struct {
	chatID int64
	origin string
}

type browserGrant647 struct {
	expiresAt time.Time
	usesLeft  int
}

// browserMutatingOrigin647 reports the bound origin of a mutating
// browser call (click/type via expect_origin, chained navigate
// via its URL origin), decided by the same strict parser the
// tool executes with. Read-only, unparseable and about:blank
// calls report false: they never create or ride a grant.
func browserMutatingOrigin647(tool, argsJSON string) (string, bool) {
	if NormalizeToolName(tool) != "browser" {
		return "", false
	}
	a, err := browserargs.Parse([]byte(argsJSON))
	if err != nil {
		return "", false
	}
	var origin string
	switch {
	case a.Action == "click" || a.Action == "type" || a.Action == "chain":
		origin = a.ExpectOrigin
	case a.NavigateChain379b():
		o, oerr := browserargs.OriginOf(strings.TrimSpace(a.URL))
		if oerr != nil {
			return "", false
		}
		origin = o
	default:
		return "", false
	}
	if !strings.HasPrefix(origin, "https://") && !strings.HasPrefix(origin, "http://") {
		return "", false
	}
	return origin, true
}

// browserGrant647Covers consumes one use of a live grant for
// (chatID, origin). Full-access and chat checks are the caller's.
func (g *Gate) browserGrant647Covers(chatID int64, origin string) bool {
	if g == nil || chatID == 0 || origin == "" {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	key := browserGrant647Key{chatID: chatID, origin: origin}
	grant, ok := g.browserGrants647[key]
	if !ok {
		return false
	}
	if time.Now().After(grant.expiresAt) || grant.usesLeft <= 0 {
		delete(g.browserGrants647, key)
		return false
	}
	grant.usesLeft--
	if grant.usesLeft <= 0 {
		delete(g.browserGrants647, key)
	}
	return true
}

// browserGrant647Record installs/refreshes a grant after an
// explicit owner approval. A decline revokes instead.
func (g *Gate) browserGrant647Record(chatID int64, origin string, approved bool) {
	if g == nil || chatID == 0 || origin == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	key := browserGrant647Key{chatID: chatID, origin: origin}
	if !approved {
		delete(g.browserGrants647, key)
		return
	}
	if g.browserGrants647 == nil {
		g.browserGrants647 = map[browserGrant647Key]*browserGrant647{}
	}
	g.browserGrants647[key] = &browserGrant647{
		expiresAt: time.Now().Add(browserGrant647TTL),
		usesLeft:  browserGrant647Uses,
	}
}
