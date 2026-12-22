package tools

// r862 verify862: bind the verify verdict to task identity.
// The executor stamps verdict results (standalone verify +
// chain assert_text) with a second line "[orion-task <stamp>]"
// when the turn ctx carries a taskid859 identity; core's
// identity-bound deterministic final requires that exact
// stamp, so a verdict replayed from the journal, restored
// history, or another task/chat/turn cannot satisfy this
// task. Identity-less turns (CLI/cron/child) emit byte-
// identical pre-862 results. Pure string shaping over the
// leaf taskid stamp (Windows-ready).

import (
	"context"
	"strings"

	"github.com/irfan/orion/internal/taskid"
)

func stampVerifyTask862(ctx context.Context, text string) string {
	id, ok := taskid.FromContext(ctx)
	if !ok {
		return text
	}
	head, rest, _ := strings.Cut(text, "\n")
	out := head + "\n[orion-task " + taskid.Stamp(id) + "]"
	if rest != "" {
		out += "\n" + rest
	}
	return out
}
