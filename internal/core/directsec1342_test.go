package core

// directsec1342 (Flag3): greet1341's direct step offers zero
// tools, yet a hallucinated restricted tool call (Classify
// != ClassSafe) fell through to normal execution. It must
// be DENIED: never executed, never escaped to the tool lane
// (escape would let the model re-plan the same restricted
// call with tools offered). Sentinel escape, skill detour
// escape and safe-tool execution are greet1341 behaviour,
// pinned by greet1341_test.go.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// directSecAgent1342 registers a recording shell_exec
// (ClassDestructive) beside a recording calculator
// (ClassSafe), with no permission gate: denial must come
// from the direct-turn rule itself, not the gate.
func directSecAgent1342(t *testing.T) (*Agent, *recordingTool, *recordingTool, *fakeProvider) {
	t.Helper()
	shell := &recordingTool{name: "shell_exec"}
	calc := &recordingTool{name: "calculator"}
	reg := tools.NewRegistry()
	for _, tool := range []tools.Tool{shell, calc} {
		if err := reg.Register(tool); err != nil {
			t.Fatalf("Register %s: %v", tool.Name(), err)
		}
	}
	prov := &fakeProvider{}
	agent := newTestAgent(t, testConfig(10), prov, reg, newFakeStore())
	return agent, shell, calc, prov
}

func TestDirectSec1342RestrictedCallDenied(t *testing.T) {
	for _, name := range []string{"shell_exec", "SHELL_EXEC", "web_search", "mcp__srv__tool", "totally_unknown_tool"} {
		t.Run(name, func(t *testing.T) {
			agent, shell, _, prov := directSecAgent1342(t)
			prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 && len(req.Tools) != 0 {
					t.Fatalf("step 1 offered %d tools, want 0", len(req.Tools))
				}
				if call > 1 {
					// An escape/re-plan step is a failure:
					// denial is terminal for the turn.
					return textResponse("ESCAPED-1342"), nil
				}
				return toolCallResponse("c1", name, `{"command":"id"}`), nil
			}
			out, err := agent.Run(context.Background(), "hi")
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if shell.callCount() != 0 {
				t.Fatalf("shell_exec executions = %d, want 0 (denied, not executed)", shell.callCount())
			}
			if got := prov.calls(); got != 1 {
				t.Fatalf("provider calls = %d, want exactly 1 (denied, not escaped)", got)
			}
			if !strings.Contains(out, "Nothing was run") {
				t.Fatalf("Run = %q, want the denial reply stating nothing ran", out)
			}
		})
	}
}

// A mixed batch is denied whole: the safe sibling must not
// execute either, or the restricted call rides in beside it.
func TestDirectSec1342MixedBatchDeniedWhole(t *testing.T) {
	agent, shell, calc, prov := directSecAgent1342(t)
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call > 1 {
			return textResponse("ESCAPED-1342"), nil
		}
		return &model.ChatResponse{
			Message: model.Message{
				Role: "assistant",
				ToolCalls: []model.ToolCall{
					{ID: "c1", Name: "calculator", Arguments: `{"text":"2+2"}`},
					{ID: "c2", Name: "shell_exec", Arguments: `{"command":"id"}`},
				},
			},
			FinishReason: "tool_calls",
		}, nil
	}
	out, err := agent.Run(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if shell.callCount() != 0 || calc.callCount() != 0 {
		t.Fatalf("executions shell=%d calc=%d, want 0/0 (batch denied whole)", shell.callCount(), calc.callCount())
	}
	if got := prov.calls(); got != 1 {
		t.Fatalf("provider calls = %d, want exactly 1 (denied, not escaped)", got)
	}
	if !strings.Contains(out, "Nothing was run") {
		t.Fatalf("Run = %q, want the denial reply", out)
	}
}
