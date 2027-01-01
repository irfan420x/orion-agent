package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/skills"
	"github.com/irfan/orion/internal/tools"
)

// journalStep is one scripted Chat reply of the journal test
// provider: a tool call, a final answer, or a block on ctx
// cancellation (the kill stand-in: the provider never answers
// because the turn is killed first).
type journalStep struct {
	tool   *model.ToolCall
	answer string
	block  bool
}

// journalProvider is a scriptable model.Provider for the journal
// replay tests. Each Chat call runs the next scripted step; a
// step past the end of the script is an error, so a test that
// drives more provider calls than scripted fails loudly instead
// of answering from a stale script.
type journalProvider struct {
	mu    sync.Mutex
	steps []journalStep
	calls int
}

func (p *journalProvider) Name() string { return "journal-test" }

func (p *journalProvider) Chat(ctx context.Context, _ model.ChatRequest) (*model.ChatResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	if call > len(p.steps) {
		return nil, fmt.Errorf("journal-test provider: no script step for call %d", call)
	}
	step := p.steps[call-1]
	if step.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if step.tool != nil {
		return toolCallResponse(step.tool.ID, step.tool.Name, step.tool.Arguments), nil
	}
	return textResponse(step.answer), nil
}

func (p *journalProvider) Stream(_ context.Context, _ model.ChatRequest, _ func(chunk string) error) (*model.ChatResponse, error) {
	return nil, fmt.Errorf("journal-test provider: Stream unused")
}

func journalTestAgent(t *testing.T, prov model.Provider, reg *tools.Registry, journal *ToolJournal) *Agent {
	t.Helper()
	a := newTestAgent(t, testConfig(5), prov, reg, newFakeStore())
	if journal != nil {
		a.SetToolJournal(journal)
	}
	return a
}

// waitJournalRecord waits until the journal holds n records for
// update id (proving the record is durable), or fails the test.
func waitJournalRecord(t *testing.T, j *ToolJournal, updateID int64, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(j.Records(updateID)) < n {
		if time.Now().After(deadline) {
			t.Fatalf("journal for update %d still holds %d records, want %d", updateID, len(j.Records(updateID)), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestJournalReplaysToolAcrossRestart is the F-A9-1 regression
// test: a turn killed mid-execution (the provider never answers
// its second call because the run context is cancelled — the
// SIGTERM/restart stand-in) is re-delivered after the restart,
// and the tool it already ran executes exactly once across both
// runs. The "without journal" subtest is the negative control:
// without the fix the tool runs twice, proving the test is
// sensitive to the bug.
func TestJournalReplaysToolAcrossRestart(t *testing.T) {
	toolCall := &model.ToolCall{ID: "call-1", Name: "calculator", Arguments: `{"text":"hello"}`}

	runKilledTurn := func(t *testing.T, agent *Agent, echo *recordingTool, journal *ToolJournal) {
		t.Helper()
		ctx, cancel := context.WithCancel(WithUpdateID(context.Background(), 100))
		errCh := make(chan error, 1)
		go func() {
			_, err := agent.Run(ctx, "do the thing")
			errCh <- err
		}()
		// Wait for the record to be durable, then kill the
		// turn mid-execution (after the tool ran, before the
		// provider answered the next step).
		if journal != nil {
			waitJournalRecord(t, journal, 100, 1)
		} else {
			deadline := time.Now().Add(5 * time.Second)
			for echo.callCount() == 0 {
				if time.Now().After(deadline) {
					t.Fatal("run 1: tool never executed")
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		cancel()
		select {
		case err := <-errCh:
			if err == nil {
				t.Error("run 1: expected a cancellation error, got nil")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("run 1 did not return after cancel")
		}
	}

	t.Run("with journal", func(t *testing.T) {
		dir := t.TempDir()
		j1, err := NewToolJournal(dir)
		if err != nil {
			t.Fatalf("NewToolJournal: %v", err)
		}
		echo := &recordingTool{name: "calculator"}
		reg := tools.NewRegistry()
		if err := reg.Register(echo); err != nil {
			t.Fatalf("Register calculator: %v", err)
		}
		prov1 := &journalProvider{steps: []journalStep{
			{tool: toolCall},
			{block: true},
		}}
		agent1 := journalTestAgent(t, prov1, reg, j1)
		runKilledTurn(t, agent1, echo, j1)
		if got := echo.callCount(); got != 1 {
			t.Fatalf("run 1: echo ran %d times, want 1", got)
		}
		// Restart: a fresh agent and provider, the journal
		// reloaded from the same directory, the same update id.
		j2, err := NewToolJournal(dir)
		if err != nil {
			t.Fatalf("NewToolJournal (restart): %v", err)
		}
		prov2 := &journalProvider{steps: []journalStep{
			{tool: toolCall},
			{answer: "final answer"},
		}}
		agent2 := journalTestAgent(t, prov2, reg, j2)
		reply, err := agent2.Run(WithUpdateID(context.Background(), 100), "do the thing")
		if err != nil {
			t.Fatalf("run 2: %v", err)
		}
		if reply != "final answer" {
			t.Errorf("run 2 reply = %q, want \"final answer\"", reply)
		}
		if got := echo.callCount(); got != 1 {
			t.Errorf("tool ran %d times across the restart, want exactly 1", got)
		}
		if recs := j2.Records(100); len(recs) != 1 {
			t.Errorf("journal holds %d records for update 100, want 1 (the replay must not record again)", len(recs))
		}
	})

	t.Run("without journal", func(t *testing.T) {
		echo := &recordingTool{name: "calculator"}
		reg := tools.NewRegistry()
		if err := reg.Register(echo); err != nil {
			t.Fatalf("Register calculator: %v", err)
		}
		prov1 := &journalProvider{steps: []journalStep{
			{tool: toolCall},
			{block: true},
		}}
		agent1 := journalTestAgent(t, prov1, reg, nil)
		runKilledTurn(t, agent1, echo, nil)
		prov2 := &journalProvider{steps: []journalStep{
			{tool: toolCall},
			{answer: "final answer"},
		}}
		agent2 := journalTestAgent(t, prov2, reg, nil)
		if _, err := agent2.Run(WithUpdateID(context.Background(), 100), "do the thing"); err != nil {
			t.Fatalf("run 2: %v", err)
		}
		if got := echo.callCount(); got != 2 {
			t.Errorf("without a journal the tool ran %d times, want 2 (the negative control must show the double execution)", got)
		}
	})
}

// TestJournalSkillRestrictionSurvivesRedelivery is the F-A10-1
// regression test: a re-delivered turn must keep the skill
// restriction. Run 1 invokes the adder skill (Tools: echo), then
// calls the disallowed tool "datetime" (refused), then the allowed
// "calculator", and is killed before the provider answers. Run 2
// re-delivers the same update with the same script: the skill
// invoke must re-execute and re-activate (it is excluded from
// the journal — a replayed invoke would never fire
// setActiveSkill), so "datetime" is refused again, and "calculator"
// replays instead of re-executing.
//
// The Audit 10 probe reproduced the bug on rc14: run 2 executed
// "datetime" once (the restriction had dropped with the replayed
// invoke) and journalled it, so a third delivery would replay
// the bypassed call too. On the fixed code "datetime" runs zero
// times across both runs and the journal holds exactly one
// record (echo): the skill invoke is never recorded.
func TestJournalSkillRestrictionSurvivesRedelivery(t *testing.T) {
	dir := t.TempDir()
	j1, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	skillReg := skills.NewRegistry()
	if err := skillReg.Register(skills.Skill{
		Name:        "adder",
		Description: "Adds numbers with the echo tool.",
		Content:     "# Adder\nADD-BODY-MARKER-9z\nUse the echo tool to say the answer.",
		Tools:       []string{"calculator"},
	}); err != nil {
		t.Fatalf("Register adder: %v", err)
	}
	skillTool, err := tools.NewSkillTool(skillReg)
	if err != nil {
		t.Fatalf("NewSkillTool: %v", err)
	}
	echo := &recordingTool{name: "calculator"}
	other := &recordingTool{name: "datetime"}
	reg := tools.NewRegistry()
	for _, tool := range []tools.Tool{skillTool, echo, other} {
		if err := reg.Register(tool); err != nil {
			t.Fatalf("Register %s: %v", tool.Name(), err)
		}
	}
	script := []journalStep{
		{tool: &model.ToolCall{ID: "c1", Name: "skill", Arguments: `{"name":"adder"}`}},
		{tool: &model.ToolCall{ID: "c2", Name: "datetime", Arguments: `{"text":"x"}`}},
		{tool: &model.ToolCall{ID: "c3", Name: "calculator", Arguments: `{"text":"hi"}`}},
		{block: true},
	}
	agent1 := journalTestAgent(t, &journalProvider{steps: script}, reg, j1)
	agent1.SetSkills(skillReg)
	ctx, cancel := context.WithCancel(WithUpdateID(context.Background(), 100))
	errCh := make(chan error, 1)
	go func() {
		_, err := agent1.Run(ctx, "do the thing")
		errCh <- err
	}()
	// The skill invoke is excluded from the journal, so the only
	// record run 1 leaves is the allowed echo call; wait for it
	// to be durable, then kill the turn mid-execution.
	waitJournalRecord(t, j1, 100, 1)
	cancel()
	select {
	case err := <-errCh:
		if err == nil {
			t.Error("run 1: expected a cancellation error, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run 1 did not return after cancel")
	}
	if got := other.callCount(); got != 0 {
		t.Fatalf("run 1: disallowed tool \"other\" ran %d times, want 0 (the skill restriction must refuse it)", got)
	}
	if got := echo.callCount(); got != 1 {
		t.Fatalf("run 1: echo ran %d times, want 1", got)
	}
	// Restart: a fresh agent and provider, the journal reloaded
	// from the same directory, the same update id and script,
	// ending in a final answer instead of the kill.
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal (restart): %v", err)
	}
	script2 := append(append([]journalStep{}, script[:3]...), journalStep{answer: "final answer"})
	agent2 := journalTestAgent(t, &journalProvider{steps: script2}, reg, j2)
	agent2.SetSkills(skillReg)
	reply, err := agent2.Run(WithUpdateID(context.Background(), 100), "do the thing")
	if err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if reply != "final answer" {
		t.Errorf("run 2 reply = %q, want \"final answer\"", reply)
	}
	if got := other.callCount(); got != 0 {
		t.Errorf("disallowed tool \"other\" ran %d times across the re-delivery, want 0 (the skill restriction must hold on run 2 as well)", got)
	}
	if got := echo.callCount(); got != 1 {
		t.Errorf("echo ran %d times across the re-delivery, want exactly 1 (run 2 must replay it)", got)
	}
	if recs := j2.Records(100); len(recs) != 1 {
		t.Errorf("journal holds %d records for update 100, want 1 (echo only: the skill invoke is excluded, the refused call was never recorded)", len(recs))
	}
}

// TestJournalRepeatsIdenticalCallInOneTurn proves the occurrence
// index does not over-replay: a turn that legitimately calls the
// same tool with the same arguments twice executes it twice, and
// a re-delivered turn replays both occurrences without executing
// either again.
func TestJournalRepeatsIdenticalCallInOneTurn(t *testing.T) {
	dir := t.TempDir()
	j1, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	// process_list: non-dedupable live-state tool, so identical
	// repeats legitimately execute twice (calculator repeats
	// dedupe since the ceiling-partial fix).
	echo := &recordingTool{name: "process_list"}
	reg := tools.NewRegistry()
	if err := reg.Register(echo); err != nil {
		t.Fatalf("Register process_list: %v", err)
	}
	call := &model.ToolCall{ID: "call-1", Name: "process_list", Arguments: `{"text":"a"}`}
	script := []journalStep{
		{tool: call},
		{tool: call},
		{answer: "done"},
	}
	agent1 := journalTestAgent(t, &journalProvider{steps: script}, reg, j1)
	if reply, err := agent1.Run(WithUpdateID(context.Background(), 100), "twice"); err != nil || reply != "done" {
		t.Fatalf("run 1: reply %q, err %v", reply, err)
	}
	if got := echo.callCount(); got != 2 {
		t.Fatalf("run 1: echo ran %d times, want 2", got)
	}
	if recs := j1.Records(100); len(recs) != 2 {
		t.Fatalf("journal holds %d records, want 2 (occurrences 0 and 1)", len(recs))
	}
	// Re-delivery: the same script, a fresh agent, the journal
	// reloaded. Both calls replay; neither executes.
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal (restart): %v", err)
	}
	agent2 := journalTestAgent(t, &journalProvider{steps: script}, reg, j2)
	if reply, err := agent2.Run(WithUpdateID(context.Background(), 100), "twice"); err != nil || reply != "done" {
		t.Fatalf("run 2: reply %q, err %v", reply, err)
	}
	if got := echo.callCount(); got != 2 {
		t.Errorf("tool ran %d times across the re-delivery, want exactly 2", got)
	}
}

// TestJournalCanonicalisesArguments proves a re-issued call with
// the same arguments in a different key order still replays:
// the journal keys on canonical arguments, not raw text.
func TestJournalCanonicalisesArguments(t *testing.T) {
	dir := t.TempDir()
	j1, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	echo := &recordingTool{name: "calculator"}
	reg := tools.NewRegistry()
	if err := reg.Register(echo); err != nil {
		t.Fatalf("Register calculator: %v", err)
	}
	agent1 := journalTestAgent(t, &journalProvider{steps: []journalStep{
		{tool: &model.ToolCall{ID: "call-1", Name: "calculator", Arguments: `{"b":1,"a":2}`}},
		{answer: "done"},
	}}, reg, j1)
	if _, err := agent1.Run(WithUpdateID(context.Background(), 100), "order"); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal (restart): %v", err)
	}
	agent2 := journalTestAgent(t, &journalProvider{steps: []journalStep{
		{tool: &model.ToolCall{ID: "call-1", Name: "calculator", Arguments: `{"a":2,"b":1}`}},
		{answer: "done"},
	}}, reg, j2)
	if _, err := agent2.Run(WithUpdateID(context.Background(), 100), "order"); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if got := echo.callCount(); got != 1 {
		t.Errorf("tool ran %d times, want 1 (key order must not defeat the replay)", got)
	}
}

// TestJournalExcludesSubagentTools proves the subagent lifecycle
// tools are never journalled: their results reference in-process
// Manager state that does not survive a restart, so a
// re-delivered turn re-executes them against the live Manager
// instead of replaying a dead task id.
func TestJournalExcludesSubagentTools(t *testing.T) {
	dir := t.TempDir()
	j1, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	spawn := &recordingTool{name: "subagent_spawn"}
	reg := tools.NewRegistry()
	if err := reg.Register(spawn); err != nil {
		t.Fatalf("Register subagent_spawn: %v", err)
	}
	script := []journalStep{
		{tool: &model.ToolCall{ID: "call-1", Name: "subagent_spawn", Arguments: `{"text":"work"}`}},
		{answer: "done"},
	}
	agent1 := journalTestAgent(t, &journalProvider{steps: script}, reg, j1)
	// union1347: multi-word input — a single short token is
	// greet1341 direct-lane shape, where directsec1342 denies
	// the restricted subagent_spawn batch whole; this test
	// means the normal tool lane.
	if _, err := agent1.Run(WithUpdateID(context.Background(), 100), "spawn a worker"); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if got := spawn.callCount(); got != 1 {
		t.Fatalf("run 1: subagent_spawn ran %d times, want 1", got)
	}
	if recs := j1.Records(100); len(recs) != 0 {
		t.Fatalf("journal holds %d records for an excluded tool, want 0", len(recs))
	}
	j2, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal (restart): %v", err)
	}
	agent2 := journalTestAgent(t, &journalProvider{steps: script}, reg, j2)
	if _, err := agent2.Run(WithUpdateID(context.Background(), 100), "spawn a worker"); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if got := spawn.callCount(); got != 2 {
		t.Errorf("subagent_spawn ran %d times across the re-delivery, want 2 (excluded tools always re-execute)", got)
	}
}

// A restarted browser can expose a different page even with the same
// update id. A prior snapshot or verify receipt is not live evidence.
// The mutating click is a negative control: do not execute it again.
func TestJournalRefreshesBrowserObservations(t *testing.T) {
	t.Run("live", checkLiveRedelivery)
	for _, tc := range []struct {
		action, args string
		fresh        bool
	}{
		{"extract", `{"action":"extract","url":"https://example.com"}`, true},
		{"snapshot", `{"action":"snapshot"}`, true},
		{"verify", `{"action":"verify","text":"Current plan","expect_origin":"https://example.com"}`, true},
		{"click", `{"action":"click","text":"Continue","expect_origin":"https://example.com"}`, false},
	} {
		t.Run(tc.action, func(t *testing.T) {
			dir := t.TempDir()
			j, err := NewToolJournal(dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := j.Record(111, "browser", CanonicalToolArguments(tc.args), "stale browser receipt", 0, false); err != nil {
				t.Fatal(err)
			}
			j, err = NewToolJournal(dir)
			if err != nil {
				t.Fatal(err)
			}
			reg := tools.NewRegistry()
			stub := &recordingTool{name: "browser"}
			if err := reg.Register(stub); err != nil {
				t.Fatal(err)
			}
			a := journalTestAgent(t, &journalProvider{}, reg, j)
			result, denied := a.executeToolResult(WithUpdateID(context.Background(), 111), model.ToolCall{ID: "browser-call", Name: "browser", Arguments: tc.args})
			if denied || result.Failed {
				t.Fatalf("unexpected tool refusal: %+v", result)
			}
			if tc.fresh {
				if stub.callCount() != 1 || result.Text == "stale browser receipt" {
					t.Fatalf("observation not refreshed: %+v calls=%d", result, stub.callCount())
				}
			} else if stub.callCount() != 0 || result.Text != "stale browser receipt" {
				t.Fatalf("click replay executed: %+v calls=%d", result, stub.callCount())
			}
		})
	}
}

// Simulate a process disappearing after the browser effect but before
// Execute returns and the completion record is written.
type errorBrowserJournalTool struct{ recordingTool }

func (t *errorBrowserJournalTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	_, _ = t.recordingTool.Execute(ctx, args)
	return "", fmt.Errorf("connection lost after possible effect")
}

type crashBrowserJournalTool struct {
	recordingTool
	effectPath string
}

func (t *crashBrowserJournalTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	_, _ = t.recordingTool.Execute(ctx, args)
	if err := os.WriteFile(t.effectPath, []byte("effect occurred"), 0600); err != nil {
		return "", err
	}
	os.Exit(77)
	return "", nil
}
func TestBrowserMutationJournalSurvivesCrashBeforeResult(t *testing.T) {
	const args = `{"action":"click","text":"Continue","expect_origin":"https://example.com"}`
	call := model.ToolCall{ID: "click", Name: "browser", Arguments: args}
	ctx := WithUpdateID(context.Background(), 511)
	makeAgent := func(t *testing.T, j *ToolJournal, stub tools.Tool) *Agent {
		reg := tools.NewRegistry()
		if err := reg.Register(stub); err != nil {
			t.Fatal(err)
		}
		return journalTestAgent(t, &journalProvider{}, reg, j)
	}
	// A child process exits after a fixture-only effect, before any
	// completion record can be published. Registry panic recovery must
	// not accidentally turn the simulated crash into a normal error.
	if dir := os.Getenv("ORION_TEST_BROWSER_JOURNAL_CRASH_DIR"); dir != "" {
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		crashed := &crashBrowserJournalTool{recordingTool: recordingTool{name: "browser"}, effectPath: filepath.Join(dir, "effect")}
		makeAgent(t, j, crashed).executeToolResult(ctx, call)
		t.Fatal("child did not exit during effect")
	}
	t.Run("live", checkLiveCrash)
	t.Run("interrupted mutation is not dispatched again", func(t *testing.T) {
		dir := t.TempDir()
		child := exec.Command(os.Args[0], "-test.run=^TestBrowserMutationJournalSurvivesCrashBeforeResult$")
		child.Env = append(os.Environ(), "ORION_TEST_BROWSER_JOURNAL_CRASH_DIR="+dir)
		out, err := child.CombinedOutput()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 77 {
			t.Fatalf("child did not crash as intended: %v %s", err, out)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "effect")); err != nil || string(b) != "effect occurred" {
			t.Fatalf("fixture effect missing: %q %v", b, err)
		}
		reopened, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		stub := &recordingTool{name: "browser"}
		a := makeAgent(t, reopened, stub)
		result, _ := a.executeToolResult(ctx, call)
		if stub.callCount() != 0 || !result.Failed || !strings.Contains(result.Text, "unknown") {
			t.Fatalf("unsafe replay: calls=%d result=%+v", stub.callCount(), result)
		}
		// Changing the arguments or occurrence must not let an
		// automatic retry mutate the page before owner reconciliation.
		result, _ = a.executeToolResult(ctx, model.ToolCall{ID: "different-click", Name: "browser", Arguments: `{"action":"click","text":"Confirm","expect_origin":"https://example.com"}`})
		if stub.callCount() != 0 || !result.Failed {
			t.Fatalf("unknown effect did not block further mutation: %+v", result)
		}
		// A read-only observation must still be allowed to reconcile the page.
		result, _ = a.executeToolResult(ctx, model.ToolCall{ID: "snapshot", Name: "browser", Arguments: `{"action":"snapshot"}`})
		if stub.callCount() != 1 || result.Failed {
			t.Fatalf("snapshot did not refresh: %+v", result)
		}
	})
	t.Run("completed mutation replays its real outcome", func(t *testing.T) {
		dir := t.TempDir()
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		stub := &recordingTool{name: "browser"}
		a := makeAgent(t, j, stub)
		result, _ := a.executeToolResult(ctx, call)
		if result.Failed || stub.callCount() != 1 {
			t.Fatalf("first result=%+v calls=%d", result, stub.callCount())
		}
		expected := result.Text
		reopened, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		a = makeAgent(t, reopened, stub)
		result, _ = a.executeToolResult(ctx, call)
		if result.Failed || result.Text != expected || stub.callCount() != 1 {
			t.Fatalf("real result not replayed: %+v calls=%d", result, stub.callCount())
		}
	})
	t.Run("cannot persist intent: no effect", func(t *testing.T) {
		dir := t.TempDir()
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(j.dir, "511.jsonl"), 0700); err != nil {
			t.Fatal(err)
		}
		stub := &recordingTool{name: "browser"}
		a := makeAgent(t, j, stub)
		result, _ := a.executeToolResult(ctx, call)
		if stub.callCount() != 0 || !result.Failed {
			t.Fatalf("dispatched without durable intent: calls=%d result=%+v", stub.callCount(), result)
		}
	})
	t.Run("ambiguous transport failure leaves intent unresolved", func(t *testing.T) {
		dir := t.TempDir()
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		stub := &errorBrowserJournalTool{recordingTool: recordingTool{name: "browser"}}
		a := makeAgent(t, j, stub)
		result, _ := a.executeToolResult(ctx, call)
		if !result.Failed || !strings.Contains(result.Text, "unknown") || stub.callCount() != 1 {
			t.Fatalf("missing uncertainty: %+v", result)
		}
		reopened, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		a = makeAgent(t, reopened, stub)
		result, _ = a.executeToolResult(ctx, call)
		if !result.Failed || stub.callCount() != 1 {
			t.Fatalf("ambiguous mutation repeated: %+v calls=%d", result, stub.callCount())
		}
	})
	t.Run("corrupt journal is not permission to mutate", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "511.jsonl"), []byte("{partial"), 0600); err != nil {
			t.Fatal(err)
		}
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		stub := &recordingTool{name: "browser"}
		a := makeAgent(t, j, stub)
		result, _ := a.executeToolResult(ctx, call)
		if !result.Failed || stub.callCount() != 0 {
			t.Fatalf("corrupt record allowed mutation: %+v", result)
		}
	})

	t.Run("atomic claim and task isolation", func(t *testing.T) {
		j, err := NewToolJournal(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: 512}
		key := CanonicalToolArguments(args)
		type receipt struct {
			replay bool
			err    error
		}
		results := make(chan receipt, 2)
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _, replay, err := j.BeginBrowserEffect(id, "browser", key, 0)
				results <- receipt{replay, err}
			}()
		}
		wg.Wait()
		close(results)
		claims := 0
		for r := range results {
			if r.err != nil {
				t.Fatal(r.err)
			}
			if !r.replay {
				claims++
			}
		}
		if claims != 1 {
			t.Fatalf("claims = %d, want exactly one", claims)
		}
		other := TaskIdentity{Surface: "telegram", ChatID: 12, UpdateID: 512}
		if _, _, replay, err := j.BeginBrowserEffect(other, "browser", key, 0); err != nil || replay {
			t.Fatalf("different task inherited pending state: replay=%v err=%v", replay, err)
		}
	})

}

// Recreate both the agent and the on-disk index. A new look produces
// a different ref even when it points to the same operation.
func checkLiveRedelivery(t *testing.T) {
	dir := t.TempDir()
	ctx := WithUpdateID(context.Background(), 713)
	reg := tools.NewRegistry()
	stubs := map[string]*recordingTool{}
	for _, op := range liveActions {
		name := "mcp__live__" + op
		stubs[op] = &recordingTool{name: name}
		if err := reg.Register(stubs[op]); err != nil {
			t.Fatal(err)
		}
		observe := op == "look" || op == "status" || op == "wait_text" || op == "tabs"
		if journalExcludedCall(name, nil) != observe || browserMutationNeedsIntent(name, nil) == observe {
			t.Fatalf("unsafe classification of %s", name)
		}
	}
	reopen := func() *Agent {
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		return journalTestAgent(t, &journalProvider{}, reg, j)
	}
	execute := func(a *Agent, op, args string) tools.ToolResult {
		t.Helper()
		r, _ := a.executeToolResult(ctx, model.ToolCall{ID: op, Name: stubs[op].name, Arguments: args})
		return r
	}
	one := reopen()
	for _, op := range []string{"status", "look", "tabs", "wait_text"} {
		if r := execute(one, op, "{}"); r.Failed {
			t.Fatal(r)
		}
	}
	if r := execute(one, "type", `{"ref":"e101","name":"City","text":"Dhaka"}`); r.Failed {
		t.Fatal(r)
	}
	if r := execute(one, "click", `{"ref":"e201","name":"Save","expect_text":"Saved"}`); r.Failed {
		t.Fatal(r)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "713.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "Dhaka") || strings.Contains(string(raw), "mcp__live__look") ||
		strings.Count(string(raw), `"pending":true`) != 2 {
		t.Fatal("unexpected persisted Live data")
	}
	two := reopen()
	for _, op := range []string{"status", "look", "tabs", "wait_text"} {
		if r := execute(two, op, "{}"); r.Failed || stubs[op].callCount() != 2 {
			t.Fatalf("stale %s: %+v", op, r)
		}
	}
	for op, args := range map[string]string{
		"type":  `{"ref":"e102","name":"City","text":"Dhaka","keyboard":true}`,
		"click": `{"ref":"e202","name":"Save"}`,
	} {
		r := execute(two, op, args)
		if r.Failed || !strings.Contains(r.Text, "Historical Live receipt") || stubs[op].callCount() != 1 {
			t.Fatalf("redelivery %s: %+v", op, r)
		}
	}
	if r := execute(two, "type", `{"ref":"e103","name":"City","text":"Sylhet"}`); r.Failed || stubs["type"].callCount() != 2 {
		t.Fatalf("distinct write suppressed: %+v", r)
	}
}

func checkLiveCrash(t *testing.T) {
	ctx := WithUpdateID(context.Background(), 714)
	dir := os.Getenv("ORION_TEST_LIVE_CRASH_DIR")
	if dir != "" {
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatal(err)
		}
		reg := tools.NewRegistry()
		crash := &crashBrowserJournalTool{recordingTool: recordingTool{name: "mcp__live__click"}, effectPath: filepath.Join(dir, "effect")}
		if err := reg.Register(crash); err != nil {
			t.Fatal(err)
		}
		a := journalTestAgent(t, &journalProvider{}, reg, j)
		a.executeToolResult(ctx, model.ToolCall{Name: crash.name, Arguments: `{"ref":"e111","name":"Next"}`})
		t.Fatal("missing crash")
	}
	dir = t.TempDir()
	child := exec.Command(os.Args[0], "-test.run=^TestBrowserMutationJournalSurvivesCrashBeforeResult$/^live$")
	child.Env = append(os.Environ(), "ORION_TEST_LIVE_CRASH_DIR="+dir)
	out, err := child.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 77 {
		t.Fatalf("child: %v %s", err, out)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "effect")); err != nil || string(b) != "effect occurred" {
		t.Fatal("missing effect")
	}
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	reg := tools.NewRegistry()
	a := journalTestAgent(t, &journalProvider{}, reg, j)
	for _, tc := range []model.ToolCall{
		{Name: "mcp__live__click", Arguments: `{"ref":"e222","name":"Next"}`},
		{Name: "mcp__live__type", Arguments: `{"ref":"e333","name":"City","text":"Dhaka"}`},
		{Name: "browser", Arguments: `{"action":"click","text":"Next","expect_origin":"https://example.com"}`},
		{Name: "mcp__live__look", Arguments: "{}"},
	} {
		stub := &recordingTool{name: tc.Name}
		if err := reg.Register(stub); err != nil {
			t.Fatal(err)
		}
		r, _ := a.executeToolResult(ctx, tc)
		if liveObservation(tc.Name) {
			if r.Failed || stub.callCount() != 1 {
				t.Fatalf("observation blocked: %+v", r)
			}
		} else if !r.Failed || !strings.Contains(r.Text, "unknown") || stub.callCount() != 0 {
			t.Fatalf("unsafe %s retry: %+v", tc.Name, r)
		}
	}
}
