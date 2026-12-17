package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// r391 lane B: the tool-free final (core forceFinalStep) strips tool
// definitions but keeps assistant tool_calls + role:"tool" history.
// Strict OpenAI-compatible upstreams 400 on tool artifacts with no
// matching tools definitions, and freepool/failover re-send the same
// shape to every leg (Atlas 2026-12-18: glm-5.3:free 429, fallback
// 400 on tool-free final). The wire must flatten tool history to
// plain text when no tools are defined; tool-using requests and
// history-free tool-free requests stay byte-identical.

func toolHistory391() []Message {
	return []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "open the page and tell me the title"},
		{Role: "assistant", Content: "", ToolCalls: []ToolCall{
			{ID: "call_1", Name: "browser_navigate", Arguments: `{"url":"https://example.com"}`},
		}},
		{Role: "tool", ToolCallID: "call_1", Content: "navigated: Example Domain"},
		{Role: "user", Content: "answer now with what you have"},
	}
}

func TestToolFreeFinalFlattensToolHistory391(t *testing.T) {
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"m","choices":[{"message":{"role":"assistant","content":"Example Domain"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`))
	}))
	defer srv.Close()
	for _, name := range []string{"openrouter", "or-free", "deepseek"} {
		p := &openAIProvider{name: name, cfg: ProviderConfig{Model: "some-model", BaseURL: srv.URL}}
		resp, err := p.Chat(context.Background(), ChatRequest{Messages: toolHistory391()})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if resp.Message.Content != "Example Domain" {
			t.Fatalf("%s: content %q", name, resp.Message.Content)
		}
		got := string(body)
		for _, banned := range []string{`"tool_calls"`, `"tool_call_id"`, `"role":"tool"`} {
			if strings.Contains(got, banned) {
				t.Errorf("%s tool-free wire contains %s: %s", name, banned, got)
			}
		}
		// Evidence preserved as text: call name, arguments, result.
		for _, want := range []string{"browser_navigate", "example.com", "navigated: Example Domain"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s tool-free wire lost %q: %s", name, want, got)
			}
		}
		if name == "or-free" && !strings.Contains(got, `"tools":[]`) {
			t.Errorf("or-free r243 empty tools array lost: %s", got)
		}
		if name != "or-free" && strings.Contains(got, `"tools"`) {
			t.Errorf("%s tool-free wire gained tools field: %s", name, got)
		}
	}
}

func TestToolUsingAndHistoryFreeWireUnchanged391(t *testing.T) {
	// Tool-using: tool_calls/tool role/tools all present verbatim.
	p := &openAIProvider{name: "openrouter", cfg: ProviderConfig{Model: "m"}}
	req := ChatRequest{
		Messages: toolHistory391(),
		Tools: []ToolDefinition{{Name: "browser_navigate", Description: "nav",
			Parameters: map[string]any{"type": "object"}}},
	}
	got := wireBytes(t, p, req)
	for _, want := range []string{`"tool_calls"`, `"role":"tool"`, `"tools":[{`} {
		if !strings.Contains(got, want) {
			t.Errorf("tool-using wire lost %s: %s", want, got)
		}
	}
	// History-free tool-free (compaction shape): exact historic bytes.
	req2 := ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}, MaxTokens: 800}
	want := `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":800}`
	if got := wireBytes(t, p, req2); got != want {
		t.Errorf("history-free tool-free wire = %s, want byte-identical %s", got, want)
	}
	// Anthropic + Ollama seams: no tool_use/tool_result/tool_calls
	// blocks on a tool-free request with tool history.
	ap := &anthropicProvider{cfg: ProviderConfig{Model: "m"}}
	ab, err := ap.buildRequest(ChatRequest{Messages: toolHistory391()}, false)
	if err != nil {
		t.Fatal(err)
	}
	aj, _ := json.Marshal(ab)
	for _, banned := range []string{`"tool_use"`, `"tool_result"`} {
		if strings.Contains(string(aj), banned) {
			t.Errorf("anthropic tool-free wire contains %s: %s", banned, aj)
		}
	}
	if !strings.Contains(string(aj), "navigated: Example Domain") {
		t.Errorf("anthropic tool-free wire lost result: %s", aj)
	}
	op := &ollamaProvider{cfg: ProviderConfig{Model: "m"}}
	ob, err := op.buildRequest(ChatRequest{Messages: toolHistory391()}, false)
	if err != nil {
		t.Fatal(err)
	}
	oj, _ := json.Marshal(ob)
	if strings.Contains(string(oj), `"tool_calls"`) || strings.Contains(string(oj), `"role":"tool"`) {
		t.Errorf("ollama tool-free wire keeps tool artifacts: %s", oj)
	}
	if !strings.Contains(string(oj), "navigated: Example Domain") {
		t.Errorf("ollama tool-free wire lost result: %s", oj)
	}
}
