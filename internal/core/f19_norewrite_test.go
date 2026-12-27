package core

// F19: the provider's explicit browser steps are the approved and
// executed steps. Orion must not synthesize extra type/click/
// navigation/first-video legs, complete a standalone click/type
// from the owner's words, or turn a snapshot read into an action.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// toolResultsInReq19 collects tool-role contents visible to the
// provider on a request, so tests assert the result the model
// actually receives for correction.
func toolResultsInReq19(req model.ChatRequest) string {
	var b strings.Builder
	for _, m := range req.Messages {
		if m.Role == "tool" {
			b.WriteString(m.Content)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func runF19(t *testing.T, input string, prov *fakeProvider, tool *clickRepairStub432) string {
	t.Helper()
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), input)
	if err != nil {
		t.Fatalf("Run(%q): %v", input, err)
	}
	return out
}

func TestF19SnapshotStaysSnapshot(t *testing.T) {
	tool := &clickRepairStub432{}
	const snap = `{"action":"snapshot"}`
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("f19-snap", snap, 1000), nil
		}
		return final432("page read", 1000), nil
	}}
	out := runF19(t, "ekta bangla gan chalao", prov, tool)
	if out != "page read" {
		t.Fatalf("out = %q, want provider final", out)
	}
	exec := tool.executed()
	if len(exec) != 1 || exec[0] != snap {
		t.Fatalf("executed = %v, want exactly the proposed snapshot %s", exec, snap)
	}
}

func TestF19NavigateNotCompleted(t *testing.T) {
	tool := &clickRepairStub432{}
	const nav = `{"action":"navigate","url":"https://duckduckgo.com/"}`
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("f19-nav", nav, 1000), nil
		}
		return final432("page open", 1000), nil
	}}
	out := runF19(t, armedInput432, prov, tool)
	if out != "page open" {
		t.Fatalf("out = %q, want provider final", out)
	}
	exec := tool.executed()
	if len(exec) != 1 || exec[0] != nav {
		t.Fatalf("executed = %v, want exactly the proposed plain navigate %s (no type/click legs, no refusal)", exec, nav)
	}
	if prov.calls() != 2 {
		t.Errorf("provider calls = %d, want 2 (navigate, final)", prov.calls())
	}
}

func TestF19InvalidClickSpecificErrorNoRepair(t *testing.T) {
	tool := &clickRepairStub432{}
	const bad = `{"action":"click","expect_origin":"https://duckduckgo.com"}`
	const fixed = `{"action":"click","text":"Search","expect_origin":"https://duckduckgo.com"}`
	var seen string
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return step432("f19-bad", bad, 1000), nil
		case 2:
			seen = toolResultsInReq19(req)
			return step432("f19-fixed", fixed, 1000), nil
		}
		return final432("clicked", 1000), nil
	}}
	out := runF19(t, armedInput432, prov, tool)
	if out != "clicked" {
		t.Fatalf("out = %q, want provider final after its own correction", out)
	}
	if !strings.Contains(seen, "click needs exactly one of selector or text") {
		t.Errorf("tool result to provider = %q, want specific missing selector/text error", seen)
	}
	// F17 seam: the invalid proposal is corrected before
	// approval/execution — never repaired, never executed;
	// only the provider's own corrected proposal runs, as-is.
	exec := tool.executed()
	if len(exec) != 1 || exec[0] != fixed {
		t.Fatalf("executed = %v, want only provider correction unchanged (invalid click not executed)", exec)
	}
}

func TestF19MissingSelectorVsMissingOriginVsDenied(t *testing.T) {
	cases := []struct {
		name string
		args string
		deny bool
		want string
	}{
		{"missing selector", `{"action":"click","expect_origin":"https://duckduckgo.com"}`, false, "click needs exactly one of selector or text"},
		{"missing origin", `{"action":"click","text":"Search"}`, false, "needs expect_origin"},
		{"denied", `{"action":"click","text":"Search","expect_origin":"https://duckduckgo.com"}`, true, "permission denied"},
	}
	results := map[string]string{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := &clickRepairStub432{}
			var seen string
			prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 {
					return step432("f19-distinct", tc.args, 1000), nil
				}
				seen = toolResultsInReq19(req)
				return final432("reported", 1000), nil
			}}
			a, _, _ := budgetTestAgent(t, prov, tool)
			a.RestoreRevealedTools([]string{"browser"})
			ctx := context.Background()
			if tc.deny {
				var gate *permissions.Gate
				gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
					go gate.Resolve(req.ID, false, nil)
					return nil
				})
				a.SetPermissionGate(gate)
				ctx = permissions.WithApprovalContext(ctx, 42, 42)
			}
			if _, err := a.Run(ctx, armedInput432); err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !strings.Contains(seen, tc.want) {
				t.Errorf("result = %q, want containing %q", seen, tc.want)
			}
			results[tc.name] = seen
			if len(tool.executed()) != 0 {
				t.Errorf("invalid/denied call executed: %v", tool.executed())
			}
			for _, e := range tool.executed() {
				if e != tc.args {
					t.Errorf("executed args mutated: %s, want proposed %s", e, tc.args)
				}
			}
		})
	}
	if results["missing selector"] == results["missing origin"] ||
		results["missing selector"] == results["denied"] ||
		results["missing origin"] == results["denied"] {
		t.Errorf("results not distinct: %v", results)
	}
}

func TestF19ExplicitChainExecutesAsProposed(t *testing.T) {
	tool := &clickRepairStub432{}
	const chain = `{"action":"chain","expect_origin":"https://duckduckgo.com","steps":[{"click_text":"Search"},{"assert_text":"orion agent"}]}`
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("f19-chain", chain, 1000), nil
		}
		return final432("chain done", 1000), nil
	}}
	out := runF19(t, armedInput432, prov, tool)
	if out != "chain done" {
		t.Fatalf("out = %q, want provider final", out)
	}
	exec := tool.executed()
	if len(exec) != 1 || exec[0] != chain {
		t.Fatalf("executed = %v, want exactly the proposed explicit chain %s", exec, chain)
	}
}

func TestF19SecretValueNotSynthesized(t *testing.T) {
	tool := &clickRepairStub432{}
	const nav = `{"action":"navigate","url":"https://example.com/login"}`
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return step432("f19-secret", nav, 1000), nil
		}
		return final432("login page open", 1000), nil
	}}
	runF19(t, "open example.com in the browser, type my password hunter2 and click Log in", prov, tool)
	exec := tool.executed()
	if len(exec) != 1 || exec[0] != nav || strings.Contains(exec[0], "hunter2") {
		t.Fatalf("executed = %v, want plain proposed navigate, secret never synthesized", exec)
	}
}
