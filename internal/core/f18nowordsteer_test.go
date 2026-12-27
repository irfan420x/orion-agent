package core

// F18 (stability FIX-PLAN 2026-12-26): account Cancel/Change/Free
// and screenshot-first instructions must not be triggered by words
// in the owner's input. Quoted, translated, unit-test and negated
// mentions arm nothing: no injected action instruction, no
// pre-revealed browser/screenshot, no tool call the model did not
// itself propose. A real proposal the model makes still goes
// through the permission gate exactly as proposed, and a denied
// capture proposal still blocks shell/code own-capture bypass for
// the rest of the turn — keyed on the denied proposal, never on
// input words.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

func TestF18NoWordSteerNoCall(t *testing.T) {
	inputs := []string{
		"Translate 'cancel my subscription' into Bengali",
		"Write a unit test for the cancel subscription button",
		"Do not take a screenshot. Define the word screenshot.",
		"স্ক্রিনশট নিও না, শব্দটার মানে বলো",
		// Even a genuine-sounding ask gets no word-triggered
		// steer or pre-reveal: the provider decides, then
		// discovers the tool via tool_search.
		"Spotify Premium cancel koro",
		"screenshot nao",
	}
	for _, input := range inputs {
		var firstReq model.ChatRequest
		calls := 0
		fp := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			calls = call
			if call == 1 {
				firstReq = req
			}
			return textResponse("done"), nil
		}}
		a := deferralTestAgentWithProvider(t, fp)
		out, err := a.Run(context.Background(), input)
		if err != nil {
			t.Fatalf("%q: Run: %v", input, err)
		}
		if out != "done" || calls != 1 {
			t.Fatalf("%q: out=%q provider calls=%d, want scripted answer in one call", input, out, calls)
		}
		// No Orion-injected system message beyond the stable
		// prompt (paraphrase-resistant: any action instruction
		// would ride as an extra system message).
		systems := 0
		for _, m := range firstReq.Messages {
			if m.Role == "system" {
				systems++
			}
		}
		if systems != 1 {
			t.Fatalf("%q: %d system messages, want only the stable prompt: %+v", input, systems, firstReq.Messages)
		}
		offered := defNameSet(firstReq.Tools)
		if offered["browser"] || offered["screenshot"] {
			t.Fatalf("%q: browser/screenshot pre-revealed by input words, offered %v", input, offered)
		}
	}
}

// f18StubTool records every execution with its exact arguments.
type f18StubTool struct {
	mu   sync.Mutex
	name string
	args []string
}

func (s *f18StubTool) Name() string        { return s.name }
func (s *f18StubTool) Description() string { return "test tool " + s.name }
func (s *f18StubTool) RiskClass() permissions.Class {
	return permissions.Classify(s.name)
}
func (s *f18StubTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: s.name, Description: s.Description()}
}
func (s *f18StubTool) Execute(_ context.Context, raw json.RawMessage) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.args = append(s.args, string(raw))
	return "ok:" + s.name, nil
}
func (s *f18StubTool) executions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.args...)
}

// f18Agent builds an agent over stub tools with a gate that denies
// the named tools and approves everything else.
func f18Agent(t *testing.T, fp *fakeProvider, deny []string, stubs ...*f18StubTool) *Agent {
	t.Helper()
	reg := tools.NewRegistry()
	for _, s := range stubs {
		if err := reg.Register(s); err != nil {
			t.Fatal(err)
		}
	}
	rules := permissions.NewRuleStore("")
	for _, name := range deny {
		if err := rules.Set(name, permissions.ActionDeny); err != nil {
			t.Fatal(err)
		}
	}
	var gate *permissions.Gate
	gate = permissions.NewGate(rules, func(_ context.Context, req permissions.ApprovalRequest) error {
		go func() {
			time.Sleep(10 * time.Millisecond)
			gate.Resolve(req.ID, true, nil)
		}()
		return nil
	})
	a := newTestAgent(t, testConfig(8), fp, reg, newFakeStore())
	a.SetPermissionGate(gate)
	return a
}

func f18Ctx() context.Context {
	return permissions.WithApprovalContext(context.Background(), 42, 42)
}

// A real account/screenshot proposal from the model still needs
// consent: approved executes exactly as proposed, denied executes
// nothing and no retry is synthesized.
func TestF18RealProposalStillGated(t *testing.T) {
	chainArgs := `{"action":"chain","expect_origin":"https://example.com","steps":[{"click_text":"Account"},{"click_text":"Subscription"},{"click_text":"Cancel"},{"assert_text":"Free"}]}`
	for _, tc := range []struct {
		name string
		tool string
		args string
	}{
		{"browser chain", "browser", chainArgs},
		{"screenshot", "screenshot", `{}`},
	} {
		for _, approve := range []bool{true, false} {
			stub := &f18StubTool{name: tc.tool}
			fp := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 {
					return toolCallResponse("c1", tc.tool, tc.args), nil
				}
				return textResponse("done"), nil
			}}
			var deny []string
			if !approve {
				deny = []string{tc.tool}
			}
			a := f18Agent(t, fp, deny, stub)
			out, err := a.Run(f18Ctx(), "please handle this for me")
			if err != nil {
				t.Fatalf("%s approve=%v: Run: %v", tc.name, approve, err)
			}
			if out != "done" {
				t.Fatalf("%s approve=%v: out=%q, want done", tc.name, approve, out)
			}
			got := stub.executions()
			if approve {
				if len(got) != 1 || got[0] != tc.args {
					t.Fatalf("%s approved: executions=%v, want exactly the proposed call", tc.name, got)
				}
			} else if len(got) != 0 {
				t.Fatalf("%s denied: executions=%v, want none", tc.name, got)
			}
		}
	}
}

// After the owner denies a model-proposed capture, shell/code
// own-capture is refused for the rest of the turn (the denial must
// not be bypassed), while unrelated shell work still runs. The
// input contains no capture words: the block is keyed on the
// denied proposal alone.
func TestF18DeniedScreenshotShellBypassRefused(t *testing.T) {
	shot := &f18StubTool{name: "screenshot"}
	shell := &f18StubTool{name: "shell_exec"}
	fp := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("c1", "screenshot", `{}`), nil
		case 2:
			return toolCallResponse("c2", "shell_exec", `{"command":"gnome-screenshot -f /tmp/x.png"}`), nil
		case 3:
			return toolCallResponse("c3", "shell_exec", `{"command":"ls ~/Pictures"}`), nil
		default:
			return textResponse("done"), nil
		}
	}}
	a := f18Agent(t, fp, []string{"screenshot"}, shot, shell)
	out, err := a.Run(f18Ctx(), "check what is open on my desktop")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "done" {
		t.Fatalf("out=%q, want done", out)
	}
	if got := shot.executions(); len(got) != 0 {
		t.Fatalf("denied screenshot executed: %v", got)
	}
	got := shell.executions()
	if len(got) != 1 || !strings.Contains(got[0], "ls ~/Pictures") {
		t.Fatalf("shell executions=%v, want only the unrelated ls (own-capture refused)", got)
	}
}

// A second own-capture attempt after the refusal trips the turn
// instead of looping (bounded, r290/r400 pattern).
func TestF18DeniedScreenshotRepeatBypassTrips(t *testing.T) {
	shot := &f18StubTool{name: "screenshot"}
	shell := &f18StubTool{name: "shell_exec"}
	fp := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("c1", "screenshot", `{}`), nil
		case 2:
			return toolCallResponse("c2", "shell_exec", `{"command":"grim /tmp/x.png"}`), nil
		case 3:
			return toolCallResponse("c3", "shell_exec", `{"command":"spectacle -b -o /tmp/x.png"}`), nil
		default:
			return textResponse("done"), nil
		}
	}}
	a := f18Agent(t, fp, []string{"screenshot"}, shot, shell)
	_, err := a.Run(f18Ctx(), "check what is open on my desktop")
	if err == nil {
		t.Fatal("repeat own-capture after denial must trip the turn")
	}
	if got := shell.executions(); len(got) != 0 {
		t.Fatalf("own-capture executed after denial: %v", got)
	}
}
