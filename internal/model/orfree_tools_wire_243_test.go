package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// r243 lane C: auto-compaction side calls carry no tools, so the
// wire omitted `tools` entirely (toOpenAITools(nil)=nil +
// omitempty) and the or-free aggregator 400'd on the missing
// tools array while history pressure sat at 93-100%. The or-free
// provider must send an explicit empty array on no-tool
// requests; every other provider's wire stays byte-identical
// (field absent), and tool turns are unchanged for all.

func wireBytes(t *testing.T, p *openAIProvider, req ChatRequest) string {
	t.Helper()
	b, err := json.Marshal(p.buildRequest(req, false))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOrFreeNoToolRequestSendsEmptyToolsArray(t *testing.T) {
	// Compaction side-call shape: messages + cap + temperature,
	// no tools (internal/core defaultCompactionSummariser).
	temp := 0.0
	req := ChatRequest{
		Messages: []Message{
			{Role: "system", Content: "You summarise conversations into compact memories."},
			{Role: "user", Content: "Summarise..."},
		},
		MaxTokens:   800,
		Temperature: &temp,
	}
	p := &openAIProvider{name: "or-free", cfg: ProviderConfig{Model: "or-free"}}
	got := wireBytes(t, p, req)
	if !strings.Contains(got, `"tools":[]`) {
		t.Errorf("or-free no-tool wire = %s, want explicit \"tools\":[]", got)
	}
	// Streaming shares buildRequest; pin it too.
	b, err := json.Marshal(p.buildRequest(req, true))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"tools":[]`) {
		t.Errorf("or-free no-tool stream wire = %s, want explicit \"tools\":[]", b)
	}
}

func TestNonOrFreeNoToolRequestOmitsTools(t *testing.T) {
	req := ChatRequest{
		Messages:  []Message{{Role: "user", Content: "hi"}},
		MaxTokens: 800,
	}
	for _, name := range []string{"", "deepseek", "openrouter", "custom"} {
		p := &openAIProvider{name: name, cfg: ProviderConfig{Model: "some-model"}}
		got := wireBytes(t, p, req)
		if strings.Contains(got, `"tools"`) {
			t.Errorf("provider %q no-tool wire = %s, want tools field absent (byte-identical)", p.Name(), got)
		}
	}
}

func TestToolTurnWireUnchangedForOrFreeAndOthers(t *testing.T) {
	req := ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools: []ToolDefinition{{
			Name:        "shell_exec",
			Description: "run a command",
			Parameters:  map[string]any{"type": "object"},
		}},
	}
	wantTools := `"tools":[{"type":"function","function":{"name":"shell_exec","description":"run a command","parameters":{"type":"object"}}}]`
	for _, name := range []string{"or-free", "deepseek", ""} {
		p := &openAIProvider{name: name, cfg: ProviderConfig{Model: "some-model"}}
		got := wireBytes(t, p, req)
		if !strings.Contains(got, wantTools) {
			t.Errorf("provider %q tool wire = %s, want tools array %s", p.Name(), got, wantTools)
		}
	}
}
