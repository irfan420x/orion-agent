package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
)

// r1197: sidefirst1196 option 1 — the deterministic-trip
// cooldown (5m) is shorter than real inter-run gaps (23m,
// 7m42s deploy->turn), so every fresh CLI process re-burned
// ~12.5k side tokens. Lengthen to 60m; in-memory and persisted
// expiry are the same value, so both move together. Transient
// errors still never trip.

func TestSideBreakerCooldown60m1197(t *testing.T) {
	t.Run("persisted until at least trip+55m, fresh agent suppressed zero calls", func(t *testing.T) {
		dir := t.TempDir()
		p1 := emptyProvider1193("or-free", "or-free")
		a1 := agent1193(t, dir, p1)
		trip := time.Now()
		if _, err := a1.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("first call: want response, got %v", err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "side-breaker.json"))
		if err != nil {
			t.Fatalf("persisted state: %v", err)
		}
		var state struct {
			Entries map[string]struct {
				Until time.Time `json:"until"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(data, &state); err != nil {
			t.Fatalf("persisted state parse: %v", err)
		}
		entry, ok := state.Entries[SideTaskSelector]
		if !ok {
			t.Fatal("persisted state: no selector entry")
		}
		// Literal bound from the spec (60m cooldown), not
		// recomputed from the production constant.
		if entry.Until.Before(trip.Add(55 * time.Minute)) {
			t.Fatalf("persisted until %s is before trip+55m %s (cooldown too short)",
				entry.Until.Format(time.RFC3339), trip.Add(55*time.Minute).Format(time.RFC3339))
		}
		p2 := emptyProvider1193("or-free", "or-free")
		a2 := agent1193(t, dir, p2)
		if _, err := a2.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err == nil {
			t.Fatal("fresh agent: want suppressed error so caller degrades")
		}
		if p2.calls() != 0 {
			t.Fatalf("fresh agent provider calls = %d, want 0", p2.calls())
		}
	})

	t.Run("route change re-probes", func(t *testing.T) {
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

	t.Run("expired persisted entry re-probes", func(t *testing.T) {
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

	t.Run("usable success clears", func(t *testing.T) {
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

	t.Run("extraction empty never trips", func(t *testing.T) {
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

	t.Run("transient error never trips", func(t *testing.T) {
		dir := t.TempDir()
		p := &namedProvider1193{
			fakeProvider: &fakeProvider{chatFn: func(int, model.ChatRequest) (*model.ChatResponse, error) {
				return nil, errors.New("429 rate limited")
			}},
			name: "or-free", model: "or-free",
		}
		a := agent1193(t, dir, p)
		_, _ = a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil)
		_, _ = a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil)
		if p.calls() != 2 {
			t.Fatalf("provider calls = %d, want 2 (transient never suppresses)", p.calls())
		}
		if _, err := os.Stat(filepath.Join(dir, "side-breaker.json")); !os.IsNotExist(err) {
			t.Fatalf("transient error must not persist suppression, stat err = %v", err)
		}
	})
}
