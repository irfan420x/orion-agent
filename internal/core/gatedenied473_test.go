package core

// r473 lane A gatedenied473 (Vega detfinal454 verdict
// 9584ada1 residual 2): recordChainOutcome416 sets
// cf.chainDone + cf.chainDenied on gate denial, and the
// detfinal454 delivery fires on forceFinalStep &&
// cf.chainDone — so an owner-denied type/click chain with a
// Title in hand delivered a clean "Verified from the live
// tab" final that never said the legs were denied and never
// executed. The deterministic final must name the denial;
// the successful-chain final stays byte-identical, and a
// denied chain with no title keeps today's model path.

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

type deniedStub473 struct {
	mu    sync.Mutex
	calls int
}

func (*deniedStub473) Name() string        { return "browser" }
func (*deniedStub473) Description() string { return "browser stub" }
func (*deniedStub473) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*deniedStub473) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "browser", Description: "browser stub", Parameters: map[string]any{"type": "object"}}
}
func (b *deniedStub473) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	if strings.Contains(string(raw), `"snapshot"`) {
		return "Browser session (firefox) snapshot:\nPage: about:blank\nOrigin: about:blank (pass exactly this as expect_origin when clicking/typing/scrolling below)\n\n[no visible text]", nil
	}
	return "Browser session (firefox): navigated to https://duckduckgo.com/\n" +
		"Page: https://duckduckgo.com/\n" +
		"Origin: https://duckduckgo.com (pass exactly this as expect_origin when clicking/typing/scrolling below)\n" +
		"Title: DuckDuckGo - Protection. Privacy. Peace of mind.\n\n[withheld: page text]", nil
}

// denyChainGate473 approves plain browser calls and denies
// any call carrying a type leg (value), like an owner
// refusing the type/click chain at the permission gate.
func denyChainGate473() *permissions.Gate {
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		approve := !strings.Contains(req.Arguments, `"value"`)
		go gate.Resolve(req.ID, approve, nil)
		return nil
	})
	return gate
}

func TestGateDenied473FinalNamesDenial(t *testing.T) {
	tool := &deniedStub473{}
	toolFreeCalls := 0
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			toolFreeCalls++
			return final432("model final answer", 8000), nil
		}
		switch call {
		case 1, 2:
			// Plain navigate: first is chain-force stubbed,
			// the repeat executes and puts the homepage
			// Title in hand.
			return step432(fmt.Sprintf("c%d", call), `{"action":"navigate","url":"https://duckduckgo.com/"}`, 8000), nil
		case 3:
			// The type/click chain: owner denies at gate.
			return step432("c3", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"textarea[name=q]","value":"orion agent","text":"Search"}`, 8000), nil
		default:
			return step432(fmt.Sprintf("c%d", call), `{"action":"snapshot"}`, 8000), nil
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	a.SetPermissionGate(denyChainGate473())
	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	out, err := a.Run(ctx, armedInput432)
	if err != nil {
		t.Fatalf("gate-denied task err = %v, want honest deterministic answer", err)
	}
	if strings.HasPrefix(out, "Verified from the live tab") {
		t.Fatalf("gate-denied out = %q, must not claim verified chain final", out)
	}
	if !strings.Contains(out, "denied") || !strings.Contains(out, "not executed") {
		t.Fatalf("gate-denied out = %q, want denial + legs-not-executed wording", out)
	}
	if !strings.Contains(out, "Title: DuckDuckGo") {
		t.Fatalf("gate-denied out = %q, want real Title evidence kept", out)
	}
	if toolFreeCalls != 0 {
		t.Fatalf("tool-free provider calls = %d, want 0 (deterministic final)", toolFreeCalls)
	}
}

// Innocent: denied chain with no Title in hand — no
// deterministic final is invented; the model path stands.
func TestGateDenied473NoTitleKeepsModelFinal(t *testing.T) {
	tool := &deniedStub473{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("c1", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"textarea[name=q]","value":"orion agent","text":"Search"}`, 8000), nil
		}
		return final432("the browser action was denied, so I could not search", 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	a.SetPermissionGate(denyChainGate473())
	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	out, err := a.Run(ctx, armedInput432)
	if err != nil || out != "the browser action was denied, so I could not search" {
		t.Fatalf("denied no-title task = %q, %v; want model final unchanged", out, err)
	}
}
