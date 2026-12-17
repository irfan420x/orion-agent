package core

// Round 249: ceiling projection wiring restore. Root cause: the
// r222 promotion kept turnceiling.go + seam tests but dropped the
// agent.go wiring leg, so ceilingProjectionForcesFinal had zero
// production callers on main 34a4abc5 and the 222 tests were red.
// This guard covers the interaction the 222 tests miss: deferred
// tool calls pending when the projection forces the final step
// must not trigger the deferred-reminder loop (which would pay
// another full prompt past the ceiling); the forced answer is
// delivered as-is.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestCeilingProjectionDeferredPending249(t *testing.T) {
	tool := &ceilingTool{}
	reminderSeen := false
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "still have pending tool calls") {
				reminderSeen = true
			}
		}
		switch call {
		case 1:
			// 8 fillers execute, tail deferred. 30k used.
			r := overCapBatch("w249", model.ToolCall{ID: "tail-249", Name: "calculator", Arguments: `{"n":99}`})
			r.Usage = model.Usage{PromptTokens: 30000, TotalTokens: 30000}
			return r, nil
		case 2:
			// Projection 30k+30k < 65,536: tools still offered.
			if len(req.Tools) == 0 {
				t.Errorf("call 2: tools stripped before projection crossed ceiling")
			}
			return usageToolResponse("c2-249", 30000), nil
		default:
			// Projection 60k+30k >= 65,536: tool-free forced final.
			if len(req.Tools) > 0 {
				return usageToolResponse("cx-249", 30000), nil
			}
			r := textResponse("forced answer, deferred dropped honestly")
			r.Usage = model.Usage{PromptTokens: 30000, TotalTokens: 30000}
			return r, nil
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	out, err := a.Run(context.Background(), "batch task near ceiling")
	if err != nil || out != "forced answer, deferred dropped honestly" {
		t.Fatalf("deferred+projection turn = %q, %v; want delivered forced answer, nil", out, err)
	}
	if prov.calls() != 3 {
		t.Errorf("provider calls = %d, want 3 (no reminder loop past ceiling)", prov.calls())
	}
	if reminderSeen {
		t.Error("deferred-reminder injected on/after forced-final step")
	}
}
