package tools

import (
	"context"
	"sort"
	"sync"
	"time"
)

// neutraliseTargets336 blanks every target in parallel, each
// with its own fresh timeout (r336). The previous sequential
// loop shared one 2s ctx in map order: a wedged hostile
// context burned the whole budget and later contexts got an
// already-cancelled ctx, were never blanked, and their
// blocked private requests could be released at disconnect —
// fail-open inside the fail-closed teardown. cdpClient.call
// is concurrent-safe (pending map under mu, ws frame writes
// serialised), and the distinct-context count is bounded by
// the browser's tabs/frames. Errors stay discarded: teardown
// is best-effort, but every target now gets a real attempt.
func neutraliseTargets336(targets []string, timeout time.Duration, call func(ctx context.Context, id string) error) {
	targets = append([]string(nil), targets...)
	sort.Strings(targets)
	var wg sync.WaitGroup
	for _, id := range targets {
		if id == "" {
			continue
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			_ = call(ctx, id)
		}(id)
	}
	wg.Wait()
}
