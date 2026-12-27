package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// Weather token-bloat regression: a network tool denied at the
// approval gate must not send the model routing around the denial
// through other tools, re-sending the whole prompt floor per step
// (live: 5 steps x ~8.9k = 44,629 tokens for one weather ask).
// Prompter-failed (non-TTY: nobody could be asked) is terminal in
// the same batch — no further provider step at all. Owner-denied
// arms a block: the next network tool is refused unexecuted and
// the turn ends, while a text report / safe tool still works.

func networkDenialAgent(t *testing.T, prov *fakeProvider, gate *permissions.Gate, stubs ...*gateStubTool) *Agent {
	t.Helper()
	reg := tools.NewRegistry()
	for _, stub := range stubs {
		if err := reg.Register(stub); err != nil {
			t.Fatal(err)
		}
	}
	a := newTestAgent(t, testConfig(8), prov, reg, newFakeStore())
	a.SetPermissionGate(gate)
	return a
}

func fetchThenSearchProvider() *fakeProvider {
	return &fakeProvider{
		chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
			switch call {
			case 1:
				return toolCallResponse("call-1", "web_fetch", `{"url":"https://example.com/weather"}`), nil
			case 2:
				return toolCallResponse("call-2", "web_search", `{"query":"weather singapore"}`), nil
			default:
				return textResponse("routed-around"), nil
			}
		},
	}
}

func TestNetworkDenialPrompterFailedIsTerminal(t *testing.T) {
	gate := permissions.NewGate(permissions.NewRuleStore(""), func(context.Context, permissions.ApprovalRequest) error {
		return errors.New("stdin is not a terminal, so nobody can approve this call; re-run with --yes to auto-approve gated tools")
	})
	fetch := &gateStubTool{name: "web_fetch"}
	search := &gateStubTool{name: "web_search"}
	prov := fetchThenSearchProvider()
	a := networkDenialAgent(t, prov, gate, fetch, search)

	out, err := a.Run(context.Background(), "weather in singapore?")
	if err == nil {
		t.Fatalf("Run = %q, nil error; want terminal denial notice (model must not route around a prompter-failed denial)", out)
	}
	for _, want := range []string{"web_fetch", "could not ask for approval", "not an owner decline"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("terminal error = %q, want it to contain %q", err, want)
		}
	}
	if got := fetch.callCount() + search.callCount(); got != 0 {
		t.Errorf("network executions = %d, want 0 (denied fetch and routed-around search must never run)", got)
	}
	if prov.chatCalls != 1 {
		t.Errorf("provider steps = %d, want 1 (prompter-failed denial ends the turn with no further prompt resend)", prov.chatCalls)
	}
}

func TestNetworkDenialOwnerDeniedBlocksNextNetworkTool(t *testing.T) {
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		gate.Resolve(req.ID, false, nil)
		return nil
	})
	fetch := &gateStubTool{name: "web_fetch"}
	search := &gateStubTool{name: "web_search"}
	prov := fetchThenSearchProvider()
	a := networkDenialAgent(t, prov, gate, fetch, search)

	out, err := a.Run(context.Background(), "weather in singapore?")
	if err == nil {
		t.Fatalf("Run = %q, nil error; want terminal denial notice after the routed-around web_search", out)
	}
	for _, want := range []string{"web_search", "owner declined", "web_fetch"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("terminal error = %q, want it to contain %q", err, want)
		}
	}
	if got := fetch.callCount() + search.callCount(); got != 0 {
		t.Errorf("network executions = %d, want 0 (owner-denied fetch and bypass search must never run)", got)
	}
	if prov.chatCalls != 2 {
		t.Errorf("provider steps = %d, want 2 (denial step + blocked bypass step, then the turn ends)", prov.chatCalls)
	}
}

func TestNetworkDenialOwnerDeniedStillAllowsSafeToolAndReport(t *testing.T) {
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		gate.Resolve(req.ID, false, nil)
		return nil
	})
	fetch := &gateStubTool{name: "web_fetch"}
	calc := &gateStubTool{name: "calculator"}
	prov := &fakeProvider{
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			switch call {
			case 1:
				return toolCallResponse("call-1", "web_fetch", `{"url":"https://example.com/weather"}`), nil
			case 2:
				// The denial the model sees must name it an owner
				// decline, distinct from a prompter failure.
				joined := ""
				for _, m := range req.Messages {
					joined += m.Content + "\n"
				}
				if !strings.Contains(joined, "owner declined") {
					t.Errorf("denial result fed to model does not distinguish owner decline:\n%s", joined)
				}
				return toolCallResponse("call-2", "calculator", `{"expression":"1+1"}`), nil
			default:
				return textResponse("reported-denial"), nil
			}
		},
	}
	a := networkDenialAgent(t, prov, gate, fetch, calc)

	out, err := a.Run(context.Background(), "weather in singapore?")
	if err != nil {
		t.Fatalf("Run: %v (owner denial must still let the model use safe tools and report)", err)
	}
	if out != "reported-denial" {
		t.Errorf("Run = %q, want %q", out, "reported-denial")
	}
	if got := calc.callCount(); got != 1 {
		t.Errorf("calculator executions = %d, want 1 (safe tools are not blocked by a network denial)", got)
	}
	if got := fetch.callCount(); got != 0 {
		t.Errorf("web_fetch executions = %d, want 0", got)
	}
}
