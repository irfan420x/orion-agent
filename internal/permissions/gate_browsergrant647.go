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
// origin in the SAME task auto-allow for browserGrant647TTL,
// at most browserGrant647Uses times, recorded with source
// "browser-grant647". The first card announces the grant
// (browserSummary). Deny rules (checked before this leg),
// unattended turns, tool-less turns, child policy, cross-origin
// calls, other chats, chatless turns (F-25: no chat, no grant),
// default mode and expired/exhausted grants all behave exactly
// as before. A decline revokes any grant for that origin.
//
// perm861: the grant is bound to the task identity
// (surface+chat+update), not chat alone. Before, the key was
// {chatID, origin}, so an approval in one task auto-allowed
// click/type in a DIFFERENT task/turn in the same chat for 10
// minutes — cross-task grant reuse. A turn with no identity
// (CLI, cron, child) or an identity whose chat differs from
// the approval chat neither creates nor rides a grant: it
// prompts exactly as before the grant existed. A steered
// leftover carries a rebound update id, so it is a new task
// and gets a fresh card.
// Residual, named: subsequent type values on the granted origin
// are not card-shown; bounded by
// origin+task+TTL+uses+full-only. Standing always-allow rules
// remain per-chat user decisions, not task grants.
// Platform-independent: no OS wiring, same core on any surface.

import (
	"strings"
	"time"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/taskid"
)

const (
	browserGrant647TTL  = 10 * time.Minute
	browserGrant647Uses = 20
)

type browserGrant647Key struct {
	surface  string
	chatID   int64
	updateID int64
	origin   string
}

// browserGrant647KeyFor binds a grant to one task identity and
// origin. ok is false when the turn carries no valid identity
// or the identity's chat is not the approval chat — a grant
// must never be created or ridden on a partial/mismatched key.
func browserGrant647KeyFor(chatID int64, id taskid.Identity, origin string) (browserGrant647Key, bool) {
	if chatID == 0 || origin == "" || !id.Valid() || id.ChatID != chatID {
		return browserGrant647Key{}, false
	}
	return browserGrant647Key{
		surface:  id.Surface,
		chatID:   id.ChatID,
		updateID: id.UpdateID,
		origin:   origin,
	}, true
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
// this task on this origin. Full-access and unattended checks
// are the caller's.
func (g *Gate) browserGrant647Covers(chatID int64, id taskid.Identity, origin string) bool {
	key, ok := browserGrant647KeyFor(chatID, id, origin)
	if g == nil || !ok {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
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
func (g *Gate) browserGrant647Record(chatID int64, id taskid.Identity, origin string, approved bool) {
	key, ok := browserGrant647KeyFor(chatID, id, origin)
	if g == nil || !ok {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !approved {
		delete(g.browserGrants647, key)
		return
	}
	if g.browserGrants647 == nil {
		g.browserGrants647 = map[browserGrant647Key]*browserGrant647{}
	}
	// Each task has a unique update ID; old keys will never be looked up
	// again. Prune expired entries on insertion so an always-on daemon
	// does not retain every approval it has ever issued.
	now := time.Now()
	for k, grant := range g.browserGrants647 {
		if !now.Before(grant.expiresAt) || grant.usesLeft <= 0 {
			delete(g.browserGrants647, k)
		}
	}
	g.browserGrants647[key] = &browserGrant647{
		expiresAt: now.Add(browserGrant647TTL),
		usesLeft:  browserGrant647Uses,
	}
}
