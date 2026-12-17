package tools

import (
	"context"
	"errors"
	"testing"
	"time"
)

// r337 lane B: BiDi close() discarded removeIntercept's result and
// shared one 2s ctx with unsubscribe. A refused removal leaked the
// intercept into a reused session (no neutralise, silent
// disconnect); a hanging removal starved unsubscribe entirely.

func TestBrowserRemoveIntercept337bFailureReported(t *testing.T) {
	var calls []string
	call := func(ctx context.Context, method string, params map[string]any) error {
		calls = append(calls, method)
		if ctx.Err() != nil {
			t.Errorf("%s got cancelled ctx: %v", method, ctx.Err())
		}
		if method == "network.removeIntercept" {
			if params["intercept"] != "i-1" {
				t.Errorf("intercept param = %v, want i-1", params["intercept"])
			}
			return errors.New("no such intercept")
		}
		return nil
	}
	ok := teardownIntercept337b(call, "i-1", true, []string{"network.beforeRequestSent"})
	if ok {
		t.Fatal("removal failure must report not-ok so close() neutralises")
	}
	if len(calls) != 2 || calls[0] != "network.removeIntercept" || calls[1] != "session.unsubscribe" {
		t.Fatalf("calls = %v, want remove then unsubscribe (unsubscribe still attempted)", calls)
	}
}

func TestBrowserRemoveIntercept337bHangDoesNotStarveUnsubscribe(t *testing.T) {
	// Shrink the leg budget so the hang leg is fast; production 2s.
	old := teardownLegTimeout337b
	teardownLegTimeout337b = 50 * time.Millisecond
	defer func() { teardownLegTimeout337b = old }()
	var unsubCtxErr error
	unsubCalled := false
	call := func(ctx context.Context, method string, params map[string]any) error {
		if method == "network.removeIntercept" {
			<-ctx.Done()
			return ctx.Err()
		}
		unsubCalled = true
		unsubCtxErr = ctx.Err()
		return nil
	}
	ok := teardownIntercept337b(call, "i-1", true, []string{"e"})
	if ok {
		t.Fatal("hanging removal (ctx timeout) must report not-ok")
	}
	if !unsubCalled {
		t.Fatal("unsubscribe never attempted")
	}
	if unsubCtxErr != nil {
		t.Fatalf("unsubscribe ctx already cancelled (%v): shared-ctx starvation", unsubCtxErr)
	}
}

func TestBrowserRemoveIntercept337bInnocentAndDialogOnly(t *testing.T) {
	var calls []string
	call := func(ctx context.Context, method string, params map[string]any) error {
		calls = append(calls, method)
		if method == "session.unsubscribe" {
			ev, _ := params["events"].([]string)
			if len(ev) != 1 || ev[0] != "browsingContext.userPromptOpened" {
				t.Errorf("events = %v", params["events"])
			}
		}
		return nil
	}
	if !teardownIntercept337b(call, "i-9", true, []string{"browsingContext.userPromptOpened"}) {
		t.Fatal("innocent teardown must report ok")
	}
	calls = nil
	// Dialog-only: no intercept installed; unsubscribe failure alone
	// must not report not-ok (close() must never neutralise for it).
	failUnsub := func(ctx context.Context, method string, params map[string]any) error {
		calls = append(calls, method)
		return errors.New("gone")
	}
	if !teardownIntercept337b(failUnsub, "", true, []string{"browsingContext.userPromptOpened"}) {
		t.Fatal("dialog-only unsubscribe failure must still report ok")
	}
	if len(calls) != 1 || calls[0] != "session.unsubscribe" {
		t.Fatalf("calls = %v, want unsubscribe only", calls)
	}
}
