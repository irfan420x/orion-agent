package core

// r862 verify862: deterministic VERIFY final bound to task
// identity. A verdict stamped for another task (journal
// replay, restored/merged history, reused ToolCallID) or
// carrying no stamp must not satisfy an identity turn;
// identity-less turns keep legacy anchored behaviour.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/taskid"
)

func stamped862(id TaskIdentity, text string) string {
	head, rest, _ := strings.Cut(text, "\n")
	out := head + "\n[orion-task " + taskid.Stamp(id) + "]"
	if rest != "" {
		out += "\n" + rest
	}
	return out
}

func TestVerify862TaskBound(t *testing.T) {
	taskA := TaskIdentity{Surface: "telegram", ChatID: 42, SenderID: 7, UpdateID: 100}
	taskB := TaskIdentity{Surface: "telegram", ChatID: 42, SenderID: 7, UpdateID: 101}
	ctxA := WithTaskIdentity(context.Background(), taskA)
	ctxB := WithTaskIdentity(context.Background(), taskB)

	passA := msgs660("browser", verifyArgs660, "c1", stamped862(taskA, verifyPass660))
	if got := latestVerifyPassFinal862(ctxA, passA); !strings.Contains(got, "VERIFY PASS") {
		t.Fatalf("same-task stamped PASS must be terminal, got %q", got)
	}
	if got := latestVerifyPassFinal862(ctxB, passA); got != "" {
		t.Fatalf("other-task stamped PASS must not satisfy, got %q", got)
	}
	if got := deterministicVerifyFinal862(ctxB, passA); got != "" {
		t.Fatalf("other-task stamped PASS det-final must fail closed, got %q", got)
	}
	// Delimited history shape: stamp is line after verdict.
	delim := msgs660("browser", verifyArgs660, "c1",
		externalBegin655+"\n"+stamped862(taskA, verifyPass660))
	if got := latestVerifyPassFinal862(ctxA, delim); !strings.Contains(got, "VERIFY PASS") {
		t.Fatalf("delimited same-task PASS = %q", got)
	}
	// Unstamped (pre-862 / replayed) verdict in identity turn:
	// fail closed to provider final, never deterministic.
	unstamped := msgs660("browser", verifyArgs660, "c1", verifyPass660)
	if got := latestVerifyPassFinal862(ctxA, unstamped); got != "" {
		t.Fatalf("unstamped PASS in identity turn must fail closed, got %q", got)
	}
	// FAIL stamped for this task: honest det-final, not terminal.
	failA := msgs660("browser", verifyArgs660, "c1", stamped862(taskA, verifyFail660))
	if got := latestVerifyPassFinal862(ctxA, failA); got != "" {
		t.Fatalf("FAIL must stay recoverable, got %q", got)
	}
	if got := deterministicVerifyFinal862(ctxA, failA); !strings.Contains(got, "VERIFY FAIL") {
		t.Fatalf("same-task FAIL det-final = %q", got)
	}
	if got := deterministicVerifyFinal862(ctxB, failA); got != "" {
		t.Fatalf("other-task FAIL det-final must fail closed, got %q", got)
	}
	// Identity-less turn (CLI/cron/child): legacy anchored path.
	if got := latestVerifyPassFinal862(context.Background(), unstamped); !strings.Contains(got, "VERIFY PASS") {
		t.Fatalf("identity-less legacy PASS = %q", got)
	}
	// Stamp must not leak raw ids and must differ per task.
	if taskid.Stamp(taskA) == "" || taskid.Stamp(taskA) == taskid.Stamp(taskB) ||
		strings.Contains(taskid.Stamp(taskA), "42") && len(taskid.Stamp(taskA)) < 12 {
		t.Fatalf("stamp shape wrong: %q vs %q", taskid.Stamp(taskA), taskid.Stamp(taskB))
	}
	if taskid.Stamp(TaskIdentity{}) != "" {
		t.Fatal("invalid identity must have empty stamp")
	}
	// Sender is not part of the task key (SameTask semantics).
	taskA2 := taskA
	taskA2.SenderID = 0
	if taskid.Stamp(taskA) != taskid.Stamp(taskA2) {
		t.Fatal("stamp must ignore sender")
	}
}
