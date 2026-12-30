package core

// P1 tool-result budget + P2 fail-loop guard (plan P1-P6,
// muse-notes 874bd77). Seams: Agent.Run with a scripted provider
// and registered stub tools — the same public boundary the loop
// serves in production. Expected budgets are literals from the
// plan ruling (per-step aggregate 64 KiB, per-turn aggregate
// 192 KiB at the default 256 KiB per-result cap), not recomputed
// from the implementation's constants.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// bigResultTool returns a caller-sized run of one marker byte, so
// a test can tell exactly which result was admitted and how much
// of it survived. Registered as "datetime" (safe class, non-dedupable, no per-tool result cap:
// parallel-safe, no per-tool registry cap below the global one).
type bigResultTool struct{ calls atomic.Int32 }

func (*bigResultTool) Name() string        { return "datetime" }
func (*bigResultTool) Description() string { return "big result stub" }
func (*bigResultTool) RiskClass() permissions.Class {
	return permissions.ClassSafe
}
func (*bigResultTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "datetime", Description: "big result stub", Parameters: map[string]any{"type": "object"}}
}
func (b *bigResultTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	b.calls.Add(1)
	var p struct {
		N int    `json:"n"`
		M string `json:"m"`
	}
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	if p.M == "" {
		p.M = "x"
	}
	return strings.Repeat(p.M, p.N), nil
}

// flakyTool fails or succeeds per its arguments and counts
// executions, so a test can prove the guard refused a call
// instead of executing it. Registered as process_list
// (non-dedupable): fail-loop fixtures need identical successes
// to execute, which calculator no longer does.
type flakyTool struct {
	// name overrides the registered name (default process_list).
	name  string
	calls atomic.Int32
	// script, when set, decides failure per execution number
	// (1-based); past its end the args decide.
	script []bool
}

func (f *flakyTool) Name() string {
	if f.name != "" {
		return f.name
	}
	return "process_list"
}
func (*flakyTool) Description() string { return "flaky stub" }
func (*flakyTool) RiskClass() permissions.Class {
	return permissions.ClassSafe
}
func (f *flakyTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: f.Name(), Description: "flaky stub", Parameters: map[string]any{"type": "object"}}
}
func (f *flakyTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	n := int(f.calls.Add(1))
	if n <= len(f.script) {
		if f.script[n-1] {
			return "", errors.New("boom exploded")
		}
		return "ok result", nil
	}
	var p struct {
		Fail bool `json:"fail"`
	}
	_ = json.Unmarshal(args, &p)
	if p.Fail {
		return "", errors.New("boom exploded")
	}
	return "ok result", nil
}

func budgetTestAgent(t *testing.T, p model.Provider, tool tools.Tool) (*Agent, *fakeStore, string) {
	t.Helper()
	cfg := testConfig(40)
	dataDir := t.TempDir()
	cfg.DataDir = dataDir
	reg := tools.NewRegistry()
	if err := reg.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	mem := newFakeStore()
	return newTestAgent(t, cfg, p, reg, mem), mem, dataDir
}

func toolMessageBytes(mem *fakeStore) (total int, texts []string) {
	for _, m := range toolResults(mem) {
		total += len(m.Content)
		texts = append(texts, m.Content)
	}
	return total, texts
}

// P1 step aggregate: four 32 KiB results in one step (128 KiB
// total) must be admitted under the 64 KiB step budget (plus one
// bounded notice per truncated result), the overflow persisted
// to disk in full, and the model told where it went.
func TestToolBudgetStepAggregateCapsParallelResults(t *testing.T) {
	tool := &bigResultTool{}
	batch := batchResponse(
		model.ToolCall{ID: "c1", Name: "datetime", Arguments: `{"n":32768,"m":"a"}`},
		model.ToolCall{ID: "c2", Name: "datetime", Arguments: `{"n":32768,"m":"b"}`},
		model.ToolCall{ID: "c3", Name: "datetime", Arguments: `{"n":32768,"m":"c"}`},
		model.ToolCall{ID: "c4", Name: "datetime", Arguments: `{"n":32768,"m":"d"}`},
	)
	prov := scriptedBatchProvider(batch)
	a, mem, dataDir := budgetTestAgent(t, prov, tool)

	var finished *ProgressEvent
	_, err := a.RunWithEventHandler(context.Background(), "read four big things", func(ev ProgressEvent) {
		if ev.Kind == EventTurnFinished {
			e := ev
			finished = &e
		}
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	total, texts := toolMessageBytes(mem)
	if len(texts) != 4 {
		t.Fatalf("tool messages = %d, want 4", len(texts))
	}
	// 64 KiB budget + at most ~512 bytes of notice per result.
	if total > 65536+4*512 {
		t.Errorf("admitted tool bytes in one step = %d, want <= %d", total, 65536+4*512)
	}
	if total < 32768 {
		t.Errorf("admitted tool bytes = %d, want at least the first full result", total)
	}
	// First result fits whole; a later one carries the budget
	// notice naming a persisted file.
	if texts[0] != strings.Repeat("a", 32768) {
		t.Errorf("first result altered: len=%d", len(texts[0]))
	}
	noticeFound := false
	for _, txt := range texts[1:] {
		if strings.Contains(txt, "tool-result budget") && strings.Contains(txt, filepath.Join(dataDir, "tool-results")) {
			noticeFound = true
		}
	}
	if !noticeFound {
		t.Errorf("no budget notice with persisted path in %q", texts[1:])
	}
	// Persisted files hold the FULL original results.
	entries, err := os.ReadDir(filepath.Join(dataDir, "tool-results"))
	if err != nil {
		t.Fatalf("ReadDir tool-results: %v", err)
	}
	fullFound := false
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dataDir, "tool-results", e.Name()))
		if err != nil {
			t.Fatalf("ReadFile %s: %v", e.Name(), err)
		}
		if len(b) == 32768 {
			fullFound = true
		}
		if info, _ := e.Info(); info != nil && info.Mode().Perm() != 0o600 {
			t.Errorf("persisted file %s mode = %v, want 0600", e.Name(), info.Mode().Perm())
		}
	}
	if !fullFound {
		t.Errorf("no persisted file holds a full 32768-byte result (%d files)", len(entries))
	}
	if finished == nil {
		t.Fatal("no TurnFinished event")
	}
	if finished.ToolBytesSaved <= 0 {
		t.Errorf("ToolBytesSaved = %d, want > 0", finished.ToolBytesSaved)
	}
	// Saved + admitted accounts for the original 128 KiB (notice
	// bytes make admitted slightly larger than the kept content).
	if finished.ToolBytesSaved+total < 131072 || finished.ToolBytesSaved+total > 131072+4*512 {
		t.Errorf("saved(%d)+admitted(%d) does not account for 131072 original bytes", finished.ToolBytesSaved, total)
	}
	if finished.ToolCapHits == 0 {
		t.Errorf("ToolCapHits = 0, want budget truncations counted (typed flag)")
	}
}

// P1 turn aggregate: 60 KiB per step across many steps must stop
// growing the prompt at the 192 KiB turn budget.
func TestToolBudgetTurnAggregateBoundsPromptGrowth(t *testing.T) {
	tool := &bigResultTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 6 {
			return toolCallResponse(fmt.Sprintf("c%d", call), "datetime",
				fmt.Sprintf(`{"n":61440,"m":%q}`, string(rune('a'+call)))), nil
		}
		return textResponse("done"), nil
	}}
	a, mem, _ := budgetTestAgent(t, prov, tool)
	if _, err := a.Run(context.Background(), "keep reading"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	total, texts := toolMessageBytes(mem)
	if len(texts) != 6 {
		t.Fatalf("tool messages = %d, want 6", len(texts))
	}
	if total > 196608+6*512 {
		t.Errorf("admitted tool bytes in turn = %d, want <= %d", total, 196608+6*512)
	}
	// The last result is preview/notice only, not 60 KiB.
	if len(texts[5]) > 4096 {
		t.Errorf("last result len = %d, want a bounded preview once the turn budget is spent", len(texts[5]))
	}
	if !strings.Contains(texts[5], "tool-result budget") {
		t.Errorf("last result missing budget notice: %.200q", texts[5])
	}
}

// P1 under budget: small results are byte-identical, nothing is
// persisted, nothing is counted as saved.
func TestToolBudgetUnderBudgetUntouched(t *testing.T) {
	tool := &bigResultTool{}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "datetime", Arguments: `{"n":100,"m":"z"}`},
	))
	a, mem, dataDir := budgetTestAgent(t, prov, tool)
	var finished *ProgressEvent
	if _, err := a.RunWithEventHandler(context.Background(), "small", func(ev ProgressEvent) {
		if ev.Kind == EventTurnFinished {
			e := ev
			finished = &e
		}
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	_, texts := toolMessageBytes(mem)
	if len(texts) != 1 || texts[0] != strings.Repeat("z", 100) {
		t.Errorf("small result altered: %q", texts)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "tool-results")); !os.IsNotExist(err) {
		t.Errorf("tool-results dir created for an under-budget turn (err=%v)", err)
	}
	if finished == nil || finished.ToolBytesSaved != 0 {
		t.Errorf("ToolBytesSaved = %v, want 0", finished)
	}
}

// P1 persist failure is fail-open: the result is still bounded,
// and the notice must not claim a path that does not exist.
func TestToolBudgetPersistFailureStillBounds(t *testing.T) {
	tool := &bigResultTool{}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "datetime", Arguments: `{"n":32768,"m":"a"}`},
		model.ToolCall{ID: "c2", Name: "datetime", Arguments: `{"n":32768,"m":"b"}`},
		model.ToolCall{ID: "c3", Name: "datetime", Arguments: `{"n":32768,"m":"c"}`},
	))
	a, mem, dataDir := budgetTestAgent(t, prov, tool)
	// Block persistence: tool-results exists as a regular file.
	if err := os.WriteFile(filepath.Join(dataDir, "tool-results"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(context.Background(), "big"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	total, texts := toolMessageBytes(mem)
	if total > 65536+3*512 {
		t.Errorf("admitted = %d, want bounded despite persist failure", total)
	}
	for _, txt := range texts {
		if strings.Contains(txt, filepath.Join(dataDir, "tool-results")+string(filepath.Separator)) {
			t.Errorf("notice claims a persisted path that was never written: %.200q", txt)
		}
	}
}

// P2: the same tool with identical arguments failing twice, then
// attempted a third time, stops the turn honestly: the third
// call never executes, Run returns a typed fail-loop error
// naming the tool, and the turn's tool-error count keeps the
// outcome from ever reading ok.
func TestFailLoopGuardStopsIdenticalFailures(t *testing.T) {
	tool := &flakyTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		return toolCallResponse(fmt.Sprintf("c%d", call), "process_list", `{"fail":true,"x":1}`), nil
	}}
	a, mem, _ := budgetTestAgent(t, prov, tool)
	var finished *ProgressEvent
	_, err := a.RunWithEventHandler(context.Background(), "do it", func(ev ProgressEvent) {
		if ev.Kind == EventTurnFinished {
			e := ev
			finished = &e
		}
	})
	if err == nil {
		t.Fatal("Run succeeded, want fail-loop stop")
	}
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("error = %v (%T), want *FailLoopError", err, err)
	}
	if loopErr.Tool != "process_list" {
		t.Errorf("FailLoopError.Tool = %q, want process_list", loopErr.Tool)
	}
	if !strings.Contains(err.Error(), "boom exploded") {
		t.Errorf("error does not carry the last failure: %v", err)
	}
	if got := tool.calls.Load(); got != 2 {
		t.Errorf("tool executed %d times, want exactly 2 (third refused)", got)
	}
	if finished == nil || finished.Err == nil {
		t.Errorf("TurnFinished.Err = %v, want the fail-loop error", finished)
	}
	if finished.ToolErrors < 2 {
		t.Errorf("ToolErrors = %d, want >= 2 so outcome is never ok", finished.ToolErrors)
	}
	// History linkage: every requested call has a result,
	// including the refused one.
	if got := len(toolResults(mem)); got != 3 {
		t.Errorf("tool results in history = %d, want 3", got)
	}
}

// P2: different arguments after a failure are a new attempt, not
// a loop — the turn proceeds and can succeed.
func TestFailLoopGuardAllowsDifferentArgs(t *testing.T) {
	tool := &flakyTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("c1", "process_list", `{"fail":true,"x":1}`), nil
		case 2:
			return toolCallResponse("c2", "process_list", `{"fail":true,"x":2}`), nil
		case 3:
			return toolCallResponse("c3", "process_list", `{"fail":false,"x":3}`), nil
		}
		return textResponse("recovered"), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	out, err := a.Run(context.Background(), "try")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "recovered" {
		t.Errorf("out = %q, want recovered", out)
	}
	if got := tool.calls.Load(); got != 3 {
		t.Errorf("tool executed %d times, want 3", got)
	}
}

// P2: argument identity is canonical — key order does not make
// a repeated failure a different call.
func TestFailLoopGuardCanonicalArgs(t *testing.T) {
	tool := &flakyTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("c1", "process_list", `{"fail":true,"x":1}`), nil
		case 2:
			return toolCallResponse("c2", "process_list", `{"x":1,"fail":true}`), nil
		}
		return textResponse("should not reach"), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	prov.chatFn = func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("c1", "process_list", `{"fail":true,"x":1}`), nil
		case 2:
			return toolCallResponse("c2", "process_list", `{"x":1,"fail":true}`), nil
		case 3:
			return toolCallResponse("c3", "process_list", `{"fail":true,"x":1}`), nil
		}
		return textResponse("done"), nil
	}
	_, err := a.Run(context.Background(), "try")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("err = %v, want FailLoopError (canonical args must match across key order)", err)
	}
	if got := tool.calls.Load(); got != 2 {
		t.Errorf("tool executed %d times, want 2", got)
	}
}

// P2: a success with identical arguments resets the count —
// fail, succeed, fail, answer is recovery, not a loop.
func TestFailLoopGuardSuccessResets(t *testing.T) {
	tool := &flakyTool{script: []bool{true, false, true}}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 3 {
			return toolCallResponse(fmt.Sprintf("c%d", call), "process_list", `{"x":1}`), nil
		}
		return textResponse("recovered"), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	out, err := a.Run(context.Background(), "try")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "recovered" {
		t.Errorf("out = %q, want recovered", out)
	}
	if got := tool.calls.Load(); got != 3 {
		t.Errorf("tool executed %d times, want 3", got)
	}
}
