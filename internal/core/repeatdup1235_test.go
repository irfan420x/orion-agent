package core

// r1235 repeat-key duplicate case-variant class (Vega
// repeat1226 verdict residual 1, probe-proven): when one
// shell_exec/code_exec call carries several case variants of
// a semantic field ({"Command":"echo A","COMMAND":"echo B"}),
// Go struct unmarshal executes the LAST variant in JSON order
// (shellExecArgs/codeExecArgs, json.Unmarshal), but
// repeatSuccessKey1182 unmarshalled into a map — order lost —
// and keyed on the exact canonical key if present, else the
// sorted-first variant. So the key could name a command that
// never ran: an executed-echo-A call counted as echo-B
// (wrongful stub) and an executed-echo-B call keyed as echo-X
// (evasion). The key must resolve variants in JSON order,
// last wins, exactly as the tool's unmarshal does. Same seam
// as repeat1226_test.go (Agent.Run, scripted provider, stubs).

import (
	"context"
	"errors"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func TestRepeatDup1235LastVariantWinsKey(t *testing.T) {
	call := func(id, args string) model.ToolCall {
		return model.ToolCall{ID: id, Name: "shell_exec", Arguments: args}
	}

	t.Run("reversed duplicates execute a different command, not stubbed", func(t *testing.T) {
		shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
		a, _ := dedupAgent(t, stepProvider(
			// Executes echo B (last variant wins).
			call("1", `{"Command":"echo A","COMMAND":"echo B"}`),
			call("2", `{"command":"echo B"}`),
			// Executes echo A — a different call, must run.
			call("3", `{"COMMAND":"echo B","Command":"echo A"}`),
		), shell)
		out, err := a.Run(context.Background(), "run it")
		if err != nil || out != "done" {
			t.Fatalf("Run = %q, %v; want done, nil (third call executes echo A, not a repeat of echo B)", out, err)
		}
		if got := shell.calls.Load(); got != 3 {
			t.Fatalf("shell_exec executed %d times, want 3 (reversed duplicate variants not wrongful-stubbed)", got)
		}
	})

	t.Run("duplicate variants cannot evade the armed count", func(t *testing.T) {
		shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
		a, _ := dedupAgent(t, stepProvider(
			// Both duplicate forms execute echo B (last wins).
			call("1", `{"command":"echo X","Command":"echo B"}`),
			call("2", `{"command":"echo B"}`),
			call("3", `{"command":"echo X","Command":"echo B"}`),
			call("4", `{"command":"echo B"}`),
		), shell)
		_, err := a.Run(context.Background(), "run it")
		var loopErr *FailLoopError
		if !errors.As(err, &loopErr) || !loopErr.RepeatSuccess1182 {
			t.Fatalf("err = %v (%T), want RepeatSuccess1182 FailLoopError", err, err)
		}
		if got := shell.calls.Load(); got != 2 {
			t.Fatalf("shell_exec executed %d times, want 2 (duplicate-variant repeats stubbed/refused)", got)
		}
	})
}
