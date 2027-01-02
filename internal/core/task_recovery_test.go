package core

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// Fixture only. Count invocations of a local fake that records a simulated effect
// and then returns an error before delivering the receipt.
func TestBrowserAmbiguousDispatchAcrossSurfaces(t *testing.T) {
	for _, name := range []string{"browser", "mcp__live__click"} {
		for _, scope := range []string{"interactive", "journal-no-update", "journal-with-update"} {
			t.Run(name+"/"+scope, func(t *testing.T) {
				stub := &errorBrowserJournalTool{recordingTool: recordingTool{name: name}}
				reg := tools.NewRegistry()
				if err := reg.Register(stub); err != nil {
					t.Fatal(err)
				}
				a := newTestAgent(t, testConfig(6), &fakeProvider{}, reg, newFakeStore())
				ctx := context.Background()
				if scope != "interactive" {
					j, e := NewToolJournal(t.TempDir())
					if e != nil {
						t.Fatal(e)
					}
					a.SetToolJournal(j)
				}
				if scope == "journal-with-update" {
					ctx = WithUpdateID(ctx, 811)
				}
				s := a.newToolTurnState()
				args := `{"action":"click","text":"Continue","expect_origin":"https://example.com"}`
				if name != "browser" {
					args = `{"ref":"e1","name":"Continue"}`
				}
				var out []model.Message
				for k, id := range []string{"one", "two"} {
					s.beginStep()
					e := a.executeToolBatch(ctx, k+1, []model.ToolCall{{ID: id, Name: name, Arguments: args}}, model.Usage{}, new(int), new(bool), s, new(toolBatchStats), func(m model.Message) { out = append(out, m) })
					if e != nil {
						t.Fatal(e)
					}
				}
				t.Logf("scope=%s tool=%s writes=%d first_hint=%t second=%q", scope, name, stub.callCount(), strings.Contains(out[0].Content, "browser.effect_unknown"), out[1].Content)
				if stub.callCount() != 1 {
					t.Errorf("expected exactly one dispatch after an uncertain result")
				}
			})
		}
	}
}

func TestDiscussionPreservesGeneralTools(t *testing.T) {
	for _, c := range []struct {
		q        string
		wantLive bool
	}{
		{"Use the live browser", true},
		{"Do not use the live browser. Calculate 4+4", false},
		{"What is a live browser?", false},
		{"Could you explain what a live browser is?", false},
		{"What does a live browser do?", false},
		{"I want to know how a live browser works", false},
		{"লাইভ ব্রাউজার আর হেডলেস ব্রাউজারের পার্থক্য কী?", false},
		{"লাইভ ব্রাউজিং করো", true},
		{"লাইভ ব্রাউজিং কী?", false},
		{"Fix the live browser integration and run tests", false},
		{"Please fix the live browser integration and run tests", false},
		{"How can I configure the headless browser?", false},
	} {
		var req model.ChatRequest
		p := &fakeProvider{chatFn: func(n int, r model.ChatRequest) (*model.ChatResponse, error) {
			if n == 1 {
				req = r
			}
			return textResponse("ok"), nil
		}}
		a := deferralTestAgentWithProvider(t, p)
		for _, op := range liveActions {
			if e := a.tools.Register(&gateStubTool{name: "mcp__live__" + op}); e != nil {
				t.Fatal(e)
			}
		}
		if _, e := a.Run(t.Context(), c.q); e != nil {
			t.Fatal(e)
		}
		names := defNameSet(req.Tools)
		t.Logf("%q tools=%d live=%t calculator=%t", c.q, len(req.Tools), names["mcp__live__status"], names["calculator"])
		if names["mcp__live__status"] != c.wantLive {
			t.Errorf("unexpected route for %q", c.q)
		}
	}
}

func TestLiveOwnerTransferWhileMutationPending(t *testing.T) {
	for _, durable := range []bool{false, true} {
		click := &errorBrowserJournalTool{recordingTool: recordingTool{name: "mcp__live__click"}}
		look := &recordingTool{name: "mcp__live__look"}
		hand := &recordingTool{name: "mcp__live__handoff"}
		reg := tools.NewRegistry()
		for _, tool := range []tools.Tool{click, look, hand} {
			if err := reg.Register(tool); err != nil {
				t.Fatal(err)
			}
		}
		a := newTestAgent(t, testConfig(6), &fakeProvider{}, reg, newFakeStore())
		ctx := context.Background()
		if durable {
			j, err := NewToolJournal(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a.SetToolJournal(j)
			ctx = WithTaskIdentity(ctx, TaskIdentity{Surface: "telegram", ChatID: 26, UpdateID: 821})
		}
		s := a.newToolTurnState()
		calls := []model.ToolCall{{ID: "click", Name: click.Name(), Arguments: `{"ref":"e1","name":"Continue"}`}, {ID: "look", Name: look.Name(), Arguments: "{}"}, {ID: "handoff", Name: hand.Name(), Arguments: "{}"}}
		var out []model.Message
		err := a.executeToolBatch(ctx, 1, calls, model.Usage{}, new(int), new(bool), s, new(toolBatchStats), func(m model.Message) { out = append(out, m) })
		if err != nil || len(out) != 3 {
			t.Fatalf("batch failed %v", err)
		}
		t.Logf("durable=%t dispatch click=%d look=%d handoff=%d final=%q", durable, click.callCount(), look.callCount(), hand.callCount(), out[2].Content)
		if click.callCount() != 1 || look.callCount() != 1 || hand.callCount() != 1 {
			t.Error("owner handoff unavailable after uncertain click")
		}
		// A handoff is not a receipt for the earlier click.
		retry := model.ToolCall{ID: "retry", Name: click.Name(), Arguments: `{"ref":"e2","name":"Continue"}`}
		err = a.executeToolBatch(ctx, 2, []model.ToolCall{retry}, model.Usage{}, new(int), new(bool), s, new(toolBatchStats), func(model.Message) {})
		if err != nil || click.callCount() != 1 {
			t.Fatalf("handoff cleared unresolved write: %v", err)
		}
	}
}

// Identical successful calls with unchanged inputs and outputs supply no new evidence.
// A finite mock avoids making a real provider request.
func TestUnchangedReadsDoNotRenewBudget(t *testing.T) {
	tool := &ceilingTool{}
	p := &fakeProvider{chatFn: func(n int, req model.ChatRequest) (*model.ChatResponse, error) {
		if n <= 12 {
			return usageToolResponse(fmt.Sprintf("same-%d", n), 30000), nil
		}
		return textResponse("scripted stop"), nil
	}}
	a, _, _ := budgetTestAgent(t, p, tool)
	var logs bytes.Buffer
	a.SetLogger(log.New(&logs, "", 0))
	out, err := a.Run(context.Background(), "Check the time once then give me the result.")
	extensions := strings.Count(logs.String(), "default ceiling extended")
	t.Logf("unchanged success, identical arguments: provider=%d tool=%d simulated usage=%d extensions=%d result=%q err=%v", p.calls(), tool.calls.Load(), 30000*tool.calls.Load(), extensions, out, err)
	if extensions > 1 || p.calls() > 5 {
		t.Error("unchanged successful reads repeatedly buy more budget without new evidence")
	}
}

func TestProjectedBudgetUsesSelectedTools(t *testing.T) {
	a := deferralTestAgentWithProvider(t, &fakeProvider{})
	for _, op := range liveActions {
		if err := a.tools.Register(&gateStubTool{name: "mcp__live__" + op}); err != nil {
			t.Fatal(err)
		}
	}
	msgs := []model.Message{{Role: "user", Content: "লাইভ ব্রাউজিং করো"}}
	for _, defs := range [][]model.ToolDefinition{a.liveDefinitions(), a.toolDefinitions(), nil} {
		want := estimateTurnPlan(msgs, defs, 0, 0).EstPromptTokens
		_, _, _, got := a.ceilingHardStopExt(model.Usage{TotalTokens: 1}, msgs, 0, false, 0, defs)
		if got != want {
			t.Errorf("catalog size %d: estimate %d, want %d", len(defs), got, want)
		}
	}
}

func TestProjectContinuationIsScoped(t *testing.T) {
	h := []model.Message{{Role: "user", Content: "test goal"}, {Role: "assistant", ToolCalls: []model.ToolCall{{Name: "file_write", Arguments: `{"path":"site.html","content":"private body"}`}}}, {Role: "tool", Content: "raw tool result"}}
	for _, input := range []string{"চালিয়ে যাও", "continue", "কন্টিনিউ করো"} {
		note := projectContinuation(input, h)
		if !strings.Contains(note, "site.html") || !strings.Contains(note, "test goal") || strings.Contains(note, "private body") || strings.Contains(note, "raw tool") {
			t.Error("wrong checkpoint")
		}
	}
	if projectContinuation("new question", h) != "" || projectContinuation("continue", append(h, model.Message{Role: "assistant", Content: "done"})) != "" {
		t.Fatal("project crossed a task boundary")
	}
}
