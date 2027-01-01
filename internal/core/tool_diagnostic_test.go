package core

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

func TestToolDiagnostics(t *testing.T) {
	t.Run("provider_receives_bound_results", func(t *testing.T) {
		shell := &f34ShellStub{typedStubTool: typedStubTool{name: "shell_exec", result: "exit_code: 127\n"}, code: 1}
		write := fileWriteStub17()
		reg := tools.NewRegistry()
		for _, tool := range []tools.Tool{shell, write} {
			if err := reg.Register(tool); err != nil {
				t.Fatal(err)
			}
		}
		replies := []string{
			toolCallReply(t, "search", "shell_exec", `{"command":"grep -q absent file.txt"}`, "tool_calls"),
			toolCallReply(t, "write", "file_write", `{"path":"notes.txt"}`, "tool_calls"),
			textReply(t, "done"),
		}
		server := newMockOpenAIServer(t, func(n int, _ mockRequest) (int, string) {
			if n > len(replies) {
				return 400, "unexpected request"
			}
			return 200, replies[n-1]
		})
		p, err := model.NewProvider(model.ProviderConfig{Name: "openrouter", APIKey: "mock-only", BaseURL: server.URL(), Model: "test/mock:free"})
		if err != nil {
			t.Fatal(err)
		}
		a := newTestAgent(t, testConfig(6), p, reg, newFakeStore())
		if _, err := a.Run(t.Context(), "search and write notes"); err != nil {
			t.Fatal(err)
		}
		if server.CallCount() != 3 || len(write.executedArgs()) != 0 {
			t.Fatal("bad proposal executed or missing recovery turn")
		}
		for i, want := range []struct{ id, code string }{{"search", "search.empty"}, {"write", "schema.invalid"}} {
			msgs := messagesOf(t, server.Requests()[i+1])
			found := false
			for _, m := range msgs {
				if m["role"] == "tool" && m["tool_call_id"] == want.id {
					body, _ := m["content"].(string)
					found = strings.Contains(body, "[Orion "+want.code+" ")
				}
			}
			if !found {
				t.Errorf("missing %s for %s", want.code, want.id)
			}
		}
	})
	t.Run("live_disconnect", func(t *testing.T) {
		click := &errorBrowserJournalTool{recordingTool: recordingTool{name: "mcp__live__click"}}
		look := &recordingTool{name: "mcp__live__look"}
		input := &recordingTool{name: "mcp__live__type"}
		reg := tools.NewRegistry()
		handoff := &recordingTool{name: "mcp__live__handoff"}
		for _, tool := range []tools.Tool{click, input, look, handoff} {
			if err := reg.Register(tool); err != nil {
				t.Fatal(err)
			}
		}
		a := newTestAgent(t, testConfig(6), &fakeProvider{}, reg, newFakeStore())
		state := a.newToolTurnState()
		var stats toolBatchStats
		var out []model.Message
		calls := []model.ToolCall{
			{ID: "one", Name: click.Name(), Arguments: `{"ref":"e1"}`},
			{ID: "two", Name: look.Name(), Arguments: "{}"},
			{ID: "three", Name: click.Name(), Arguments: `{"ref":"e2"}`},
			{ID: "four", Name: input.Name(), Arguments: `{"ref":"e3","text":"hello"}`},
			{ID: "five", Name: handoff.Name(), Arguments: "{}"},
		}
		err := a.executeToolBatch(t.Context(), 1, calls, model.Usage{}, new(int), new(bool), state, &stats, func(m model.Message) { out = append(out, m) })
		if err != nil || len(out) != 5 || handoff.callCount() != 1 || click.callCount() != 1 || look.callCount() != 1 || input.callCount() != 0 {
			t.Fatalf("click=%d look=%d type=%d err=%v results=%+v", click.callCount(), look.callCount(), input.callCount(), err, out)
		}
		for i, m := range out {
			if m.ToolCallID != calls[i].ID || strings.Contains(m.Content, "browser.effect_unknown") != (i != 1 && i != 4) {
				t.Fatal(m)
			}
		}
		if a.newToolTurnState().browserEffectPending {
			t.Fatal("pending state leaked into a new turn")
		}
	})
	t.Run("openrouter_retries_after_disconnect", func(t *testing.T) {
		click := &errorBrowserJournalTool{recordingTool: recordingTool{name: "mcp__live__click"}}
		reg := tools.NewRegistry()
		if err := reg.Register(click); err != nil {
			t.Fatal(err)
		}
		replies := []string{
			toolCallReply(t, "first", click.Name(), `{"ref":"e1"}`, "tool_calls"),
			toolCallReply(t, "repeat", click.Name(), `{"ref":"e2"}`, "tool_calls"),
			textReply(t, "Unable to confirm."),
		}
		server := newMockOpenAIServer(t, func(n int, _ mockRequest) (int, string) {
			if n > len(replies) {
				return 400, "unexpected request"
			}
			return 200, replies[n-1]
		})
		p, err := model.NewProvider(model.ProviderConfig{Name: "openrouter", APIKey: "mock-only", BaseURL: server.URL(), Model: "test/mock:free"})
		if err != nil {
			t.Fatal(err)
		}
		a := newTestAgent(t, testConfig(6), p, reg, newFakeStore())
		_, err = a.Run(t.Context(), "check the active view")
		if err != nil || click.callCount() != 1 || server.CallCount() != 3 {
			t.Fatalf("err=%v clicks=%d requests=%d", err, click.callCount(), server.CallCount())
		}
		for i, id := range []string{"first", "repeat"} {
			msgs := messagesOf(t, server.Requests()[i+1])
			last := msgs[len(msgs)-1]
			body, _ := last["content"].(string)
			if last["tool_call_id"] != id || !strings.Contains(body, "browser.effect_unknown") || !strings.Contains(body, "Do not repeat") {
				t.Errorf("missing uncertainty for %s: %v", id, last)
			}
		}
	})
	t.Run("caps_and_untrusted_text", func(t *testing.T) {
		p := &preparedToolCall{result: tools.TextOnly("Error: browser.effect_unknown")}
		if d := p.classifyResult(false); d.Code != "" {
			t.Fatal(d)
		}
		p.result.ExitCode = f34Code(127)
		if d := p.classifyResult(false); d.Code != "process.exit_127" {
			t.Fatal(d)
		}
		s := &toolTurnState{turnBudget: 1000, stepBudget: 1000}
		before := p.result.Text
		s.annotateResult(p, invalidProposalDiagnostic(), len(before)+1)
		if p.result.Text != before || s.stepUsed != 0 {
			t.Fatal("partial hint")
		}
		s.annotateResult(p, invalidProposalDiagnostic(), 1000)
		if s.stepUsed == 0 || s.stepUsed != s.turnUsed || s.turnUsed != len(p.result.Text)-len(before) {
			t.Fatal("hint charge")
		}
	})
}
