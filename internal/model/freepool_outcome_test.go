package model

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPoolOutcomeAndPreferredFreeModel(t *testing.T) {
	native := []ToolDefinition{{Name: "lookup", Parameters: map[string]any{"required": []string{"city"}}}}
	if validPoolCalls(native, []ToolCall{{Name: "lookup", Arguments: "{}"}}) ||
		!validPoolCalls(native, []ToolCall{{Name: "lookup", Arguments: `{"city":"Dhaka"}`}}) {
		t.Fatal("required fields in native tool definitions must be checked")
	}
	const a, b = "vendor/a:free", "vendor/b:free"
	fake := &fakeFreePool{catalog: catalogJSON(freeModel(a), freeModel(b))}
	server := httptest.NewServer(fake.handler())
	defer server.Close()
	p := newPoolProvider(t, server, FreePoolConfig{})
	req := toolReq()
	req.PreferredFreeModel = b
	resp, err := p.Chat(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.PoolModelID != b {
		t.Fatal("preference lost")
	}
	st := p.state.stats[b]
	if st.ToolSuccesses != 0 || st.ToolCallResponses != 0 || st.Successes != 1 {
		t.Fatalf("text response misclassified: %+v", st)
	}
	p.recordSuccess(b, true, validPoolCalls(req.Tools, []ToolCall{{Name: "noop", Arguments: "{}"}}), time.Second, Usage{})
	p.recordSuccess(b, true, validPoolCalls(req.Tools, []ToolCall{{Name: "bad", Arguments: "{}"}}), time.Second, Usage{})
	p.recordSuccess(b, true, validPoolCalls(req.Tools, []ToolCall{{Name: "noop", Arguments: "[]"}}), time.Second, Usage{})
	if st.ToolAttempts != 4 || st.ToolSuccesses != 1 {
		t.Fatal("invalid tool response credited")
	}
	streamed, err := p.Stream(context.Background(), req, func(string) error { return nil })
	if err != nil || streamed.PoolModelID != b {
		t.Fatalf("stream preference: %+v %v", streamed, err)
	}
	bad := &ChatResponse{Message: Message{Role: "assistant", ToolCalls: []ToolCall{{Name: "unlisted", Arguments: "{}"}}}}
	p.acceptResponse(b, req, bad, time.Millisecond)
	if bad.PoolModelID != "" {
		t.Fatal("invalid tool call seeded a preference")
	}
	p.state.mu.Lock()
	st.CooldownUntil = time.Now().Add(time.Hour)
	p.state.mu.Unlock()
	for _, id := range []string{b, "vendor/paid"} {
		req.PreferredFreeModel = id
		r, err := p.Chat(context.Background(), req)
		if err != nil || r.PoolModelID != a {
			t.Fatal("ineligible preference used", err)
		}
	}
}

func TestPartialPromptCoverage(t *testing.T) {
	t.Run("per catalog model", checkPoolCoverage)
	known := Usage{PromptTokens: 1000, PromptCacheHitTokens: 800, CacheReported: true, CacheCoveredPromptTokens: 1000}
	unknown := Usage{PromptTokens: 9000}
	for _, order := range [][]Usage{{known, unknown}, {unknown, known}} {
		var u Usage
		for _, part := range order {
			u.Add(part)
		}
		if u.CoveredPrompt() != 1000 || u.CacheHit() != 800 || u.CacheMiss() != 9200 {
			t.Fatalf("mixed usage %+v", u)
		}
		var total Usage
		total.Add(u)
		total.Add(Usage{PromptTokens: 500, CacheReported: true, CacheCoveredPromptTokens: 500})
		if total.CoveredPrompt() != 1500 || total.PromptTokens-total.CoveredPrompt() != 9000 {
			t.Fatal("lost zero or unknown")
		}
	}
}

func checkPoolCoverage(t *testing.T) {
	const a, b = "vendor/a:free", "vendor/b:free"
	// The wire model can differ from the selected catalog ID.
	fake := &fakeFreePool{
		catalog: catalogJSON(freeModel(a), freeModel(b)),
		streamBody: map[string]string{a: `data: {"model":"wire-name","choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}

data: {"choices":[],"usage":{"prompt_tokens":90,"completion_tokens":3,"total_tokens":93,"prompt_tokens_details":{"cached_tokens":72}}}

data: [DONE]

`},
	}
	srv := httptest.NewServer(fake.handler())
	defer srv.Close()
	p := newPoolProvider(t, srv, FreePoolConfig{})
	req := toolReq()
	req.PreferredFreeModel = a
	// An ordinary response reports ten prompt tokens without a split.
	if _, err := p.Chat(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	usage := func() string { return strings.Join(FreePoolUsageLines(), "\n") }
	if !strings.Contains(usage(), "cache unknown") {
		t.Fatalf("missing split shown as a measured hit rate: %s", usage())
	}
	if _, err := p.Stream(t.Context(), req, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	// A measured zero for a different model must stay separate.
	p.acceptResponse(b, req, &ChatResponse{Usage: Usage{
		PromptTokens: 50, CacheReported: true, CacheCoveredPromptTokens: 50,
	}}, time.Millisecond)
	stats, ok := FreePoolStats(p)
	if !ok || len(stats) != 2 || stats[0].Model != a || stats[1].Model != b ||
		stats[0].Cache != (FreePoolCache{PromptTokens: 100, CoveredTokens: 90, HitTokens: 72}) ||
		stats[1].Cache != (FreePoolCache{PromptTokens: 50, CoveredTokens: 50}) {
		t.Fatalf("incorrect catalog attribution: %+v", stats)
	}
	for _, want := range []string{"cache 80.0% hit (90.0% coverage)", "cache 0.0% hit (100.0% coverage)"} {
		if !strings.Contains(usage(), want) {
			t.Fatalf("missing %q in %s", want, usage())
		}
	}
}
