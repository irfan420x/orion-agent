package core

import (
	"context"
	"testing"
)

// taskid859: first leg of the task-identity bundle. The tool
// journal keyed replay on the bare update id, so two different
// tasks sharing an update id (different surface or chat) could
// replay each other's recorded tool results. Replay must be
// scoped to the full task identity; pre-859 unstamped records
// still replay (24h retention bounds the compat window).

func TestTaskIdentityContext859(t *testing.T) {
	id := TaskIdentity{Surface: "telegram", ChatID: 77, SenderID: 9, UpdateID: 100}
	ctx := WithTaskIdentity(context.Background(), id)
	if got, ok := TaskIdentityFromContext(ctx); !ok || got != id {
		t.Fatalf("identity = %+v, %v; want %+v, true", got, ok, id)
	}
	if got := UpdateIDFromContext(ctx); got != 100 {
		t.Fatalf("update id = %d, want 100 (legacy seam kept)", got)
	}
	if _, ok := TaskIdentityFromContext(context.Background()); ok {
		t.Fatal("background ctx must carry no identity")
	}
	cleared := ClearTaskIdentity(ctx)
	if _, ok := TaskIdentityFromContext(cleared); ok {
		t.Fatal("cleared ctx must carry no identity")
	}
	if got := UpdateIDFromContext(cleared); got != 0 {
		t.Fatalf("cleared update id = %d, want 0", got)
	}
	// A leftover/steered message is a new task: same surface and
	// chat, new update id, sender unknown (0), never the main
	// turn's sender.
	lf := id.RebindUpdate(101)
	if lf.Surface != "telegram" || lf.ChatID != 77 || lf.UpdateID != 101 || lf.SenderID != 0 {
		t.Fatalf("rebound identity = %+v", lf)
	}
}

func TestJournalReplayScopedToTaskIdentity859(t *testing.T) {
	j, err := NewToolJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mine := TaskIdentity{Surface: "telegram", ChatID: 77, SenderID: 9, UpdateID: 100}
	if err := j.RecordTask(mine, "shell_exec", `{"cmd":"ls"}`, "mine", 0, false); err != nil {
		t.Fatal(err)
	}
	if got, _, ok := j.LookupTask(mine, "shell_exec", `{"cmd":"ls"}`, 0); !ok || got != "mine" {
		t.Fatalf("same-task lookup = %q, %v; want mine, true", got, ok)
	}
	// Same update id, different chat: a different task. Its turn
	// must execute fresh, never replay this task's result.
	otherChat := TaskIdentity{Surface: "telegram", ChatID: 88, SenderID: 9, UpdateID: 100}
	if got, _, ok := j.LookupTask(otherChat, "shell_exec", `{"cmd":"ls"}`, 0); ok {
		t.Fatalf("cross-chat lookup replayed %q, want miss", got)
	}
	// Same update id and chat id, different surface: also a
	// different task (Discord snowflake vs Telegram counter).
	otherSurface := TaskIdentity{Surface: "discord", ChatID: 77, SenderID: 9, UpdateID: 100}
	if got, _, ok := j.LookupTask(otherSurface, "shell_exec", `{"cmd":"ls"}`, 0); ok {
		t.Fatalf("cross-surface lookup replayed %q, want miss", got)
	}
	// Legacy unstamped record (pre-859 file) still replays for a
	// stamped task: compat inside the 24h retention window.
	if err := j.Record(200, "shell_exec", `{"cmd":"pwd"}`, "legacy", 0, false); err != nil {
		t.Fatal(err)
	}
	legacyTask := TaskIdentity{Surface: "telegram", ChatID: 77, SenderID: 9, UpdateID: 200}
	if got, _, ok := j.LookupTask(legacyTask, "shell_exec", `{"cmd":"pwd"}`, 0); !ok || got != "legacy" {
		t.Fatalf("legacy lookup = %q, %v; want legacy, true", got, ok)
	}
	// Stamped record survives a reload (restart) with its scope.
	j2, err := NewToolJournal(j.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if got, _, ok := j2.LookupTask(otherChat, "shell_exec", `{"cmd":"ls"}`, 0); ok {
		t.Fatalf("reloaded cross-chat lookup replayed %q, want miss", got)
	}
	if got, _, ok := j2.LookupTask(mine, "shell_exec", `{"cmd":"ls"}`, 0); !ok || got != "mine" {
		t.Fatalf("reloaded same-task lookup = %q, %v; want mine, true", got, ok)
	}
}
