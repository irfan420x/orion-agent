package core

// F19: validity/invalid-loop coverage formerly r432. Standalone
// click/type completion is removed (f19_norewrite_test.go); an
// invalid click must not latch complexFlow/grace and the second
// invalid call trips terminally. Seam: Agent.Run with scripted
// provider + browser stub refusing invalid args like the real
// tool (browserargs.Parse).

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

type clickRepairStub432 struct {
	mu   sync.Mutex
	args []string
}

func (*clickRepairStub432) Name() string        { return "browser" }
func (*clickRepairStub432) Description() string { return "browser stub" }
func (*clickRepairStub432) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*clickRepairStub432) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *clickRepairStub432) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	b.mu.Lock()
	b.args = append(b.args, string(raw))
	b.mu.Unlock()
	if _, err := browserargs.Parse(raw); err != nil {
		return "", err
	}
	return "results page title: orion agent at DuckDuckGo", nil
}
func (b *clickRepairStub432) executed() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.args...)
}

func step432(id, args string, tokens int) *model.ChatResponse {
	r := toolCallResponse(id, "browser", args)
	r.Usage = model.Usage{PromptTokens: tokens, TotalTokens: tokens}
	return r
}
func final432(text string, tokens int) *model.ChatResponse {
	r := textResponse(text)
	r.Usage = model.Usage{PromptTokens: tokens, TotalTokens: tokens}
	return r
}

const armedInput432 = "open duckduckgo.com in the browser, type orion agent and click Search, then tell me the results title"

// Invalid click{} after a simple navigate must not latch complex
// or grace: 25k regime + second invalid call trips terminally.
// Live shape burned 128,843 tok over 11 steps.
func TestInvalidClick432DoesNotLatchOrLoop(t *testing.T) {
	tool := &clickRepairStub432{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("i1", `{"action":"navigate","url":"https://duckduckgo.com/"}`, 8000), nil
		}
		return step432("i2", `{"action":"click"}`, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	_, err := a.Run(context.Background(), "open duckduckgo.com in the browser and tell me the title")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("invalid click loop err = %v, want FailLoopError terminal stop", err)
	}
	if prov.calls() != 3 {
		t.Errorf("provider calls = %d, want 3 (navigate + 2 invalid, then stop; never grace loop)", prov.calls())
	}
}

// Validity predicates: valid click latches (login grace innocent
// path), invalid/malformed browser calls do not; desktop tools
// unchanged.
func TestValidityLatch432Predicates(t *testing.T) {
	validClick := `{"action":"click","text":"Log in","expect_origin":"https://example.com"}`
	if !validComplexCall432("browser", validClick) || !validInteractiveCall432("browser", validClick) {
		t.Error("valid click must latch complex + interactive grace")
	}
	for _, args := range []string{
		`{"action":"click"}`,
		`{"action":"click","url":"https://example.com/"}`,
		`{"action":"type","selector":"#q"}`,
		`not json`,
		`{"action":"step"}`,
	} {
		if validComplexCall432("browser", args) || validInteractiveCall432("browser", args) {
			t.Errorf("invalid browser %s must not latch complex/grace", args)
		}
	}
	if !validInteractiveCall432("browser", `{"action":"navigate","url":"https://example.com/"}`) {
		t.Error("valid navigate stays interactive (innocent path)")
	}
	if validComplexCall432("browser", `{"action":"navigate","url":"https://example.com/"}`) {
		t.Error("plain navigate is simple, not complex")
	}
	for _, name := range []string{"ground", "screenshot", "input"} {
		if !validComplexCall432(name, `{}`) || !validInteractiveCall432(name, `{}`) {
			t.Errorf("%s classification changed, want complex+interactive", name)
		}
	}
}
