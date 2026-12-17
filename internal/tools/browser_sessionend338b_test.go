package tools

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBrowserSessionEnd338b(t *testing.T) {
	// Innocent path: exactly one session.end call.
	calls := 0
	endBiDiSession338b(2*time.Second, func(ctx context.Context, method string, params map[string]any) error {
		calls++
		if method != "session.end" || len(params) != 0 {
			t.Fatalf("call %d = %s %v, want session.end {}", calls, method, params)
		}
		if ctx.Err() != nil {
			t.Fatalf("call %d ctx already cancelled", calls)
		}
		return nil
	})
	if calls != 1 {
		t.Fatalf("innocent path calls = %d, want 1", calls)
	}

	// Transient refusal: one retry with a fresh live ctx.
	calls = 0
	endBiDiSession338b(2*time.Second, func(ctx context.Context, method string, params map[string]any) error {
		calls++
		if ctx.Err() != nil {
			t.Fatalf("retry ctx already cancelled on call %d", calls)
		}
		if calls == 1 {
			return errors.New("refused")
		}
		return nil
	})
	if calls != 2 {
		t.Fatalf("transient refusal calls = %d, want 2", calls)
	}

	// Persistent refusal: bounded at exactly two attempts.
	calls = 0
	endBiDiSession338b(2*time.Second, func(ctx context.Context, method string, params map[string]any) error {
		calls++
		return errors.New("refused")
	})
	if calls != 2 {
		t.Fatalf("persistent refusal calls = %d, want 2 (bounded)", calls)
	}
}
