package tools

import (
	"context"
	"sync"
	"testing"
	"time"
)

// r336: neutralise() shared one 2s ctx across sequential
// map-order navigates — a hanging hostile context burned the
// budget and later contexts were never blanked (fail-open).
func TestBrowserNeutralise336HangingTargetDoesNotStarveOthers(t *testing.T) {
	var mu sync.Mutex
	attempted := map[string]bool{}
	call := func(ctx context.Context, id string) error {
		mu.Lock()
		attempted[id] = true
		mu.Unlock()
		if id == "hang" {
			<-ctx.Done() // wedged context: only its own bound frees it
			return ctx.Err()
		}
		if ctx.Err() != nil {
			return ctx.Err() // starved: budget already burned
		}
		return nil
	}
	start := time.Now()
	neutraliseTargets336([]string{"hang", "hostile-a", "hostile-b", ""}, 300*time.Millisecond, call)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("neutralise took %v, want bounded ~per-target timeout", elapsed)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, id := range []string{"hang", "hostile-a", "hostile-b"} {
		if !attempted[id] {
			t.Errorf("target %q never attempted", id)
		}
	}
	if attempted[""] {
		t.Error("empty context id attempted")
	}
}

func TestBrowserNeutralise336SingleTargetInnocent(t *testing.T) {
	calls := 0
	neutraliseTargets336([]string{"only"}, time.Second, func(ctx context.Context, id string) error {
		calls++
		if id != "only" {
			t.Errorf("id = %q, want only", id)
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("ctx has no deadline")
		}
		return nil
	})
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}
