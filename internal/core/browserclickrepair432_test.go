package core

// r432 lane A: Atlas 911f0ee3 live FAIL 128,843 tok — standalone
// click{} never synth-repaired, invalid click latched complexFlow
// escaping the 25k simple budget into 131,072 grace. Seam:
// Agent.Run with scripted provider + browser stub that refuses
// invalid args exactly like the real tool (browserargs.Parse).

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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

// Split flow: valid standalone type, then click{} — repair must
// complete the click from extracted label + known origin instead
// of dying invalid and looping.
func TestClickRepair432StandaloneClickCompleted(t *testing.T) {
	tool := &clickRepairStub432{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return step432("r1", `{"action":"type","selector":"textarea[name=q]","value":"orion agent","expect_origin":"https://duckduckgo.com"}`, 8000), nil
		case 2:
			return step432("r2", `{"action":"click"}`, 8000), nil
		}
		return final432("results title read", 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil || out != "results title read" {
		t.Fatalf("split click task = %q, %v; want repaired click then title", out, err)
	}
	exec := tool.executed()
	if len(exec) != 2 || prov.calls() != 3 {
		t.Fatalf("executions/calls = %d/%d, want 2/3 (%v)", len(exec), prov.calls(), exec)
	}
	if !strings.Contains(exec[1], `"text":"Search"`) ||
		!strings.Contains(exec[1], `"expect_origin":"https://duckduckgo.com"`) {
		t.Errorf("repaired click args = %s, want text=Search bound to duckduckgo origin", exec[1])
	}
}

// Type shapes: value without selector (defsel path) executes;
// selector without value gets the extracted owner value.
func TestClickRepair432TypeShapesCompleted(t *testing.T) {
	// value-only type: Parse-valid via defsel, then click{} repair.
	tool := &clickRepairStub432{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return step432("t1", `{"action":"type","value":"orion agent","expect_origin":"https://duckduckgo.com"}`, 8000), nil
		case 2:
			return step432("t2", `{"action":"click","expect_origin":"https://duckduckgo.com"}`, 8000), nil
		}
		return final432("results title read", 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil || out != "results title read" {
		t.Fatalf("defsel type task = %q, %v", out, err)
	}
	exec := tool.executed()
	if len(exec) != 2 {
		t.Fatalf("executions = %d, want 2 (%v)", len(exec), exec)
	}
	if parsed, perr := browserargs.Parse([]byte(exec[0])); perr != nil || !parsed.DefaultSelector406 {
		t.Errorf("type args = %s parsed=%+v err=%v, want defsel flag", exec[0], parsed, perr)
	}
	if !strings.Contains(exec[1], `"text":"Search"`) {
		t.Errorf("repaired click args = %s, want text=Search", exec[1])
	}

	// selector-only type: extracted value injected pre-gate.
	tool2 := &clickRepairStub432{}
	prov2 := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("t3", `{"action":"type","selector":"textarea[name=q]","expect_origin":"https://duckduckgo.com"}`, 8000), nil
		}
		return final432("typed", 8000), nil
	}}
	a2, _, _ := budgetTestAgent(t, prov2, tool2)
	a2.RestoreRevealedTools([]string{"browser"})
	if _, err := a2.Run(context.Background(), armedInput432); err != nil {
		t.Fatalf("selector-only type task: %v", err)
	}
	exec2 := tool2.executed()
	if len(exec2) != 1 || !strings.Contains(exec2[0], `"value":"orion agent"`) {
		t.Errorf("repaired type args = %v, want extracted value injected", exec2)
	}
}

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

// Repair guards: read-only turn, secret input, stray model value
// that is not owner intent, and cross-origin legs never repair.
func TestClickRepair432Guards(t *testing.T) {
	mk := func(input string) *toolTurnState {
		s := &toolTurnState{}
		s.cf.armed = chainForceIntent404(input)
		if s.cf.armed {
			s.cs = extractChainSynth409(input)
		}
		s.lastOrigin432 = "https://duckduckgo.com"
		return s
	}
	if got := mk("open duckduckgo.com in the browser and tell me the title").
		repairStandalone432("browser", `{"action":"click"}`); got != "" {
		t.Errorf("read-only turn repaired: %s", got)
	}
	if got := mk("open example.com in the browser, type my password hunter2 and click Log in").
		repairStandalone432("browser", `{"action":"click"}`); got != "" {
		t.Errorf("secret input repaired: %s", got)
	}
	s := mk(armedInput432)
	if got := s.repairStandalone432("browser", `{"action":"click","value":"something else"}`); got != "" {
		t.Errorf("stray non-intent value repaired: %s", got)
	}
	if got := s.repairStandalone432("browser",
		`{"action":"extract","url":"https://duckduckgo.com/","value":"orion agent","text":"Search","expect_origin":"https://evil.example"}`); got != "" {
		t.Errorf("cross-origin legs repaired: %s", got)
	}
	// Same-origin extract shape converts to the navigate chain.
	got := s.repairStandalone432("browser",
		`{"action":"extract","url":"https://duckduckgo.com/","value":"orion agent","text":"Search","expect_origin":"https://duckduckgo.com"}`)
	if !strings.Contains(got, `"action":"navigate"`) || strings.Contains(got, "expect_origin") {
		t.Errorf("same-origin extract legs = %s, want navigate chain without expect_origin", got)
	}
}
