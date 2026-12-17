package core

import (
	"context"
	"testing"
	"time"
)

// r250: the memory selector provider call must not fire when no
// topical memory is selectable (all surfaced / all tool-usage docs
// / blank input), and its manifest must carry only selectable
// headers. Feedback standing guidance is unaffected.

func selector250Memories() []TypedMemory {
	now := time.Now()
	return []TypedMemory{
		{Name: "prefer-brevity", Description: "User prefers short answers", Type: "feedback", Body: "Keep replies short.", UpdatedAt: now.Add(-time.Hour)},
		{Name: "deploy-notes", Description: "How to deploy the web service", Type: "project", Body: "Deploy with the deploy script.", UpdatedAt: now.Add(-2 * time.Hour)},
		{Name: "calculator-usage", Description: "How to use the calculator tool", Type: "reference", Body: "Use the calculator tool for arithmetic.", UpdatedAt: now.Add(-3 * time.Hour)},
	}
}

func TestSelector250SkipsWhenAllTopicalSurfaced(t *testing.T) {
	a := newV2TestAgent(t)
	a.SetTypedMemorySource(&fakeTypedSource{memories: selector250Memories()})
	calls := 0
	a.SetMemorySelector(func(ctx context.Context, manifest []TypedMemory, input string, recentTools []string, surfaced []string) ([]string, error) {
		calls++
		return []string{"deploy-notes"}, nil
	})
	got := a.recallTypedFor(context.Background(), "how do I deploy?", nil)
	if calls != 1 || len(got) != 2 {
		t.Fatalf("first turn calls=%d got=%v, want 1 call, feedback+deploy-notes", calls, namesOf(got))
	}
	// deploy-notes now surfaced; calculator-usage still eligible,
	// so the selector fires but must not see deploy-notes.
	var seenManifest []string
	a.SetMemorySelector(func(ctx context.Context, manifest []TypedMemory, input string, recentTools []string, surfaced []string) ([]string, error) {
		calls++
		seenManifest = namesOf(manifest)
		return []string{"calculator-usage"}, nil
	})
	got = a.recallTypedFor(context.Background(), "calculator?", nil)
	if calls != 2 {
		t.Fatalf("second turn calls=%d, want 2 (one eligible remains)", calls)
	}
	for _, n := range seenManifest {
		if n == "deploy-notes" || n == "prefer-brevity" {
			t.Errorf("selector manifest contains unselectable %q: %v", n, seenManifest)
		}
	}
	// All topical surfaced now: no selector call, feedback recurs.
	got = a.recallTypedFor(context.Background(), "how do I deploy?", nil)
	if calls != 2 {
		t.Errorf("all-surfaced turn selector calls=%d, want still 2 (skipped)", calls)
	}
	if len(got) != 1 || got[0].Name != "prefer-brevity" {
		t.Errorf("all-surfaced turn got=%v, want feedback only", namesOf(got))
	}
}

func TestSelector250SkipsWhenOnlyToolUsageDocs(t *testing.T) {
	a := newV2TestAgent(t)
	a.SetTypedMemorySource(&fakeTypedSource{memories: selector250Memories()})
	a.markSurfaced([]string{"deploy-notes"})
	a.noteToolCallExecuted("calculator")
	calls := 0
	a.SetMemorySelector(func(ctx context.Context, manifest []TypedMemory, input string, recentTools []string, surfaced []string) ([]string, error) {
		calls++
		return []string{"calculator-usage"}, nil
	})
	got := a.recallTypedFor(context.Background(), "calculator arithmetic", nil)
	if calls != 0 {
		t.Errorf("tool-doc-only turn selector calls=%d, want 0 (skipped)", calls)
	}
	if len(got) != 1 || got[0].Name != "prefer-brevity" {
		t.Errorf("tool-doc-only turn got=%v, want feedback only", namesOf(got))
	}
}

func TestSelector250SkipsBlankInput(t *testing.T) {
	a := newV2TestAgent(t)
	a.SetTypedMemorySource(&fakeTypedSource{memories: selector250Memories()})
	calls := 0
	a.SetMemorySelector(func(ctx context.Context, manifest []TypedMemory, input string, recentTools []string, surfaced []string) ([]string, error) {
		calls++
		return []string{"deploy-notes"}, nil
	})
	got := a.recallTypedFor(context.Background(), "   ", nil)
	if calls != 0 {
		t.Errorf("blank-input turn selector calls=%d, want 0 (skipped)", calls)
	}
	if len(got) != 1 || got[0].Name != "prefer-brevity" {
		t.Errorf("blank-input turn got=%v, want feedback only", namesOf(got))
	}
}
