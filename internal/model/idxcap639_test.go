package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// idxcap639: stream delta indices are server-controlled. A huge index
// must not pad the accumulator slice without bound (one SSE line ->
// OOM), and a negative anthropic block index must not panic.

func TestMergeStreamToolCallsHugeIndex639(t *testing.T) {
	var dst []openAIToolCall
	mergeStreamToolCalls(&dst, []openAIToolCall{
		{Index: 200000, ID: "evil", Type: "function", Function: openAIToolCallFunction{Name: "boom"}},
		{Index: 0, ID: "call_1", Type: "function", Function: openAIToolCallFunction{Name: "get_weather", Arguments: "{}"}},
	})
	if len(dst) != 1 {
		t.Fatalf("len(dst) = %d, want 1 (huge index dropped, no padding)", len(dst))
	}
	if dst[0].ID != "call_1" || dst[0].Function.Name != "get_weather" {
		t.Fatalf("dst[0] = %+v, want the legit call", dst[0])
	}
}

func TestMergeStreamToolCallsIndexBoundary639(t *testing.T) {
	var dst []openAIToolCall
	mergeStreamToolCalls(&dst, []openAIToolCall{
		{Index: 1024, ID: "over", Type: "function", Function: openAIToolCallFunction{Name: "over"}},
	})
	if len(dst) != 0 {
		t.Fatalf("len(dst) = %d, want 0 (index at cap dropped)", len(dst))
	}
	mergeStreamToolCalls(&dst, []openAIToolCall{
		{Index: 1023, ID: "edge", Type: "function", Function: openAIToolCallFunction{Name: "edge"}},
	})
	if len(dst) != 1024 || dst[1023].ID != "edge" {
		t.Fatalf("len(dst) = %d, want 1024 with edge call last", len(dst))
	}
}

func TestAnthropicStreamNegativeBlockIndex639(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10}}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":-1,\"delta\":{\"type\":\"text_delta\",\"text\":\"evil\"}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":200000,\"content_block\":{\"type\":\"text\"}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	var chunks []string
	resp, err := mustProvider(t, "anthropic", srv.URL).Stream(context.Background(), sampleRequest(), func(chunk string) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if resp == nil || resp.Message.Content != "hi" {
		t.Fatalf("resp = %+v, want content %q", resp, "hi")
	}
	if len(chunks) != 1 || chunks[0] != "hi" {
		t.Fatalf("chunks = %q, want [hi] (out-of-range delta not emitted)", chunks)
	}
}
