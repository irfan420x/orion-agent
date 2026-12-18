package model

import (
	"encoding/base64"
	"strings"
	"testing"
)

// r546 (Atlas 21:46 deepseek vision order): tool-result images must
// reach a vision model as user-role image_url content — the shape
// proven against the DeepSeek direct API — never as array content
// inside role:"tool", which strict OpenAI-compatible upstreams
// ignore/reject, leaving the model only the JSON summary + file
// path (live: screenshot + code_exec x4, ceiling 64515 tok).
func TestShot546ToolImageDeliveredAsUserImageURL(t *testing.T) {
	got := marshalWire(t, []Message{
		{Role: "user", Content: "screenshot dekhao"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "screenshot", Arguments: "{}"}}},
		{Role: "tool", Content: `{"file":"/home/x/.orion/screenshots/a.jpg","vision_route":"main"}`, ToolCallID: "c1", Images: []ImageContent{{Data: testJPEG}}},
	})
	// Tool message: plain string content, no image_url inside it.
	if !strings.Contains(got, `{"role":"tool","content":"{\"file\"`) {
		t.Errorf("tool message not text-only string: %s", got)
	}
	// Exactly one image_url, inside a following user message.
	if n := strings.Count(got, `"type":"image_url"`); n != 1 {
		t.Errorf("image_url count = %d, want 1: %s", n, got)
	}
	wantURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(testJPEG)
	userImg := `{"role":"user","content":[{"type":"text","text":"` + toolImage546Text + `"},{"type":"image_url","image_url":{"url":"` + wantURL + `"}}]}`
	if !strings.Contains(got, userImg) {
		t.Errorf("wire missing user-role image message %s in %s", userImg, got)
	}
	// No code_exec wandering: instruction rides with the image.
	if !strings.Contains(toolImage546Text, "code_exec") {
		t.Errorf("instruction must forbid code_exec inspection: %q", toolImage546Text)
	}
}

// Parallel tool results stay contiguous: images flush after the
// whole tool run, never between tool results.
func TestShot546ParallelToolImagesFlushAfterRun(t *testing.T) {
	out := toOpenAIMessages([]Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "screenshot", Arguments: "{}"}, {ID: "c2", Name: "ground", Arguments: "{}"}}},
		{Role: "tool", Content: "shot", ToolCallID: "c1", Images: []ImageContent{{Data: testJPEG}}},
		{Role: "tool", Content: "ground", ToolCallID: "c2", Images: []ImageContent{{Data: testPNG}}},
		{Role: "assistant", Content: "done"},
	})
	if len(out) != 5 {
		t.Fatalf("messages = %d, want 5 (assistant, tool, tool, user-image, assistant): %+v", len(out), out)
	}
	if out[1].Role != "tool" || out[2].Role != "tool" || out[3].Role != "user" {
		t.Fatalf("roles = %s,%s,%s,%s,%s", out[0].Role, out[1].Role, out[2].Role, out[3].Role, out[4].Role)
	}
	parts, ok := out[3].Content.([]openAIContentPart)
	if !ok || len(parts) != 3 { // instruction + 2 images
		t.Fatalf("user image parts = %#v, want instruction+2 images", out[3].Content)
	}
}

// A following plain user turn (force-final instruction) merges with
// the image delivery: no consecutive user turns (r393 strict
// templates).
func TestShot546ToolImageMergesIntoFollowingUserTurn(t *testing.T) {
	out := toOpenAIMessages([]Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "screenshot", Arguments: "{}"}}},
		{Role: "tool", Content: "shot", ToolCallID: "c1", Images: []ImageContent{{Data: testJPEG}}},
		{Role: "user", Content: "answer now"},
	})
	if len(out) != 3 {
		t.Fatalf("messages = %d, want 3: %+v", len(out), out)
	}
	parts, ok := out[2].Content.([]openAIContentPart)
	if !ok || len(parts) != 3 || parts[2].Text != "answer now" {
		t.Fatalf("merged user parts = %#v", out[2].Content)
	}
}

// Unusable tool images degrade to text only, no empty user turn.
func TestShot546UnusableToolImageNoUserTurn(t *testing.T) {
	out := toOpenAIMessages([]Message{
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Name: "screenshot", Arguments: "{}"}}},
		{Role: "tool", Content: "shot", ToolCallID: "c1", Images: []ImageContent{{Data: []byte("not an image")}}},
	})
	if len(out) != 2 {
		t.Fatalf("messages = %d, want 2: %+v", len(out), out)
	}
}
