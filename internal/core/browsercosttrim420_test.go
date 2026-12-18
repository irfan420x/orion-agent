package core

// r420 lane A costtrim420: after an interactive (browser) batch,
// the next step offered the full core catalogue (<=4,168 wire
// tok) + revealed browser. That step is answer-or-browser;
// definitions narrow to tool_search + revealed tools. Core
// tools stay reachable: exact tool_search reveals them (tools
// TestSearchDeferredExactCoreReveals420) and toolDefinitions
// must not duplicate a revealed core tool.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

type stubNamedTool420 struct{ name string }

func (s stubNamedTool420) Name() string        { return s.name }
func (s stubNamedTool420) Description() string { return s.name + " stub" }
func (s stubNamedTool420) RiskClass() permissions.Class {
	return permissions.Classify(s.name)
}
func (s stubNamedTool420) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: s.name, Description: s.name + " stub", Parameters: map[string]any{"type": "object"}}
}
func (s stubNamedTool420) Execute(context.Context, json.RawMessage) (string, error) {
	return "ok", nil
}

func TestPostBrowserDefsNarrowed420(t *testing.T) {
	var step2Tools []string
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			r := toolCallResponse("c1", "browser", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion agent","text":"Search"}`)
			r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
			return r, nil
		}
		for _, d := range req.Tools {
			step2Tools = append(step2Tools, d.Name)
		}
		r := textResponse("orion agent at DuckDuckGo")
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	cfg := testConfig(40)
	cfg.DataDir = t.TempDir()
	reg := tools.NewRegistry()
	for _, name := range []string{"shell_exec", "web_search", "file_read", "tool_search"} {
		if err := reg.Register(stubNamedTool420{name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.Register(&browserStubTool289{}); err != nil {
		t.Fatal(err)
	}
	a := newTestAgent(t, cfg, prov, reg, newFakeStore())
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open duckduckgo.com, type orion agent and click Search, tell me the title")
	if err != nil || out != "orion agent at DuckDuckGo" {
		t.Fatalf("run = %q, %v", out, err)
	}
	want := map[string]bool{"tool_search": true, "browser": true}
	if len(step2Tools) != len(want) {
		t.Fatalf("post-browser defs = %v, want tool_search+browser only", step2Tools)
	}
	for _, n := range step2Tools {
		if !want[n] {
			t.Errorf("post-browser defs include core catalogue tool %q", n)
		}
	}
}

func TestRevealedCoreToolNotDuplicated420(t *testing.T) {
	cfg := testConfig(40)
	cfg.DataDir = t.TempDir()
	reg := tools.NewRegistry()
	for _, name := range []string{"web_search", "tool_search"} {
		if err := reg.Register(stubNamedTool420{name}); err != nil {
			t.Fatal(err)
		}
	}
	a := newTestAgent(t, cfg, &fakeProvider{}, reg, newFakeStore())
	a.RestoreRevealedTools([]string{"web_search"})
	count := 0
	for _, d := range a.toolDefinitions() {
		if d.Name == "web_search" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("web_search definitions = %d, want 1", count)
	}
}
