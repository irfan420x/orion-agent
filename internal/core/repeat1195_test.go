package core

// r1195 non-consecutive repeat guard: song1194 ran the same
// yt-dlp shell_exec to exit 0 three times, the r1182
// consecutive-only guard stubbed the 4th, and the 5th executed
// again before the 63739-token budget stop. Identical
// successes (same folded name + canonical args + identical
// result) must count across the whole task, intervening
// outcomes notwithstanding: A,A,other,A is stub-steered and
// a further unchanged A trips FailLoopError. Same seam as
// repeat1182_test.go (Agent.Run, scripted provider, stubs).

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func TestRepeat1195NonConsecutiveStubThenTrip(t *testing.T) {
	shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
	write := &dedupStubTool{name: "file_write", size: 10, class: permissions.ClassDestructive}
	a, mem := dedupAgent(t, stepProvider(
		shellCall("1"), shellCall("2"),
		model.ToolCall{ID: "3", Name: "file_write", Arguments: `{"path":"/tmp/x","content":"hi"}`},
		shellCall("4"), shellCall("5"), shellCall("6"),
	), shell, write)
	_, err := a.Run(context.Background(), "download the song")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("err = %v (%T), want *FailLoopError (A,A,other,A stubbed, next A trips)", err, err)
	}
	if !loopErr.RepeatSuccess1182 {
		t.Fatalf("loopErr = %+v, want RepeatSuccess1182 stop", loopErr)
	}
	if got := shell.calls.Load(); got != 2 {
		t.Fatalf("shell_exec executed %d times, want 2 (non-consecutive repeats stubbed/refused)", got)
	}
	if got := write.calls.Load(); got != 1 {
		t.Fatalf("file_write executed %d times, want 1", got)
	}
	_, texts := toolMessageBytes(mem)
	if len(texts) != 5 {
		t.Fatalf("tool results = %d, want 5 (6th never requested)", len(texts))
	}
	if !strings.Contains(texts[3], "unchanged") || !strings.Contains(texts[3], "Do not repeat") {
		t.Fatalf("4th result (A after other) = %q, want steer stub", texts[3])
	}
}

// Below threshold, an intervening call does not block the one
// verification repeat: A,other,A executes both times.
func TestRepeat1195InterveningBelowThresholdExecutes(t *testing.T) {
	shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
	write := &dedupStubTool{name: "file_write", size: 10, class: permissions.ClassDestructive}
	a, _ := dedupAgent(t, stepProvider(
		shellCall("1"),
		model.ToolCall{ID: "2", Name: "file_write", Arguments: `{"path":"/tmp/x","content":"hi"}`},
		shellCall("3"),
	), shell, write)
	out, err := a.Run(context.Background(), "check, write, recheck")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil", out, err)
	}
	if got := shell.calls.Load(); got != 2 {
		t.Fatalf("shell_exec executed %d times, want 2", got)
	}
}
