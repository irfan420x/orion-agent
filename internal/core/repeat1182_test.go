package core

// r1182 repeat-command loop-break: identical (r1195: task-scoped, non-consecutive)
// SUCCESSES of a non-dedupable tool (r1181: shell_exec
// `yt-dlp --version` x5, 62490 tokens, budget stop) must not
// re-execute unbounded. Seam: Agent.Run with scripted provider
// + stub tools (same seam as toolbudget_dedup221_test.go).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

func shellCall(id string) model.ToolCall {
	return model.ToolCall{ID: id, Name: "shell_exec", Arguments: `{"command":"yt-dlp --version"}`}
}

// Two identical successes execute (first + one verification
// repeat), the third identical request is stub-steered without
// executing, and a fourth unchanged request trips the typed
// loop error instead of burning another prompt resend.
func TestRepeat1182IdenticalShellSuccessStubThenTrip(t *testing.T) {
	tool := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
	a, mem := dedupAgent(t, stepProvider(
		shellCall("1"), shellCall("2"), shellCall("3"), shellCall("4"), shellCall("5"),
	), tool)
	_, err := a.Run(context.Background(), "download the song")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("err = %v (%T), want *FailLoopError", err, err)
	}
	if !strings.Contains(err.Error(), "repeat-success") {
		t.Fatalf("err = %q, want repeat-success loop stop", err)
	}
	if got := tool.calls.Load(); got != 2 {
		t.Fatalf("shell_exec executed %d times, want 2 (3rd stubbed, 4th refused)", got)
	}
	_, texts := toolMessageBytes(mem)
	if len(texts) != 4 {
		t.Fatalf("tool results = %d, want 4 (linkage complete, 5th never requested)", len(texts))
	}
	if !strings.Contains(texts[2], "unchanged") || !strings.Contains(texts[2], "Do not repeat") {
		t.Fatalf("3rd result = %q, want steer stub naming unchanged result", texts[2])
	}
	// conclude1210 (song1209: download PASS, identical
	// read-only verify repeated steps 2/4/5/6, turn ended
	// as loop error instead of a success answer): the stub
	// must be a single conclude-now directive — give the
	// final answer now from the evidence already gathered,
	// no further tool calls — not a menu whose "next
	// action" option invites another call.
	if !strings.Contains(texts[2], "final answer now") ||
		!strings.Contains(texts[2], "evidence already gathered") ||
		!strings.Contains(texts[2], "no further tool calls") {
		t.Fatalf("3rd result = %q, want conclude-now steer (final answer now, evidence already gathered, no further tool calls)", texts[2])
	}
	if strings.Contains(texts[2], "next action") {
		t.Fatalf("3rd result = %q, steer must not offer a next-action option (song1209 loop)", texts[2])
	}
}

// Canonical arguments: key order does not make a repeat a
// different call.
func TestRepeat1182CanonicalArgsMatch(t *testing.T) {
	tool := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
	a, _ := dedupAgent(t, stepProvider(
		model.ToolCall{ID: "1", Name: "shell_exec", Arguments: `{"command":"yt-dlp --version","timeout":5}`},
		model.ToolCall{ID: "2", Name: "shell_exec", Arguments: `{"timeout":5,"command":"yt-dlp --version"}`},
		model.ToolCall{ID: "3", Name: "shell_exec", Arguments: `{"command":"yt-dlp --version","timeout":5}`},
	), tool)
	out, err := a.Run(context.Background(), "check version")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil (stub is not a failure)", out, err)
	}
	if got := tool.calls.Load(); got != 2 {
		t.Fatalf("shell_exec executed %d times, want 2", got)
	}
}

// r1195 supersedes the r1182 intervening-reset: counts are
// task-scoped, so A,A,other,A is stub-steered (not a failure;
// a model that then answers finishes cleanly). The trip leg
// is TestRepeat1195NonConsecutiveStubThenTrip.
func TestRepeat1182InterveningCallDoesNotReset(t *testing.T) {
	shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
	write := &dedupStubTool{name: "file_write", size: 10, class: permissions.ClassDestructive}
	a, _ := dedupAgent(t, stepProvider(
		shellCall("1"), shellCall("2"),
		model.ToolCall{ID: "3", Name: "file_write", Arguments: `{"path":"/tmp/x","content":"hi"}`},
		shellCall("4"),
	), shell, write)
	out, err := a.Run(context.Background(), "install then check")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil (stub is not a failure)", out, err)
	}
	if got := shell.calls.Load(); got != 2 {
		t.Fatalf("shell_exec executed %d times, want 2 (intervening write does not reset count)", got)
	}
}

type countingShellTool struct{ calls atomic.Int32 }

func (*countingShellTool) Name() string        { return "shell_exec" }
func (*countingShellTool) Description() string { return "counting stub" }
func (*countingShellTool) RiskClass() permissions.Class {
	return permissions.ClassDestructive
}
func (*countingShellTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "shell_exec", Description: "counting stub", Parameters: map[string]any{"type": "object"}}
}
func (c *countingShellTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	return fmt.Sprintf("state %d", c.calls.Add(1)), nil
}

// A different result each time is visible progress/state
// change, not a loop: every repeat executes.
func TestRepeat1182DifferentResultResets(t *testing.T) {
	tool := &countingShellTool{}
	cfg := testConfig(40)
	cfg.DataDir = t.TempDir()
	reg := tools.NewRegistry()
	if err := reg.Register(tool); err != nil {
		t.Fatalf("Register: %v", err)
	}
	a := newTestAgent(t, cfg, stepProvider(
		shellCall("1"), shellCall("2"), shellCall("3"), shellCall("4"),
	), reg, newFakeStore())
	if _, err := a.Run(context.Background(), "poll the counter"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := tool.calls.Load(); got != 4 {
		t.Fatalf("shell_exec executed %d times, want 4 (result changed each time)", got)
	}
}

// Polling/cheap tools legitimately repeat identically.
func TestRepeat1182ExemptPollingUnaffected(t *testing.T) {
	tool := &dedupStubTool{name: "process_list", size: 20}
	var calls []model.ToolCall
	for i := 0; i < 4; i++ {
		calls = append(calls, model.ToolCall{ID: fmt.Sprint(i), Name: "process_list", Arguments: `{}`})
	}
	a, _ := dedupAgent(t, stepProvider(calls...), tool)
	if _, err := a.Run(context.Background(), "watch processes"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := tool.calls.Load(); got != 4 {
		t.Fatalf("process_list executed %d times, want 4 (exempt polling tool)", got)
	}
}
