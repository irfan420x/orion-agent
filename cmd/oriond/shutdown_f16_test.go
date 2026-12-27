package main

// shutdown_f16_test.go — F16 (stability plan): poll exit, signal and
// restart must share one shutdown path. Before the fix the poll-exit
// branch returned without Drain/WaitTurns, the restart branch drained
// before cancelling the poll loop (new work could still arrive, and
// the supervised exit-42 branch never joined the poll loop), and
// `!Drain(...) || !WaitTurns(...)` short-circuited WaitTurns whenever
// Drain timed out. These tests pin the unified daemonShutdown order:
// cancel (stop new work) -> join poll (bounded) -> Drain -> WaitTurns,
// with WaitTurns running even when Drain times out, and restart
// preparation failing before any teardown so the daemon keeps running.

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/selfheal"
)

// shutdownRecorder records the order shutdown steps run in.
type shutdownRecorder struct {
	mu    sync.Mutex
	steps []string
}

func (r *shutdownRecorder) add(step string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.steps = append(r.steps, step)
}

func (r *shutdownRecorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.steps...)
}

func assertSteps(t *testing.T, rec *shutdownRecorder, want []string) {
	t.Helper()
	got := rec.got()
	if len(got) != len(want) {
		t.Fatalf("shutdown steps = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("shutdown steps = %v, want %v", got, want)
		}
	}
}

// F16 acceptance: poll exits first — Drain and WaitTurns still run.
func TestDaemonShutdownPollExitedFirstStillDrainsAndWaits(t *testing.T) {
	rec := &shutdownRecorder{}
	pollErr := make(chan error, 1) // empty: joining again would block
	s := daemonShutdown{
		cancel:          func() { rec.add("cancel") },
		pollErr:         pollErr,
		drain:           func(time.Duration) bool { rec.add("drain"); return true },
		waitTurns:       func(time.Duration) bool { rec.add("waitTurns"); return true },
		timeout:         time.Second,
		pollJoinTimeout: 10 * time.Millisecond,
	}
	if !s.run(true) {
		t.Fatal("run(pollExited=true) = false, want true when drain+wait succeed")
	}
	assertSteps(t, rec, []string{"cancel", "drain", "waitTurns"})
}

// Restart/signal order: cancel stops new work first, the poll loop is
// joined, only then are in-flight turns drained and their tails joined.
func TestDaemonShutdownCancelsAndJoinsPollBeforeDrain(t *testing.T) {
	rec := &shutdownRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	pollErr := make(chan error, 1)
	go func() {
		<-ctx.Done()
		rec.add("pollExited")
		pollErr <- nil
	}()
	s := daemonShutdown{
		cancel: func() {
			rec.add("cancel")
			cancel()
		},
		pollErr:         pollErr,
		drain:           func(time.Duration) bool { rec.add("drain"); return true },
		waitTurns:       func(time.Duration) bool { rec.add("waitTurns"); return true },
		timeout:         time.Second,
		pollJoinTimeout: 5 * time.Second,
	}
	if !s.run(false) {
		t.Fatal("run(pollExited=false) = false, want true")
	}
	assertSteps(t, rec, []string{"cancel", "pollExited", "drain", "waitTurns"})
}

// A Drain timeout must not skip WaitTurns (the old `||` short-circuit
// did exactly that), and both waits share one deadline.
func TestDaemonShutdownWaitTurnsRunsWhenDrainTimesOut(t *testing.T) {
	rec := &shutdownRecorder{}
	var drainBudget, waitBudget time.Duration
	s := daemonShutdown{
		cancel:  func() { rec.add("cancel") },
		pollErr: make(chan error, 1),
		drain: func(d time.Duration) bool {
			rec.add("drain")
			drainBudget = d
			time.Sleep(30 * time.Millisecond)
			return false
		},
		waitTurns: func(d time.Duration) bool {
			rec.add("waitTurns")
			waitBudget = d
			return true
		},
		timeout:         200 * time.Millisecond,
		pollJoinTimeout: 10 * time.Millisecond,
	}
	if s.run(true) {
		t.Fatal("run = true, want false when Drain times out")
	}
	assertSteps(t, rec, []string{"cancel", "drain", "waitTurns"})
	if waitBudget <= 0 || waitBudget >= drainBudget {
		t.Fatalf("WaitTurns budget %s, want 0 < budget < Drain budget %s (one shared deadline)", waitBudget, drainBudget)
	}
}

// A poll loop that never exits must not hang shutdown: the join is
// bounded and Drain/WaitTurns still run afterwards.
func TestDaemonShutdownPollJoinBounded(t *testing.T) {
	rec := &shutdownRecorder{}
	s := daemonShutdown{
		cancel:          func() { rec.add("cancel") },
		pollErr:         make(chan error, 1), // never sends
		drain:           func(time.Duration) bool { rec.add("drain"); return true },
		waitTurns:       func(time.Duration) bool { rec.add("waitTurns"); return true },
		timeout:         time.Second,
		pollJoinTimeout: 20 * time.Millisecond,
	}
	start := time.Now()
	if !s.run(false) {
		t.Fatal("run = false, want true (drain+wait succeeded after bounded poll join)")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("shutdown took %s, want bounded by the poll join timeout", elapsed)
	}
	assertSteps(t, rec, []string{"cancel", "drain", "waitTurns"})
}

// F16 acceptance: restart preparation failure leaves the daemon
// running — prepareRestart reports the failure before any teardown,
// and only the re-exec action needs preflight at all.
func TestPrepareRestartPreflightFailureLeavesDaemonRunning(t *testing.T) {
	boom := errors.New("binary deleted")
	noEnv := func(string) string { return "" }

	// Unsupervised + preflight failure: error, so the caller keeps
	// polling without cancelling or draining anything.
	action, _, err := prepareRestart(false, noEnv, "/bin/oriond", func(string) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("prepareRestart preflight failure err = %v, want %v", err, boom)
	}
	if action != selfheal.ActionReexec {
		t.Fatalf("action = %v, want re-exec (the action preflight guards)", action)
	}

	// Unsupervised + preflight success: preparation succeeds.
	if _, _, err := prepareRestart(false, noEnv, "/bin/oriond", func(string) error { return nil }); err != nil {
		t.Fatalf("prepareRestart success err = %v, want nil", err)
	}

	// Supervised: exit-42 needs no preflight; it must not even run,
	// so a deleted binary cannot block a supervised restart.
	called := false
	action, _, err = prepareRestart(true, noEnv, "/bin/oriond", func(string) error {
		called = true
		return boom
	})
	if err != nil || action != selfheal.ActionExit42 || called {
		t.Fatalf("supervised prepareRestart = (%v, err=%v, preflightCalled=%v), want (exit-42, nil, false)", action, err, called)
	}
}
