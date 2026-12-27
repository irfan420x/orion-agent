package core

// greet1341: a trivial single-token turn (হাই / hi, by shape —
// no language word list) is a direct main turn: step 1 offers
// zero tools, so the provider cannot
// detour into the skill tool; exactly one provider call, one
// reply. A provider that semantically needs tools escapes via
// the exact sentinel and the normal tool lane runs step 2.

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// A skill-only call on the tool-free step is the defect
// detour: dropped unexecuted, escape to the normal lane.
func TestGreet1341SkillCallOnDirectStepDropped(t *testing.T) {
	agent, calc, _, prov, _ := skillTestAgent(t)
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("c1", "skill", `{"name":"adder","task":"reply to user"}`), nil
		case 2:
			if len(req.Tools) == 0 {
				t.Fatal("escape step offered no tools")
			}
			return textResponse("AFTER-DETOUR-1341"), nil
		default:
			return textResponse("EXTRA-1341"), nil
		}
	}
	out, err := agent.Run(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "AFTER-DETOUR-1341" {
		t.Fatalf("Run = %q, want answer after detour escape", out)
	}
	if got := calc.callCount(); got != 0 {
		t.Fatalf("calculator executions = %d, want 0", got)
	}
}

// A real tool call on the direct step is the provider's
// semantic needs-tools signal in executable form: it runs.
func TestGreet1341RealToolCallOnDirectStepExecutes(t *testing.T) {
	agent, calc, _, prov, _ := skillTestAgent(t)
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return toolCallResponse("c1", "calculator", `{"text":"2+2"}`), nil
		}
		return textResponse("ACTED-1341"), nil
	}
	out, err := agent.Run(context.Background(), "play")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "ACTED-1341" {
		t.Fatalf("Run = %q, want acted answer", out)
	}
	if got := calc.callCount(); got != 1 {
		t.Fatalf("calculator executions = %d, want 1", got)
	}
}

// Non-trivial input keeps the normal lane: tools on step 1.
func TestGreet1341NonTrivialKeepsTools(t *testing.T) {
	for _, input := range []string{"download the song please", "17*23", "hello there friend"} {
		agent, _, _, prov, _ := skillTestAgent(t)
		var firstTools int
		prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call == 1 {
				firstTools = len(req.Tools)
			}
			return textResponse("NORMAL-1341"), nil
		}
		if _, err := agent.Run(context.Background(), input); err != nil {
			t.Fatalf("Run(%q): %v", input, err)
		}
		if firstTools == 0 {
			t.Fatalf("Run(%q): step 1 offered no tools, want normal lane", input)
		}
	}
}
