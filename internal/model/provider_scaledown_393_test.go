package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// r393 lane A: post-391b scaledown leg still 400s on the tool-free
// final (Atlas 999eff82; exact body UNVERIFIED). 391b flatten turns
// each tool result into role:user, so the final wire carries
// consecutive user turns (result, then final instruction; parallel
// calls give user/user/user). The Anthropic seam merges consecutive
// same-role turns because strict alternation is required (400
// otherwise); the OpenAI/Ollama seams did not. Flattened tool-free
// history must strictly alternate (system exempt), drop empty
// user/assistant turns, and keep only last-in-run images so the
// OpenAI most-recent-image send decision is unchanged.

func TestToolFreeFlattenAlternates393(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	msgs := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "open the page and tell me the title"},
		{Role: "assistant", Content: "", ToolCalls: []ToolCall{
			{ID: "call_1", Name: "browser_navigate", Arguments: `{"url":"https://example.com"}`},
			{ID: "call_2", Name: "browser_snapshot", Arguments: `{}`},
		}},
		{Role: "tool", ToolCallID: "call_1", Content: "navigated: Example Domain",
			Images: []ImageContent{{Data: png, MIMEType: "image/png"}}},
		{Role: "tool", ToolCallID: "call_2", Content: "snapshot: Example Domain"},
		{Role: "assistant", Content: ""},
		{Role: "user", Content: "answer now with what you have"},
	}
	p := &openAIProvider{name: "or-free", cfg: ProviderConfig{Model: "m"}}
	got := wireBytes(t, p, ChatRequest{Messages: msgs})
	var wire struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(got), &wire); err != nil {
		t.Fatal(err)
	}
	roles := make([]string, 0, len(wire.Messages))
	for _, m := range wire.Messages {
		roles = append(roles, m.Role)
		if string(m.Content) == `""` {
			t.Errorf("empty %s turn on wire: %s", m.Role, got)
		}
	}
	want := "system,user,assistant,user"
	if strings.Join(roles, ",") != want {
		t.Errorf("roles = %v, want %s; wire %s", roles, want, got)
	}
	for _, wantText := range []string{
		"browser_navigate", "navigated: Example Domain",
		"snapshot: Example Domain", "answer now with what you have",
		`"tools":[]`,
	} {
		if !strings.Contains(got, wantText) {
			t.Errorf("wire lost %q: %s", wantText, got)
		}
	}
	// Screenshot was not in the last turn of its run: it must not
	// become a new image_url surface for a text-only leg.
	if strings.Contains(got, "image_url") {
		t.Errorf("merged wire gained image_url: %s", got)
	}
	// Ollama seam: same alternation.
	op := &ollamaProvider{cfg: ProviderConfig{Model: "m"}}
	ob, err := op.buildRequest(ChatRequest{Messages: msgs}, false)
	if err != nil {
		t.Fatal(err)
	}
	oroles := make([]string, 0, len(ob.Messages))
	for _, m := range ob.Messages {
		oroles = append(oroles, m.Role)
	}
	if strings.Join(oroles, ",") != want {
		t.Errorf("ollama roles = %v, want %s", oroles, want)
	}
}
