package app

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/coststats"
	"github.com/irfan/orion/internal/failstats"
	"github.com/irfan/orion/internal/model"
)

func TestCacheCoverageCompatibilityTag(t *testing.T) {
	for _, known := range []int{0, 1000} {
		u := model.Usage{}
		u.Add(model.Usage{PromptTokens: known, CacheReported: true, CacheCoveredPromptTokens: known, PromptCacheHitTokens: known * 8 / 10})
		u.Add(model.Usage{PromptTokens: 9000})
		var buf bytes.Buffer
		a := &App{Logger: log.New(&buf, "2027/01/01 11:22:33 ", 0)}
		a.logTurnUsage(8, &core.TurnStats{Provider: "fixture", Model: "local", PromptTokens: u.PromptTokens, Tokens: u.PromptTokens, CacheCoveredPromptTokens: u.CoveredPrompt(), CacheReported: u.CacheReported, CachePromptTokens: u.CachePrompt(), CacheHitTokens: u.CacheHit()}, nil)
		rec, ok := failstats.ParseTurnLine(strings.TrimSpace(buf.String()))
		if !ok || rec.Corrupt {
			t.Fatal("fixture rejected")
		}
		p := coststats.Aggregate([]failstats.TurnRecord{rec}).Providers[0]
		t.Logf("covered=%d prompt=%d logged cache_covered=%d cache_prompt=%d aggregate_unknown=%v", known, u.PromptTokens, rec.CacheCovered, rec.CachePrompt, p.CacheHitRate == nil)
		if rec.CacheCovered != rec.CachePrompt {
			t.Error("writer emits contradictory denominators")
		}
	}
}
func TestCanonicalCoverageWins(t *testing.T) {
	base := "2027/01/01 11:22:33 app: chat 7: turn usage tokens=10000 provider=openrouter prompt=10000 cached=800 cache_reported=1 cache_covered=1000"
	for _, suffix := range []string{"", " cache_prompt=0", " cache_prompt=9000"} {
		r, ok := failstats.ParseTurnLine(base + suffix)
		if !ok {
			t.Fatal("line not parsed")
		}
		count := len(coststats.Aggregate([]failstats.TurnRecord{r}).Providers)
		t.Logf("legacy=%q corrupt=%t providers=%d", suffix, r.Corrupt, count)
		if r.Corrupt {
			t.Error("legacy tag invalidates valid canonical record")
		}
	}
}

func TestChildCeilingPropagatesPartialAnswer(t *testing.T) {
	p := &scriptedProvider{name: "child", chatFn: func(n int, req model.ChatRequest) (*model.ChatResponse, error) {
		return &model.ChatResponse{Message: model.Message{Role: "assistant", ToolCalls: []model.ToolCall{{ID: "child-call", Name: "calculator", Arguments: `{"expression":"21+21"}`}}}, Usage: model.Usage{PromptTokens: 9000, CompletionTokens: 50, TotalTokens: 9050}, FinishReason: "tool_calls"}, nil
	}}
	cfg := testSubagentConfig(6)
	cfg.PerTurnTokenCeiling = 15000
	exec := newSubagentExecutor(p, cfg, nil, nil, nil, nil, nil, nil, nil)
	out, usage, err := exec(context.Background(), "calculate 21 plus 21 and verify the result")
	var ce *core.TurnCeilingError
	if !errors.As(err, &ce) {
		t.Fatalf("expected a ceiling error, got %v", err)
	}
	t.Logf("child calls=%d usage=%d output=%q summary=%q", p.calls, usage.Tokens, out, ce.PartialSummary())
	if !strings.Contains(ce.PartialSummary(), "42") {
		t.Fatal("fixture missing calculator output")
	}
	if !strings.Contains(out, "42") {
		t.Error("child summary was available but omitted from executor output")
	}
}
