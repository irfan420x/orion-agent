package model

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

// hugecap620: a provider/aggregator reporting a huge positive
// usage count passed estimateUsage verbatim (negusage609 clamps
// only negatives, totalfloor612 only floors an under-split
// total). prompt=MaxInt with total=0 derived total by addition
// and overflowed negative, so budget rejected the whole turn
// uncharged; a merely huge report (2^40) charged as-is. The
// largest context window in context_window.go is ~1M tokens, so
// a single-turn field above 10M is malformed, not a measurement:
// it must be treated as unreported, like a negative count.
func TestHugeCap620ChatHugePromptFilled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1099511627776,"completion_tokens":5,"total_tokens":1099511627781}}`)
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
	if u.PromptTokens <= 0 || u.PromptTokens > 10_000_000 {
		t.Errorf("PromptTokens = %d, want heuristic fill in (0, 10M]", u.PromptTokens)
	}
	if u.CompletionTokens != 5 {
		t.Errorf("CompletionTokens = %d, want provider-reported 5 verbatim", u.CompletionTokens)
	}
	if u.TotalTokens != u.PromptTokens+5 {
		t.Errorf("TotalTokens = %d, want prompt+5 = %d", u.TotalTokens, u.PromptTokens+5)
	}
	if u.Source != UsageSourceMixed {
		t.Errorf("Source = %q, want %q", u.Source, UsageSourceMixed)
	}
}

func TestHugeCap620MaxIntPromptNoOverflow(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: math.MaxInt, CompletionTokens: 50, TotalTokens: 0})
	if u.PromptTokens <= 0 || u.PromptTokens > 10_000_000 {
		t.Errorf("PromptTokens = %d, want heuristic fill in (0, 10M]", u.PromptTokens)
	}
	if u.TotalTokens != u.PromptTokens+50 || u.TotalTokens <= 0 {
		t.Errorf("TotalTokens = %d, want positive prompt+50 = %d (no overflow)", u.TotalTokens, u.PromptTokens+50)
	}
	if u.Source != UsageSourceMixed {
		t.Errorf("Source = %q, want %q", u.Source, UsageSourceMixed)
	}
}

func TestHugeCap620HugeTotalDerivedFromSplit(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1 << 40})
	if u.TotalTokens != 1500 {
		t.Errorf("TotalTokens = %d, want re-derived 1500", u.TotalTokens)
	}
	if u.Source != UsageSourceProvider {
		t.Errorf("Source = %q, want %q (split was fully reported)", u.Source, UsageSourceProvider)
	}
}

func TestHugeCap620HugeCacheCountsUnreported(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 1000, CompletionTokens: 50, TotalTokens: 1050,
			CacheReported: true, PromptCacheHitTokens: 1 << 40, PromptCacheMissTokens: 1 << 40})
	if u.PromptCacheHitTokens != 0 || u.PromptCacheMissTokens != 0 {
		t.Errorf("cache hit/miss = %d/%d, want 0/0 (huge report is no report)",
			u.PromptCacheHitTokens, u.PromptCacheMissTokens)
	}
	if u.TotalTokens != 1050 {
		t.Errorf("TotalTokens = %d, want 1050 verbatim", u.TotalTokens)
	}
}

func TestHugeCap620AtCapVerbatim(t *testing.T) {
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "hello there, this is a prompt"}}}
	u := estimateUsage(req, Message{Role: "assistant", Content: "ok"},
		Usage{PromptTokens: 10_000_000, CompletionTokens: 500, TotalTokens: 10_000_500})
	if u.PromptTokens != 10_000_000 || u.CompletionTokens != 500 || u.TotalTokens != 10_000_500 {
		t.Errorf("usage = %+v, want at-cap report verbatim", u)
	}
	if u.Source != UsageSourceProvider {
		t.Errorf("Source = %q, want %q", u.Source, UsageSourceProvider)
	}
}
