package core

// F19 armed split (formerly r456): one explicit leg succeeding
// must not mark the turn chain-complete while the other leg is
// undone (reserve continuation and detfinal key off chainDone).
// chainDone only when both explicit leg kinds succeeded, or on
// gate denial.

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/irfan/orion/internal/tools"
	"strings"
	"sync"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// splitStub456 fails the named action failTimes times, then
// succeeds with Title evidence (detfinal454 shape).
type splitStub456 struct {
	mu       sync.Mutex
	args     []string
	fail     map[string]int // action -> remaining failures
	failLegs bool           // navigate carrying legs always fails
}

func (*splitStub456) Name() string        { return "browser" }
func (*splitStub456) Description() string { return "browser stub" }
func (*splitStub456) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*splitStub456) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *splitStub456) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	b.mu.Lock()
	b.args = append(b.args, string(raw))
	var parsed struct {
		Action string `json:"action"`
		Value  string `json:"value"`
		Text   string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parsed)
	fail := b.fail[parsed.Action] > 0 ||
		(b.failLegs && parsed.Action == "navigate" && (parsed.Value != "" || parsed.Text != ""))
	if b.fail[parsed.Action] > 0 {
		b.fail[parsed.Action]--
	}
	b.mu.Unlock()
	if fail {
		// A target rejected before input is safe to re-plan. A generic
		// transport error after dispatch would be an ambiguous write.
		return "", &tools.ToolError{Tool: "browser", Kind: "preflight", Err: fmt.Errorf("target unavailable before input for %s", string(raw))}
	}
	return "Page: https://duckduckgo.com/\nTitle: orion agent at DuckDuckGo", nil
}
func (b *splitStub456) executed() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.args...)
}
func (b *splitStub456) countAction(action string) int {
	n := 0
	for _, a := range b.executed() {
		if strings.Contains(a, `"action":"`+action+`"`) {
			n++
		}
	}
	return n
}

const (
	typeArgs456  = `{"action":"type","selector":"textarea[name=q]","value":"orion agent","expect_origin":"https://duckduckgo.com"}`
	clickArgs456 = `{"action":"click","text":"Search","expect_origin":"https://duckduckgo.com"}`
)

// Type leg succeeds, click fails once: the click leg is still
// undone, so the reserve chain continuation must still grant
// its retry instead of reserve-final/detfinal ending the turn
// with the click never done.
func TestArmedSplit456TypeOKClickRetryGranted(t *testing.T) {
	tool := &splitStub456{fail: map[string]int{"click": 1}}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			return final432("could not complete the search", 8000), nil
		}
		if call == 1 {
			return step432("s1", typeArgs456, 8000), nil
		}
		return step432(fmt.Sprintf("s%d", call), clickArgs456, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil {
		t.Fatalf("split type-ok task err = %v, out = %q", err, out)
	}
	if tool.countAction("click") != 2 {
		t.Errorf("click executions = %d, want 2 (fail + granted retry); exec=%v out=%q calls=%d",
			tool.countAction("click"), tool.executed(), out, prov.calls())
	}
	if !strings.Contains(out, "Title: orion agent at DuckDuckGo") {
		t.Errorf("out = %q, want verified Title after both legs done", out)
	}
}

// Click leg succeeds, type fails once: symmetric — type leg
// still undone, continuation retry must be granted.
func TestArmedSplit456ClickOKTypeRetryGranted(t *testing.T) {
	tool := &splitStub456{fail: map[string]int{"type": 1}}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			return final432("could not complete the search", 8000), nil
		}
		if call == 1 {
			return step432("s1", clickArgs456, 8000), nil
		}
		return step432(fmt.Sprintf("s%d", call), typeArgs456, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil {
		t.Fatalf("split click-ok task err = %v, out = %q", err, out)
	}
	if tool.countAction("type") != 2 {
		t.Errorf("type executions = %d, want 2 (fail + granted retry); exec=%v out=%q calls=%d",
			tool.countAction("type"), tool.executed(), out, prov.calls())
	}
	if !strings.Contains(out, "Title: orion agent at DuckDuckGo") {
		t.Errorf("out = %q, want verified Title after both legs done", out)
	}
}

// Vega regression, both directions: one leg ok, the other
// fails forever — bounded wrap-up, never a grace-ceiling burn.
func TestArmedSplit456FailingLegLoopBounded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first string
		rest  string
		fail  map[string]int
	}{
		{"type-ok click-fail", typeArgs456, clickArgs456, map[string]int{"click": 99}},
		{"click-ok type-fail", clickArgs456, typeArgs456, map[string]int{"type": 99}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := &splitStub456{fail: tc.fail, failLegs: true}
			prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if len(req.Tools) == 0 {
					return final432("could not complete the search", 8000), nil
				}
				if call == 1 {
					return step432("s1", tc.first, 8000), nil
				}
				return step432(fmt.Sprintf("s%d", call), tc.rest, 8000), nil
			}}
			a, _, _ := budgetTestAgent(t, prov, tool)
			a.RestoreRevealedTools([]string{"browser"})
			out, err := a.Run(context.Background(), armedInput432)
			if err != nil || out != "could not complete the search" {
				t.Fatalf("failing-leg loop = %q, %v; want bounded reserve-final wrap-up", out, err)
			}
			if prov.calls() > 4 {
				t.Errorf("provider calls = %d, want <=4 (never 131,072 burn)", prov.calls())
			}
		})
	}
}

// Innocent split: both legs succeed at low cost — normal
// completion, model final stands.
func TestArmedSplit456BothLegsOKCompletes(t *testing.T) {
	tool := &splitStub456{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return step432("s1", typeArgs456, 1000), nil
		case 2:
			return step432("s2", clickArgs456, 1000), nil
		}
		return final432("results title read", 1000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil || out != "results title read" {
		t.Fatalf("both-legs split = %q, %v; want normal completion", out, err)
	}
	if len(tool.executed()) != 2 {
		t.Errorf("executions = %v, want type then click", tool.executed())
	}
}
