package core

// Round 860 budget leg (re-audit 2026-12-22 finding 9): main +
// side (selector/vision/extraction/compaction/retry/child) usage
// counted ONCE under one task ID, reserve before the leg,
// reconcile after, unknown when usage is missing. Root causes on
// main 7eeb85b3: accumulators are agent-global with no task key
// (late extraction folds into the NEXT turn, late child dropped
// at reset), checkTurnUsageLimit folds side but NOT the child
// leg, missing side usage is dropped as zero, and nothing
// reserves before a leg so in-flight spend is invisible to the
// limit check.

import (
	"context"
	"errors"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// One task, every leg, counted once: duplicate reserve and
// duplicate reconcile of the same leg ID must not double-count,
// per-leg totals sum to the charged total, and a second task ID
// is fully isolated.
func TestTaskBudgetLedgerCountsEachLegOnce860(t *testing.T) {
	l := NewTaskBudgetLedger()
	r := l.Reserve("task-1", BudgetLegSelector, "sel-1", 800)
	r2 := l.Reserve("task-1", BudgetLegSelector, "sel-1", 800)
	if r != r2 {
		t.Fatalf("duplicate reserve = %+v, want existing %+v", r2, r)
	}
	sel := model.Usage{PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000}
	if !l.Reconcile(r, &sel) {
		t.Fatal("first reconcile rejected")
	}
	if l.Reconcile(r, &sel) {
		t.Fatal("second reconcile accepted: leg would double-count")
	}
	l.Record("task-1", BudgetLegMain, "main-1", model.Usage{TotalTokens: 6000})
	l.Record("task-1", BudgetLegMain, "main-1", model.Usage{TotalTokens: 6000})
	l.Record("task-1", BudgetLegVision, "vis-1", model.Usage{TotalTokens: 500})
	l.Record("task-1", BudgetLegChild, "child-1", model.Usage{TotalTokens: 2000})
	l.Record("task-2", BudgetLegMain, "main-1", model.Usage{TotalTokens: 777})

	snap := l.Snapshot("task-1")
	if snap.Charged != 9500 {
		t.Errorf("Charged = %d, want 9500 (6000 main + 1000 selector + 500 vision + 2000 child, each once)", snap.Charged)
	}
	sum := 0
	for _, v := range snap.ByLeg {
		sum += v
	}
	if sum != snap.Charged {
		t.Errorf("per-leg sum %d != Charged %d", sum, snap.Charged)
	}
	if !snap.Known || snap.Unknown != 0 || snap.Outstanding != 0 {
		t.Errorf("snapshot Known/Unknown/Outstanding = %v/%d/%d, want true/0/0", snap.Known, snap.Unknown, snap.Outstanding)
	}
	if got := l.Snapshot("task-2").Charged; got != 777 {
		t.Errorf("task-2 Charged = %d, want 777 (task isolation)", got)
	}
}

// Reserve before the leg: outstanding estimate is visible in the
// projected total before reconcile; missing usage reconciles as
// UNKNOWN (estimate stays charged, Known=false), never as zero.
func TestTaskBudgetReserveThenUnknown860(t *testing.T) {
	l := NewTaskBudgetLedger()
	r := l.Reserve("task-1", BudgetLegExtraction, "ext-1", 1200)
	snap := l.Snapshot("task-1")
	if snap.Outstanding != 1 || snap.Charged != 1200 {
		t.Fatalf("pre-reconcile Outstanding/Charged = %d/%d, want 1/1200 (reserve visible)", snap.Outstanding, snap.Charged)
	}
	if !l.Reconcile(r, nil) {
		t.Fatal("unknown reconcile rejected")
	}
	snap = l.Snapshot("task-1")
	if snap.Unknown != 1 || snap.Known {
		t.Errorf("Unknown/Known = %d/%v, want 1/false (missing usage is unknown, not zero)", snap.Unknown, snap.Known)
	}
	if snap.Charged != 1200 {
		t.Errorf("Charged = %d, want 1200 (estimate stays charged when usage missing)", snap.Charged)
	}
	// Zero usage with no source is also missing, not a free call.
	r2 := l.Reserve("task-1", BudgetLegCompaction, "cmp-1", 300)
	l.Reconcile(r2, &model.Usage{})
	if got := l.Snapshot("task-1").Unknown; got != 2 {
		t.Errorf("Unknown = %d, want 2 (zero unsourced usage is unknown)", got)
	}
}

// Cache hits never raise the limit: charged total includes
// cache-hit tokens in full; the hit split is reported separately.
func TestTaskBudgetCacheHitDoesNotRaiseLimit860(t *testing.T) {
	l := NewTaskBudgetLedger()
	l.Record("task-1", BudgetLegMain, "main-1", model.Usage{
		PromptTokens: 10000, CompletionTokens: 500, TotalTokens: 10500,
		PromptCacheHitTokens: 9000, PromptCacheMissTokens: 1000, CacheReported: true,
	})
	snap := l.Snapshot("task-1")
	if snap.Charged != 10500 {
		t.Errorf("Charged = %d, want 10500 (cache hit does not discount the charged total)", snap.Charged)
	}
	if snap.CacheHit != 9000 {
		t.Errorf("CacheHit = %d, want 9000 reported separately", snap.CacheHit)
	}
}

// Weather shape: main + side under one task ID stays honestly
// under the 15k acceptance bound only when side is included in
// the same total (unit simulation, not a live claim).
func TestTaskBudgetWeatherShapeInclSide860(t *testing.T) {
	l := NewTaskBudgetLedger()
	l.Record("weather-1", BudgetLegMain, "main-1", model.Usage{TotalTokens: 7000})
	l.Record("weather-1", BudgetLegMain, "main-2", model.Usage{TotalTokens: 6500})
	snap := l.Snapshot("weather-1")
	if snap.Charged >= 15000 {
		t.Errorf("weather Charged = %d, want < 15000 incl side", snap.Charged)
	}
	l.Record("weather-1", BudgetLegSelector, "sel-1", model.Usage{TotalTokens: 2000})
	if got := l.Snapshot("weather-1").Charged; got != 15500 {
		t.Errorf("weather Charged with selector = %d, want 15500 (side leg visible, bound honestly crossed)", got)
	}
}

// Wiring pin: the per-turn/daily limit check must see main +
// side + child + outstanding reservations. Pre-860 it folded
// side only, so child spend was invisible to the daily budget.
func TestCheckTurnUsageLimitIncludesChildAndReserve860(t *testing.T) {
	prov := &fakeProvider{}
	a, _, _ := budgetTestAgent(t, prov, &browserStubTool289{})
	ctx := WithTaskIdentity(context.Background(), TaskIdentity{Surface: "telegram", ChatID: 42, SenderID: 7, UpdateID: 99})
	if key := a.beginBudgetTask860(ctx); key != "telegram/42/99" {
		t.Fatalf("budget task key = %q, want telegram/42/99 (taskid859 identity)", key)
	}
	a.AddSideChannelUsage(model.Usage{TotalTokens: 1000})
	a.AddSubagentUsage(2000)
	a.budgetLedger().Reserve(a.currentBudgetTask(), BudgetLegSelector, "sel-inflight", 400)
	var seen model.Usage
	a.SetTurnUsageLimitCheck(func(u model.Usage) error { seen = u; return nil })
	if err := a.checkTurnUsageLimit(model.Usage{TotalTokens: 5000}); err != nil {
		t.Fatalf("checkTurnUsageLimit: %v", err)
	}
	if seen.TotalTokens != 8400 {
		t.Errorf("limit check saw %d, want 8400 (5000 main + 1000 side + 2000 child + 400 reserved)", seen.TotalTokens)
	}
}

// Wiring pin: a side call whose provider reports no usage (error
// path, nil response) reconciles UNKNOWN in the ledger instead
// of vanishing as zero; a reported side call reconciles actuals.
func TestRunSideCallMetersUnknownAndActual860(t *testing.T) {
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return nil, errors.New("provider down")
		}
		r := textResponse("ok")
		r.Usage = model.Usage{PromptTokens: 300, CompletionTokens: 50, TotalTokens: 350}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, &browserStubTool289{})
	a.beginBudgetTask860(context.Background())
	req := model.ChatRequest{Messages: []model.Message{{Role: "user", Content: "pick memories"}}}
	if _, err := a.runSideCall(context.Background(), SideTaskSelector, req, nil); err == nil {
		t.Fatal("first side call: want error")
	}
	if _, err := a.runSideCall(context.Background(), SideTaskSelector, req, nil); err != nil {
		t.Fatalf("second side call: %v", err)
	}
	snap := a.budgetLedger().Snapshot(a.currentBudgetTask())
	if snap.Unknown != 1 || snap.Known {
		t.Errorf("Unknown/Known = %d/%v, want 1/false", snap.Unknown, snap.Known)
	}
	if snap.ByLeg[BudgetLegSelector] < 350 {
		t.Errorf("selector leg = %d, want >= 350 (actuals + unknown estimate)", snap.ByLeg[BudgetLegSelector])
	}
	if snap.Outstanding != 0 {
		t.Errorf("Outstanding = %d, want 0 (every reserve reconciled)", snap.Outstanding)
	}
	// Side fold for TurnFinished still carries the reported 350.
	if got := a.sideChannelUsageSoFar().TotalTokens; got != 350 {
		t.Errorf("side fold = %d, want 350", got)
	}
}

// Wiring pin: vision tool usage and child usage land in the
// ledger under their own legs, once.
func TestVisionAndChildLegsRecorded860(t *testing.T) {
	prov := &fakeProvider{}
	a, _, _ := budgetTestAgent(t, prov, &browserStubTool289{})
	a.beginBudgetTask860(context.Background())
	a.recordToolUsage860(model.Usage{TotalTokens: 600})
	a.AddSubagentUsage(1500)
	snap := a.budgetLedger().Snapshot(a.currentBudgetTask())
	if snap.ByLeg[BudgetLegVision] != 600 || snap.ByLeg[BudgetLegChild] != 1500 || snap.Charged != 2100 {
		t.Errorf("vision/child/charged = %d/%d/%d, want 600/1500/2100",
			snap.ByLeg[BudgetLegVision], snap.ByLeg[BudgetLegChild], snap.Charged)
	}
	if got := a.sideChannelUsageSoFar().TotalTokens; got != 600 {
		t.Errorf("side fold = %d, want 600 (vision still folds into turn total)", got)
	}
}
