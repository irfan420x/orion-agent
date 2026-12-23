package core

// r1247 identical-failure guard case/junk evasion (Atlas
// order 4b409694 fix-forward). r1226 narrowed the
// identical-SUCCESS key for shell_exec/code_exec to the
// schema-known semantic fields, matched case-insensitively,
// dropping timeout in any case and junk fields — but the
// identical-FAILURE guard kept the plain failKey (folded
// name + canonical raw arguments, keys case-sensitive, junk
// kept). Go struct unmarshal honours "Command" exactly as
// "command" and ignores unknown fields, so a failing call
// repeated as {"Command":X,"junk":1} or with
// "Timeout_Seconds" for "timeout_seconds" executed the
// identical call under a fresh key and never armed the
// guard. The failure key now canonicalizes the same way,
// except the timeout VALUE stays in the key (r1219: a
// longer timeout after timeout failures is a legitimate
// change) — only its key case is folded. Same seam as
// repeat1226_test.go (Agent.Run, scripted provider, stubs).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// failKeyStubTool1247 always fails with a per-execution
// error text (digits are not folded by the same-error
// signature, so that guard stays out of these tests) and
// counts executions, proving refusal vs execution.
type failKeyStubTool1247 struct {
	name  string
	calls atomic.Int32
}

func (s *failKeyStubTool1247) Name() string        { return s.name }
func (s *failKeyStubTool1247) Description() string { return "failing stub" }
func (s *failKeyStubTool1247) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (s *failKeyStubTool1247) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: s.name, Description: "failing stub", Parameters: map[string]any{"type": "object"}}
}
func (s *failKeyStubTool1247) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	return "", fmt.Errorf("boom %d", s.calls.Add(1))
}

func failKeyAgent1247(t *testing.T, p model.Provider, stub *failKeyStubTool1247) *Agent {
	t.Helper()
	cfg := testConfig(40)
	cfg.DataDir = t.TempDir()
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatalf("Register %s: %v", stub.name, err)
	}
	return newTestAgent(t, cfg, p, reg, newFakeStore())
}

func TestFailKey1247CaseAndJunkFieldsDoNotEvadeFailureGuard(t *testing.T) {
	t.Run("shell case-variant timeout-case and junk arm then trip", func(t *testing.T) {
		shell := &failKeyStubTool1247{name: "shell_exec"}
		call := func(id, args string) model.ToolCall {
			return model.ToolCall{ID: id, Name: "shell_exec", Arguments: args}
		}
		a := failKeyAgent1247(t, stepProvider(
			call("1", `{"command":"false-cmd","timeout_seconds":30}`),
			call("2", `{"Command":"false-cmd","Timeout_Seconds":30,"junk":1}`),
			call("3", `{"COMMAND":"false-cmd","timeout_seconds":30,"other":"x"}`),
			call("4", `{"command":"false-cmd","timeout_seconds":30}`),
		), shell)
		_, err := a.Run(context.Background(), "run it")
		var loopErr *FailLoopError
		if !errors.As(err, &loopErr) || loopErr.RepeatSuccess1182 || loopErr.SameError {
			t.Fatalf("err = %v (%T), want identical-failure FailLoopError", err, err)
		}
		if got := shell.calls.Load(); got != 2 {
			t.Fatalf("shell_exec executed %d times, want 2 (case/junk-varied repeats refused)", got)
		}
	})

	t.Run("longer timeout after failures stays a different call", func(t *testing.T) {
		shell := &failKeyStubTool1247{name: "shell_exec"}
		call := func(id, args string) model.ToolCall {
			return model.ToolCall{ID: id, Name: "shell_exec", Arguments: args}
		}
		a := failKeyAgent1247(t, stepProvider(
			call("1", `{"command":"slow-cmd","timeout_seconds":30}`),
			call("2", `{"Command":"slow-cmd","Timeout_Seconds":30,"junk":1}`),
			call("3", `{"command":"slow-cmd","timeout_seconds":120}`),
		), shell)
		out, err := a.Run(context.Background(), "run it")
		if err != nil || out != "done" {
			t.Fatalf("Run = %q, %v; want done, nil (timeout value change is legitimate)", out, err)
		}
		if got := shell.calls.Load(); got != 3 {
			t.Fatalf("shell_exec executed %d times, want 3", got)
		}
	})

	t.Run("code_exec stdin stays semantic on the failure side", func(t *testing.T) {
		code := &failKeyStubTool1247{name: "code_exec"}
		call := func(id, args string) model.ToolCall {
			return model.ToolCall{ID: id, Name: "code_exec", Arguments: args}
		}
		a := failKeyAgent1247(t, stepProvider(
			call("1", `{"language":"python","code":"raise SystemExit(1)","stdin":"a"}`),
			call("2", `{"Language":"python","Code":"raise SystemExit(1)","Stdin":"a","junk":true}`),
			call("3", `{"language":"python","code":"raise SystemExit(1)","stdin":"b"}`),
		), code)
		out, err := a.Run(context.Background(), "run it")
		if err != nil || out != "done" {
			t.Fatalf("Run = %q, %v; want done, nil (different stdin is a different call)", out, err)
		}
		if got := code.calls.Load(); got != 3 {
			t.Fatalf("code_exec executed %d times, want 3", got)
		}
	})
}
