package tools

import (
	"context"
	"errors"
	"testing"
)

// r336b: child target paused by waitForDebuggerOnStart whose
// Runtime.runIfWaitingForDebugger resume is refused must take the
// fail-closed leg (poison + close), not hang silently.

func TestBrowserChildResume336bInnocentSingleCall(t *testing.T) {
	var calls []string
	poisoned := false
	resumeChildTarget336b(context.Background(),
		func(ctx context.Context, sess, method string, p map[string]any) error {
			calls = append(calls, sess+" "+method)
			return nil
		},
		func(ctx context.Context, method string, p map[string]any) error {
			calls = append(calls, method)
			return nil
		},
		func() { poisoned = true }, "sess1", "tgt1")
	if poisoned || len(calls) != 1 || calls[0] != "sess1 Runtime.runIfWaitingForDebugger" {
		t.Fatalf("calls=%v poisoned=%v, want single resume, no poison/close", calls, poisoned)
	}
}

func TestBrowserChildResume336bRefusedPoisonsAndCloses(t *testing.T) {
	var calls []string
	var closeParams map[string]any
	poisoned := false
	resumeChildTarget336b(context.Background(),
		func(ctx context.Context, sess, method string, p map[string]any) error {
			calls = append(calls, method)
			return errors.New("session closed")
		},
		func(ctx context.Context, method string, p map[string]any) error {
			calls = append(calls, method)
			closeParams = p
			return nil
		},
		func() { poisoned = true }, "sess1", "tgt1")
	if !poisoned {
		t.Fatal("resume refused: want poison")
	}
	if len(calls) != 2 || calls[1] != "Target.closeTarget" || closeParams["targetId"] != "tgt1" {
		t.Fatalf("calls=%v closeParams=%v, want resume then closeTarget tgt1", calls, closeParams)
	}
}

func TestBrowserChildResume336bRefusedNoTargetIDPoisonOnly(t *testing.T) {
	closes := 0
	poisoned := false
	resumeChildTarget336b(context.Background(),
		func(ctx context.Context, sess, method string, p map[string]any) error {
			return errors.New("refused")
		},
		func(ctx context.Context, method string, p map[string]any) error { closes++; return nil },
		func() { poisoned = true }, "sess1", "")
	if !poisoned || closes != 0 {
		t.Fatalf("poisoned=%v closes=%d, want poison only", poisoned, closes)
	}
}

func TestBrowserChildResume336bCloseAlsoRefusedStillPoisons(t *testing.T) {
	poisoned := false
	resumeChildTarget336b(context.Background(),
		func(ctx context.Context, sess, method string, p map[string]any) error {
			return errors.New("refused")
		},
		func(ctx context.Context, method string, p map[string]any) error {
			return errors.New("close refused")
		},
		func() { poisoned = true }, "sess1", "tgt1")
	if !poisoned {
		t.Fatal("want poison even when close also refused")
	}
}
