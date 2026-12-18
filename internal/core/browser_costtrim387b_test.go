package core

// r387 lane B: a NEW tool_search reveal pasted the tool's full
// schema into tool-result history while the same definition also
// joined every later provider call — browser alone ~3.6k chars
// (~900 tok) resent on every remaining step of the turn. Atlas
// DDG click+type: 27,861 tok > 25k. The reveal result must be a
// compact ack; the definition in the tools list is the schema.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/skills"
)

func TestBrowserRevealAckCompact387b(t *testing.T) {
	a := deferralTestAgent(t)
	ctx := context.Background()
	res, denied := a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"browser"}`})
	if denied {
		t.Fatal("tool_search must not be gate-denied")
	}
	if !strings.HasPrefix(res.Text, "REVEALED: browser") {
		t.Fatalf("result must start REVEALED: browser, got:\n%s", res.Text)
	}
	if len(res.Text) > 200 {
		t.Errorf("browser reveal result = %d chars, want compact ack <200 (schema rides in tools list, not history)", len(res.Text))
	}
	if strings.Contains(res.Text, "expect_origin") || strings.Contains(res.Text, "ONE-CALL") {
		t.Errorf("reveal result pastes schema/description into history:\n%s", res.Text)
	}
	// The definition itself must still be offered next call.
	found := false
	for _, d := range a.toolDefinitions() {
		if d.Name == "browser" {
			found = true
			if !strings.Contains(d.Description, "ONE-CALL") {
				t.Errorf("browser definition lost its description")
			}
		}
	}
	if !found {
		t.Fatal("toolDefinitions must offer browser after reveal")
	}
	// Measured saving vs the registry's full-schema result.
	tool, ok := a.tools.Get("tool_search")
	if !ok {
		t.Fatal("tool_search not registered")
	}
	full, err := tool.Execute(ctx, []byte(`{"query":"browser"}`))
	if err != nil {
		t.Fatalf("registry tool_search: %v", err)
	}
	// r509 ackthresh509 (Vega union390 residual 1): the old absolute
	// >=3000 threshold went stale when desclean388b shrank the
	// definition (4149 -> 2708 chars); saving fell to ~2679 with the
	// ack unchanged at 122. Pin the durable invariant instead: the
	// ack must save at least 85% of the full result AND at least
	// 2000 chars (~500 tok/step) so the saving stays material even
	// as the definition keeps shrinking.
	if saved := len(full) - len(res.Text); saved < 2000 || saved*100 < len(full)*85 {
		t.Errorf("saving = %d chars (full %d, ack %d), want >=2000 and >=85%% of full", saved, len(full), len(res.Text))
	} else {
		t.Logf("browser reveal: full %d chars -> ack %d chars, saved %d chars (~%d tok/step resent)", len(full), len(res.Text), saved, saved/4)
	}
}

// Innocent paths unchanged: no-match stays REVEALED: none, and a
// skill-withheld reveal still names the restriction.
func TestRevealAckInnocent387b(t *testing.T) {
	a := deferralTestAgent(t)
	ctx := context.Background()
	res, _ := a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"zzzqqq"}`})
	if !strings.HasPrefix(res.Text, "REVEALED: none") {
		t.Errorf("no-match result changed:\n%s", res.Text)
	}
	a.setActiveSkill(skills.Skill{Name: "web-only", Tools: []string{"web_search"}})
	res, _ = a.executeToolResult(ctx, model.ToolCall{Name: "tool_search", Arguments: `{"query":"browser"}`})
	if !strings.Contains(res.Text, "not available while the active skill restricts tools") {
		t.Errorf("withheld note missing:\n%s", res.Text)
	}
	if defNameSet(a.toolDefinitions())["browser"] {
		t.Error("browser must stay hidden under skill restriction")
	}
}
