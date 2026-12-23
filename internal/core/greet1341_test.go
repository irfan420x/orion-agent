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

func TestGreet1341DirectTurnNoTools(t *testing.T) {
	for _, input := range []string{"হাই", "hi"} {
		t.Run(input, func(t *testing.T) {
			agent, _, _, prov, _ := skillTestAgent(t)
			var firstReq model.ChatRequest
			prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 {
					firstReq = req
				}
				if len(req.Tools) > 0 {
					// The live defect: tools offered -> the
					// provider invokes a skill instead of
					// replying, repeatedly.
					return toolCallResponse("c1", "skill", `{"name":"adder","task":"reply to user"}`), nil
				}
				return textResponse("DIRECT-REPLY-1341"), nil
			}
			out, err := agent.Run(context.Background(), input)
			if err != nil {
				t.Fatalf("Run(%q): %v", input, err)
			}
			if out != "DIRECT-REPLY-1341" {
				t.Fatalf("Run(%q) = %q, want the one direct reply", input, out)
			}
			if got := prov.calls(); got != 1 {
				t.Fatalf("provider calls = %d, want exactly 1", got)
			}
			if len(firstReq.Tools) != 0 {
				t.Fatalf("step 1 offered %d tools %v, want 0", len(firstReq.Tools), toolNamesOf(firstReq))
			}
		})
	}
}

// The escape: the provider semantically decides the short
// message needs action and replies the exact sentinel; step 2
// is the normal tool lane (tools offered, tool executed).
func TestGreet1341SentinelEscapesToTools(t *testing.T) {
	agent, calc, _, prov, _ := skillTestAgent(t)
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			if len(req.Tools) != 0 {
				t.Fatalf("step 1 offered %d tools, want 0", len(req.Tools))
			}
			return textResponse("ORION_NEEDS_TOOLS"), nil
		case 2:
			if len(req.Tools) == 0 {
				t.Fatal("escape step offered no tools")
			}
			return toolCallResponse("c1", "calculator", `{"text":"2+2"}`), nil
		default:
			return textResponse("ESCAPED-ANSWER-1341"), nil
		}
	}
	out, err := agent.Run(context.Background(), "play")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "ESCAPED-ANSWER-1341" {
		t.Fatalf("Run = %q, want escaped answer (sentinel never delivered)", out)
	}
	if got := calc.callCount(); got != 1 {
		t.Fatalf("calculator executions = %d, want 1", got)
	}
}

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
