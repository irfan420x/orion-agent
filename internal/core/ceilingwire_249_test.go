package core

// Round 249: ceiling projection wiring restore. Root cause: the
// r222 promotion kept turnceiling.go + seam tests but dropped the
// agent.go wiring leg, so ceilingProjectionForcesFinal had zero
// production callers on main 34a4abc5 and the 222 tests were red.
// This guard covers the interaction the 222 tests miss: deferred
// tool calls pending when the projection forces the final step
// must not trigger the deferred-reminder loop (which would pay
// another full prompt past the ceiling); r384 hard-stops before
// that step instead, partial findings terminal.

import (
	"context"
	"errors"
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
			r := overCapBatchFiller("w249", "datetime", model.ToolCall{ID: "tail-249", Name: "calculator", Arguments: `{"n":99}`})
			r.Usage = model.Usage{PromptTokens: 30000, TotalTokens: 30000}
			return r, nil
		case 2:
			// Projection 30k+30k < 65,536: tools still offered.
			if len(req.Tools) == 0 {
				t.Errorf("call 2: tools stripped before projection crossed ceiling")
			}
			return usageToolResponse("c2-249", 30000), nil
		default:
			t.Errorf("call %d: provider called after projection crossed ceiling", call)
			return usageToolResponse("cx-249", 30000), nil
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 65536 // explicit: hard stop (default now extends on progress)
	_, err := a.Run(context.Background(), "batch task near ceiling")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) || cerr.Ceiling != 65536 || cerr.Used != 60000 {
		t.Fatalf("deferred+projection err = %v, want TurnCeilingError 65536/60000", err)
	}
	if prov.calls() != 2 {
		t.Errorf("provider calls = %d, want 2 (hard stop, no reminder loop past ceiling)", prov.calls())
	}
	if reminderSeen {
		t.Error("deferred-reminder injected on/after forced-final step")
	}
}
