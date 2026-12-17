package core

// Round 290 browser-first: alternating screenshot->ground with unchanged
// evidence and no intervening action is a no-progress loop. Before this
// slice only the capture quota (15/turn, 150 full) bounded it, burning a
// prompt+image resend per step. Seam: Agent.Run with scripted provider +
// stub observation tools returning volatile-field JSON (snapshot_id,
// taken_at, file path differ per call; evidence identical).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

type obsStubTool struct {
	name    string
	calls   atomic.Int32
	changed atomic.Bool // evidence changes on every call when set
}

func (s *obsStubTool) Name() string                 { return s.name }
func (s *obsStubTool) Description() string          { return "obs stub" }
func (s *obsStubTool) RiskClass() permissions.Class { return permissions.ClassNetwork }
func (s *obsStubTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: s.name, Description: "obs stub", Parameters: map[string]any{"type": "object"}}
}
func (s *obsStubTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	n := s.calls.Add(1)
	window := "Firefox - YouTube"
	if s.changed.Load() {
		window = fmt.Sprintf("Firefox - video %d", n)
	}
	if s.name == "ground" {
		return fmt.Sprintf(`{"snapshot_id":"snap-%d","taken_at":"2026-12-17T21:00:%02d+08:00","tree_walk_ms":%d,"focused_window":{"app":"firefox","title":%q},"elements":[{"id":1,"name":"Play"}],"coverage":"grounded"}`,
			n, n, 100+n, window), nil
	}
	return fmt.Sprintf(`{"file":"/tmp/capture-%d.png","size_bytes":%d,"width":1920,"height":1080,"focused_window":%q,"vision_route":"main"}`,
		n, 50000+n, window), nil
}

func obsAgent(t *testing.T, p model.Provider, regTools ...tools.Tool) (*Agent, *fakeStore) {
	t.Helper()
	cfg := testConfig(40)
	cfg.DataDir = t.TempDir()
	reg := tools.NewRegistry()
	for _, tool := range regTools {
		if err := reg.Register(tool); err != nil {
			t.Fatalf("Register %s: %v", tool.Name(), err)
		}
	}
	mem := newFakeStore()
	return newTestAgent(t, cfg, p, reg, mem), mem
}

func obsCall(id, name string) model.ToolCall {
	return model.ToolCall{ID: id, Name: name, Arguments: `{}`}
}

// Two unchanged screenshot+ground cycles execute; the next observation is
// refused with a steering stub (not executed, not a failure), and acting
// (input) afterwards resets the guard so observing works again.
func TestObsLoopAlternatingUnchangedRefusedThenActionResets(t *testing.T) {
	shot := &obsStubTool{name: "screenshot"}
	ground := &obsStubTool{name: "ground"}
	input := &dedupStubTool{name: "input", size: 10, class: permissions.ClassDestructive}
	a, mem := obsAgent(t, stepProvider(
		obsCall("1", "screenshot"), obsCall("2", "ground"),
		obsCall("3", "screenshot"), obsCall("4", "ground"),
		obsCall("5", "screenshot"), // refused: stub, no execution
		model.ToolCall{ID: "6", Name: "input", Arguments: `{"op":"click","x":1,"y":2}`},
		obsCall("7", "screenshot"), // executes again after progress
	), shot, ground, input)
	out, err := a.Run(context.Background(), "play the video")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil (first refusal is a stub, not a failure)", out, err)
	}
	if got := shot.calls.Load(); got != 3 {
		t.Fatalf("screenshot executed %d times, want 3 (2 cycles + 1 after input; refused repeat must not execute)", got)
	}
	if got := ground.calls.Load(); got != 2 {
		t.Fatalf("ground executed %d times, want 2", got)
	}
	_, texts := toolMessageBytes(mem)
	if len(texts) != 7 {
		t.Fatalf("tool results = %d, want 7 (linkage complete)", len(texts))
	}
	if !strings.Contains(texts[4], "no-progress") || !strings.Contains(texts[4], "unchanged") {
		t.Fatalf("refused result = %q, want no-progress unchanged-evidence stub", texts[4])
	}
}

// Stubborn alternation after the stub trips the typed loop error and ends
// the turn instead of burning to capture quota / ceiling.
func TestObsLoopStubbornAlternationTrips(t *testing.T) {
	shot := &obsStubTool{name: "screenshot"}
	ground := &obsStubTool{name: "ground"}
	a, _ := obsAgent(t, stepProvider(
		obsCall("1", "screenshot"), obsCall("2", "ground"),
		obsCall("3", "screenshot"), obsCall("4", "ground"),
		obsCall("5", "screenshot"), // stub
		obsCall("6", "ground"),     // trips
		obsCall("7", "screenshot"), // never reached
	), shot, ground)
	_, err := a.Run(context.Background(), "play the video")
	var loopErr *FailLoopError
	if err == nil || !strings.Contains(err.Error(), "observation loop") {
		t.Fatalf("Run err = %v, want observation-loop FailLoopError", err)
	}
	if !errors.As(err, &loopErr) || !loopErr.ObservationLoop {
		t.Fatalf("err = %#v, want FailLoopError{ObservationLoop:true}", err)
	}
	if shot.calls.Load() != 2 || ground.calls.Load() != 2 {
		t.Fatalf("executions shot=%d ground=%d, want 2/2 (refusals never execute)", shot.calls.Load(), ground.calls.Load())
	}
}

// Changed evidence is progress: alternating observations of a changing
// screen are not refused.
func TestObsLoopChangedEvidenceNotRefused(t *testing.T) {
	shot := &obsStubTool{name: "screenshot"}
	ground := &obsStubTool{name: "ground"}
	shot.changed.Store(true)
	ground.changed.Store(true)
	a, _ := obsAgent(t, stepProvider(
		obsCall("1", "screenshot"), obsCall("2", "ground"),
		obsCall("3", "screenshot"), obsCall("4", "ground"),
		obsCall("5", "screenshot"), obsCall("6", "ground"),
	), shot, ground)
	if _, err := a.Run(context.Background(), "watch it load"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if shot.calls.Load() != 3 || ground.calls.Load() != 3 {
		t.Fatalf("executions shot=%d ground=%d, want 3/3 (changed evidence)", shot.calls.Load(), ground.calls.Load())
	}
}
