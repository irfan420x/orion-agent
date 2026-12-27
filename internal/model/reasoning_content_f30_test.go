package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// F30: reasoning_content is a provider-private field some adapters
// (DeepSeek thinking mode with tool calls) require echoed back on
// the next request of the SAME turn. It must round-trip through
// those adapters only — never to another provider, and never into
// a serialised Message (persistent history / transcript / log).

const f30Secret = "f30-private-reasoning-fixture"

func f30ToolHistory() []Message {
	return []Message{
		{Role: "user", Content: "run the echo step"},
		{
			Role:                    "assistant",
			Content:                 "",
			ToolCalls:               []ToolCall{{ID: "call-1", Name: "calculator", Arguments: `{"text":"hi"}`}},
			ReasoningContent:        f30Secret,
			ReasoningContentPresent: true,
		},
		{Role: "tool", ToolCallID: "call-1", Content: "calculator:hi"},
	}
}

func f30Request() ChatRequest {
	return ChatRequest{
		Messages: f30ToolHistory(),
		Tools: []ToolDefinition{{
			Name:        "calculator",
			Description: "Echoes the text argument back.",
			Parameters:  map[string]any{"type": "object"},
		}},
	}
}

// TestF30DeepSeekChatReasoningRoundTrip: a fake DeepSeek endpoint
// returns reasoning_content with a tool call; the decoded response
// carries it, and the second (same-turn) request echoes it back on
// the assistant tool-call message. An explicitly empty
// reasoning_content is echoed as present-but-empty, not dropped.
func TestF30DeepSeekChatReasoningRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reasoning string // wire value in the first response
		wantWire  string // exact fragment required in request 2
	}{
		{"non-empty", f30Secret, `"reasoning_content":"` + f30Secret + `"`},
		{"explicitly empty", "", `"reasoning_content":""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				bodies = append(bodies, string(body))
				n := len(bodies)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				if n == 1 {
					fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":%q,"tool_calls":[{"id":"call-1","type":"function","function":{"name":"calculator","arguments":"{\"text\":\"hi\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`, tc.reasoning)
					return
				}
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`)
			}))
			defer srv.Close()

			p := mustProvider(t, "deepseek", srv.URL)
			resp, err := p.Chat(context.Background(), ChatRequest{
				Messages: []Message{{Role: "user", Content: "run the echo step"}},
				Tools:    f30Request().Tools,
			})
			if err != nil {
				t.Fatalf("first Chat: %v", err)
			}
			if resp.Message.ReasoningContent != tc.reasoning || !resp.Message.ReasoningContentPresent {
				t.Fatalf("decoded reasoning = %q present=%v, want %q present=true",
					resp.Message.ReasoningContent, resp.Message.ReasoningContentPresent, tc.reasoning)
			}
			// Second request of the same turn: the assistant
			// tool-call message exactly as decoded, plus the
			// tool result.
			second := ChatRequest{
				Messages: []Message{
					{Role: "user", Content: "run the echo step"},
					resp.Message,
					{Role: "tool", ToolCallID: "call-1", Content: "calculator:hi"},
				},
				Tools: f30Request().Tools,
			}
			if _, err := p.Chat(context.Background(), second); err != nil {
				t.Fatalf("second Chat: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(bodies) != 2 {
				t.Fatalf("requests = %d, want 2", len(bodies))
			}
			if strings.Contains(bodies[0], "reasoning_content") {
				t.Errorf("first request must not invent reasoning_content: %s", bodies[0])
			}
			if !strings.Contains(bodies[1], tc.wantWire) {
				t.Errorf("second request lost the required field, want %s in: %s", tc.wantWire, bodies[1])
			}
		})
	}
}

// TestF30ReasoningNotSentToOtherProviders: the same in-flight
// history handed to any other adapter (the failover leg of the
// same step, or a later turn on a different provider) must not
// carry reasoning_content on the wire. A custom endpoint that IS
// the DeepSeek API host is the DeepSeek adapter by endpoint and
// does echo.
func TestF30ReasoningNotSentToOtherProviders(t *testing.T) {
	req := f30Request()
	cases := []struct {
		name  string
		build func() ([]byte, error)
		want  bool // reasoning_content on the wire
	}{
		{"deepseek", func() ([]byte, error) {
			p := &openAIProvider{name: "deepseek", cfg: ProviderConfig{Name: "deepseek", Model: "deepseek-flash"}}
			return json.Marshal(p.buildRequest(req, false))
		}, true},
		{"custom at deepseek host", func() ([]byte, error) {
			p := &openAIProvider{name: "custom", cfg: ProviderConfig{Name: "custom", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-flash"}}
			return json.Marshal(p.buildRequest(req, false))
		}, true},
		{"openai", func() ([]byte, error) {
			p := &openAIProvider{cfg: ProviderConfig{Name: "openai", Model: "gpt-test"}}
			return json.Marshal(p.buildRequest(req, false))
		}, false},
		{"openrouter", func() ([]byte, error) {
			p := &openAIProvider{name: "openrouter", cfg: ProviderConfig{Name: "openrouter", Model: "deepseek/deepseek-chat"}}
			return json.Marshal(p.buildRequest(req, false))
		}, false},
		{"or-free", func() ([]byte, error) {
			p := &openAIProvider{name: "or-free", cfg: ProviderConfig{Name: "or-free", Model: "or-free"}}
			return json.Marshal(p.buildRequest(req, false))
		}, false},
		{"custom elsewhere", func() ([]byte, error) {
			p := &openAIProvider{name: "custom", cfg: ProviderConfig{Name: "custom", BaseURL: "https://example.invalid/v1", Model: "some-model"}}
			return json.Marshal(p.buildRequest(req, false))
		}, false},
		{"anthropic", func() ([]byte, error) {
			p := &anthropicProvider{cfg: ProviderConfig{Name: "anthropic", Model: "claude-test"}}
			built, err := p.buildRequest(req, false)
			if err != nil {
				return nil, err
			}
			return json.Marshal(built)
		}, false},
		{"ollama", func() ([]byte, error) {
			p := &ollamaProvider{cfg: ProviderConfig{Name: "ollama", Model: "qwen-test"}}
			built, err := p.buildRequest(req, false)
			if err != nil {
				return nil, err
			}
			return json.Marshal(built)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wire, err := tc.build()
			if err != nil {
				t.Fatalf("buildRequest: %v", err)
			}
			got := strings.Contains(string(wire), `"reasoning_content":"`+f30Secret+`"`)
			if got != tc.want {
				t.Errorf("reasoning_content on wire = %v, want %v: %s", got, tc.want, wire)
			}
			if !tc.want && strings.Contains(string(wire), f30Secret) {
				t.Errorf("private reasoning leaked to %s wire: %s", tc.name, wire)
			}
		})
	}
}

// TestF30DeepSeekStreamReasoningAccumulates: streamed
// reasoning_content fragments accumulate in order onto the
// returned message (so the next same-turn request can echo them),
// and are never emitted as user-visible chunks.
func TestF30DeepSeekStreamReasoningAccumulates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"reasoning_content\":\"f30-private-\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"reasoning-fixture\",\"tool_calls\":[{\"index\":0,\"id\":\"call-1\",\"type\":\"function\",\"function\":{\"name\":\"calculator\",\"arguments\":\"{\\\"text\\\":\\\"hi\\\"}\"}}]},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var chunks []string
	resp, err := mustProvider(t, "deepseek", srv.URL).Stream(context.Background(), f30Request(), func(chunk string) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if resp.Message.ReasoningContent != f30Secret || !resp.Message.ReasoningContentPresent {
		t.Fatalf("streamed reasoning = %q present=%v, want %q present=true",
			resp.Message.ReasoningContent, resp.Message.ReasoningContentPresent, f30Secret)
	}
	if len(resp.Message.ToolCalls) != 1 {
		t.Fatalf("ToolCalls = %+v, want 1", resp.Message.ToolCalls)
	}
	for _, c := range chunks {
		if strings.Contains(c, "f30-private") {
			t.Errorf("reasoning leaked into user-visible stream chunk %q", c)
		}
	}
}

// TestF30MessageReasoningNeverSerializes: a Message carrying
// reasoning must not put it into any JSON encoding (persistent
// history, transcript, logs all encode Message), and decoding a
// stored message must not resurrect it.
func TestF30MessageReasoningNeverSerializes(t *testing.T) {
	msg := f30ToolHistory()[1]
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(raw), "reasoning") || strings.Contains(string(raw), f30Secret) {
		t.Errorf("serialised Message carries reasoning: %s", raw)
	}
	var back Message
	if err := json.Unmarshal([]byte(`{"role":"assistant","content":"x","reasoning_content":"`+f30Secret+`"}`), &back); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if back.ReasoningContent != "" || back.ReasoningContentPresent {
		t.Errorf("decoded stored Message resurrected reasoning: %+v", back)
	}
}
