package core

// F34: core classifies a benign shell search probe from the
// TYPED exit code (ToolResult.ExitCode) plus the command in the
// arguments — never by sniffing result text, where a printed
// number could flip the status. A grep/rg no-match (1) is not a
// tool error and does not arm the identical-failure guard; a
// missing command (127) still does both.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

func f34Code(n int) *int { return &n }

func TestF34BenignShellProbeClassification(t *testing.T) {
	cases := []struct {
		name string
		tool string
		args string
		code *int
		want bool
	}{
		{"grep no match", "shell_exec", `{"command":"grep -q missing file.txt"}`, f34Code(1), true},
		{"rg no match", "shell_exec", `{"command":"rg absent ."}`, f34Code(1), true},
		{"egrep path", "shell_exec", `{"command":"/usr/bin/egrep -q x f"}`, f34Code(1), true},
		{"case variant field", "shell_exec", `{"Command":"grep -q x f"}`, f34Code(1), true},
		{"missing command 127", "shell_exec", `{"command":"grep x"}`, f34Code(127), false},
		{"grep error 2", "shell_exec", `{"command":"grep -q x /no/such/file"}`, f34Code(2), false},
		{"grep success 0", "shell_exec", `{"command":"grep x f"}`, f34Code(0), false},
		{"no typed code", "shell_exec", `{"command":"grep -q x f"}`, nil, false},
		{"other tool", "code_exec", `{"command":"grep -q x f"}`, f34Code(1), false},
		{"non-search exit 1", "shell_exec", `{"command":"false"}`, f34Code(1), false},
		{"compound semicolon", "shell_exec", `{"command":"grep -q x f; false"}`, f34Code(1), false},
		{"pipeline", "shell_exec", `{"command":"cat f | grep -q x"}`, f34Code(1), false},
		{"or compound", "shell_exec", `{"command":"grep -q x f || false"}`, f34Code(1), false},
		{"subshell", "shell_exec", `{"command":"(grep -q x f)"}`, f34Code(1), false},
		{"redirect", "shell_exec", `{"command":"grep x f > out.txt"}`, f34Code(1), false},
		{"bad args", "shell_exec", `not json`, f34Code(1), false},
		{"empty command", "shell_exec", `{"command":"  "}`, f34Code(1), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isBenignShellProbeFailure(tc.tool, tc.args, tc.code); got != tc.want {
				t.Fatalf("isBenignShellProbeFailure(%q,%q,%v)=%v, want %v",
					tc.tool, tc.args, tc.code, got, tc.want)
			}
		})
	}
}

// f34ShellStub is a shell_exec-shaped tool returning a fixed
// typed exit code; its text deliberately carries the opposite
// number to prove core never sniffs it.
type f34ShellStub struct {
	typedStubTool
	code int
}

func (s *f34ShellStub) ExecuteResult(_ context.Context, _ json.RawMessage) (tools.ToolResult, error) {
	return tools.ToolResult{Text: s.result, Failed: s.code != 0, ExitCode: f34Code(s.code)}, nil
}

func f34RunBatch(t *testing.T, a *Agent, state *toolTurnState, args string) toolBatchStats {
	t.Helper()
	var stats toolBatchStats
	fetchCount := 0
	searchedUsable := false
	err := a.executeToolBatch(context.Background(), 1,
		[]model.ToolCall{{ID: "c1", Name: "shell_exec", Arguments: args}},
		model.Usage{}, &fetchCount, &searchedUsable, state, &stats,
		func(model.Message) {})
	if err != nil {
		t.Fatalf("executeToolBatch: %v", err)
	}
	return stats
}

// Identical grep no-match twice: no tool errors, fail-loop guard
// never arms. Identical missing-command (127) twice: tool errors
// counted and the guard arms, even though its text prints
// "exit_code: 1".
func TestF34FailureGuardDistinguishesBenignProbe(t *testing.T) {
	grepArgs := `{"command":"grep -q absent file.txt"}`

	benign := &f34ShellStub{
		typedStubTool: typedStubTool{name: "shell_exec", result: "exit_code: 1\noutput:\n127\n"},
		code:          1,
	}
	a := newTestAgent(t, testConfig(5), &fakeProvider{}, typedRegistry(t, benign), newFakeStore())
	state := a.newToolTurnState()
	for i := 0; i < 2; i++ {
		stats := f34RunBatch(t, a, state, grepArgs)
		if stats.toolErrors != 0 {
			t.Fatalf("benign probe run %d toolErrors=%d, want 0", i+1, stats.toolErrors)
		}
	}
	if loopErr := state.checkRepeat("shell_exec", grepArgs); loopErr != nil {
		t.Fatalf("benign probe armed fail-loop guard: %v", loopErr)
	}

	missing := &f34ShellStub{
		typedStubTool: typedStubTool{name: "shell_exec", result: "exit_code: 1\noutput:\n1\n"},
		code:          127,
	}
	a2 := newTestAgent(t, testConfig(5), &fakeProvider{}, typedRegistry(t, missing), newFakeStore())
	state2 := a2.newToolTurnState()
	for i := 0; i < 2; i++ {
		stats := f34RunBatch(t, a2, state2, grepArgs)
		if stats.toolErrors != 1 {
			t.Fatalf("127 run %d toolErrors=%d, want 1 (printed 1 must not mask typed 127)", i+1, stats.toolErrors)
		}
	}
	if loopErr := state2.checkRepeat("shell_exec", grepArgs); loopErr == nil {
		t.Fatal("127 twice did not arm fail-loop guard")
	}
}
