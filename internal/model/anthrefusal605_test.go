package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// r605 lane A anthrefusal605: an Anthropic refusal with empty or
// unusable content must reach core as FinishReason "refusal" (core
// filterfinish603 delivers the filter notice), not die in the
// provider as a generic no-content error — and Stream must not burn
// a second Chat call on the fallback for it.

func TestAnthropicChatEmptyRefusalDelivered605(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"test-model","content":[],"stop_reason":"refusal","usage":{"input_tokens":10,"output_tokens":0}}`)
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "anthropic", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty refusal): %v, want delivered refusal", err)
	}
	if resp.FinishReason != "refusal" || resp.Message.Content != "" || len(resp.Message.ToolCalls) != 0 {
		t.Errorf("resp = %+v, want empty content, no tool calls, finish refusal", resp)
	}
}

func TestAnthropicChatUnusableBlocksRefusalDelivered605(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"test-model","content":[{"type":"thinking","thinking":""}],"stop_reason":"refusal","usage":{"input_tokens":10,"output_tokens":3}}`)
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "anthropic", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(thinking-only refusal): %v, want delivered refusal", err)
	}
	if resp.FinishReason != "refusal" {
		t.Errorf("FinishReason = %q, want refusal", resp.FinishReason)
	}
}

func TestAnthropicStreamEmptyRefusalNoFallback605(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"test-model\",\"usage\":{\"input_tokens\":10}}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"refusal\"},\"usage\":{\"output_tokens\":0}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "anthropic", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(empty refusal): %v, want delivered refusal", err)
	}
	if resp.FinishReason != "refusal" || resp.Message.Content != "" {
		t.Errorf("resp = %+v, want empty content, finish refusal", resp)
	}
	if hits.Load() != 1 {
		t.Errorf("server hits = %d, want 1 (no Chat fallback second call)", hits.Load())
	}
}

func TestAnthropicChatEmptyEndTurnStillErrors605(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"test-model","content":[],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":0}}`)
	}))
	defer srv.Close()

	if _, err := mustProvider(t, "anthropic", srv.URL).Chat(context.Background(), sampleRequest()); err == nil {
		t.Fatal("Chat(empty end_turn): expected error, got nil (empty guard must stay)")
	}
}
