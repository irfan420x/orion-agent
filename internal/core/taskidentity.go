package core

import "context"

// TaskIdentity is the stable identity of one user task (one
// inbound message turn): which surface it arrived on, which chat
// or session, who sent it, and the surface's message/update id.
// It is the first leg of the task-identity bundle — budget,
// permission, verification and the single-Telegram-message owner
// key on this identity in later legs instead of each inventing
// its own partial key (bare update id, bare chat id).
//
// SenderID is the actor, not part of the task key: the same task
// redelivered carries the same sender, and a steered leftover is
// a NEW task whose sender is unknown at the rebind seam (0),
// never silently the main turn's sender. Surface is a plain
// string ("telegram", "discord") because core must never import
// messaging; the gateway that mints the identity names itself.
type TaskIdentity struct {
	Surface  string
	ChatID   int64
	SenderID int64
	UpdateID int64
}

// Valid reports whether the identity can scope anything: a task
// needs a surface and a non-zero update id. ChatID may be 0 only
// for surfaces without chats; SenderID 0 means unknown actor.
func (id TaskIdentity) Valid() bool {
	return id.Surface != "" && id.UpdateID != 0
}

// SameTask reports whether two identities name the same task:
// same surface, chat and update id. Sender is deliberately not
// compared (see TaskIdentity). An invalid identity is the same
// task as nothing, not even itself.
func (id TaskIdentity) SameTask(other TaskIdentity) bool {
	return id.Valid() && other.Valid() &&
		id.Surface == other.Surface &&
		id.ChatID == other.ChatID &&
		id.UpdateID == other.UpdateID
}

// RebindUpdate returns the identity of a follow-up message in the
// same surface and chat (a steered leftover): new update id,
// sender unknown. The leftover is a new task and must never
// inherit the main turn's journal namespace or actor.
func (id TaskIdentity) RebindUpdate(updateID int64) TaskIdentity {
	return TaskIdentity{Surface: id.Surface, ChatID: id.ChatID, UpdateID: updateID}
}

type taskIdentityKey struct{}

// WithTaskIdentity carries id on ctx and also sets the legacy
// update-id seam (WithUpdateID), so existing journal/offset
// readers keep working unchanged. An invalid identity clears
// both: a half-identity must never scope replay or approvals.
func WithTaskIdentity(ctx context.Context, id TaskIdentity) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if !id.Valid() {
		return ClearTaskIdentity(ctx)
	}
	ctx = context.WithValue(ctx, taskIdentityKey{}, id)
	return WithUpdateID(ctx, id.UpdateID)
}

// TaskIdentityFromContext reads the identity carried by ctx.
// ok is false for entrypoints that mint none (CLI, cron, child
// turns) — callers must treat that as "unscoped", never invent
// an identity from partial fields.
func TaskIdentityFromContext(ctx context.Context) (TaskIdentity, bool) {
	if ctx == nil {
		return TaskIdentity{}, false
	}
	id, ok := ctx.Value(taskIdentityKey{}).(TaskIdentity)
	if !ok || !id.Valid() {
		return TaskIdentity{}, false
	}
	return id, true
}

// ClearTaskIdentity removes the identity and the legacy update
// id from ctx. Child/subagent turns run under it: a child must
// never share the parent task's journal namespace or actor.
func ClearTaskIdentity(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, taskIdentityKey{}, TaskIdentity{})
	return WithUpdateID(ctx, 0)
}
