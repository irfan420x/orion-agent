package tools

// r546 lane A leg 2 (Atlas 2026-12-18 21:46 order): intercept
// verdict-delivery failure blanked the owner's live tab.
// Root cause: handleBiDiEvent recorded EVERY blocked request's
// context in blockedCtx — including guard-approved public
// requests — and any poison (continue verdict + fallback fail
// both undelivered, r328b) made teardown neutralise(blockedCtx),
// navigating the owner's tab to about:blank even though the only
// unproven verdict was for an approved PUBLIC request whose late
// release is harmless. r387 narrowed failedCtx to hostile-only;
// blockedCtx stayed over-broad — same class, second leg.
//
// Fix: unprovenCtx records exactly the contexts whose verdict is
// unproven for a request NOT proven public (guard refusal, flood,
// closing fail-fast, unparseable/no-id). Teardown neutralise
// targets that set; an empty set blanks the chosen tab
// fail-closed (unknown-context poison, r387 preserved) UNLESS
// every poison on the client is accounted for by approved-public
// verdict failures (poison-count equality in close), in which
// case nothing is blanked. Any other poison source (auth,
// overflow, unknown) breaks the equality and fail-closed stands.

// neutraliseTargets546 is the exact teardown blank set.
func neutraliseTargets546(chosen string, unproven map[string]bool, publicOnlyPoison bool) []string {
	if len(unproven) > 0 {
		ids := make([]string, 0, len(unproven))
		for id := range unproven {
			if id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) > 0 {
			return ids
		}
		// Only unknown-context marks: fail closed on chosen.
		return []string{chosen}
	}
	if publicOnlyPoison {
		return nil
	}
	return []string{chosen}
}

// neutraliseTargets851 is the exact teardown blank set
// (r851, re-audit P0 browser session): union of unproven
// non-public contexts and — only when removeIntercept failed,
// so the leaked intercept still holds their blocked requests —
// every blocked context. Previously close() never read
// blockedCtx, so a removal hang blanked the owner's chosen tab
// and left the actually-blocked (e.g. child popup) tab held.
// Unknown-context mark adds chosen fail-closed; empty set
// blanks chosen unless every poison is approved-public and
// removal succeeded (r546 preserved: blocked public contexts
// alone never blank).
func neutraliseTargets851(chosen string, unproven, blocked map[string]bool, publicOnlyPoison, removalFailed bool) []string {
	ids := map[string]bool{}
	unknown := false
	for id := range unproven {
		if id == "" {
			unknown = true
		} else {
			ids[id] = true
		}
	}
	if removalFailed {
		for id := range blocked {
			if id != "" {
				ids[id] = true
			}
		}
	}
	if unknown {
		ids[chosen] = true
	}
	if len(ids) == 0 {
		if publicOnlyPoison && !removalFailed {
			return nil
		}
		return []string{chosen}
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	return out
}

// markUnproven546 records a context whose non-public/unknown
// verdict is unproven. Empty context records the unknown mark.
func (c *bidiConn) markUnproven546(contextID string) {
	c.mu.Lock()
	if c.unprovenCtx546 == nil {
		c.unprovenCtx546 = map[string]bool{}
	}
	c.unprovenCtx546[contextID] = true
	c.mu.Unlock()
}

// markPublicPoison546 accounts one client poison to an
// approved-public verdict double-failure.
func (c *bidiConn) markPublicPoison546() {
	c.mu.Lock()
	c.publicPoisons546++
	c.mu.Unlock()
}

// publicOnlyPoison546 reports whether every poison on the client
// is accounted for by approved-public verdict failures.
func (c *bidiConn) publicOnlyPoison546() bool {
	c.mu.Lock()
	n := c.publicPoisons546
	c.mu.Unlock()
	return n > 0 && c.client.poisonCount546() == n
}
