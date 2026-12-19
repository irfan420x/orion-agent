package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// defercap635: a provider response's tool-call count is
// provider-controlled; excess calls past the per-step cap are
// deferred for a names-only reminder. The deferred list must stay
// bounded in count and in stored name/arguments size so one
// response cannot blow up the reminder message, the log, dedupe
// CPU, or retained memory.
func TestDeferCap635BoundsDeferredCalls(t *testing.T) {
	var calls []model.ToolCall
	for i := 0; i < 5000; i++ {
		calls = append(calls, model.ToolCall{
			Name:      fmt.Sprintf("tool_%d", i),
			Arguments: fmt.Sprintf(`{"i":%d}`, i),
		})
	}
	got := appendDeferred(nil, calls...)
	if len(got) > 32 {
		t.Fatalf("deferred count = %d, want <= 32", len(got))
	}
	if len(got) == 0 || got[0].Name != "tool_0" {
		t.Fatalf("first deferred call not preserved: %+v", got)
	}

	// Appending more to a full list must not grow it.
	got = appendDeferred(got, model.ToolCall{Name: "late", Arguments: "{}"})
	if len(got) > 32 {
		t.Fatalf("deferred count after append to full list = %d, want <= 32", len(got))
	}

	// A single megabyte-scale name/arguments is stored bounded.
	huge := model.ToolCall{
		Name:      strings.Repeat("n", 1<<20),
		Arguments: strings.Repeat("a", 1<<20),
	}
	got = appendDeferred(nil, huge)
	if len(got) != 1 {
		t.Fatalf("huge call deferred count = %d, want 1", len(got))
	}
	if len(got[0].Name) > 80 {
		t.Fatalf("stored deferred name = %d bytes, want <= 80", len(got[0].Name))
	}
	if len(got[0].Arguments) > 300 {
		t.Fatalf("stored deferred arguments = %d bytes, want <= 300", len(got[0].Arguments))
	}
	// The raw executed call still removes its bounded entry.
	if rest := removeDeferred(got, huge); len(rest) != 0 {
		t.Fatalf("removeDeferred(huge) left %d entries, want 0", len(rest))
	}
}

// Innocents: ordinary deferral, folded-name dedupe, and removal
// behave exactly as before the cap.
func TestDeferCap635Innocents(t *testing.T) {
	a := model.ToolCall{Name: "web_fetch", Arguments: `{"url":"https://example.com"}`}
	b := model.ToolCall{Name: "shell_exec", Arguments: `{"command":"ls"}`}
	got := appendDeferred(nil, a, b)
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("ordinary deferred calls changed: %+v", got)
	}
	// Folded re-issue dedupes.
	got = appendDeferred(got, model.ToolCall{Name: "WEB_FETCH", Arguments: a.Arguments})
	if len(got) != 2 {
		t.Fatalf("folded duplicate not deduped: %+v", got)
	}
	// Removal of an executed call, and a non-matching removal.
	got = removeDeferred(got, a)
	if len(got) != 1 || got[0] != b {
		t.Fatalf("removeDeferred(a) = %+v, want [b]", got)
	}
	got = removeDeferred(got, model.ToolCall{Name: "nope", Arguments: "{}"})
	if len(got) != 1 {
		t.Fatalf("non-matching removal changed list: %+v", got)
	}
	// Distinct long-argument calls of different lengths are not
	// collapsed by the storage bound.
	long1 := model.ToolCall{Name: "t", Arguments: strings.Repeat("x", 1000)}
	long2 := model.ToolCall{Name: "t", Arguments: strings.Repeat("x", 2000)}
	got = appendDeferred(nil, long1, long2)
	if len(got) != 2 {
		t.Fatalf("distinct long-argument calls collapsed: %d entries", len(got))
	}
}
