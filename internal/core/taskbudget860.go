package core

// Round 860 budget leg (re-audit 2026-12-22 finding 9): every
// provider leg of a task — main loop, selector, vision,
// extraction, compaction, compress, review, retry, child — is
// counted ONCE under one task ID, reserved before the leg runs
// and reconciled after, with missing usage recorded as UNKNOWN
// instead of vanishing as zero. Pure core (no OS, no I/O):
// Windows-ready by construction, keyed on a task-ID string so
// the taskid859 identity leg can supply the key when Atlas
// unions the two slices hunk-level.
//
// Rules:
//   - Reserve is deduped by (taskID, legID): reserving the same
//     leg twice returns the existing reservation, never a second
//     charge. Reconcile is idempotent, first wins: a leg is
//     counted exactly once however many times it is reported.
//   - Outstanding reservations count in the charged total at
//     their estimate, so in-flight spend is visible to budget
//     checks before it reconciles.
//   - Reconcile with nil usage, or zero usage carrying no
//     source, is UNKNOWN: the estimate stays charged and the
//     snapshot reports Known=false. Missing usage is never a
//     free call.
//   - Cache-hit tokens are reported separately and never
//     discounted from the charged total: a cache hit does not
//     raise the effective limit.
//   - All sums saturate; negative components are sanitised the
//     same way side usage already is (sanitiseSideUsage).
//   - The task map is bounded: past maxBudgetTasks860 the
//     oldest task is evicted (its legs are long finished; the
//     turn fold in finishTurn remains the durable record).

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/irfan/orion/internal/model"
)

// BudgetLeg names one provider-spend leg of a task.
type BudgetLeg string

const (
	BudgetLegMain       BudgetLeg = "main"
	BudgetLegSelector   BudgetLeg = "selector"
	BudgetLegVision     BudgetLeg = "vision"
	BudgetLegExtraction BudgetLeg = "extraction"
	BudgetLegCompaction BudgetLeg = "compaction"
	BudgetLegCompress   BudgetLeg = "compress"
	BudgetLegReview     BudgetLeg = "review"
	BudgetLegRetry      BudgetLeg = "retry"
	BudgetLegChild      BudgetLeg = "child"
	BudgetLegSide       BudgetLeg = "side"
)

// budgetLegForSideTask860 maps a side-call task name to its leg.
func budgetLegForSideTask860(task string) BudgetLeg {
	switch strings.ToLower(strings.TrimSpace(task)) {
	case SideTaskSelector:
		return BudgetLegSelector
	case SideTaskExtraction:
		return BudgetLegExtraction
	case SideTaskCompaction:
		return BudgetLegCompaction
	case SideTaskCompress:
		return BudgetLegCompress
	case SideTaskReview:
		return BudgetLegReview
	default:
		return BudgetLegSide
	}
}

const maxBudgetTasks860 = 64

// BudgetReservation is one reserved leg. The zero value is not
// a reservation; Reconcile on it is a no-op returning false.
type BudgetReservation struct {
	TaskID   string
	Leg      BudgetLeg
	LegID    string
	Estimate int
}

type budgetLegState860 struct {
	leg        BudgetLeg
	estimate   int
	charged    int
	cacheHit   int
	reconciled bool
	unknown    bool
}

type budgetTaskState860 struct {
	legs map[string]*budgetLegState860
}

// TaskBudgetSnapshot is one task's accounting at a moment:
// Charged is reconciled actuals plus outstanding estimates plus
// unknown estimates — the number a limit check must use.
type TaskBudgetSnapshot struct {
	TaskID      string
	Charged     int
	CacheHit    int
	Unknown     int
	Outstanding int
	ByLeg       map[BudgetLeg]int
	Known       bool
}

// TaskBudgetLedger is the per-task budget book. Safe for
// concurrent use: side legs report from background goroutines.
type TaskBudgetLedger struct {
	mu    sync.Mutex
	tasks map[string]*budgetTaskState860
	order []string
}

func NewTaskBudgetLedger() *TaskBudgetLedger {
	return &TaskBudgetLedger{tasks: map[string]*budgetTaskState860{}}
}

func (l *TaskBudgetLedger) taskLocked(taskID string) *budgetTaskState860 {
	if t, ok := l.tasks[taskID]; ok {
		return t
	}
	for len(l.order) >= maxBudgetTasks860 {
		delete(l.tasks, l.order[0])
		l.order = l.order[1:]
	}
	t := &budgetTaskState860{legs: map[string]*budgetLegState860{}}
	l.tasks[taskID] = t
	l.order = append(l.order, taskID)
	return t
}

// Reserve books estimate tokens for one leg before it runs.
// The same (taskID, legID) reserved again returns the existing
// reservation unchanged — a leg is never reserved twice.
func (l *TaskBudgetLedger) Reserve(taskID string, leg BudgetLeg, legID string, estimate int) BudgetReservation {
	if l == nil || taskID == "" || legID == "" {
		return BudgetReservation{}
	}
	if estimate < 0 {
		estimate = 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.taskLocked(taskID)
	if st, ok := t.legs[legID]; ok {
		return BudgetReservation{TaskID: taskID, Leg: st.leg, LegID: legID, Estimate: st.estimate}
	}
	t.legs[legID] = &budgetLegState860{leg: leg, estimate: estimate, charged: estimate}
	return BudgetReservation{TaskID: taskID, Leg: leg, LegID: legID, Estimate: estimate}
}

// Reconcile settles a reservation with the leg's actual usage.
// First reconcile wins; later ones return false and change
// nothing (counted once). Nil usage, or zero usage with no
// source, settles UNKNOWN: the estimate stays charged.
func (l *TaskBudgetLedger) Reconcile(r BudgetReservation, u *model.Usage) bool {
	if l == nil || r.TaskID == "" || r.LegID == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.tasks[r.TaskID]
	if !ok {
		return false
	}
	st, ok := t.legs[r.LegID]
	if !ok || st.reconciled {
		return false
	}
	st.reconciled = true
	if u == nil {
		st.unknown = true
		return true
	}
	su := sanitiseSideUsage(*u)
	if su.TotalTokens <= 0 && su.Source == "" {
		st.unknown = true
		return true
	}
	st.charged = su.TotalTokens
	if su.PromptCacheHitTokens > 0 {
		st.cacheHit = su.PromptCacheHitTokens
	}
	return true
}

// Record books a leg that has already run (reserve estimate 0 +
// reconcile) in one call, deduped by legID like Reserve.
func (l *TaskBudgetLedger) Record(taskID string, leg BudgetLeg, legID string, u model.Usage) bool {
	r := l.Reserve(taskID, leg, legID, 0)
	if r.LegID == "" {
		return false
	}
	return l.Reconcile(r, &u)
}

// Snapshot returns the task's current accounting. An unknown
// task snapshots as zero and Known.
func (l *TaskBudgetLedger) Snapshot(taskID string) TaskBudgetSnapshot {
	snap := TaskBudgetSnapshot{TaskID: taskID, ByLeg: map[BudgetLeg]int{}, Known: true}
	if l == nil {
		return snap
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.tasks[taskID]
	if !ok {
		return snap
	}
	for _, st := range t.legs {
		snap.Charged = saturatingAdd(snap.Charged, st.charged)
		snap.CacheHit = saturatingAdd(snap.CacheHit, st.cacheHit)
		snap.ByLeg[st.leg] = saturatingAdd(snap.ByLeg[st.leg], st.charged)
		if st.unknown {
			snap.Unknown++
			snap.Known = false
		}
		if !st.reconciled {
			snap.Outstanding++
		}
	}
	return snap
}

// OutstandingEstimate is the reserved-but-unreconciled estimate
// total for a task: spend already committed but not yet in any
// accumulator, for limit checks.
func (l *TaskBudgetLedger) OutstandingEstimate(taskID string) int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.tasks[taskID]
	if !ok {
		return 0
	}
	total := 0
	for _, st := range t.legs {
		if !st.reconciled {
			total = saturatingAdd(total, st.estimate)
		}
	}
	return total
}

// --- Agent wiring -------------------------------------------------

// budgetLedger returns the agent's ledger, creating it on first
// use (zero-value agents in tests stay safe).
func (a *Agent) budgetLedger() *TaskBudgetLedger {
	a.budgetMu860.Lock()
	defer a.budgetMu860.Unlock()
	if a.budgetLedger860 == nil {
		a.budgetLedger860 = NewTaskBudgetLedger()
	}
	return a.budgetLedger860
}

// beginBudgetTask860 starts the budget task for a new turn and
// returns its ID: the taskid859 TaskIdentity key
// (surface/chat/update) when ctx carries a valid identity, so
// budget books under the same task as journal/permission/
// verify; otherwise a per-agent turn sequence (CLI/cron/child
// entrypoints mint no identity and must not invent one).
func (a *Agent) beginBudgetTask860(ctx context.Context) string {
	if id, ok := TaskIdentityFromContext(ctx); ok {
		key := fmt.Sprintf("%s/%d/%d", id.Surface, id.ChatID, id.UpdateID)
		a.budgetMu860.Lock()
		a.budgetTask860 = key
		a.budgetMu860.Unlock()
		return key
	}
	a.budgetMu860.Lock()
	a.budgetSeq860++
	id := fmt.Sprintf("turn-%d", a.budgetSeq860)
	a.budgetTask860 = id
	a.budgetMu860.Unlock()
	return id
}

// currentBudgetTask is the task legs are currently booked
// under. Before the first turn it begins one lazily so early
// side spend (pre-turn compaction/recall) is still keyed.
func (a *Agent) currentBudgetTask() string {
	a.budgetMu860.Lock()
	id := a.budgetTask860
	a.budgetMu860.Unlock()
	if id == "" {
		return a.beginBudgetTask860(context.Background())
	}
	return id
}

func (a *Agent) nextBudgetLegID860(prefix string) string {
	a.budgetMu860.Lock()
	a.budgetLegSeq860++
	n := a.budgetLegSeq860
	a.budgetMu860.Unlock()
	return fmt.Sprintf("%s-%d", prefix, n)
}

// recordMainUsage860 books one main-loop step's usage.
func (a *Agent) recordMainUsage860(step int, u model.Usage) {
	a.budgetLedger().Record(a.currentBudgetTask(), BudgetLegMain,
		fmt.Sprintf("main-step-%d", step), u)
}

// recordToolUsage860 books tool-incurred spend (aux vision):
// ledger leg vision, plus the existing side fold so the turn
// total carries it exactly as before.
func (a *Agent) recordToolUsage860(u model.Usage) {
	a.budgetLedger().Record(a.currentBudgetTask(), BudgetLegVision,
		a.nextBudgetLegID860("vision"), u)
	a.addSideChannelUsage860(u)
}

// addSideChannelUsage860 is the side fold without ledger
// recording, for callers that already booked their leg
// (runSideCall reconcile, vision record).
func (a *Agent) addSideChannelUsage860(u model.Usage) {
	u = sanitiseSideUsage(u)
	if u.TotalTokens <= 0 {
		return
	}
	a.sideMu.Lock()
	defer a.sideMu.Unlock()
	addUsageSaturating(&a.sideUsage, u)
}
