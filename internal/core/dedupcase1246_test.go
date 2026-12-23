package core

// r1246 dedup field-name case class: the round-221 dedup key
// was failKey (CanonicalToolArguments, case-sensitive keys,
// unknown fields kept), while tool arg structs unmarshal
// case-insensitively and ignore unknown fields (decodeArgs,
// no DisallowUnknownFields). So file_read {"path":"/x"} then
// {"Path":"/x"} — or the same call plus a junk field —
// executed the identical read again, evading the dedup stub;
// r1226/r1235 fixed this class only for the shell/code
// repeat-success key. Values stay case-sensitive: a path
// differing only by case is a different call and must run.

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestDedupCase1246FieldVariantStubbed(t *testing.T) {
	call := func(id, args string) model.ToolCall {
		return model.ToolCall{ID: id, Name: "file_read", Arguments: args}
	}
	tool := &dedupStubTool{name: "file_read", size: 20}
	a, _ := dedupAgent(t, stepProvider(
		call("1", `{"path":"/tmp/X.txt"}`),
		// Identical execution (struct unmarshal folds the
		// field name); must be dedup-stubbed, not re-run.
		call("2", `{"Path":"/tmp/X.txt"}`),
		// Junk unknown field is ignored by the tool; same call.
		call("3", `{"path":"/tmp/X.txt","junk":1}`),
		// Different value case = different file; must run.
		call("4", `{"path":"/tmp/x.txt"}`),
	), tool)
	out, err := a.Run(context.Background(), "read it")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil", out, err)
	}
	if got := tool.calls.Load(); got != 2 {
		t.Fatalf("file_read executed %d times, want 2 (case-variant + junk-field repeats stubbed, value-case change runs)", got)
	}
}
