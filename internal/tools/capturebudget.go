// Package tools — the shared computer-use budget (F-A23W2-14 /
// F-M2R-16).
//
// Before this file, ground, screenshot and input each enforced
// their own identical 15/turn + 120/hour limit on their own
// per-instance counters: a turn could spend 15 groundings + 15
// screenshots + 15 input calls (45 computer-use calls), and every
// child agent got a fresh set of counters on top — a parent at
// 30 captures/turn plus 30 more per child, all ClassSafe
// ground/screenshot calls with no approval. The budget is shared across
// all three tools: each scoped owner
// turn spends at most captureMaxPerTurn calls, with one shared
// device-wide captureMaxPerHour quota.
//
// The per-tool 1 s min-interval stays per tool instance (it
// throttles how fast ONE tool is called, not the budget), and the
// per-tool error messages stay per tool ("at most 15 groundings
// per turn", ...); only the turn/hour counting is shared.
//
// Owner agent turns carry a distinct scope in their execution context.
// BeginTurn resets only the compatibility counter for direct callers.
// Production child registries exclude all computer-use tools. A future
// child allowed to capture must be bound to the parent scope explicitly.
//
// Full access (P0-8, round 216): full = main user, so the shared
// budget lifts 10x in full mode (150/turn, 1200/hour — see
// captureLimits). The bound stays finite and fail-closed, the
// P0-5 catastrophic-only pattern: a multi-step desktop task fits
// in one turn (~3 shared calls per step, so 150 ≈ 50 steps),
// while a runaway loop still stops. Default, zero and bogus
// modes keep 15/120 byte-for-byte. Named exceptions that stay in
// BOTH modes: the sensitive-window refusal and the ydotool +
// KWin/Plasma platform dependence (computeruse.go header,
// SECURITY.md access-mode section), the 1 s per-tool
// min-interval, and computer-use off in unattended turns.
package tools

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/irfan/orion/internal/accessmode"
)

// captureMaxPerTurn / captureMaxPerHour are the shared
// computer-use budget in default access mode (plan §4.1's
// 15/turn, 120/hour — the numbers are unchanged, the counting is
// shared instead of once per tool). The per-tool constants
// (groundMaxPerTurn, screenshotMaxPerTurn, inputMaxPerTurn, ...)
// alias these so the limits cannot drift apart between tools.
// captureMaxPerTurnFull / captureMaxPerHourFull are the full-mode
// lift (P0-8): 10x, still a hard bound — 1200/hour is one call
// per 3 s sustained, so only a genuine runaway loop reaches it.
const (
	captureMaxPerTurn     = 15
	captureMaxPerHour     = 120
	captureMaxPerTurnFull = 150
	captureMaxPerHourFull = 1200
)

// captureLimits is the single place access mode becomes budget
// numbers: every charge site (ground, screenshot, input, and
// input's screenshot-diff capture) passes these to Charge and
// interpolates the same numbers into its refusal, so the error
// always states the actual limit for the mode. Only an explicit
// full mode lifts; zero/default/bogus fail closed to 15/120.
func captureLimits(mode accessmode.Mode) (maxPerTurn, maxPerHour int) {
	if mode.Full() {
		return captureMaxPerTurnFull, captureMaxPerHourFull
	}
	return captureMaxPerTurn, captureMaxPerHour
}

// errCaptureBudgetTurn / errCaptureBudgetHour are the Charge
// refusals. They are internal signals: each tool wraps them in
// its own rate-limit message, so the model hears "at most 15
// groundings per turn" from ground and "at most 15 captures per
// turn" from screenshot, as before.
var (
	errCaptureBudgetTurn = errors.New("capture budget: per-turn limit reached")
	errCaptureBudgetHour = errors.New("capture budget: per-hour limit reached")
)

// CaptureBudget is the shared per-turn + per-hour counter for
// computer-use calls. The zero value is usable, but tools always
// get one from NewCaptureBudget or ToolDeps; use NewCaptureBudget
// so the intent is explicit.
type CaptureBudget struct {
	mu        sync.Mutex
	turnCalls int // legacy unscoped callers only
	epoch     uint64
	hourCalls []*captureCharge
}

type captureTurnKey struct{}
type captureTurnScope struct {
	mu     sync.Mutex
	counts map[*CaptureBudget]int
}
type captureCharge struct {
	at       time.Time
	scope    *captureTurnScope
	epoch    uint64
	refunded bool
}

// WithCaptureTurn gives each production owner turn a distinct scope. The
// shared hourly quota remains device-wide. Direct tool callers without
// a scope retain the older BeginTurn contract. Child registries do not
// expose computer-use tools; a future allowed child must inherit the
// parent's scope, rather than manufacture another quota.
func WithCaptureTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, captureTurnKey{}, &captureTurnScope{counts: make(map[*CaptureBudget]int)})
}

func NewCaptureBudget() *CaptureBudget { return &CaptureBudget{} }

// ChargeFor returns an idempotent refund receipt for this exact charge.
// It is valid only when the caller knows that no effect occurred.
func (b *CaptureBudget) ChargeFor(ctx context.Context, now time.Time, maxPerTurn, maxPerHour int) (func(), error) {
	scope, _ := ctx.Value(captureTurnKey{}).(*captureTurnScope)
	b.mu.Lock()
	defer b.mu.Unlock()
	count := b.turnCalls
	if scope != nil {
		scope.mu.Lock()
		defer scope.mu.Unlock()
		count = scope.counts[b]
	}
	if count >= maxPerTurn {
		return nil, errCaptureBudgetTurn
	}
	cutoff := now.Add(-time.Hour)
	kept := b.hourCalls[:0]
	for _, entry := range b.hourCalls {
		if entry.at.After(cutoff) {
			kept = append(kept, entry)
		}
	}
	clear(b.hourCalls[len(kept):])
	b.hourCalls = kept
	if len(b.hourCalls) >= maxPerHour {
		return nil, errCaptureBudgetHour
	}
	if scope != nil {
		scope.counts[b]++
	} else {
		b.turnCalls++
	}
	entry := &captureCharge{at: now, scope: scope, epoch: b.epoch}
	b.hourCalls = append(b.hourCalls, entry)
	return func() { b.mu.Lock(); defer b.mu.Unlock(); b.refundLocked(entry) }, nil
}

// Charge is the unscoped compatibility path for direct tool callers.
func (b *CaptureBudget) Charge(now time.Time, maxPerTurn, maxPerHour int) error {
	_, err := b.ChargeFor(context.Background(), now, maxPerTurn, maxPerHour)
	return err
}

func (b *CaptureBudget) refundLocked(entry *captureCharge) {
	if entry.refunded {
		return
	}
	entry.refunded = true
	if entry.scope != nil {
		entry.scope.mu.Lock()
		if entry.scope.counts[b] > 0 {
			entry.scope.counts[b]--
		}
		entry.scope.mu.Unlock()
	} else if entry.epoch == b.epoch && b.turnCalls > 0 {
		b.turnCalls--
	}
	for i, e := range b.hourCalls {
		if e == entry {
			copy(b.hourCalls[i:], b.hourCalls[i+1:])
			b.hourCalls[len(b.hourCalls)-1] = nil
			b.hourCalls = b.hourCalls[:len(b.hourCalls)-1]
			break
		}
	}
}

// Refund only exists for older unscoped callers. It cannot refund a
// scoped operation or a prior turn's charge.
func (b *CaptureBudget) Refund() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := len(b.hourCalls) - 1; i >= 0; i-- {
		e := b.hourCalls[i]
		if e.scope == nil && e.epoch == b.epoch {
			b.refundLocked(e)
			return
		}
	}
}

// BeginTurn resets the compatibility counter, never other live scopes.
func (b *CaptureBudget) BeginTurn() { b.mu.Lock(); defer b.mu.Unlock(); b.turnCalls = 0; b.epoch++ }

func (b *CaptureBudget) TurnCalls() int { b.mu.Lock(); defer b.mu.Unlock(); return b.turnCalls }
func (b *CaptureBudget) HourCalls() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.hourCalls) }
