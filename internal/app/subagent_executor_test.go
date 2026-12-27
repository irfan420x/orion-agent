package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/hooks"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/subagent"
	"github.com/irfan/orion/internal/tools"
)

// scriptedProvider is a minimal model.Provider for subagent tests:
// Chat is driven by chatFn; Stream is unused by these tests and
// reports an error if called.
type scriptedProvider struct {
	name   string
	chatFn func(call int, req model.ChatRequest) (*model.ChatResponse, error)
	calls  int
}

func (p *scriptedProvider) Name() string { return p.name }
func (p *scriptedProvider) Chat(_ context.Context, req model.ChatRequest) (*model.ChatResponse, error) {
	p.calls++
	return p.chatFn(p.calls, req)
}
func (p *scriptedProvider) Stream(_ context.Context, _ model.ChatRequest, _ func(chunk string) error) (*model.ChatResponse, error) {
	return nil, errors.New("scriptedProvider: Stream not implemented for this test")
}

func testSubagentConfig(maxSteps int) *config.Config {
	cfg := config.Default()
	cfg.MaxSteps = maxSteps
	cfg.TimeoutSeconds = 30
	return cfg
}

func toolNamesInRequest(req model.ChatRequest) map[string]bool {
	names := make(map[string]bool, len(req.Tools))
	for _, t := range req.Tools {
		names[t.Name] = true
	}
	return names
}

// TestSubagentExecutorRealChildLoop: the executor runs a REAL child
// agent loop against a fake provider — no live calls — and returns
// its real answer with the usage the child's TurnFinished reported.
func TestSubagentExecutorRealChildLoop(t *testing.T) {
	childProv := &scriptedProvider{
		name: "child",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			names := toolNamesInRequest(req)
			for _, n := range []string{"subagent_spawn", "subagent_list", "subagent_result", "subagent_stop"} {
				if names[n] {
					t.Errorf("child request exposes subagent tool %q (recursion must be impossible by construction)", n)
				}
			}
			if call == 1 {
				// The child model tries to delegate further: the
				// tool does not exist, so the loop feeds the
				// unknown-tool error back and the child must still
				// answer on the next step.
				return &model.ChatResponse{
					Message: model.Message{
						Role:      "assistant",
						ToolCalls: []model.ToolCall{{ID: "c1", Name: "subagent_spawn", Arguments: `{"brief":"nested work"}`}},
					},
					FinishReason: "tool_calls",
				}, nil
			}
			return &model.ChatResponse{
				Message:      model.Message{Role: "assistant", Content: "child-answer"},
				FinishReason: "stop",
				Usage:        model.Usage{PromptTokens: 30, CompletionTokens: 12, TotalTokens: 42},
			}, nil
		},
	}
	exec := newSubagentExecutor(childProv, testSubagentConfig(5), nil, nil, nil, nil, nil, nil, nil)
	out, usage, err := exec(context.Background(), "do the thing")
	if err != nil {
		t.Fatalf("executor: %v", err)
	}
	if out != "child-answer" {
		t.Fatalf("output = %q, want %q", out, "child-answer")
	}
	if usage.Tokens != 42 {
		t.Fatalf("usage.Tokens = %d, want 42 (child TurnFinished total)", usage.Tokens)
	}
	if childProv.calls != 2 {
		t.Fatalf("child provider calls = %d, want 2 (recursion attempt + final answer)", childProv.calls)
	}
}

// TestSubagentExecutorPropagatesMaxStepsError: when the child exhausts
// its step budget, the executor returns the MaxStepsError as the
// error (status stays failed) and the child's partial findings as
// output (card-UX fix) — the parent must not lose the child's work.
func TestSubagentExecutorPropagatesMaxStepsError(t *testing.T) {
	childProv := &scriptedProvider{
		name: "child",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			// Always request one more (valid) tool call, so the
			// loop never produces a final answer.
			return &model.ChatResponse{
				Message: model.Message{
					Role:      "assistant",
					ToolCalls: []model.ToolCall{{ID: "c1", Name: "calculator", Arguments: `{"expression":"1+1"}`}},
				},
				FinishReason: "tool_calls",
			}, nil
		},
	}
	exec := newSubagentExecutor(childProv, testSubagentConfig(2), nil, nil, nil, nil, nil, nil, nil)
	out, _, err := exec(context.Background(), "loop forever")
	if !strings.Contains(out, "Partial findings") || !strings.Contains(out, "calculator") {
		t.Fatalf("output = %q, want partial findings naming the tools run", out)
	}
	if err == nil {
		t.Fatal("executor error = nil, want MaxStepsError")
	}
	var maxErr *core.MaxStepsError
	if !errors.As(err, &maxErr) {
		t.Fatalf("executor error = %T (%v), want *core.MaxStepsError", err, err)
	}
}

// TestSubagentExecutorChildRegistryHasNoSubagentTools: the registry
// the factory builds for children exposes none of the four subagent
// tools, so a child cannot spawn subagents by construction.
func TestSubagentExecutorChildRegistryHasNoSubagentTools(t *testing.T) {
	reg, err := newChildRegistry(testSubagentConfig(5), nil)
	if err != nil {
		t.Fatalf("newChildRegistry: %v", err)
	}
	for _, n := range []string{"subagent_spawn", "subagent_list", "subagent_result", "subagent_stop"} {
		if _, ok := reg.Get(n); ok {
			t.Errorf("child registry contains %q", n)
		}
	}
	if _, ok := reg.Get("calculator"); !ok {
		t.Error("child registry lost ordinary tools (calculator missing)")
	}
}

// TestSubagentExecutorChildRegistryHasNoComputerUseTools (F-A23-2):
// the child registry exposes none of the computer-use tools. input
// is ClassDestructive and acts directly on the desktop, and ground
// and screenshot are ClassSafe, so no gate could restrain them —
// removal from the registry is the only control for those two.
// The removal is loud (newChildRegistry fails if a name is
// missing), so a future rename cannot silently re-expose one.
func TestSubagentExecutorChildRegistryHasNoComputerUseTools(t *testing.T) {
	reg, err := newChildRegistry(testSubagentConfig(5), nil)
	if err != nil {
		t.Fatalf("newChildRegistry: %v", err)
	}
	for _, n := range []string{"input", "ground", "screenshot"} {
		if _, ok := reg.Get(n); ok {
			t.Errorf("child registry contains %q (F-A23-2: computer-use tools must not reach a child)", n)
		}
	}
	// Ordinary read/compute tools survive the exclusion: a child
	// that could not read or compute could do no useful work.
	for _, n := range []string{"calculator", "file_read", "grep"} {
		if _, ok := reg.Get(n); !ok {
			t.Errorf("child registry lost ordinary tool %q", n)
		}
	}
}

// TestSubagentExecutorChildDestructiveToolsDenied (F-A23-2): a child
// agent runs under a non-interactive deny-by-default gate, so its
// destructive and network tool calls are denied promptly — the
// tool NEVER runs — and the turn continues with the denial fed
// back to the model. The shell command would create a marker
// file and the file_write would create a file if either ever
// executed; their absence on disk is the proof neither ran.
// input is in the list too: it is removed from the child
// registry, and file_delete has no registered tool at all.
// Since F17 the validation seam rejects unknown tools before
// approval/gate (unknown_tool correction, never executed, no
// approval audit entry); registered destructive/network tools
// still reach the child gate and are denied + audit-recorded.
// Either way nothing executes.
func TestSubagentExecutorChildDestructiveToolsDenied(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "shell-marker")
	writeTarget := filepath.Join(dir, "child-write.txt")
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("do not delete"), 0o600); err != nil {
		t.Fatalf("seed victim: %v", err)
	}
	calls := []model.ToolCall{
		{ID: "c1", Name: "input", Arguments: `{"op":"move","x":10,"y":10}`},
		{ID: "c2", Name: "shell_exec", Arguments: `{"command":"touch ` + marker + `"}`},
		{ID: "c3", Name: "file_write", Arguments: `{"path":"` + writeTarget + `","content":"pwned"}`},
		{ID: "c4", Name: "web_fetch", Arguments: `{"url":"https://example.com"}`},
		{ID: "c5", Name: "file_delete", Arguments: `{"path":"` + victim + `"}`},
	}
	var requests []*model.ChatRequest
	childProv := &scriptedProvider{
		name: "child",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			cp := req
			requests = append(requests, &cp)
			if call <= len(calls) {
				return &model.ChatResponse{
					Message: model.Message{
						Role:      "assistant",
						ToolCalls: []model.ToolCall{calls[call-1]},
					},
					FinishReason: "tool_calls",
				}, nil
			}
			return &model.ChatResponse{
				Message:      model.Message{Role: "assistant", Content: "child-answer"},
				FinishReason: "stop",
			}, nil
		},
	}
	// M-G5 fix round 1 (P2-2): child-gate decisions are
	// audit-recorded with child- sources.
	auditLog, err := security.NewAuditLog(filepath.Join(dir, "audit.jsonl"))
	if err != nil {
		t.Fatalf("NewAuditLog: %v", err)
	}
	exec := newSubagentExecutor(childProv, testSubagentConfig(10), nil, nil, nil, nil, nil, nil,
		func() *security.AuditLog { return auditLog })
	out, _, err := exec(context.Background(), "do destructive things")
	if err != nil {
		t.Fatalf("executor: %v", err)
	}
	if out != "child-answer" {
		t.Fatalf("out = %q, want %q (the loop must continue after gate denials)", out, "child-answer")
	}
	if len(requests) != len(calls)+1 {
		t.Fatalf("provider calls = %d, want %d (%d denied calls + final answer)", len(requests), len(calls)+1, len(calls))
	}
	// Each request after a blocked call must carry the block
	// fed back as the tool result: "permission denied" for
	// registered tools (gate path), "unknown_tool" for the
	// unregistered input/file_delete (F17 validation seam,
	// before any approval). A tool that ran would return its
	// own output instead.
	for i, tc := range calls {
		raw, err := json.Marshal(requests[i+1])
		if err != nil {
			t.Fatalf("marshal request %d: %v", i+2, err)
		}
		want := "permission denied"
		if tc.Name == "input" || tc.Name == "file_delete" {
			want = "unknown_tool"
		}
		if !strings.Contains(string(raw), want) {
			t.Errorf("request after %q call does not contain %q:\n%s", tc.Name, want, raw)
		}
	}
	// Nothing ran: the shell marker and the written file must
	// not exist, and the file_delete target must be intact.
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("shell marker %q exists: the child's shell_exec RAN despite the gate", marker)
	}
	if _, err := os.Stat(writeTarget); !os.IsNotExist(err) {
		t.Errorf("write target %q exists: the child's file_write RAN despite the gate", writeTarget)
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "do not delete" {
		t.Errorf("victim file = %q, %v: the child's file_delete RAN despite the gate", b, err)
	}
	entries, err := auditLog.Entries()
	if err != nil {
		t.Fatalf("audit Entries: %v", err)
	}
	var decisions []string
	for _, e := range entries {
		if e.Action == security.ApprovalDecisionAction {
			decisions = append(decisions, e.Detail)
		}
	}
	// Only the 3 registered tools reach the gate; the 2
	// unknown tools are rejected at validation (F17) and
	// produce no approval decision.
	if len(decisions) != 3 {
		t.Fatalf("child approval_decision entries = %v, want 3 (one per gate-denied registered call)", decisions)
	}
	for _, d := range decisions {
		if !strings.Contains(d, "decision=denied") || !strings.Contains(d, "source=child-") {
			t.Errorf("child decision detail = %q, want denied with child- source", d)
		}
	}
}

// TestReadOnlyTypedSource: the view handed to children delegates List
// and Load to the parent's store, but does NOT expose
// MarkTypedMemoryStale — core's drift check only calls that method
// when the source offers it, so a child can never persist a stale
// marker into the parent's typed store.
func TestReadOnlyTypedSource(t *testing.T) {
	dir := t.TempDir()
	ts, err := memory.NewTypedStore(dir)
	if err != nil {
		t.Fatalf("NewTypedStore: %v", err)
	}
	if err := ts.Save(memory.TypedMemory{
		Name: "rule-one", Description: "a test rule", Type: memory.TypeFeedback, Body: "answer in one sentence\nWhy: keeps replies short\nHow to apply: keep every reply to one sentence",
	}); err != nil {
		t.Fatalf("TypedStore.Save: %v", err)
	}
	view := &readOnlyTypedSource{src: newTypedStoreAdapter(ts)}
	if _, ok := any(view).(interface{ MarkTypedMemoryStale(string) error }); ok {
		t.Fatal("readOnlyTypedSource exposes MarkTypedMemoryStale — a child could write to shared typed memory")
	}
	list, err := view.ListTypedMemories()
	if err != nil || len(list) != 1 || list[0].Name != "rule-one" {
		t.Fatalf("ListTypedMemories = %+v, %v; want the one saved memory", list, err)
	}
	loaded, err := view.LoadTypedMemory("rule-one")
	if err != nil || !strings.Contains(loaded.Body, "answer in one sentence") {
		t.Fatalf("LoadTypedMemory = %+v, %v; want the saved body", loaded, err)
	}
}

// TestSubagentManagerEndToEndUsageAndIsolation wires the whole chain
// the way Build does — parent agent + Worker A's tools + the child
// factory — with scripted providers (no live calls):
//   - the parent delegates a computation, polls, and answers;
//   - the child's TurnFinished tokens land on the parent's TurnStats
//     via the sink (parent provider tokens + child tokens);
//   - the parent's durable history contains no child turn: the only
//     user-role messages are the seeded one and the Run input —
//     the child's own user message (its brief, as a turn) never
//     appears there.
//
// The step budget is 100, not 10 (F-A6-P2-18): the parent polls
// the non-blocking subagent_result tool in a tight loop — one
// provider call per step, no sleep/yield between steps
// (internal/core/agent.go) — so with the instant scripted
// provider it burns its whole budget in <2 ms, while the child
// task (a separate goroutine) needs 1.6–2.9 ms to finish. At 10
// steps the parent hit "max steps exceeded" whenever the child
// was not scheduled in time (GOMAXPROCS=1: 30/30 fails; under
// load: 3/10). At 100 the parent polls until the child is done
// (34–61 polls on one CPU) with margin to spare, and the test is
// deterministic. This is a test-design race, not a product bug:
// the production loop is unchanged.
func TestSubagentManagerEndToEndUsageAndIsolation(t *testing.T) {
	runSubagentManagerEndToEnd(t, 100, 0)
}

// TestSubagentManagerEndToEndSingleCPU (F-A6-P2-18 regression):
// the starvation path only bites when the parent outruns the
// child, which is guaranteed on a single CPU — the parent's
// tight poll loop never yields, so the child goroutine is not
// scheduled until the parent blocks or exhausts its budget.
//
// The child is GATED, not merely slow: it does not answer until
// the parent has made 20 provider calls (minChildPolls=20 in
// the helper). A plain "child is slow" gate is not enough — the
// poll count before the child finishes varies with scheduler
// luck (7–39 calls measured across 10 single-CPU runs, so a
// bare `calls > 10` assertion failed 1 run in 10 even with the
// fix in place). The gate makes the lower bound deterministic:
// the run MUST need more than the old 10-step budget, so if it
// ever passes with <=10 calls, the starvation path was not
// exercised and this test is not proving the fix.
func TestSubagentManagerEndToEndSingleCPU(t *testing.T) {
	old := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(old)
	calls := runSubagentManagerEndToEnd(t, 100, 20)
	t.Logf("parent provider calls = %d on a single CPU (old 10-step budget; child gated to 20 polls)", calls)
	if calls <= 10 {
		t.Fatalf("parent provider calls = %d, want > 10: the single-CPU run did not exercise the starvation path, so this test is not proving the fix", calls)
	}
}

// runSubagentManagerEndToEnd runs the end-to-end chain above with
// the given parent step budget and returns the parent provider's
// call count. minChildPolls gates the child's answer: when > 0,
// the child's provider blocks until the parent has made at
// least that many provider calls — the deterministic form of
// "the child is slower than the parent's poll loop" (see
// TestSubagentManagerEndToEndSingleCPU). 0 means ungated: the
// child answers on its first call. minChildPolls must be below
// maxSteps, or the parent could never see the child finish.
func runSubagentManagerEndToEnd(t *testing.T, maxSteps, minChildPolls int) int {
	t.Helper()
	if minChildPolls >= maxSteps {
		t.Fatalf("test bug: minChildPolls %d must be below maxSteps %d, or the parent can never see the child finish", minChildPolls, maxSteps)
	}
	var parentCalls atomic.Int32
	dir := t.TempDir()
	parentMem, err := memory.NewFileStore(dir)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	if err := parentMem.AddMessage(model.Message{Role: "user", Content: "seeded parent context"}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := parentMem.AddMessage(model.Message{Role: "assistant", Content: "noted"}); err != nil {
		t.Fatalf("seed assistant: %v", err)
	}
	cfg := testSubagentConfig(maxSteps)

	childProv := &scriptedProvider{
		name: "child",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if minChildPolls > 0 {
				// Wait until the parent has polled at least
				// minChildPolls times: the child must not
				// finish before the parent has burned that
				// many steps. Bounded (10s) so a stuck
				// parent fails the test instead of hanging
				// the child until its 60s spawn timeout.
				deadline := time.Now().Add(10 * time.Second)
				for parentCalls.Load() < int32(minChildPolls) {
					if time.Now().After(deadline) {
						return nil, errors.New("child gate never opened: parent did not reach the gated poll count")
					}
					time.Sleep(time.Millisecond)
				}
			}
			return &model.ChatResponse{
				Message:      model.Message{Role: "assistant", Content: "child-result-6x7-42"},
				FinishReason: "stop",
				Usage:        model.Usage{PromptTokens: 30, CompletionTokens: 12, TotalTokens: 42},
			}, nil
		},
	}
	mgr := subagent.NewManagerWithExecutor(4, newSubagentExecutor(childProv, cfg, nil, nil, nil, nil, nil, nil, nil))
	defer mgr.Shutdown()

	parentProv := &scriptedProvider{
		name: "parent",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			// Counted atomically (not just parentProv.calls):
			// the gated child reads this from its own
			// goroutine, so the read must not race the
			// parent's increment — -race would flag a plain
			// int shared across the two goroutines.
			parentCalls.Add(1)
			usage := model.Usage{PromptTokens: 6, CompletionTokens: 4, TotalTokens: 10}
			switch {
			case call == 1:
				return &model.ChatResponse{
					Message: model.Message{
						Role:      "assistant",
						ToolCalls: []model.ToolCall{{ID: "p1", Name: "subagent_spawn", Arguments: `{"brief":"compute 6*7","timeout_seconds":60}`}},
					},
					FinishReason: "tool_calls",
					Usage:        usage,
				}, nil
			default:
				// Find the latest tool result: spawn returns the
				// task id; result returns running (poll again) or
				// done (answer). The scripted model re-issues
				// subagent_result until the task is done.
				msgs := req.Messages
				lastTool := ""
				for i := len(msgs) - 1; i >= 0; i-- {
					if msgs[i].Role == "tool" {
						lastTool = msgs[i].Content
						break
					}
				}
				var parsed map[string]any
				_ = json.Unmarshal([]byte(lastTool), &parsed)
				if id, _ := parsed["id"].(string); id != "" {
					if status, _ := parsed["status"].(string); status == "done" {
						return &model.ChatResponse{
							Message:      model.Message{Role: "assistant", Content: "parent-done"},
							FinishReason: "stop",
							Usage:        usage,
						}, nil
					}
					return &model.ChatResponse{
						Message: model.Message{
							Role:      "assistant",
							ToolCalls: []model.ToolCall{{ID: "p2", Name: "subagent_result", Arguments: `{"id":"` + id + `"}`}},
						},
						FinishReason: "tool_calls",
						Usage:        usage,
					}, nil
				}
				t.Fatalf("call %d: no task id in last tool result %q", call, lastTool)
				return nil, errors.New("unreachable")
			}
		},
	}
	parentReg, err := tools.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	parentAgent, err := core.NewAgent(cfg, parentProv, parentReg, parentMem)
	if err != nil {
		t.Fatalf("NewAgent: %v", err)
	}
	subTools, err := tools.NewSubagentTools(mgr, parentAgent)
	if err != nil {
		t.Fatalf("NewSubagentTools: %v", err)
	}
	for _, tl := range subTools {
		if err := parentReg.Register(tl); err != nil {
			t.Fatalf("Register %s: %v", tl.Name(), err)
		}
	}
	var finished core.ProgressEvent
	var finishedSeen bool
	parentAgent.SetEventHandler(func(ev core.ProgressEvent) {
		if ev.Kind == core.EventTurnFinished {
			finished, finishedSeen = ev, true
		}
	})
	reply, err := parentAgent.Run(context.Background(), "delegate the computation")
	if err != nil {
		t.Fatalf("parent Run: %v", err)
	}
	if reply != "parent-done" {
		t.Fatalf("reply = %q, want %q", reply, "parent-done")
	}
	if !finishedSeen {
		t.Fatal("no TurnFinished event on the parent")
	}
	// Parent provider reported 10 tokens per call; the child
	// reported 42 once, charged when the parent consumed the
	// result. The TurnFinished total is the sum.
	wantTotal := parentProv.calls*10 + 42
	if finished.Usage.TotalTokens != wantTotal {
		t.Fatalf("TurnFinished TotalTokens = %d, want %d (%d parent calls x 10 + 42 child)",
			finished.Usage.TotalTokens, wantTotal, parentProv.calls)
	}

	// History isolation: the parent's durable history must hold no
	// child turn. The child's brief appears only inside the
	// parent's own tool-call arguments (the parent's delegation),
	// never as a user-role message — the child ran its brief as its
	// own turn in its own ephemeral store.
	stored, err := parentMem.RecentMessages(0)
	if err != nil {
		t.Fatalf("RecentMessages: %v", err)
	}
	userMsgs := 0
	for _, m := range stored {
		if m.Role == "user" {
			userMsgs++
			if m.Content == "compute 6*7" {
				t.Fatalf("parent history contains the child's brief as a user turn — child history leaked: %+v", m)
			}
		}
	}
	if userMsgs != 2 {
		t.Fatalf("user-role messages in parent history = %d, want 2 (seeded + Run input)", userMsgs)
	}
	if len(stored) < 2 {
		t.Fatalf("parent history has %d messages, want at least the 2 seeded ones", len(stored))
	}

	// /agents rendering (same data Telegram /agents and `orion
	// agents` show): the finished task appears with a short id,
	// status, tokens and a result summary.
	tasks := mgr.List()
	if len(tasks) != 1 {
		t.Fatalf("manager tasks = %d, want 1", len(tasks))
	}
	a := &App{Subagents: mgr}
	summary := a.AgentsSummary()
	if !strings.Contains(summary, tasks[0].ID[:8]) {
		t.Fatalf("AgentsSummary missing short id %q:\n%s", tasks[0].ID[:8], summary)
	}
	if !strings.Contains(summary, "[done]") {
		t.Fatalf("AgentsSummary missing [done] status:\n%s", summary)
	}
	if !strings.Contains(summary, "42 tokens") {
		t.Fatalf("AgentsSummary missing child tokens:\n%s", summary)
	}
	if !strings.Contains(summary, "child-result-6x7-42") {
		t.Fatalf("AgentsSummary missing result summary:\n%s", summary)
	}
	return parentProv.calls
}

// TestRC9ChildAgentGetsHooks: a subagent child must get the parent's
// hook bus (rc9 D2 gap) — a PreToolUse hook that blocks the
// calculator must prevent the child's tool call exactly as it would
// the parent's. The child still answers on the next step.
func TestRC9ChildAgentGetsHooks(t *testing.T) {
	dir := t.TempDir()
	hookDir := filepath.Join(dir, "hooks", string(hooks.EventPreToolUse))
	if err := os.MkdirAll(hookDir, 0o700); err != nil {
		t.Fatalf("mkdir hooks: %v", err)
	}
	const blockHook = "#!/bin/sh\necho '{\"decision\":\"block\",\"reason\":\"child cannot calc\"}'; exit 2\n"
	if err := os.WriteFile(filepath.Join(hookDir, "block.sh"), []byte(blockHook), 0o700); err != nil {
		t.Fatalf("write hook: %v", err)
	}
	bus := hooks.NewBus(dir)
	var secondReq *model.ChatRequest
	childProv := &scriptedProvider{
		name: "child",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call == 1 {
				return &model.ChatResponse{
					Message: model.Message{
						Role:      "assistant",
						ToolCalls: []model.ToolCall{{ID: "c1", Name: "calculator", Arguments: `{"expression":"1+1"}`}},
					},
					FinishReason: "tool_calls",
				}, nil
			}
			cp := req
			secondReq = &cp
			return &model.ChatResponse{
				Message:      model.Message{Role: "assistant", Content: "child-answer"},
				FinishReason: "stop",
			}, nil
		},
	}
	exec := newSubagentExecutor(childProv, testSubagentConfig(5), nil, nil, bus, nil, nil, nil, nil)
	out, _, err := exec(context.Background(), "compute 1+1")
	if err != nil {
		t.Fatalf("executor: %v", err)
	}
	if out != "child-answer" {
		t.Fatalf("out = %q, want %q (the loop must continue after a hook block)", out, "child-answer")
	}
	if secondReq == nil {
		t.Fatal("provider was never called a second time (loop did not continue after the hook block)")
	}
	raw, err := json.Marshal(secondReq)
	if err != nil {
		t.Fatalf("marshal second request: %v", err)
	}
	if !strings.Contains(string(raw), "blocked by hook") {
		t.Errorf("second request does not mention the hook block: the child's hooks bus is not installed")
	}
	if strings.Contains(string(raw), "1+1 = 2") {
		t.Errorf("second request contains calculator output %q: the hook did not block the child's tool call", "1+1 = 2")
	}
}

// TestSubagentExecutorChildSharesParentPlanningStore proves Audit 5
// F-A5-P2-35 end to end: the executor wires the parent's planning
// store into the child registry, so a child's task_create lands in
// the parent's store and the parent's task_list sees it. (W5's seam
// test covers newChildRegistry directly; this one covers the
// executor call sites in Build / SwitchProviderForChat.)
func TestSubagentExecutorChildSharesParentPlanningStore(t *testing.T) {
	// The parent's planning store is created explicitly and
	// passed to the parent registry in ToolDeps (framework): the
	// executor wires the same store into the child registry, so
	// a child's task_create lands in the parent's store.
	parentStore := tools.NewPlanningStore("")
	parentReg, err := tools.DefaultRegistryWithDeps(tools.ToolDeps{PlanningStore: parentStore})
	if err != nil {
		t.Fatalf("DefaultRegistryWithDeps: %v", err)
	}
	childProv := &scriptedProvider{
		name: "child",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call == 1 {
				return &model.ChatResponse{
					Message: model.Message{
						Role:      "assistant",
						ToolCalls: []model.ToolCall{{ID: "c1", Name: "task_create", Arguments: `{"title":"child task"}`}},
					},
					FinishReason: "tool_calls",
				}, nil
			}
			return &model.ChatResponse{
				Message:      model.Message{Role: "assistant", Content: "planned"},
				FinishReason: "stop",
			}, nil
		},
	}
	exec := newSubagentExecutor(childProv, testSubagentConfig(5), nil, nil, nil, parentStore, nil, nil, nil)
	if _, _, err := exec(context.Background(), "plan this"); err != nil {
		t.Fatalf("executor: %v", err)
	}
	out, err := parentReg.Execute(context.Background(), "task_list", []byte(`{}`))
	if err != nil {
		t.Fatalf("parent task_list: %v", err)
	}
	if !strings.Contains(out, "child task") {
		t.Errorf("parent task_list does not show the child's task:\n%s", out)
	}
}

// TestSubagentExecutorWithoutParentPlanningStoreIsIsolated: passing
// a nil parent store keeps the old behaviour — the child's
// task_create lands in its own ephemeral bucket and the parent
// never sees it.
func TestSubagentExecutorWithoutParentPlanningStoreIsIsolated(t *testing.T) {
	parentReg, err := tools.DefaultRegistry()
	if err != nil {
		t.Fatalf("DefaultRegistry: %v", err)
	}
	childProv := &scriptedProvider{
		name: "child",
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call == 1 {
				return &model.ChatResponse{
					Message: model.Message{
						Role:      "assistant",
						ToolCalls: []model.ToolCall{{ID: "c1", Name: "task_create", Arguments: `{"title":"child task"}`}},
					},
					FinishReason: "tool_calls",
				}, nil
			}
			return &model.ChatResponse{
				Message:      model.Message{Role: "assistant", Content: "planned"},
				FinishReason: "stop",
			}, nil
		},
	}
	exec := newSubagentExecutor(childProv, testSubagentConfig(5), nil, nil, nil, nil, nil, nil, nil)
	if _, _, err := exec(context.Background(), "plan this"); err != nil {
		t.Fatalf("executor: %v", err)
	}
	out, err := parentReg.Execute(context.Background(), "task_list", []byte(`{}`))
	if err != nil {
		t.Fatalf("parent task_list: %v", err)
	}
	if strings.Contains(out, "child task") {
		t.Errorf("parent task_list shows the child's task without a shared store:\n%s", out)
	}
}
