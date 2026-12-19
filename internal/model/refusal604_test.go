package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// refusal604: an OpenAI-compatible provider refusal arrives as
// message.refusal (content null, finish_reason "stop"), not as
// content. It must be delivered as the answer text with finish
// "refusal", never die as an empty-response error with the
// refusal text lost.
func TestRefusal604ChatRefusalOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":null,"refusal":"I can't help with that."},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":5,"total_tokens":8}}`)
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "openai", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Message.Content != "I can't help with that." {
		t.Errorf("Content = %q, want the refusal text", resp.Message.Content)
	}
	if resp.FinishReason != "refusal" {
		t.Errorf("FinishReason = %q, want refusal", resp.FinishReason)
	}
}

// Streaming refusals arrive as delta.refusal fragments: they emit
// live like content and land in the final message.
func TestRefusal604StreamRefusalFragments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"refusal\":\"I can't \"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"refusal\":\"help with that.\"},\"finish_reason\":null}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var chunks []string
	resp, err := mustProvider(t, "openai", srv.URL).Stream(context.Background(), sampleRequest(), func(chunk string) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if got := strings.Join(chunks, ""); got != "I can't help with that." {
		t.Errorf("streamed chunks = %q, want the refusal text", got)
	}
	if resp.Message.Content != "I can't help with that." {
		t.Errorf("Content = %q, want the refusal text", resp.Message.Content)
	}
	if resp.FinishReason != "refusal" {
		t.Errorf("FinishReason = %q, want refusal", resp.FinishReason)
	}
}

// Both content and refusal present (some aggregators send both):
// neither is dropped.
func TestRefusal604ChatContentAndRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":"Partial answer.","refusal":"The rest is refused."},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "openai", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Message.Content != "Partial answer.\n\nThe rest is refused." {
		t.Errorf("Content = %q, want content and refusal both kept", resp.Message.Content)
	}
	if resp.FinishReason != "refusal" {
		t.Errorf("FinishReason = %q, want refusal", resp.FinishReason)
	}
}

// A normal answer is byte-identical: no refusal, no finish change.
func TestRefusal604NormalAnswerUnchanged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":"Hello.","refusal":null},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	resp, err := mustProvider(t, "openai", srv.URL).Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if resp.Message.Content != "Hello." || resp.FinishReason != "stop" {
		t.Errorf("resp = %q/%q, want Hello./stop unchanged", resp.Message.Content, resp.FinishReason)
	}
}
