package core

// r454 lane A detfinal454 (Atlas 99406ca8 repeat452 FAIL):
// chain succeeded and Title evidence was in hand, an extra
// snapshot read about:blank, then reserve-final forced the
// tool-free step and the routed free model deterministically
// 400'd ("toolcall model requires a non-empty 'tools' array").
// Free routing made the lean gate a coin flip. When budget
// already forces evidence-only synthesis and the chain legs
// are done with verified Title evidence in the transcript,
// deliver the deterministic evidence answer — no provider
// call, no coin flip.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

type detFinalStub454 struct {
	mu    sync.Mutex
	calls int
}

func (*detFinalStub454) Name() string        { return "browser" }
func (*detFinalStub454) Description() string { return "browser stub" }
func (*detFinalStub454) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*detFinalStub454) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *detFinalStub454) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	b.mu.Lock()
	b.calls++
	n := b.calls
	b.mu.Unlock()
	if n == 1 {
		// Live chain shape: intercept spam head, then header.
		return "Browser session (firefox): navigated to https://duckduckgo.com/ Intercept: teardown failed closed, so the tab may have been blanked.; typed into <textarea> textarea. verified=yes (11 chars).; clicked <button> Search via trusted input.\n" +
			"Page: https://duckduckgo.com/\n" +
			"Origin: https://duckduckgo.com (pass exactly this as expect_origin when clicking/typing/scrolling below)\n" +
			"Title: orion agent at DuckDuckGo\n\n[withheld: page text]", nil
	}
	return "Browser session (firefox) snapshot:\nPage: about:blank\nOrigin: about:blank (pass exactly this as expect_origin when clicking/typing/scrolling below)\n\n[no visible text]", nil
}

func TestDetFinal454NoToolFreeProviderCall(t *testing.T) {
	tool := &detFinalStub454{}
	toolFreeCalls := 0
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			toolFreeCalls++
			return nil, fmt.Errorf("or-free: request failed with status 400: The toolcall model requires a non-empty 'tools' array; it can only respond with a tool choice")
		}
		if call == 1 {
			return step432("c1", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"textarea[name=q]","value":"orion agent","text":"Search"}`, 8000), nil
		}
		return step432(fmt.Sprintf("c%d", call), `{"action":"snapshot"}`, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil {
		t.Fatalf("detfinal task err = %v, want deterministic clean answer", err)
	}
	if !strings.Contains(out, "Title: orion agent at DuckDuckGo") {
		t.Fatalf("detfinal out = %q, want verified Title in answer", out)
	}
	if toolFreeCalls != 0 {
		t.Fatalf("tool-free provider calls = %d, want 0 (no coin flip)", toolFreeCalls)
	}
}

// Innocent: no verified Title header in evidence — today's
// tool-free reserve-final still runs and its answer stands.
func TestDetFinal454NoTitleKeepsToolFreeFinal(t *testing.T) {
	tool := &armedStub434{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			return final432("model final answer", 8000), nil
		}
		if call == 1 {
			return step432("c1", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion agent","text":"Search"}`, 8000), nil
		}
		return step432(fmt.Sprintf("c%d", call),
			fmt.Sprintf(`{"action":"navigate","url":"https://duckduckgo.com/?q=%d"}`, call), 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil || out != "model final answer" {
		t.Fatalf("no-title task = %q, %v; want tool-free model final unchanged", out, err)
	}
}

func TestDetFinal454HelperBlankOnlyHonest(t *testing.T) {
	msgs := []model.Message{
		{Role: "user", Content: "search orion agent"},
		{Role: "tool", Content: blankResult452},
	}
	if got := deterministicChainFinal454(msgs); got != "" {
		t.Fatalf("deterministicChainFinal454(blank) = %q, want honest empty", got)
	}
}
