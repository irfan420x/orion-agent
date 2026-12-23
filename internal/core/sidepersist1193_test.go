package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// r1193: the 1183/1187 side breaker is in-memory only, so every
// fresh CLI process re-burns the deterministic empty-content
// compaction+selector prompts (~12.8k side tokens, song1191)
// before suppression trips. Persist per-task expiry + route
// fingerprint under DataDir: a fresh Agent sharing the dir must
// degrade with zero provider calls inside the cooldown.

type namedProvider1193 struct {
	*fakeProvider
	name  string
	model string
}

func (p *namedProvider1193) Name() string      { return p.name }
func (p *namedProvider1193) ModelName() string { return p.model }

func agent1193(t *testing.T, dir string, p model.Provider) *Agent {
	t.Helper()
	cfg := testConfig(5)
	cfg.DataDir = dir
	return newTestAgent(t, cfg, p, tools.NewRegistry(), newFakeStore())
}

func emptyProvider1193(name, modelName string) *namedProvider1193 {
	return &namedProvider1193{
		fakeProvider: &fakeProvider{chatFn: func(int, model.ChatRequest) (*model.ChatResponse, error) {
			return sideReply("", 10), nil
		}},
		name: name, model: modelName,
	}
}

func TestSideBreakerPersistsAcrossAgents1193(t *testing.T) {
	t.Run("fresh agent suppressed, zero provider calls", func(t *testing.T) {
		dir := t.TempDir()
		p1 := emptyProvider1193("or-free", "or-free")
		a1 := agent1193(t, dir, p1)
		if _, err := a1.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("first call: want response, got %v", err)
		}
		// Fresh process simulation: new Agent, same DataDir/route.
		p2 := emptyProvider1193("or-free", "or-free")
		a2 := agent1193(t, dir, p2)
		if _, err := a2.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err == nil {
			t.Fatal("fresh agent: want suppressed error so caller degrades")
		}
		if p2.calls() != 0 {
			t.Fatalf("fresh agent provider calls = %d, want 0 (persisted suppression, no burn)", p2.calls())
		}
	})

	t.Run("route fingerprint change re-probes", func(t *testing.T) {
		dir := t.TempDir()
		a1 := agent1193(t, dir, emptyProvider1193("or-free", "or-free"))
		_, _ = a1.runSideCall(context.Background(), SideTaskCompaction, sideReq1187(), nil)
		p2 := emptyProvider1193("other", "text-model")
		a2 := agent1193(t, dir, p2)
		if _, err := a2.runSideCall(context.Background(), SideTaskCompaction, sideReq1187(), nil); err != nil {
			t.Fatalf("route changed: want re-probe response, got %v", err)
		}
		if p2.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1", p2.calls())
		}
	})

	t.Run("expired persisted entry re-probes once", func(t *testing.T) {
		dir := t.TempDir()
		a1 := agent1193(t, dir, emptyProvider1193("or-free", "or-free"))
		a1.sideCallBreakerCooldown1183 = time.Millisecond
		_, _ = a1.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil)
		time.Sleep(5 * time.Millisecond)
		p2 := emptyProvider1193("or-free", "or-free")
		a2 := agent1193(t, dir, p2)
		if _, err := a2.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("expired: want re-probe response, got %v", err)
		}
		if p2.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1", p2.calls())
		}
	})

	t.Run("usable success clears persisted entry", func(t *testing.T) {
		dir := t.TempDir()
		a1 := agent1193(t, dir, emptyProvider1193("or-free", "or-free"))
		_, _ = a1.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil)
		a1.noteSideCallResult1183(SideTaskSelector, `["prefer-brevity"]`, nil)
		p2 := emptyProvider1193("or-free", "or-free")
		a2 := agent1193(t, dir, p2)
		if _, err := a2.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("after clear: want response, got %v", err)
		}
		if p2.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1", p2.calls())
		}
	})

	t.Run("extraction empty never persists", func(t *testing.T) {
		dir := t.TempDir()
		a1 := agent1193(t, dir, emptyProvider1193("or-free", "or-free"))
		_, _ = a1.runSideCall(context.Background(), SideTaskExtraction, sideReq1187(), nil)
		p2 := emptyProvider1193("or-free", "or-free")
		a2 := agent1193(t, dir, p2)
		if _, err := a2.runSideCall(context.Background(), SideTaskExtraction, sideReq1187(), nil); err != nil {
			t.Fatalf("extraction: want response, got %v", err)
		}
		if p2.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1", p2.calls())
		}
	})

	t.Run("corrupt state file fails open", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "side-breaker.json"), []byte("{nope"), 0o600); err != nil {
			t.Fatal(err)
		}
		p := emptyProvider1193("or-free", "or-free")
		a := agent1193(t, dir, p)
		if _, err := a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("corrupt state: want fail-open response, got %v", err)
		}
		if p.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1", p.calls())
		}
	})
}
