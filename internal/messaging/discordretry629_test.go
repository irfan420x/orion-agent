package messaging

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"
)

// TestDiscordRetryAfterOverflowClampsToCap629: a huge retry_after
// (secs > ~9.22e9) must clamp to the 60s cap, not overflow the
// float->Duration conversion negative and fall back to the 1s
// backoff (retrycap628 residual).
func TestDiscordRetryAfterOverflowClampsToCap629(t *testing.T) {
	fake := newFakeDiscord(t)
	fake.mu.Lock()
	fake.rateLimitNext = 1
	fake.retryAfterSecs = 1e10
	fake.mu.Unlock()
	gw := newTestDiscordGateway(t, fake, []string{discordOwnerID}, nil)
	var mu sync.Mutex
	var sleeps []time.Duration
	gw.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		sleeps = append(sleeps, d)
		mu.Unlock()
		return nil
	}
	if err := gw.SendMessage(context.Background(), discordDMChannel, "hi"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sleeps) != 1 || sleeps[0] != 60*time.Second {
		t.Errorf("sleeps = %v, want [60s] (clamped cap)", sleeps)
	}
}

func TestDiscordRetryAfterHelper629(t *testing.T) {
	cases := []struct {
		secs float64
		want time.Duration
	}{
		{0, 0},
		{-5, 0},
		{math.NaN(), 0},
		{0.25, 250 * time.Millisecond},
		{59.5, 59500 * time.Millisecond},
		{60, 60 * time.Second},
		{1e10, 60 * time.Second},
		{math.Inf(1), 60 * time.Second},
	}
	for _, c := range cases {
		if got := discordRetryAfter(c.secs); got != c.want {
			t.Errorf("discordRetryAfter(%v) = %v, want %v", c.secs, got, c.want)
		}
	}
}
