package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// r610 lane A emptylength610: empty content + length finish (reasoning
// consumed the whole output budget) must reach core as FinishReason
// "length" (core lengthfinish599 delivers the truncation notice), not
// die in the provider as a generic no-content error — and Stream must
// not burn a second Chat call on the fallback for it.

func TestOpenAIChatEmptyLengthDelivered610(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":10,"completion_tokens":4096,"total_tokens":4106}}`)
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "or-free", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty length): %v, want delivered length finish", err)
	}
	if resp.FinishReason != "length" || resp.Message.Content != "" {
		t.Errorf("resp = %+v, want empty content, finish length", resp)
	}
}

func TestOpenAIStreamEmptyLengthNoFallback610(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"model\":\"m\",\"choices\":[{\"delta\":{\"role\":\"assistant\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"model\":\"m\",\"choices\":[{\"delta\":{},\"finish_reason\":\"length\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "or-free", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(empty length): %v, want delivered length finish", err)
	}
	if resp.FinishReason != "length" {
		t.Errorf("FinishReason = %q, want length", resp.FinishReason)
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1 (no Chat fallback for empty length)", hits.Load())
	}
}

func TestAnthropicChatEmptyMaxTokensDelivered610(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"test-model","content":[{"type":"thinking","thinking":""}],"stop_reason":"max_tokens","usage":{"input_tokens":10,"output_tokens":4096}}`)
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "anthropic", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty max_tokens): %v, want delivered length finish", err)
	}
	if resp.FinishReason != "length" {
		t.Errorf("FinishReason = %q, want length", resp.FinishReason)
	}
}

func TestAnthropicStreamEmptyMaxTokensNoFallback610(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"test-model\",\"usage\":{\"input_tokens\":10}}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"max_tokens\"},\"usage\":{\"output_tokens\":4096}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "anthropic", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(empty max_tokens): %v, want delivered length finish", err)
	}
	if resp.FinishReason != "length" {
		t.Errorf("FinishReason = %q, want length", resp.FinishReason)
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1 (no Chat fallback)", hits.Load())
	}
}

func TestOllamaChatEmptyLengthDelivered610(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"length","prompt_eval_count":10,"eval_count":4096}`)
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "ollama", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty length): %v, want delivered length finish", err)
	}
	if resp.FinishReason != "length" {
		t.Errorf("FinishReason = %q, want length", resp.FinishReason)
	}
}

func TestOllamaStreamEmptyLengthNoFallback610(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"message":{"role":"assistant","content":""},"done":true,"done_reason":"length","prompt_eval_count":10,"eval_count":4096}`+"\n")
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "ollama", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(empty length): %v, want delivered length finish", err)
	}
	if resp.FinishReason != "length" {
		t.Errorf("FinishReason = %q, want length", resp.FinishReason)
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1 (no Chat fallback)", hits.Load())
	}
}

// Innocent: empty content with a plain stop finish is still a
// provider fault and keeps the existing error.
func TestEmptyStopStillErrors610(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	if _, err := mustProvider(t, "or-free", srv.URL).Chat(context.Background(), sampleRequest()); err == nil {
		t.Error("Chat(empty stop): nil error, want empty-response error preserved")
	}
}
