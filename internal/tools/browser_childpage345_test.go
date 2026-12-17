package tools

import (
	"context"
	"errors"
	"testing"
)

func TestBrowserChildPage345EnableRefusalFailsClosed(t *testing.T) {
	for _, typ := range []string{"page", "iframe"} {
		var calls []string
		poisoned := false
		ok := enableChildPage345(context.Background(),
			func(_ context.Context, sess, method string, _ map[string]any) error {
				calls = append(calls, sess+":"+method)
				return errors.New("refused")
			},
			func(_ context.Context, method string, _ map[string]any) error {
				calls = append(calls, method)
				return nil
			},
			func() { poisoned = true }, "sess1", "tgt1", typ)
		if ok || !poisoned {
			t.Fatalf("%s: ok=%v poisoned=%v, want fail-closed", typ, ok, poisoned)
		}
		if len(calls) != 2 || calls[0] != "sess1:Page.enable" || calls[1] != "Target.closeTarget" {
			t.Fatalf("%s: calls=%v", typ, calls)
		}
	}
}

func TestBrowserChildPage345InnocentAndWorkerPaths(t *testing.T) {
	var calls []string
	poisoned := false
	sc := func(_ context.Context, sess, method string, _ map[string]any) error {
		calls = append(calls, sess+":"+method)
		return nil
	}
	c := func(_ context.Context, method string, _ map[string]any) error {
		calls = append(calls, method)
		return nil
	}
	if !enableChildPage345(context.Background(), sc, c, func() { poisoned = true }, "s", "t", "page") || poisoned {
		t.Fatal("page success must proceed unpoisoned")
	}
	if len(calls) != 1 || calls[0] != "s:Page.enable" {
		t.Fatalf("innocent calls=%v, want single Page.enable", calls)
	}
	calls = nil
	if !enableChildPage345(context.Background(), sc, c, func() { poisoned = true }, "s", "t", "worker") || len(calls) != 0 {
		t.Fatalf("worker must skip Page.enable, calls=%v", calls)
	}
	// Refusal with unknown target id: poison, no close attempt.
	calls = nil
	poisoned = false
	ok := enableChildPage345(context.Background(),
		func(_ context.Context, _, _ string, _ map[string]any) error { return errors.New("x") },
		c, func() { poisoned = true }, "s", "", "page")
	if ok || !poisoned || len(calls) != 0 {
		t.Fatalf("no-id refusal: ok=%v poisoned=%v calls=%v", ok, poisoned, calls)
	}
}
