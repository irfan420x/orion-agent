package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// negusage609: a provider/aggregator reporting negative usage
// counts passed estimateUsage untouched (it only zero-fills), so
// budget.RecordUsageForModel rejected the whole turn's usage as
// negative and nothing was charged. Negative counts are malformed
// data, not a measurement: they must be treated as unreported and
// filled by the heuristic like a zero report.
func TestNegUsage609ChatNegativeCountsEstimated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":-100,"completion_tokens":-5,"total_tokens":-105}}`)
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
	if u.PromptTokens <= 0 || u.CompletionTokens < 0 || u.TotalTokens <= 0 {
		t.Errorf("usage = %+v, want heuristic-filled non-negative counts", u)
	}
	if u.TotalTokens != u.PromptTokens+u.CompletionTokens {
		t.Errorf("total %d != prompt %d + completion %d", u.TotalTokens, u.PromptTokens, u.CompletionTokens)
	}
	if u.Source != UsageSourceEstimated {
		t.Errorf("Source = %q, want %q (negative report is no report)", u.Source, UsageSourceEstimated)
	}
}

func TestNegUsage609MixedNegativePromptFilled(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: -5, CompletionTokens: 50, TotalTokens: -1})
	if u.PromptTokens <= 0 {
		t.Errorf("PromptTokens = %d, want heuristic fill > 0", u.PromptTokens)
	}
	if u.CompletionTokens != 50 {
		t.Errorf("CompletionTokens = %d, want provider-reported 50 verbatim", u.CompletionTokens)
	}
	if u.TotalTokens != u.PromptTokens+50 {
		t.Errorf("TotalTokens = %d, want prompt+50 = %d", u.TotalTokens, u.PromptTokens+50)
	}
	if u.Source != UsageSourceMixed {
		t.Errorf("Source = %q, want %q", u.Source, UsageSourceMixed)
	}
}

func TestNegUsage609NegativeTotalDerivedFromSplit(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: -150})
	if u.PromptTokens != 100 || u.CompletionTokens != 50 || u.TotalTokens != 150 {
		t.Errorf("usage = %+v, want 100/50/150 (split verbatim, total derived)", u)
	}
	if u.Source != UsageSourceProvider {
		t.Errorf("Source = %q, want %q", u.Source, UsageSourceProvider)
	}
}

// A negative cache split with CacheReported false was not clamped
// (the clamp only ran when reported) and still made the budget
// reject the record.
func TestNegUsage609NegativeCacheUnreportedClamped(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150,
			PromptCacheHitTokens: -3, PromptCacheMissTokens: -2})
	if u.PromptCacheHitTokens != 0 || u.PromptCacheMissTokens != 0 {
		t.Errorf("cache hit/miss = %d/%d, want 0/0", u.PromptCacheHitTokens, u.PromptCacheMissTokens)
	}
	if u.PromptTokens != 100 || u.CompletionTokens != 50 || u.TotalTokens != 150 {
		t.Errorf("usage = %+v, want split verbatim 100/50/150", u)
	}
	if u.Source != UsageSourceProvider {
		t.Errorf("Source = %q, want %q", u.Source, UsageSourceProvider)
	}
}

// Innocents: a positive provider report stays byte-identical in
// its counts, and a zero report still estimates.
func TestNegUsage609InnocentsUnchanged(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hi"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 1000, CompletionTokens: 50, TotalTokens: 1050,
			PromptCacheHitTokens: 400, PromptCacheMissTokens: 600, CacheReported: true})
	if u.PromptTokens != 1000 || u.CompletionTokens != 50 || u.TotalTokens != 1050 ||
		u.PromptCacheHitTokens != 400 || u.PromptCacheMissTokens != 600 ||
		u.Source != UsageSourceProvider {
		t.Errorf("usage = %+v, want positive report verbatim, source provider", u)
	}
	z := estimateUsage(req, Message{Role: "assistant", Content: "ok"}, Usage{})
	if z.TotalTokens <= 0 || z.Source != UsageSourceEstimated {
		t.Errorf("zero usage = %+v, want estimated fill", z)
	}
}
