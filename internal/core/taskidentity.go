package core

import (
	"context"

	"github.com/irfan/orion/internal/taskid"
)

// TaskIdentity is the stable identity of one user task (one
// inbound message turn), defined in the leaf taskid package
// (perm861) so permissions can key grants on the same identity
// core keys journal replay on — core imports permissions, so a
// core-owned identity was unreadable at the gate. This alias
// keeps every existing core/messaging call site unchanged.
type TaskIdentity = taskid.Identity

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
	ctx = taskid.With(ctx, id)
	return WithUpdateID(ctx, id.UpdateID)
}

// TaskIdentityFromContext reads the identity carried by ctx.
// ok is false for entrypoints that mint none (CLI, cron, child
// turns) — callers must treat that as "unscoped", never invent
// an identity from partial fields.
func TaskIdentityFromContext(ctx context.Context) (TaskIdentity, bool) {
	return taskid.FromContext(ctx)
}

// ClearTaskIdentity removes the identity and the legacy update
// id from ctx. Child/subagent turns run under it: a child must
// never share the parent task's journal namespace or actor.
func ClearTaskIdentity(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = taskid.Clear(ctx)
	return WithUpdateID(ctx, 0)
}
