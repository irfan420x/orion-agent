package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// totalfloor612: a provider/aggregator reporting a positive
// total_tokens below prompt+completion passed estimateUsage
// verbatim (it only derives a zero total, or a total that cannot
// include a heuristic-filled prompt). Budget charges TotalTokens
// as the meter, so the turn under-charged while cost priced the
// full split. The total must floor at prompt+completion; a total
// above the split stays verbatim (cost remainder pricing owns it).
func TestTotalFloor612ChatTotalBelowSplitFloored(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1200}}`)
	}))
	defer srv.Close()
	p, err := NewProvider(ProviderConfig{Name: "or-free", BaseURL: srv.URL, Model: "or-free"})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	resp, err := p.Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	u := resp.Usage
	if u.PromptTokens != 1000 || u.CompletionTokens != 500 {
		t.Errorf("split = %d/%d, want provider-reported 1000/500 verbatim", u.PromptTokens, u.CompletionTokens)
	}
	if u.TotalTokens != 1500 {
		t.Errorf("TotalTokens = %d, want floored to prompt+completion 1500", u.TotalTokens)
	}
	if u.Source != UsageSourceProvider {
		t.Errorf("Source = %q, want %q (split was fully reported)", u.Source, UsageSourceProvider)
	}
}

func TestTotalFloor612TotalAboveSplitVerbatim(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1800})
	if u.TotalTokens != 1800 {
		t.Errorf("TotalTokens = %d, want 1800 verbatim (remainder priced by cost)", u.TotalTokens)
	}
}

func TestTotalFloor612ExactAndZeroCompletionUnchanged(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150})
	if u.TotalTokens != 150 {
		t.Errorf("TotalTokens = %d, want exact 150 unchanged", u.TotalTokens)
	}
	// Zero-output report: total == prompt is a real report.
	u = estimateUsage(req, Message{Role: "assistant", Content: ""},
		Usage{PromptTokens: 500, CompletionTokens: 0, TotalTokens: 500})
	if u.TotalTokens != 500 || u.CompletionTokens != 0 {
		t.Errorf("usage = %+v, want zero-output report unchanged", u)
	}
}

func TestTotalFloor612MixedFilledCompletionFloored(t *testing.T) {
	// Prompt reported, completion unreported (heuristic-filled),
	// total above prompt but below prompt+filled completion.
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	msg := Message{Role: "assistant", Content: "a reasonably long answer that costs some tokens to produce here"}
	u := estimateUsage(req, msg, Usage{PromptTokens: 1000, CompletionTokens: 0, TotalTokens: 1001})
	if u.CompletionTokens <= 1 {
		t.Fatalf("CompletionTokens = %d, want heuristic fill > 1 for this fixture", u.CompletionTokens)
	}
	if u.TotalTokens != u.PromptTokens+u.CompletionTokens {
		t.Errorf("TotalTokens = %d, want floored to %d", u.TotalTokens, u.PromptTokens+u.CompletionTokens)
	}
}
