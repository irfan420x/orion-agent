package core

// r1219 timeout-variation repeat guard: song1218 ran the
// identical ls+file verify twice with arguments
// {"command":"ls -lh ... && file ..."}, then a third time
// with the same command plus "timeout_seconds":120. The
// r1182/r1195 key covered ALL canonical arguments, so the
// execution-only timeout field missed the armed count and
// the third verify executed; only the 57645-token budget
// stop ended the turn. timeout_seconds bounds how long a
// shell_exec/code_exec call may run; it does not change
// what the call does or what an identical success means,
// so the repeat-success key must ignore it for those two
// tools. The identical-failure guard keeps the full key:
// retrying with a longer timeout after timeout failures is
// a legitimate change. Same seam as repeat1195_test.go
// (Agent.Run, scripted provider, stubs).

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func verifyCall1219(id, args string) model.ToolCall {
	return model.ToolCall{ID: id, Name: "shell_exec", Arguments: args}
}

// Two identical successes without a timeout, then the same
// command with timeout_seconds added: stub-steered without
// executing; a further repeat (timeout varied again) trips.
func TestRepeat1219TimeoutVariationStubThenTrip(t *testing.T) {
	shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
	a, mem := dedupAgent(t, stepProvider(
		verifyCall1219("1", `{"command":"ls -lh song.mp3 && file song.mp3"}`),
		verifyCall1219("2", `{"command":"ls -lh song.mp3 && file song.mp3"}`),
		verifyCall1219("3", `{"command":"ls -lh song.mp3 && file song.mp3","timeout_seconds":120}`),
		verifyCall1219("4", `{"command":"ls -lh song.mp3 && file song.mp3","timeout_seconds":10}`),
		verifyCall1219("5", `{"command":"ls -lh song.mp3 && file song.mp3"}`),
	), shell)
	_, err := a.Run(context.Background(), "download the song")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) || !loopErr.RepeatSuccess1182 {
		t.Fatalf("err = %v (%T), want RepeatSuccess1182 FailLoopError", err, err)
	}
	if got := shell.calls.Load(); got != 2 {
		t.Fatalf("shell_exec executed %d times, want 2 (timeout-varied repeats stubbed/refused)", got)
	}
	_, texts := toolMessageBytes(mem)
	if len(texts) != 4 {
		t.Fatalf("tool results = %d, want 4 (5th never requested)", len(texts))
	}
	if !strings.Contains(texts[2], "unchanged") || !strings.Contains(texts[2], "Do not repeat") {
		t.Fatalf("3rd result (timeout added) = %q, want steer stub", texts[2])
	}
}

// Below threshold the timeout field alone must not block
// the one verification repeat, and a different command with
// a timeout is a different call entirely.
func TestRepeat1219BelowThresholdAndDifferentCommandExecute(t *testing.T) {
	shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
	a, _ := dedupAgent(t, stepProvider(
		verifyCall1219("1", `{"command":"ls -lh song.mp3","timeout_seconds":120}`),
		verifyCall1219("2", `{"command":"ls -lh song.mp3"}`),
		verifyCall1219("3", `{"command":"file song.mp3","timeout_seconds":120}`),
	), shell)
	out, err := a.Run(context.Background(), "check the song")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil", out, err)
	}
	if got := shell.calls.Load(); got != 3 {
		t.Fatalf("shell_exec executed %d times, want 3", got)
	}
}
