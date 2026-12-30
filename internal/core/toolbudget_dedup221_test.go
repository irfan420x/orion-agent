package core

// Round 221 token+tool-choice: identical SUCCESSFUL read-only bulk
// calls in one turn must not re-execute or re-append their full
// result (Atlas CLI evidence: file_list x5, 68,801-token ceiling,
// no launch). Seam: Agent.Run with scripted provider + stub tools.

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

type dedupStubTool struct {
	name  string
	calls atomic.Int32
	size  int
	class permissions.Class
}

func (s *dedupStubTool) Name() string                 { return s.name }
func (s *dedupStubTool) Description() string          { return "dedup stub" }
func (s *dedupStubTool) RiskClass() permissions.Class { return s.class }
func (s *dedupStubTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: s.name, Description: "dedup stub", Parameters: map[string]any{"type": "object"}}
}
func (s *dedupStubTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	s.calls.Add(1)
	n := s.size
	if n == 0 {
		n = 8000
	}
	return strings.Repeat("x", n), nil
}

func dedupAgent(t *testing.T, p model.Provider, stubs ...*dedupStubTool) (*Agent, *fakeStore) {
	t.Helper()
	cfg := testConfig(40)
	cfg.DataDir = t.TempDir()
	reg := tools.NewRegistry()
	for _, s := range stubs {
		if err := reg.Register(s); err != nil {
			t.Fatalf("Register %s: %v", s.name, err)
		}
	}
	mem := newFakeStore()
	return newTestAgent(t, cfg, p, reg, mem), mem
}

// stepProvider issues one scripted call per provider step, then done.
func stepProvider(calls ...model.ToolCall) *fakeProvider {
	return &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call <= len(calls) {
			return batchResponse(calls[call-1]), nil
		}
		return textResponse("done"), nil
	}}
}

func TestDedupIdenticalSuccessNotReexecuted(t *testing.T) {
	tool := &dedupStubTool{name: "file_list"}
	var calls []model.ToolCall
	for i := 0; i < 5; i++ {
		calls = append(calls, model.ToolCall{ID: string(rune('a' + i)), Name: "file_list", Arguments: `{"path":"~/Downloads"}`})
	}
	a, mem := dedupAgent(t, stepProvider(calls...), tool)
	out, err := a.Run(context.Background(), "open the file in Downloads")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil (dedup is not a failure)", out, err)
	}
	if got := tool.calls.Load(); got != 1 {
		t.Fatalf("file_list executed %d times, want 1", got)
	}
	total, texts := toolMessageBytes(mem)
	if len(texts) != 5 {
		t.Fatalf("tool results = %d, want 5 (linkage complete)", len(texts))
	}
	if len(texts[0]) != 8000 {
		t.Fatalf("first result = %d bytes, want full 8000", len(texts[0]))
	}
	for i, txt := range texts[1:] {
		if len(txt) > 400 || !strings.Contains(txt, "already") {
			t.Fatalf("repeat %d result = %d bytes %q, want short already-called stub", i+2, len(txt), txt)
		}
	}
	// Before: 5x8000=40000 appended bytes. After: 8000 + 4 stubs.
	if total > 9600 {
		t.Fatalf("appended tool bytes = %d, want <=9600 (was 40000)", total)
	}
	t.Logf("appended tool bytes before=40000 after=%d", total)
}

func TestDedupClearedByMutatingSuccess(t *testing.T) {
	list := &dedupStubTool{name: "file_list"}
	write := &dedupStubTool{name: "file_write", size: 10, class: permissions.ClassDestructive}
	a, _ := dedupAgent(t, stepProvider(
		model.ToolCall{ID: "1", Name: "file_list", Arguments: `{"path":"/tmp/x"}`},
		model.ToolCall{ID: "2", Name: "file_write", Arguments: `{"path":"/tmp/x/f","content":"hi"}`},
		model.ToolCall{ID: "3", Name: "file_list", Arguments: `{"path":"/tmp/x"}`},
	), list, write)
	if _, err := a.Run(context.Background(), "write then list"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := list.calls.Load(); got != 2 {
		t.Fatalf("file_list executed %d times, want 2 (write clears dedup)", got)
	}
}

func TestDedupNonBulkRepeatUnaffected(t *testing.T) {
	calc := &dedupStubTool{name: "process_list", size: 10}
	a, _ := dedupAgent(t, stepProvider(
		model.ToolCall{ID: "1", Name: "process_list", Arguments: `{"expr":"1+1"}`},
		model.ToolCall{ID: "2", Name: "process_list", Arguments: `{"expr":"1+1"}`},
		model.ToolCall{ID: "3", Name: "process_list", Arguments: `{"expr":"1+1"}`},
	), calc)
	if _, err := a.Run(context.Background(), "calc"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := calc.calls.Load(); got != 3 {
		t.Fatalf("process_list executed %d times, want 3 (not deduped, live state)", got)
	}
}

func TestDedupDifferentArgsNotDeduped(t *testing.T) {
	list := &dedupStubTool{name: "file_list", size: 10}
	a, _ := dedupAgent(t, stepProvider(
		model.ToolCall{ID: "1", Name: "file_list", Arguments: `{"path":"/a"}`},
		model.ToolCall{ID: "2", Name: "file_list", Arguments: `{"path":"/b"}`},
	), list)
	if _, err := a.Run(context.Background(), "list both"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := list.calls.Load(); got != 2 {
		t.Fatalf("file_list executed %d times, want 2", got)
	}
}

func TestDedupIntraWaveIdenticalCalls(t *testing.T) {
	list := &dedupStubTool{name: "file_list"}
	batch := batchResponse(
		model.ToolCall{ID: "1", Name: "file_list", Arguments: `{"path":"~/Downloads"}`},
		model.ToolCall{ID: "2", Name: "file_list", Arguments: `{"path":"~/Downloads"}`},
		model.ToolCall{ID: "3", Name: "file_list", Arguments: `{"path":"~/Downloads"}`},
	)
	a, mem := dedupAgent(t, scriptedBatchProvider(batch), list)
	if _, err := a.Run(context.Background(), "list"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := list.calls.Load(); got != 1 {
		t.Fatalf("file_list executed %d times in one wave, want 1", got)
	}
	if _, texts := toolMessageBytes(mem); len(texts) != 3 {
		t.Fatalf("tool results = %d, want 3", len(texts))
	}
}
