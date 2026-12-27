// F27 regression: a cancelled/timed-out task whose executor ignores
// its context still occupies its concurrency slot until the executor
// truly returns. With limit 1 a second spawn must be refused while
// that executor is alive, and the late usage must be recorded once.
package subagent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestF27CancelledExecutorHoldsSlotUntilItReturns(t *testing.T) {
	f27SlotHeld(t, time.Minute, true)
}

func TestF27TimedOutExecutorHoldsSlotUntilItReturns(t *testing.T) {
	f27SlotHeld(t, 20*time.Millisecond, false)
}

func f27SlotHeld(t *testing.T, timeout time.Duration, cancel bool) {
	t.Helper()
	started := make(chan struct{})
	release := make(chan struct{})
	secondStarted := make(chan struct{}, 1)
	m := NewManagerWithExecutor(1, func(ctx context.Context, brief string) (string, Usage, error) {
		if brief == "second" {
			secondStarted <- struct{}{}
			return "second done", Usage{Tokens: 5}, nil
		}
		close(started)
		<-release // ignores ctx cancellation/timeout entirely
		return "late", Usage{Tokens: 321}, nil
	})
	defer m.Shutdown()
	var releaseOnce sync.Once
	releaseExecutor := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseExecutor() // runs before Shutdown on failure paths
	id, err := m.Spawn("first", timeout)
	if err != nil {
		t.Fatalf("Spawn first: %v", err)
	}
	<-started
	if cancel && !m.Cancel(id) {
		t.Fatalf("Cancel(%s) = false, want true", id)
	}
	// The task is recorded terminal promptly even though the
	// executor is still running.
	res, err := m.Wait(context.Background(), id)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if res.UsageSettled || res.Usage.Tokens != 0 {
		t.Fatalf("prompt result = %+v, want zero unsettled usage", res)
	}
	// Limit is 1 and the first executor is still alive: the
	// second spawn must not start.
	if _, err := m.Spawn("second", time.Minute); err == nil || !strings.Contains(err.Error(), "at capacity") {
		t.Fatalf("Spawn second while cancelled executor alive: err = %v, want at capacity", err)
	}
	select {
	case <-secondStarted:
		t.Fatal("second executor started while first (cancelled) executor still running")
	default:
	}
	// Let the first executor truly finish; its late usage is
	// recorded exactly once.
	releaseExecutor()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, ok := m.GetResult(id)
		if ok && got.UsageSettled && got.Usage.Tokens == 321 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("late usage never settled once at 321: %+v ok=%v", got, ok)
		}
		time.Sleep(time.Millisecond)
	}
	if !m.MarkCharged(id) {
		t.Fatal("MarkCharged(first) = false, want true for settled late usage")
	}
	if m.MarkCharged(id) {
		t.Fatal("MarkCharged(first) second time = true, want false (counted once)")
	}
	if got := m.DeadLetterTokens(); got != 0 {
		t.Fatalf("DeadLetterTokens = %d, want 0 (late usage not double-counted)", got)
	}
	// Only now may the second task start (slot release may
	// trail the settled-usage write by a scheduling beat).
	var id2 string
	for {
		var err error
		id2, err = m.Spawn("second", time.Minute)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Spawn second after first executor returned: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	res2, err := m.Wait(context.Background(), id2)
	if err != nil {
		t.Fatalf("Wait second: %v", err)
	}
	if !res2.UsageSettled || res2.Usage.Tokens != 5 {
		t.Fatalf("second result = %+v, want 5 settled tokens", res2)
	}
	got, _ := m.GetResult(id)
	if got.Usage.Tokens != 321 || !got.UsageSettled {
		t.Fatalf("first result after second ran = %+v, want 321 settled (counted once)", got)
	}
}
