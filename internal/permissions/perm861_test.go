package permissions

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/taskid"
)

// perm861: permission grants are bound to the task identity. A
// browser grant approved in one task must not be reused by
// another task/turn/chat/surface, and a turn with no identity
// neither creates nor rides one. Same task repeats still skip
// the prompt (r647 benchmark behaviour preserved).

func taskCtx861(chatID, senderID, updateID int64) context.Context {
	ctx := WithApprovalContext(context.Background(), chatID, senderID)
	return taskid.With(ctx, taskid.Identity{
		Surface: "telegram", ChatID: chatID, SenderID: senderID, UpdateID: updateID,
	})
}

const perm861Click = `{"action":"click","text":"Continue","expect_origin":"https://accounts.example.com"}`

func TestPerm861GrantBoundToTaskIdentity(t *testing.T) {
	g, prompts := grant647Gate(t, accessmode.Full, true)
	// Task A approves; repeat in task A rides the grant.
	for i := 0; i < 2; i++ {
		if ok, reason, _ := g.Check(taskCtx861(42, 42, 1001), "browser", perm861Click); !ok {
			t.Fatalf("task A click %d denied: %s", i, reason)
		}
	}
	if got := prompts.Load(); got != 1 {
		t.Fatalf("%d prompts in task A, want 1", got)
	}
	// Task B: same chat, same sender, new update — fresh card.
	if ok, reason, _ := g.Check(taskCtx861(42, 42, 1002), "browser", perm861Click); !ok {
		t.Fatalf("task B click denied: %s", reason)
	}
	if got := prompts.Load(); got != 2 {
		t.Errorf("%d prompts after task B, want 2 (no cross-task reuse)", got)
	}
	// Steered leftover of task B (rebound update) is a new task.
	leftover := taskid.Identity{Surface: "telegram", ChatID: 42, SenderID: 42, UpdateID: 1002}.RebindUpdate(1003)
	ctx := taskid.With(WithApprovalContext(context.Background(), 42, 0), leftover)
	if ok, reason, _ := g.Check(ctx, "browser", perm861Click); !ok {
		t.Fatalf("leftover click denied: %s", reason)
	}
	if got := prompts.Load(); got != 3 {
		t.Errorf("%d prompts after leftover, want 3", got)
	}
	// Same update id on another surface is another task.
	discord := taskid.With(WithApprovalContext(context.Background(), 42, 42),
		taskid.Identity{Surface: "discord", ChatID: 42, SenderID: 42, UpdateID: 1001})
	if ok, reason, _ := g.Check(discord, "browser", perm861Click); !ok {
		t.Fatalf("discord click denied: %s", reason)
	}
	if got := prompts.Load(); got != 4 {
		t.Errorf("%d prompts after other surface, want 4", got)
	}
	// No identity at all: prompts every time, creates nothing.
	for i := 0; i < 2; i++ {
		if ok, reason, _ := g.Check(ctxWithChat(t), "browser", perm861Click); !ok {
			t.Fatalf("identity-less click %d denied: %s", i, reason)
		}
	}
	if got := prompts.Load(); got != 6 {
		t.Errorf("%d prompts after identity-less turns, want 6", got)
	}
	// Identity chat mismatching the approval chat: no grant.
	mismatch := taskid.With(WithApprovalContext(context.Background(), 42, 42),
		taskid.Identity{Surface: "telegram", ChatID: 99, SenderID: 42, UpdateID: 1001})
	for i := 0; i < 2; i++ {
		if ok, reason, _ := g.Check(mismatch, "browser", perm861Click); !ok {
			t.Fatalf("mismatched click %d denied: %s", i, reason)
		}
	}
	if got := prompts.Load(); got != 8 {
		t.Errorf("%d prompts after mismatched identity, want 8", got)
	}
}

func TestPerm861DeclineInOtherTaskKeepsGrant(t *testing.T) {
	// A decline revokes only its own task's grant: task A keeps
	// riding after task B declines the same origin.
	g, prompts := grant647Gate(t, accessmode.Full, true)
	if ok, _, _ := g.Check(taskCtx861(42, 42, 2001), "browser", perm861Click); !ok {
		t.Fatal("task A seed denied")
	}
	// Flip the prompter to decline for task B's fresh card.
	g.prompter = func(ctx context.Context, req ApprovalRequest) error {
		prompts.Add(1)
		go g.Resolve(req.ID, false, nil)
		return nil
	}
	if ok, _, _ := g.Check(taskCtx861(42, 42, 2002), "browser", perm861Click); ok {
		t.Fatal("task B declined click approved")
	}
	if ok, reason, _ := g.Check(taskCtx861(42, 42, 2001), "browser", perm861Click); !ok {
		t.Fatalf("task A grant revoked by task B decline: %s", reason)
	}
	if got := prompts.Load(); got != 2 {
		t.Errorf("%d prompts, want 2 (seed + task B decline; task A rides)", got)
	}
}
