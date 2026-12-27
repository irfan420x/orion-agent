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
	acc := &streamToolCallAccF31{}
	acc.merge([]openAIToolCall{
		{Index: intPtrF31(200000), ID: "evil", Type: "function", Function: openAIToolCallFunction{Name: "boom"}},
		{Index: intPtrF31(0), ID: "call_1", Type: "function", Function: openAIToolCallFunction{Name: "get_weather", Arguments: "{}"}},
	})
	if len(acc.calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1 (huge index dropped, no padding)", len(acc.calls))
	}
	if acc.calls[0].id != "call_1" || acc.calls[0].name != "get_weather" {
		t.Fatalf("calls[0] = %+v, want the legit call", acc.calls[0])
	}
}

func intPtrF31(v int) *int { return &v }

func TestMergeStreamToolCallsIndexBoundary639(t *testing.T) {
	acc := &streamToolCallAccF31{}
	acc.merge([]openAIToolCall{
		{Index: intPtrF31(1024), ID: "over", Type: "function", Function: openAIToolCallFunction{Name: "over"}},
	})
	if len(acc.calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 (index at cap dropped)", len(acc.calls))
	}
	acc.merge([]openAIToolCall{
		{Index: intPtrF31(1023), ID: "edge", Type: "function", Function: openAIToolCallFunction{Name: "edge"}},
	})
	// F31: the accumulator no longer pads to the index; the edge
	// call is kept as the single accumulated call.
	if len(acc.calls) != 1 || acc.calls[0].id != "edge" {
		t.Fatalf("calls = %+v, want single edge call, no padding", acc.calls)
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
