package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/model"
)

// --- Provider access + failover ----------------------------------------
// getProvider snapshots the current provider. The lock is never
// held across a provider call.
func (a *Agent) getProvider() model.Provider {
	a.providerMu.RLock()
	defer a.providerMu.RUnlock()
	return a.provider
}

// setProvider swaps the current provider. Callers must hold runMu
// (run() and SetProvider do), so a swap never races a run starting.
func (a *Agent) setProvider(p model.Provider) {
	a.providerMu.Lock()
	defer a.providerMu.Unlock()
	a.provider = p
}

// ProviderName returns the current provider's name ("unknown" when
// unset). It takes only the provider lock, so it is safe to call
// from a progress-event handler mid-turn.
func (a *Agent) ProviderName() string {
	if p := a.getProvider(); p != nil {
		return p.Name()
	}
	return "unknown"
}

// ModelName returns the current provider's configured model name:
// the provider's own declaration when it has one, else the
// config's model. It names the serving model on TurnFinished and
// is the turn-start route check's comparison value.
func (a *Agent) ModelName() string {
	if p := a.getProvider(); p != nil {
		if name, ok := model.ModelName(p); ok && strings.TrimSpace(name) != "" {
			return name
		}
	}
	if a.cfg != nil {
		return a.cfg.Model
	}
	return ""
}

// servingModelOr returns the provider-reported serving model when
// a step reported one (M-F1), else the configured model name.
func servingModelOr(reported, configured string) string {
	if strings.TrimSpace(reported) != "" {
		return reported
	}
	return configured
}

// configuredModelFor names the model provider p is configured
// for: the provider's own declaration when it has one, else its
// config entry's model, else the global model. It attributes a
// step whose provider reported no serving model (P2-3) — a
// fallback leg names ITS configured model, never the previous
// leg's reported one.
func (a *Agent) configuredModelFor(p model.Provider) string {
	if p != nil {
		if name, ok := model.ModelName(p); ok && strings.TrimSpace(name) != "" {
			return name
		}
		if a.cfg != nil {
			want := strings.ToLower(strings.TrimSpace(p.Name()))
			for key, entry := range a.cfg.Providers {
				if strings.ToLower(strings.TrimSpace(key)) == want && strings.TrimSpace(entry.Model) != "" {
					return entry.Model
				}
			}
		}
	}
	if a.cfg != nil {
		return a.cfg.Model
	}
	return ""
}

// SetFallbackChain installs the daemon-wide failover chain (nil
// clears it). It waits for an in-flight turn, so a chain is never
// swapped under a running turn.
func (a *Agent) SetFallbackChain(c *model.FailoverChain) {
	a.runMu.Lock()
	defer a.runMu.Unlock()
	a.fallback = c
}

// SetHomeProvider names the provider restorePrimaryIfNeeded
// returns to after a failover (the chat's override provider, or
// "" for the chain head). It is the explicit-switch companion to
// SetProvider: the App calls it whenever it builds an agent on a
// provider that is NOT the chain head, so a failover in that chat
// restores to the chat's provider instead of the daemon default.
// An empty name clears the home (chain head again).
func (a *Agent) SetHomeProvider(name string) {
	a.runMu.Lock()
	defer a.runMu.Unlock()
	a.homeProvider = strings.ToLower(strings.TrimSpace(name))
}

// SetProvider swaps the agent's provider for the next turn. It waits
// for an in-flight turn: a switch never interrupts a running turn,
// which finishes on the provider it started with. The set is
// explicit, so it clears the fallback flag — the next turn must not
// "restore" away from a provider the operator chose. (This is the
// --once mechanism: the App sets the once provider here, and the
// following turn restores the persistent route explicitly.)
func (a *Agent) SetProvider(p model.Provider) {
	if p == nil {
		return
	}
	a.runMu.Lock()
	defer a.runMu.Unlock()
	a.setProvider(p)
	a.fallbackProvider = false
}

// restorePrimaryIfNeeded moves the agent back to the chain head
// when the current provider came from a failover and the first
// healthy chain entry is available again. It runs at the start of
// every turn, before any provider call, so a recovered primary is
// picked up by the very next turn. It never overrides an explicit
// provider (fallbackProvider false) and never switches to a benched
// provider: when every chain entry is benched the agent keeps its
// current provider and the turn tries it. A build failure keeps the
// current provider too — the turn runs on the fallback rather than
// failing before it starts.
func (a *Agent) restorePrimaryIfNeeded() {
	if a.fallback == nil || !a.fallbackProvider {
		return
	}
	// Home first: a chat's override provider (SetHomeProvider),
	// else the chain head. When the home provider is still
	// benched, stay where we are — FirstAvailable would pick a
	// DIFFERENT provider and call it a restore, which would move
	// an override chat onto the daemon default (or a third
	// provider) instead of its own provider.
	home := strings.ToLower(strings.TrimSpace(a.homeProvider))
	if home == "" {
		if order := a.fallback.Order(); len(order) > 0 {
			home = order[0]
		}
	}
	if home == "" {
		return
	}
	if cur := a.getProvider(); cur != nil && strings.EqualFold(cur.Name(), home) {
		// Already home: clear the flag so later turns do not
		// keep re-checking.
		a.fallbackProvider = false
		return
	}
	if a.fallback.IsCooled(home) {
		return
	}
	next, err := a.fallback.Build(home)
	if err != nil {
		a.logf("fallback restore: cannot build %s (%v); staying on %s", home, err, a.ProviderName())
		return
	}
	a.setProvider(next)
	a.fallbackProvider = false
	a.logf("fallback restore: back on %s for this turn", home)
}

// tryFailover attempts one provider switch after a failed step
// call. attempted is this turn's tried-provider set (lowercase
// names); hops accumulates the turn's switch record. It returns
// the new provider and true when the turn may retry the step on
// it, or (nil, false) when the turn must fail. It benches the
// failed provider, records the hop, and swaps the agent — the
// caller retries the same step with the same request.
//
// No switch happens when the chain is disabled, the run was
// cancelled, the failure class is FailoverNone, the chain is
// exhausted, or the next provider cannot be built: each of those
// fails the turn honestly instead of burning another call.
func (a *Agent) tryFailover(ctx context.Context, failed model.Provider, err error, attempted map[string]bool, hops *[]model.FallbackHop) (model.Provider, bool) {
	if a.fallback == nil || !a.fallback.Enabled() {
		return nil, false
	}
	if ctx.Err() != nil {
		// Cancelled (user /stop, shutdown): the turn is ending,
		// not failing over.
		return nil, false
	}
	class := model.ClassifyProviderError(err)
	if class == model.FailoverNone {
		return nil, false
	}
	failedName := ""
	if failed != nil {
		failedName = strings.ToLower(strings.TrimSpace(failed.Name()))
	}
	a.fallback.MarkFailed(failedName, class)
	// No provider-limit stop (Irfan 2027-01-01): try every
	// alternative — benched-but-untried providers included, and a
	// provider that cannot be built is skipped for the next
	// candidate, never a turn failure while alternatives remain.
	var next string
	var np model.Provider
	for {
		cand, ok := a.fallback.NextAlternative(attempted)
		if !ok {
			return nil, false
		}
		attempted[strings.ToLower(strings.TrimSpace(cand))] = true
		built, berr := a.fallback.Build(cand)
		if berr != nil {
			a.logf("fallback: cannot build %s (%v); trying next alternative", cand, berr)
			continue
		}
		next, np = cand, built
		break
	}
	*hops = append(*hops, model.FallbackHop{
		From:   failedName,
		To:     next,
		Class:  class,
		Reason: fmt.Sprintf("%s: %s", class, truncateRunesForHop(err.Error())),
	})
	a.setProvider(np)
	a.fallbackProvider = true
	a.logf("fallback: %s failed (%s); continuing on %s", failedName, class, next)
	return np, true
}

// truncateRunesForHop caps a hop reason at 300 runes so one
// provider's error body cannot bloat the TurnFinished event.
func truncateRunesForHop(s string) string {
	r := []rune(s)
	if len(r) <= 300 {
		return s
	}
	return string(r[:300]) + "…"
}

// hopSummary renders the turn's hops for an exhausted-chain error
// ("deepseek->openai (billing)").
func hopSummary(hops []model.FallbackHop) string {
	parts := make([]string, 0, len(hops))
	for _, h := range hops {
		parts = append(parts, fmt.Sprintf("%s->%s (%s)", h.From, h.To, h.Class))
	}
	return strings.Join(parts, ", ")
}
