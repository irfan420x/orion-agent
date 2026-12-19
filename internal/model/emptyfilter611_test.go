package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// r611 lane A emptyfilter611: empty content + safety-filter finish
// (content_filter, or a bare refusal finish with no refusal text)
// must reach core as that finish (core filterfinish602 delivers the
// filter notice), not die in the OpenAI provider as a generic
// no-content error — and Stream must not burn a second Chat call on
// the fallback for it.

func TestOpenAIChatEmptyContentFilterDelivered611(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":10,"completion_tokens":0,"total_tokens":10}}`)
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "or-free", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty content_filter): %v, want delivered filter finish", err)
	}
	if resp.FinishReason != "content_filter" || resp.Message.Content != "" {
		t.Errorf("resp = %+v, want empty content, finish content_filter", resp)
	}
}

func TestOpenAIChatEmptyRefusalFinishDelivered611(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":null},"finish_reason":"refusal"}]}`)
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "or-free", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat(empty refusal finish): %v, want delivered refusal finish", err)
	}
	if resp.FinishReason != "refusal" {
		t.Errorf("FinishReason = %q, want refusal", resp.FinishReason)
	}
}

func TestOpenAIStreamEmptyContentFilterNoFallback611(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"model\":\"m\",\"choices\":[{\"delta\":{\"role\":\"assistant\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"model\":\"m\",\"choices\":[{\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "or-free", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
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

// Innocent: empty content with a plain stop finish is still a
// provider fault and keeps the existing error.
func TestEmptyStopStillErrors611(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":""},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	if _, err := mustProvider(t, "or-free", srv.URL).Chat(context.Background(), sampleRequest()); err == nil {
		t.Error("Chat(empty stop): nil error, want empty-response error preserved")
	}
}
