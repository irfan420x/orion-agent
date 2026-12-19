package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// r621 lane A ollamafilter621: Vega emptyfilter611 verdict residual
// (probe 6) — Ollama empty content + done_reason content_filter /
// refusal died as a generic no-content error (Chat) or burned a
// fallback Chat into the same guard (Stream), so core
// filterfinish602's filter notice never delivered. A filtered
// finish is a delivered (stopped) answer on every provider.

func TestOllamaChatEmptyContentFilterDelivered621(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"content_filter","prompt_eval_count":10,"eval_count":0}`)
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "ollama", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty content_filter): %v, want delivered filter finish", err)
	}
	if resp.FinishReason != "content_filter" || resp.Message.Content != "" {
		t.Errorf("resp = %+v, want empty content, finish content_filter", resp)
	}
}

func TestOllamaChatEmptyRefusalDelivered621(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"refusal","prompt_eval_count":10,"eval_count":0}`)
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "ollama", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty refusal): %v, want delivered refusal finish", err)
	}
	if resp.FinishReason != "refusal" {
		t.Errorf("FinishReason = %q, want refusal", resp.FinishReason)
	}
}

func TestOllamaStreamEmptyContentFilterNoFallback621(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"message":{"role":"assistant","content":""},"done":true,"done_reason":"content_filter","prompt_eval_count":10,"eval_count":0}`+"\n")
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "ollama", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(empty content_filter): %v, want delivered filter finish", err)
	}
	if resp.FinishReason != "content_filter" {
		t.Errorf("FinishReason = %q, want content_filter", resp.FinishReason)
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1 (no Chat fallback for empty filter)", hits.Load())
	}
}

// Innocent: Ollama empty content with a plain stop done_reason is
// still a provider fault and keeps the existing error.
func TestOllamaEmptyStopStillErrors621(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":10,"eval_count":0}`)
	}))
	defer srv.Close()
	if _, err := mustProvider(t, "ollama", srv.URL).Chat(context.Background(), sampleRequest()); err == nil {
		t.Error("Chat(empty stop): nil error, want empty-response error preserved")
	}
}
