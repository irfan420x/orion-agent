package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// streamcut608 (claim 8b45c774): a stream cut mid-flight with a clean
// EOF and no terminal marker must report finish "stream_truncated",
// not a complete "stop" — core appends its cut notice from that
// finish (internal/core/streamcut608.go). A stream that DID send its
// terminal marker keeps its exact previous finish.

func TestStreamCut608OpenAINoTerminalMarker(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial ans\"}}]}\n\n")
		// Clean EOF: no finish_reason chunk, no [DONE].
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "openai", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(cut): %v", err)
	}
	if resp.Message.Content != "partial ans" {
		t.Errorf("content = %q, want partial ans preserved", resp.Message.Content)
	}
	if resp.FinishReason != "stream_truncated" {
		t.Errorf("FinishReason = %q, want stream_truncated", resp.FinishReason)
	}
}

func TestStreamCut608OpenAIFinishWithoutDoneStaysStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"},\"finish_reason\":\"stop\"}]}\n\n")
		// Clean EOF, no [DONE] — finish_reason is the terminal marker.
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "openai", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", resp.FinishReason)
	}
}

func TestStreamCut608OpenAIDoneWithoutFinishStaysStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "openai", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop ([DONE] is terminal)", resp.FinishReason)
	}
}

func TestStreamCut608AnthropicNoStopReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"test-model\",\"usage\":{\"input_tokens\":10}}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"partial ans\"}}\n\n")
		// Clean EOF: no message_delta stop_reason, no message_stop.
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "anthropic", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(cut): %v", err)
	}
	if resp.Message.Content != "partial ans" {
		t.Errorf("content = %q, want partial ans preserved", resp.Message.Content)
	}
	if resp.FinishReason != "stream_truncated" {
		t.Errorf("FinishReason = %q, want stream_truncated", resp.FinishReason)
	}
}

func TestStreamCut608AnthropicCompleteStaysStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"test-model\",\"usage\":{\"input_tokens\":10}}}\n\n")
		fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "anthropic", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", resp.FinishReason)
	}
}

func TestStreamCut608OllamaNoDone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{\"message\":{\"role\":\"assistant\",\"content\":\"partial ans\"},\"done\":false}\n")
		// Clean EOF: no done:true chunk.
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "ollama", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream(cut): %v", err)
	}
	if resp.Message.Content != "partial ans" {
		t.Errorf("content = %q, want partial ans preserved", resp.Message.Content)
	}
	if resp.FinishReason != "stream_truncated" {
		t.Errorf("FinishReason = %q, want stream_truncated", resp.FinishReason)
	}
}

func TestStreamCut608OllamaCompleteStaysStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{\"message\":{\"role\":\"assistant\",\"content\":\"Hello\"},\"done\":false}\n")
		fmt.Fprint(w, "{\"message\":{\"role\":\"assistant\",\"content\":\"\"},\"done\":true,\"done_reason\":\"stop\"}\n")
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "ollama", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q, want stop", resp.FinishReason)
	}
}
