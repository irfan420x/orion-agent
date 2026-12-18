package core

// r434 lane A armedbudget: Atlas 29b2da76 live FAIL 55,984 tok,
// ceiling 65,536, type/click/title NOT done. Valid-but-failed
// complex call latched complexFlow and switched OFF the 25k
// enforcement while armed legs stayed undone; pending
// classification also ran before synth/repair rewrite.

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

type armedStub434 struct {
	mu       sync.Mutex
	args     []string
	fail     map[string]bool // actions whose execution fails
	failLegs bool            // navigate carrying legs also fails in-page
}

func (*armedStub434) Name() string        { return "browser" }
func (*armedStub434) Description() string { return "browser stub" }
func (*armedStub434) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*armedStub434) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *armedStub434) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	b.mu.Lock()
	b.args = append(b.args, string(raw))
	b.mu.Unlock()
	var parsed struct {
		Action string `json:"action"`
		Value  string `json:"value"`
		Text   string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parsed)
	// A navigate carrying type/click legs fails in-page too:
	// legs undone is the live shape, not a stub success.
	if b.fail[parsed.Action] ||
		(b.failLegs && parsed.Action == "navigate" && (parsed.Value != "" || parsed.Text != "")) {
		return "", fmt.Errorf("in-page leg failed for %s", string(raw))
	}
	return "results page title: orion agent at DuckDuckGo", nil
}
func (b *armedStub434) executed() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.args...)
}

// One valid click that fails in-page must not exit the 25k
// regime: armed legs undone, the turn wraps up (continuation
// grant once, then reserve-final) instead of burning to the
// 65,536 base ceiling.
func TestArmedUndone434FailedComplexKeeps25k(t *testing.T) {
	tool := &armedStub434{fail: map[string]bool{"click": true}, failLegs: true}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			return final432("could not complete the search", 8000), nil
		}
		if call == 1 {
			return step432("a1", `{"action":"click","text":"Search","expect_origin":"https://duckduckgo.com"}`, 8000), nil
		}
		return step432(fmt.Sprintf("a%d", call),
			fmt.Sprintf(`{"action":"navigate","url":"https://duckduckgo.com/?q=%d"}`, call), 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil || out != "could not complete the search" {
		t.Fatalf("armed undone task = %q, %v; want reserve-final wrap-up", out, err)
	}
	if prov.calls() != 4 {
		t.Errorf("provider calls = %d, want 4 (failed click + navigate + one continuation + final; never 65,536 burn)", prov.calls())
	}
}

// Rewrite-before-classify: at >=25k used, a plain navigate that
// synth completes into the chain is pending-complex and must
// execute, not die in the simple backstop.
func TestArmedUndone434SynthLegExecutesPastBackstop(t *testing.T) {
	tool := &armedStub434{fail: map[string]bool{"click": true}}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return step432("b1", `{"action":"click","text":"Search","expect_origin":"https://duckduckgo.com"}`, 13000), nil
		case 2:
			return step432("b2", `{"action":"navigate","url":"https://duckduckgo.com/"}`, 13000), nil
		}
		return final432("results title read", 1000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil || out != "results title read" {
		t.Fatalf("synth past backstop = %q, %v", out, err)
	}
	exec := tool.executed()
	if len(exec) != 2 || !strings.Contains(exec[1], `"value":"orion agent"`) ||
		!strings.Contains(exec[1], `"text":"Search"`) {
		t.Errorf("executions = %v, want failed click then synthesized chain", exec)
	}
}

// Innocent path: armed secret/login turn extracts no legs, so
// the armed budget never binds and r289 grace governs even
// when complex legs keep failing.
func TestArmedUndone434SecretLoginKeepsGrace(t *testing.T) {
	tool := &armedStub434{fail: map[string]bool{"click": true}}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 4 {
			return step432(fmt.Sprintf("c%d", call),
				fmt.Sprintf(`{"action":"click","text":"Log in %d","expect_origin":"https://example.com"}`, call), 15000), nil
		}
		return final432("login blocked", 1000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(),
		"open example.com in the browser, type my password and click Log in")
	if err != nil || out != "login blocked" {
		t.Fatalf("secret login task = %q, %v; want grace-governed completion", out, err)
	}
	if prov.calls() != 5 || len(tool.executed()) != 4 {
		t.Errorf("calls/executions = %d/%d, want 5/4 (no 25k armed cap on secret turn)",
			prov.calls(), len(tool.executed()))
	}
}
