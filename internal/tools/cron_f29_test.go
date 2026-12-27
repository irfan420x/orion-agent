// F29 tests (stability FIX-PLAN): a panicking cron runner must
// not crash the daemon — the panic becomes a failed outcome and
// the scheduler keeps firing; work that outlives its turn
// timeout (a ctx-ignoring runner) must stay bounded by the
// worker pool instead of accumulating past it; shutdown stays
// bounded even with a hung runner.
package tools

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCronF29RunnerPanicWritesFailedOutcomeAndSchedulerSurvives(t *testing.T) {
	store := NewPlanningStore("")
	sched, list, _ := cronTestTools(store)
	ctx := cronChatCtx(111, 111)
	now := time.Now().UTC().Truncate(time.Second)
	id := cronDueJob(t, store, ctx, sched, "*/5 * * * *", "panic job", now.Add(-time.Minute))

	var panicMode atomic.Bool
	panicMode.Store(true)
	s := NewCronScheduler(store)
	s.SetRunner(func(ctx context.Context, job CronJob) (string, error) {
		if panicMode.Load() {
			panic("boom-f29")
		}
		return "ok", nil
	})
	if err := s.ProcessDue(ctx, now); err != nil {
		t.Fatalf("ProcessDue with panicking runner: %v", err)
	}
	got := mustCronList(t, list, ctx)
	j := got.Jobs[0]
	if j.ConsecutiveFailures != 1 || j.Disabled {
		t.Fatalf("job after runner panic = %+v, want 1 failure / enabled", j)
	}
	if !strings.Contains(j.LastResult, "panic") || !strings.Contains(j.LastResult, "boom-f29") {
		t.Fatalf("last result = %q, want a panic failure naming the panic", j.LastResult)
	}
	next, err := time.Parse(time.RFC3339, j.NextRun)
	if err != nil || !next.After(now) {
		t.Fatalf("next run = %q (err %v), want a future slot after %s", j.NextRun, err, now.Format(time.RFC3339))
	}
	// The scheduler survived: the next slot fires normally.
	panicMode.Store(false)
	rewriteCronJob(t, store, ctx, id, func(j *CronJob) {
		j.NextRun = now.Add(-time.Minute).Format(time.RFC3339)
	})
	if err := s.ProcessDue(ctx, now); err != nil {
		t.Fatalf("ProcessDue after panic: %v", err)
	}
	got = mustCronList(t, list, ctx)
	if got.Jobs[0].LastResult != "ok" || got.Jobs[0].ConsecutiveFailures != 0 {
		t.Fatalf("job after recovery tick = %+v, want ok / 0 failures", got.Jobs[0])
	}
}

// f29BlockingRunner blocks ignoring its context until released
// (or returns at once in ok mode), tracking live overlap.
type f29BlockingRunner struct {
	release  chan struct{}
	okMode   atomic.Bool
	calls    atomic.Int32
	alive    atomic.Int32
	maxAlive atomic.Int32
	entered  chan struct{}
	once     sync.Once
}

func (r *f29BlockingRunner) run(ctx context.Context, job CronJob) (string, error) {
	r.calls.Add(1)
	cur := r.alive.Add(1)
	for {
		m := r.maxAlive.Load()
		if cur <= m || r.maxAlive.CompareAndSwap(m, cur) {
			break
		}
	}
	r.once.Do(func() { close(r.entered) })
	defer r.alive.Add(-1)
	if r.okMode.Load() {
		return "ok", nil
	}
	<-r.release // ignores ctx: the post-timeout zombie
	return "late", nil
}

func TestCronF29TimeoutLiveWorkBoundedNoAccumulation(t *testing.T) {
	store := NewPlanningStore("")
	sched, list, _ := cronTestTools(store)
	ctxA := cronChatCtx(111, 111)
	ctxB := cronChatCtx(222, 222)
	now := time.Now().UTC().Truncate(time.Second)
	cronDueJob(t, store, ctxA, sched, "*/5 * * * *", "hung A", now.Add(-time.Minute))
	idB := cronDueJob(t, store, ctxB, sched, "*/5 * * * *", "queued B", now.Add(-time.Minute))

	runner := &f29BlockingRunner{release: make(chan struct{}), entered: make(chan struct{})}
	s := NewCronScheduler(store)
	s.SetRunner(runner.run)
	s.SetMaxWorkers(1)
	s.SetTurnTimeout(150 * time.Millisecond)

	start := time.Now()
	if err := s.ProcessDue(ctxA, now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("ProcessDue took %s: waiting on post-timeout work", elapsed)
	}
	// Exactly one runner ever entered: the timed-out zombie
	// still owns the single live-work slot, so B must not have
	// started a second live turn past the pool bound.
	if runner.calls.Load() != 1 || runner.maxAlive.Load() != 1 {
		t.Fatalf("runner calls=%d maxAlive=%d, want 1/1 (post-timeout work accumulated past the bound)",
			runner.calls.Load(), runner.maxAlive.Load())
	}
	// One chat recorded the timeout failure; the other was
	// skipped without a failure strike, its schedule advanced.
	var timeouts, skips int
	for _, c := range []context.Context{ctxA, ctxB} {
		j := mustCronList(t, list, c).Jobs[0]
		next, err := time.Parse(time.RFC3339, j.NextRun)
		if err != nil || !next.After(now) {
			t.Fatalf("job next run = %q (err %v), want future slot", j.NextRun, err)
		}
		switch {
		case strings.Contains(j.LastResult, "timed out"):
			timeouts++
			if j.ConsecutiveFailures != 1 {
				t.Fatalf("timed-out job failures = %d, want 1", j.ConsecutiveFailures)
			}
		case strings.Contains(j.LastResult, "still running"):
			skips++
			if j.ConsecutiveFailures != 0 || j.Disabled {
				t.Fatalf("skipped job = %+v, want 0 failures / enabled", j)
			}
		default:
			t.Fatalf("unexpected last result %q", j.LastResult)
		}
	}
	if timeouts != 1 || skips != 1 {
		t.Fatalf("timeouts=%d skips=%d, want 1/1", timeouts, skips)
	}
	// Once the zombie actually returns its slot frees and the
	// next schedule fires normally.
	close(runner.release)
	runner.okMode.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for {
		rewriteCronJob(t, store, ctxB, idB, func(j *CronJob) {
			j.NextRun = now.Add(-time.Minute).Format(time.RFC3339)
			j.Disabled = false
		})
		if err := s.ProcessDue(ctxB, now); err != nil {
			t.Fatalf("ProcessDue after zombie exit: %v", err)
		}
		if mustCronList(t, list, ctxB).Jobs[0].LastResult == "ok" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("B never ran after the zombie exited: %+v", mustCronList(t, list, ctxB).Jobs[0])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCronF29LatePanicAfterTimeoutDoesNotCrash(t *testing.T) {
	store := NewPlanningStore("")
	sched, list, _ := cronTestTools(store)
	ctx := cronChatCtx(111, 111)
	now := time.Now().UTC().Truncate(time.Second)
	id := cronDueJob(t, store, ctx, sched, "*/5 * * * *", "late panic", now.Add(-time.Minute))

	release := make(chan struct{})
	panicking := make(chan struct{})
	var mode atomic.Int32 // 0 = block then panic, 1 = ok
	s := NewCronScheduler(store)
	s.SetMaxWorkers(1)
	s.SetTurnTimeout(150 * time.Millisecond)
	s.SetRunner(func(ctx context.Context, job CronJob) (string, error) {
		if mode.Load() == 1 {
			return "ok", nil
		}
		<-release // ignores ctx past the timeout
		close(panicking)
		panic("late-boom-f29")
	})
	if err := s.ProcessDue(ctx, now); err != nil {
		t.Fatalf("ProcessDue: %v", err)
	}
	j := mustCronList(t, list, ctx).Jobs[0]
	if !strings.Contains(j.LastResult, "timed out") || j.ConsecutiveFailures != 1 {
		t.Fatalf("job after timeout = %+v, want timeout / 1 failure", j)
	}
	close(release)
	<-panicking
	time.Sleep(100 * time.Millisecond) // let the late panic land
	// Daemon (this process) alive and the live-work slot freed:
	// the next slot runs.
	mode.Store(1)
	deadline := time.Now().Add(5 * time.Second)
	for {
		rewriteCronJob(t, store, ctx, id, func(j *CronJob) {
			j.NextRun = now.Add(-time.Minute).Format(time.RFC3339)
			j.Disabled = false
		})
		if err := s.ProcessDue(ctx, now); err != nil {
			t.Fatalf("ProcessDue after late panic: %v", err)
		}
		if mustCronList(t, list, ctx).Jobs[0].LastResult == "ok" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never ran after late panic: %+v", mustCronList(t, list, ctx).Jobs[0])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCronF29ShutdownBoundedWithHungRunner(t *testing.T) {
	store := NewPlanningStore("")
	sched, list, _ := cronTestTools(store)
	ctx := cronChatCtx(111, 111)
	now := time.Now().UTC().Truncate(time.Second)
	cronDueJob(t, store, ctx, sched, "*/5 * * * *", "hung shutdown", now.Add(-time.Minute))

	runner := &f29BlockingRunner{release: make(chan struct{}), entered: make(chan struct{})}
	defer close(runner.release)
	s := NewCronScheduler(store)
	s.SetRunner(runner.run)
	s.SetTurnTimeout(30 * time.Second)

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- s.ProcessDue(runCtx, now) }()
	<-runner.entered
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ProcessDue on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ProcessDue did not return within 5s of shutdown with a hung runner")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("shutdown took %s, want bounded (grace only)", elapsed)
	}
	j := mustCronList(t, list, ctx).Jobs[0]
	if !strings.Contains(j.LastResult, "shutdown") || j.ConsecutiveFailures != 0 {
		t.Fatalf("job after shutdown = %+v, want shutdown outcome / 0 failures", j)
	}
	next, err := time.Parse(time.RFC3339, j.NextRun)
	if err != nil || !next.After(now) {
		t.Fatalf("next run = %q (err %v), want future slot", j.NextRun, err)
	}
}

func TestCronF29ProcessChatPanicDoesNotKillScheduler(t *testing.T) {
	store := NewPlanningStore("")
	sched, list, _ := cronTestTools(store)
	ctx := cronChatCtx(111, 111)
	now := time.Now().UTC().Truncate(time.Second)
	cronDueJob(t, store, ctx, sched, "*/5 * * * *", "allowlist panic", now.Add(-time.Minute))

	s := NewCronScheduler(store)
	s.SetRunner(func(ctx context.Context, job CronJob) (string, error) { return "ok", nil })
	s.SetAllowlistCheck(func(chatID, requesterID int64) bool { panic("allowlist-boom-f29") })
	if err := s.ProcessDue(ctx, now); err != nil {
		t.Fatalf("ProcessDue with panicking allowlist check: %v", err)
	}
	// The job was not run and its slot was not consumed: with
	// the check fixed, the next tick fires it.
	s.SetAllowlistCheck(nil)
	if err := s.ProcessDue(ctx, now); err != nil {
		t.Fatalf("ProcessDue after panic: %v", err)
	}
	j := mustCronList(t, list, ctx).Jobs[0]
	if j.LastResult != "ok" || j.ConsecutiveFailures != 0 {
		t.Fatalf("job after recovery tick = %+v, want ok / 0 failures", j)
	}
}
