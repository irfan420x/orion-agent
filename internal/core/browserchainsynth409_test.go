package core

// F19: shared arg-capturing browser stub + plain-navigate
// script for neighbouring browser tests. Deterministic chain
// synthesis from owner intent is removed; behaviour coverage is
// in f19_norewrite_test.go.

import (
	"context"
	"encoding/json"
	"sync/atomic"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

type chainSynthStub409 struct {
	calls atomic.Int32
	args  atomic.Value // string, last executed arguments
}

func (*chainSynthStub409) Name() string        { return "browser" }
func (*chainSynthStub409) Description() string { return "browser stub" }
func (*chainSynthStub409) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*chainSynthStub409) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *chainSynthStub409) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	b.calls.Add(1)
	b.args.Store(string(raw))
	return "results page title: orion at DuckDuckGo", nil
}
func (b *chainSynthStub409) lastArgs() string {
	if v := b.args.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// plainThenTitle409 scripts a model: plain navigate, then answer.
func plainThenTitle409() *fakeProvider {
	return &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			r := toolCallResponse("cs-1", "browser", `{"action":"navigate","url":"https://duckduckgo.com/"}`)
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		r := textResponse("results title read")
		r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
		return r, nil
	}}
}
