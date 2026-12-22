// Package taskid is the leaf home of the task identity: the
// stable identity of one user task (one inbound message turn).
// It lives below core and permissions (perm861) so both can key
// on the same identity without an import cycle — core imports
// permissions, so permissions could never read a core-owned
// identity from the turn context, and permission grants stayed
// keyed on chat alone. Pure and platform-independent: no OS
// wiring, the same core on any surface (Windows-ready).
package taskid

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// Identity is one user task: which surface it arrived on, which
// chat or session, who sent it, and the surface's message/update
// id. Budget, permission, verification and the
// single-Telegram-message owner key on this identity instead of
// each inventing its own partial key (bare update id, bare chat
// id).
//
// SenderID is the actor, not part of the task key: the same task
// redelivered carries the same sender, and a steered leftover is
// a NEW task whose sender is unknown at the rebind seam (0),
// never silently the main turn's sender. Surface is a plain
// string ("telegram", "discord") because this package must never
// import messaging; the gateway that mints the identity names
// itself.
type Identity struct {
	Surface  string
	ChatID   int64
	SenderID int64
	UpdateID int64
}

// Valid reports whether the identity can scope anything: a task
// needs a surface and a non-zero update id. ChatID may be 0 only
// for surfaces without chats; SenderID 0 means unknown actor.
func (id Identity) Valid() bool {
	return id.Surface != "" && id.UpdateID != 0
}

// SameTask reports whether two identities name the same task:
// same surface, chat and update id. Sender is deliberately not
// compared (see Identity). An invalid identity is the same task
// as nothing, not even itself.
func (id Identity) SameTask(other Identity) bool {
	return id.Valid() && other.Valid() &&
		id.Surface == other.Surface &&
		id.ChatID == other.ChatID &&
		id.UpdateID == other.UpdateID
}

// RebindUpdate returns the identity of a follow-up message in
// the same surface and chat (a steered leftover): new update
// id, sender unknown. The leftover is a new task and must never
// inherit the main turn's journal namespace, budget, grants or
// actor.
func (id Identity) RebindUpdate(updateID int64) Identity {
	return Identity{Surface: id.Surface, ChatID: id.ChatID, UpdateID: updateID}
}

type identityKey struct{}

// With carries id on ctx. An invalid identity clears instead: a
// half-identity must never scope replay, budget or approvals.
func With(ctx context.Context, id Identity) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if !id.Valid() {
		return Clear(ctx)
	}
	return context.WithValue(ctx, identityKey{}, id)
}

// FromContext reads the identity carried by ctx. ok is false
// for entrypoints that mint none (CLI, cron, child turns) —
// callers must treat that as "unscoped", never invent an
// identity from partial fields.
func FromContext(ctx context.Context) (Identity, bool) {
	if ctx == nil {
		return Identity{}, false
	}
	id, ok := ctx.Value(identityKey{}).(Identity)
	if !ok || !id.Valid() {
		return Identity{}, false
	}
	return id, true
}

// Clear removes the identity from ctx. Child/subagent turns run
// under it: a child must never share the parent task's journal
// namespace, budget, grants or actor.
func Clear(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, identityKey{}, Identity{})
}

// Stamp is the opaque task stamp stamped into verify verdict
// results (verify862): truncated sha256 over the SameTask
// fields (surface, chat, update — sender excluded), so a
// verdict produced for one task cannot satisfy another and
// no raw chat/update id leaks into history or the final.
// Invalid identity stamps empty: nothing may scope on it.
func Stamp(id Identity) string {
	if !id.Valid() {
		return ""
	}
	sum := sha256.Sum256([]byte("orion-task-v1|" + id.Surface + "|" +
		strconv.FormatInt(id.ChatID, 10) + "|" +
		strconv.FormatInt(id.UpdateID, 10)))
	return hex.EncodeToString(sum[:8])
}
