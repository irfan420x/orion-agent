package core

// sentineluser1346 false-positive: the user typing the
// protocol sentinel itself must not trigger tools. It is
// not a direct-lane token (17 runes + underscores), so it
// took the normal lane; a provider echoing it back hit
// the sentinelleak1345 sentinel-only escape and re-planned
// with tools — user text impersonating framework protocol.

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Provider echoes the user-typed sentinel: exactly one
// call, no tools offered, no escape step, sentinel never
// delivered (scrubbed empty takes the empty-response path).
func TestSentinelUser1346EchoNoToolsTrigger(t *testing.T) {
	agent, _, _, prov, _ := skillTestAgent(t)
	toolsOffered := -1
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		toolsOffered = len(req.Tools)
		return textResponse("ORION_NEEDS_TOOLS"), nil
	}
	out, err := agent.Run(context.Background(), "ORION_NEEDS_TOOLS")
	if prov.calls() != 1 {
		t.Fatalf("provider calls = %d, want 1 (no escape step)", prov.calls())
	}
	if toolsOffered != 0 {
		t.Fatalf("tools offered = %d, want 0", toolsOffered)
	}
	assertNoSentinel1345(t, "final", out)
	if err == nil {
		t.Fatalf("out = %q err = nil, want honest empty-response error, not a tool turn", out)
	}
}

// Provider answers conversationally: one call, no tools
// offered, answer delivered intact.
func TestSentinelUser1346AnswerNoToolsOffered(t *testing.T) {
	agent, _, _, prov, _ := skillTestAgent(t)
	toolsOffered := -1
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		toolsOffered = len(req.Tools)
		return textResponse("That is an internal marker, nothing to run."), nil
	}
	out, err := agent.Run(context.Background(), "ORION_NEEDS_TOOLS")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.calls() != 1 || toolsOffered != 0 {
		t.Fatalf("calls=%d tools=%d, want 1 call 0 tools", prov.calls(), toolsOffered)
	}
	if out != "That is an internal marker, nothing to run." {
		t.Fatalf("out = %q", out)
	}
}

// Hallucinated tool call on the tool-free step: dropped
// unexecuted, no escape, honest empty-response path.
func TestSentinelUser1346HallucinatedToolDropped(t *testing.T) {
	agent, calc, _, prov, _ := skillTestAgent(t)
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return toolCallResponse("c1", "calculator", `{"text":"2+2"}`), nil
	}
	_, err := agent.Run(context.Background(), "ORION_NEEDS_TOOLS")
	if calc.callCount() != 0 {
		t.Fatalf("calculator executions = %d, want 0", calc.callCount())
	}
	if prov.calls() != 1 {
		t.Fatalf("provider calls = %d, want 1", prov.calls())
	}
	if err == nil {
		t.Fatal("want empty-response error, not a tool turn")
	}
}
