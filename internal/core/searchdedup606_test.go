package core

// r606 lane A searchdedup606 (claim 31b51180): identical tool_search
// repeats must dedup like the r221 bulk reads. Seam: Agent.Run with
// scripted provider + stub tools (dedup221 harness).

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestSearchDedup606IdenticalRepeatNotReexecuted(t *testing.T) {
	tool := &dedupStubTool{name: "tool_search", size: 200}
	var calls []model.ToolCall
	for i := 0; i < 3; i++ {
		calls = append(calls, model.ToolCall{ID: string(rune('a' + i)), Name: "tool_search", Arguments: `{"query":"screenshot"}`})
	}
	a, mem := dedupAgent(t, stepProvider(calls...), tool)
	out, err := a.Run(context.Background(), "take a screenshot")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil (dedup is not a failure)", out, err)
	}
	if got := tool.calls.Load(); got != 1 {
		t.Fatalf("tool_search executed %d times, want 1", got)
	}
	_, texts := toolMessageBytes(mem)
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "already called with identical arguments") {
		t.Fatalf("no dedup stub in tool results: %q", joined)
	}
}

func TestSearchDedup606DifferentKeywordExecutes(t *testing.T) {
	tool := &dedupStubTool{name: "tool_search", size: 200}
	calls := []model.ToolCall{
		{ID: "a", Name: "tool_search", Arguments: `{"query":"screenshot"}`},
		{ID: "b", Name: "tool_search", Arguments: `{"query":"cron"}`},
	}
	a, _ := dedupAgent(t, stepProvider(calls...), tool)
	out, err := a.Run(context.Background(), "schedule and screenshot")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil", out, err)
	}
	if got := tool.calls.Load(); got != 2 {
		t.Fatalf("tool_search executed %d times, want 2 (different keyword)", got)
	}
}

func TestSearchDedup606StateChangeClearsStub(t *testing.T) {
	search := &dedupStubTool{name: "tool_search", size: 200}
	// process_list: a non-dedupable success is the state change
	// that clears the stub (calculator no longer qualifies: it
	// is dedupable and changes no state).
	proc := &dedupStubTool{name: "process_list", size: 10}
	calls := []model.ToolCall{
		{ID: "a", Name: "tool_search", Arguments: `{"query":"screenshot"}`},
		{ID: "b", Name: "process_list", Arguments: `{}`},
		{ID: "c", Name: "tool_search", Arguments: `{"query":"screenshot"}`},
	}
	a, _ := dedupAgent(t, stepProvider(calls...), search, proc)
	out, err := a.Run(context.Background(), "compute then screenshot")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil", out, err)
	}
	if got := search.calls.Load(); got != 2 {
		t.Fatalf("tool_search executed %d times, want 2 (intervening success clears dedup)", got)
	}
}

func TestSearchDedup606SetMembership(t *testing.T) {
	if !dedupableTool("tool_search") || !dedupableTool(" Tool_Search ") {
		t.Fatal("tool_search must be dedupable (folded name)")
	}
	// skill: identical load after skill-end must re-activate.
	// Polling reads legitimately repeat.
	for _, name := range []string{"skill", "process_list", "cron_list", "task_list", "subagent_result", "browser", "shell_exec"} {
		if dedupableTool(name) {
			t.Fatalf("%s must stay non-dedupable", name)
		}
	}
}
