package core

// M-H3 parallel tool calls: independent calls from one model step
// execute concurrently (bounded), mutating/stateful calls are serial
// barriers in call order, approvals are decided per call in call
// order before execution, and results land in history in call order
// regardless of completion order.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// batchResponse builds an assistant reply requesting several calls.
func batchResponse(calls ...model.ToolCall) *model.ChatResponse {
	return &model.ChatResponse{
		Message:      model.Message{Role: "assistant", ToolCalls: calls},
		FinishReason: "tool_calls",
	}
}

// scriptedBatchProvider returns batch on call 1, then "done".
func scriptedBatchProvider(batch *model.ChatResponse) *fakeProvider {
	return &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return batch, nil
		}
		return textResponse("done"), nil
	}}
}

func toolResults(mem *fakeStore) []model.Message {
	var out []model.Message
	for _, m := range mem.allMessages() {
		if m.Role == "tool" {
			out = append(out, m)
		}
	}
	return out
}

// barrierTool (calculator) blocks until want calls are in flight at
// once, proving concurrency; a sequential loop times out instead.
type barrierTool struct {
	want    int32
	in      atomic.Int32
	release chan struct{}
	once    sync.Once
}

func (t *barrierTool) Name() string        { return "calculator" }
func (t *barrierTool) Description() string { return "barrier" }
func (t *barrierTool) RiskClass() permissions.Class {
	return permissions.ClassSafe
}
func (t *barrierTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "calculator", Description: "barrier", Parameters: map[string]any{"type": "object"}}
}
func (t *barrierTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	if t.in.Add(1) >= t.want {
		t.once.Do(func() { close(t.release) })
	}
	select {
	case <-t.release:
	case <-time.After(5 * time.Second):
		return "", errors.New("barrier never reached: calls ran sequentially")
	}
	var p struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(args, &p)
	return "calculator:" + p.Text, nil
}

func TestParallelBatchExecutesConcurrentlyInOneStep(t *testing.T) {
	tool := &barrierTool{want: 3, release: make(chan struct{})}
	reg := tools.NewRegistry()
	if err := reg.Register(tool); err != nil {
		t.Fatal(err)
	}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "calculator", Arguments: `{"text":"a"}`},
		model.ToolCall{ID: "c2", Name: "calculator", Arguments: `{"text":"b"}`},
		model.ToolCall{ID: "c3", Name: "calculator", Arguments: `{"text":"c"}`},
	))
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	out, err := a.Run(context.Background(), "three at once")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "done" || prov.calls() != 2 {
		t.Errorf("out=%q provider calls=%d, want done/2 (one tool step + answer)", out, prov.calls())
	}
	res := toolResults(mem)
	if len(res) != 3 {
		t.Fatalf("tool results = %d, want 3: %+v", len(res), res)
	}
	for i, want := range []string{"calculator:a", "calculator:b", "calculator:c"} {
		if res[i].Content != want || res[i].ToolCallID != fmt.Sprintf("c%d", i+1) {
			t.Errorf("result[%d] = %q/%q, want %q/c%d", i, res[i].Content, res[i].ToolCallID, want, i+1)
		}
	}
	// The assistant message records all three calls.
	for _, m := range mem.allMessages() {
		if m.Role == "assistant" && len(m.ToolCalls) == 3 {
			return
		}
	}
	t.Errorf("no assistant message records all 3 calls: %+v", mem.allMessages())
}

// delayTool sleeps per argument so completion order reverses call
// order; history order must still be call order.
type delayTool struct{ name string }

func (t delayTool) Name() string        { return t.name }
func (t delayTool) Description() string { return "delay" }
func (t delayTool) RiskClass() permissions.Class {
	return permissions.Classify(t.name)
}
func (t delayTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: "delay", Parameters: map[string]any{"type": "object"}}
}
func (t delayTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Text string `json:"text"`
		Ms   int    `json:"ms"`
	}
	_ = json.Unmarshal(args, &p)
	time.Sleep(time.Duration(p.Ms) * time.Millisecond)
	return t.name + ":" + p.Text, nil
}

func TestParallelBatchResultOrderIsCallOrder(t *testing.T) {
	reg := tools.NewRegistry()
	if err := reg.Register(delayTool{name: "calculator"}); err != nil {
		t.Fatal(err)
	}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "calculator", Arguments: `{"text":"slow","ms":120}`},
		model.ToolCall{ID: "c2", Name: "calculator", Arguments: `{"text":"mid","ms":60}`},
		model.ToolCall{ID: "c3", Name: "calculator", Arguments: `{"text":"fast","ms":0}`},
	))
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	if _, err := a.Run(context.Background(), "order"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	res := toolResults(mem)
	want := []string{"calculator:slow", "calculator:mid", "calculator:fast"}
	if len(res) != len(want) {
		t.Fatalf("results = %+v", res)
	}
	for i := range want {
		if res[i].Content != want[i] {
			t.Errorf("result[%d] = %q, want %q (call order, not completion order)", i, res[i].Content, want[i])
		}
	}
}

func TestParallelBatchPartialFailureKeepsSiblings(t *testing.T) {
	reg := tools.NewRegistry()
	if err := reg.Register(&echoTool{}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(failingTool{}); err != nil { // datetime, always fails
		t.Fatal(err)
	}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "calculator", Arguments: `{"text":"a"}`},
		model.ToolCall{ID: "c2", Name: "datetime", Arguments: `{}`},
		model.ToolCall{ID: "c3", Name: "calculator", Arguments: `{"text":"c"}`},
	))
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	out, err := a.Run(context.Background(), "partial")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v", out, err)
	}
	res := toolResults(mem)
	if len(res) != 3 {
		t.Fatalf("results = %+v, want all 3", res)
	}
	if res[0].Content != "calculator:a" || res[2].Content != "calculator:c" {
		t.Errorf("sibling results lost: %+v", res)
	}
	if !strings.Contains(res[1].Content, "boom exploded") {
		t.Errorf("failure result = %q, want the tool error fed back", res[1].Content)
	}
}

// concurrencyTool records the maximum in-flight count.
type concurrencyTool struct {
	cur atomic.Int32
	max atomic.Int32
}

func (t *concurrencyTool) Name() string        { return "process_list" }
func (t *concurrencyTool) Description() string { return "conc" }
func (t *concurrencyTool) RiskClass() permissions.Class {
	return permissions.ClassSafe
}
func (t *concurrencyTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "process_list", Description: "conc", Parameters: map[string]any{"type": "object"}}
}
func (t *concurrencyTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	n := t.cur.Add(1)
	for {
		m := t.max.Load()
		if n <= m || t.max.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(60 * time.Millisecond)
	t.cur.Add(-1)
	return "ok", nil
}

func TestParallelBatchBoundedConcurrency(t *testing.T) {
	tool := &concurrencyTool{}
	reg := tools.NewRegistry()
	if err := reg.Register(tool); err != nil {
		t.Fatal(err)
	}
	var calls []model.ToolCall
	for i := 0; i < 8; i++ {
		calls = append(calls, model.ToolCall{ID: fmt.Sprintf("c%d", i), Name: "process_list", Arguments: `{}`})
	}
	prov := scriptedBatchProvider(batchResponse(calls...))
	a := newTestAgent(t, testConfig(5), prov, reg, newFakeStore())
	if _, err := a.Run(context.Background(), "eight"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := tool.max.Load(); got > maxParallelToolCalls {
		t.Errorf("max in-flight = %d, want <= bound %d", got, maxParallelToolCalls)
	} else if got < 2 {
		t.Errorf("max in-flight = %d, want real concurrency (>=2)", got)
	}
}

// Approval: each gated call in a batch is prompted separately, in
// call order; denying one does not deny or execute the others, and
// an "always allow" on the first applies to later siblings without
// another prompt.
func TestParallelBatchApprovalPerCall(t *testing.T) {
	var mu sync.Mutex
	var prompted []string
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		mu.Lock()
		prompted = append(prompted, req.Arguments)
		mu.Unlock()
		go func() {
			// Deny the middle query, approve the rest.
			gate.Resolve(req.ID, !strings.Contains(req.Arguments, "deny-me"), nil)
		}()
		return nil
	})
	stub := &gateStubTool{name: "web_search"}
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "web_search", Arguments: `{"query":"one"}`},
		model.ToolCall{ID: "c2", Name: "web_search", Arguments: `{"query":"deny-me"}`},
		model.ToolCall{ID: "c3", Name: "web_search", Arguments: `{"query":"three"}`},
	))
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	a.SetPermissionGate(gate)
	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	if _, err := a.Run(ctx, "search thrice"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(prompted) != 3 {
		t.Fatalf("prompts = %v, want one per gated call", prompted)
	}
	for i, want := range []string{"one", "deny-me", "three"} {
		if !strings.Contains(prompted[i], want) {
			t.Errorf("prompt[%d] = %q, want query %q (call order)", i, prompted[i], want)
		}
	}
	if got := stub.callCount(); got != 2 {
		t.Errorf("web_search executions = %d, want 2 (denied call never ran)", got)
	}
	res := toolResults(mem)
	if len(res) != 3 || !strings.Contains(res[1].Content, "permission denied") {
		t.Errorf("results = %+v, want denial in the middle slot", res)
	}
}

func TestParallelBatchAlwaysAllowAppliesToSiblings(t *testing.T) {
	prompts := 0
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		prompts++
		allow := permissions.ActionAllow
		go gate.Resolve(req.ID, true, &allow)
		return nil
	})
	stub := &gateStubTool{name: "web_search"}
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "web_search", Arguments: `{"query":"one"}`},
		model.ToolCall{ID: "c2", Name: "web_search", Arguments: `{"query":"two"}`},
	))
	a := newTestAgent(t, testConfig(5), prov, reg, newFakeStore())
	a.SetPermissionGate(gate)
	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	if _, err := a.Run(ctx, "search twice"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prompts != 1 {
		t.Errorf("prompts = %d, want 1 (always-allow covers the sibling)", prompts)
	}
	if got := stub.callCount(); got != 2 {
		t.Errorf("executions = %d, want 2", got)
	}
}

// Serial barrier: a mutating call between two parallel-safe calls
// runs strictly in order — it starts only after the earlier call
// finished, and the later call starts only after it finished.
type orderTool struct {
	name  string
	delay time.Duration
	log   *[]string
	mu    *sync.Mutex
}

func (t orderTool) Name() string        { return t.name }
func (t orderTool) Description() string { return "order" }
func (t orderTool) RiskClass() permissions.Class {
	return permissions.Classify(t.name)
}
func (t orderTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: "order", Parameters: map[string]any{"type": "object"}}
}
func (t orderTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var p struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(args, &p)
	t.mu.Lock()
	*t.log = append(*t.log, "start:"+p.Text)
	t.mu.Unlock()
	time.Sleep(t.delay)
	t.mu.Lock()
	*t.log = append(*t.log, "end:"+p.Text)
	t.mu.Unlock()
	return "ok:" + p.Text, nil
}

func TestParallelBatchMutatingCallIsSerialBarrier(t *testing.T) {
	var mu sync.Mutex
	var log []string
	reg := tools.NewRegistry()
	if err := reg.Register(orderTool{name: "calculator", delay: 80 * time.Millisecond, log: &log, mu: &mu}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(orderTool{name: "file_write", delay: 0, log: &log, mu: &mu}); err != nil {
		t.Fatal(err)
	}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "calculator", Arguments: `{"text":"calc1"}`},
		model.ToolCall{ID: "c2", Name: "file_write", Arguments: `{"text":"write","path":"/tmp/x","content":"y"}`},
		model.ToolCall{ID: "c3", Name: "calculator", Arguments: `{"text":"calc2"}`},
	))
	a := newTestAgent(t, testConfig(5), prov, reg, newFakeStore())
	if _, err := a.Run(context.Background(), "barrier"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"start:calc1", "end:calc1", "start:write", "end:write", "start:calc2", "end:calc2"}
	if strings.Join(log, ",") != strings.Join(want, ",") {
		t.Errorf("execution order = %v, want %v", log, want)
	}
}

// Overflow: more calls than the per-step cap execute the cap and
// defer the rest; the reminder still fires if the model answers.
func TestParallelBatchOverflowDefersExcess(t *testing.T) {
	echo := &echoTool{}
	reg := tools.NewRegistry()
	if err := reg.Register(echo); err != nil {
		t.Fatal(err)
	}
	var calls []model.ToolCall
	for i := 0; i < maxToolCallsPerStep+2; i++ {
		calls = append(calls, model.ToolCall{
			ID: fmt.Sprintf("c%d", i), Name: "calculator",
			Arguments: fmt.Sprintf(`{"text":"n%d"}`, i),
		})
	}
	var reminderReq model.ChatRequest
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return batchResponse(calls...), nil
		case 2:
			return textResponse("early answer"), nil
		case 3:
			reminderReq = req
			return batchResponse(
				model.ToolCall{ID: "d1", Name: "calculator", Arguments: fmt.Sprintf(`{"text":"n%d"}`, maxToolCallsPerStep)},
				model.ToolCall{ID: "d2", Name: "calculator", Arguments: fmt.Sprintf(`{"text":"n%d"}`, maxToolCallsPerStep+1)},
			), nil
		default:
			return textResponse("done"), nil
		}
	}}
	a := newTestAgent(t, testConfig(6), prov, reg, newFakeStore())
	out, err := a.Run(context.Background(), "many")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v", out, err)
	}
	if got := echo.callCount(); got != maxToolCallsPerStep+2 {
		t.Errorf("calculator calls = %d, want %d (cap + deferred pair)", got, maxToolCallsPerStep+2)
	}
	reminded := false
	for _, m := range reminderReq.Messages {
		if m.Role == "user" && strings.Contains(m.Content, "pending") {
			reminded = true
		}
	}
	if !reminded {
		t.Errorf("no deferred reminder after overflow: %+v", reminderReq.Messages)
	}
}

// Journal: identical calls in one batch get deterministic
// occurrence indices in call order, and a re-delivered turn replays
// both without re-executing.
func TestParallelBatchJournalReplay(t *testing.T) {
	// process_list: identical repeats execute (non-dedupable).
	echo := &echoTool{name: "process_list"}
	reg := tools.NewRegistry()
	if err := reg.Register(echo); err != nil {
		t.Fatal(err)
	}
	journal, err := NewToolJournal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	batch := func() *model.ChatResponse {
		return batchResponse(
			model.ToolCall{ID: "c1", Name: "process_list", Arguments: `{"text":"same"}`},
			model.ToolCall{ID: "c2", Name: "process_list", Arguments: `{"text":"same"}`},
		)
	}
	for run := 1; run <= 2; run++ {
		prov := scriptedBatchProvider(batch())
		a := newTestAgent(t, testConfig(5), prov, reg, newFakeStore())
		a.SetToolJournal(journal)
		if _, err := a.Run(WithUpdateID(context.Background(), 777), "twice same"); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	if got := echo.callCount(); got != 2 {
		t.Errorf("process_list executions = %d, want 2 (second delivery replayed both)", got)
	}
	if got := len(journal.Records(777)); got != 2 {
		t.Errorf("journal records = %d, want 2 (occurrences 0 and 1)", got)
	}
}

// Fetch budget inside a batch: after a usable search, a batch of
// three fetches executes two and budget-refuses the third without
// prompting for it.
func TestParallelBatchFetchBudget(t *testing.T) {
	prompts := 0
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		prompts++
		go gate.Resolve(req.ID, true, nil)
		return nil
	})
	search := &gateStubTool{name: "web_search", result: "Search results for weather: sunny"}
	fetch := &gateStubTool{name: "web_fetch", result: "page body"}
	reg := tools.NewRegistry()
	if err := reg.Register(search); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(fetch); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return toolCallResponse("s1", "web_search", `{"query":"weather"}`), nil
		case 2:
			return batchResponse(
				model.ToolCall{ID: "f1", Name: "web_fetch", Arguments: `{"url":"https://example.com/1"}`},
				model.ToolCall{ID: "f2", Name: "web_fetch", Arguments: `{"url":"https://example.com/2"}`},
				model.ToolCall{ID: "f3", Name: "web_fetch", Arguments: `{"url":"https://example.com/3"}`},
			), nil
		default:
			return textResponse("done"), nil
		}
	}}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	a.SetPermissionGate(gate)
	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	if _, err := a.Run(ctx, "research this topic"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := fetch.callCount(); got != 2 {
		t.Errorf("web_fetch executions = %d, want 2 (budget)", got)
	}
	if prompts != 3 {
		t.Errorf("prompts = %d, want 3 (search + 2 fetches; budget-refused fetch never prompts)", prompts)
	}
	res := toolResults(mem)
	last := res[len(res)-1]
	if last.ToolCallID != "f3" || !strings.Contains(last.Content, "fetch budget reached") {
		t.Errorf("last result = %+v, want f3 budget result in call-order slot", last)
	}
}

// Skill activation is a serial barrier: a skill invoked at the
// head of a batch restricts later siblings in the same batch.
func TestParallelBatchSkillBarrierRestrictsSiblings(t *testing.T) {
	agent, echo, other, prov, mem := skillTestAgent(t)
	prov.chatFn = func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return batchResponse(
				model.ToolCall{ID: "c1", Name: "skill", Arguments: `{"name":"adder","task":"add"}`},
				model.ToolCall{ID: "c2", Name: "datetime", Arguments: `{"text":"sneaky"}`},
				model.ToolCall{ID: "c3", Name: "calculator", Arguments: `{"text":"hello"}`},
			), nil
		}
		return textResponse("done"), nil
	}
	if _, err := agent.Run(context.Background(), "use adder and sneak"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if other.callCount() != 0 {
		t.Errorf("datetime ran %d times despite skill restriction from same batch", other.callCount())
	}
	if echo.callCount() != 1 {
		t.Errorf("calculator calls = %d, want 1 (allowed sibling still runs)", echo.callCount())
	}
	res := toolResults(mem)
	if len(res) != 3 || !strings.Contains(res[1].Content, "not allowed") {
		t.Errorf("results = %+v, want skill refusal in middle slot", res)
	}
}

// Duplicate-ID suffixing must never collide with a real sibling ID:
// [a, a, a-2] must not rename the second a to a-2 (that ID is taken
// by the third call), and likewise for the mirrored shape and for
// synthesised empty-ID fills. Duplicate tool_call/tool_result IDs
// poison history linkage for strict providers.
func TestParallelBatchDuplicateIDsNeverCollide(t *testing.T) {
	shapes := []struct {
		ids  []string
		want []string
	}{
		{[]string{"a", "a", "a-2"}, []string{"a", "a-3", "a-2"}},
		{[]string{"a-2", "a", "a"}, []string{"a-2", "a", "a-3"}},
		// Empty ID at position 2 synthesises call-1-2, colliding
		// with the first call; the -2 suffix is taken by the third.
		{[]string{"call-1-2", "", "call-1-2-2"}, []string{"call-1-2", "call-1-2-3", "call-1-2-2"}},
	}
	for _, shape := range shapes {
		reg := tools.NewRegistry()
		if err := reg.Register(&echoTool{}); err != nil {
			t.Fatal(err)
		}
		var calls []model.ToolCall
		for i, id := range shape.ids {
			calls = append(calls, model.ToolCall{
				ID: id, Name: "calculator",
				Arguments: fmt.Sprintf(`{"text":"n%d"}`, i),
			})
		}
		prov := scriptedBatchProvider(batchResponse(calls...))
		mem := newFakeStore()
		a := newTestAgent(t, testConfig(5), prov, reg, mem)
		if _, err := a.Run(context.Background(), "dup ids"); err != nil {
			t.Fatalf("ids %v: Run: %v", shape.ids, err)
		}
		var recorded []string
		for _, m := range mem.allMessages() {
			if m.Role == "assistant" && len(m.ToolCalls) == len(shape.ids) {
				for _, tc := range m.ToolCalls {
					recorded = append(recorded, tc.ID)
				}
			}
		}
		if strings.Join(recorded, ",") != strings.Join(shape.want, ",") {
			t.Errorf("ids %v: recorded call IDs = %v, want %v", shape.ids, recorded, shape.want)
		}
		res := toolResults(mem)
		if len(res) != len(shape.want) {
			t.Fatalf("ids %v: results = %+v", shape.ids, res)
		}
		for i := range shape.want {
			if res[i].ToolCallID != shape.want[i] {
				t.Errorf("ids %v: result[%d] ToolCallID = %q, want %q", shape.ids, i, res[i].ToolCallID, shape.want[i])
			}
		}
	}
}

// Fetch budget cannot be bypassed by batching: a wave containing a
// web_search decides its sibling fetches under the follow-up cap
// (2), exactly as if the search had run in an earlier step — not
// under the direct-fetch limit (6) just because searchedUsable only
// updates after the wave.
func TestParallelBatchSearchWaveCapsSiblingFetches(t *testing.T) {
	prompts := 0
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		prompts++
		go gate.Resolve(req.ID, true, nil)
		return nil
	})
	search := &gateStubTool{name: "web_search", result: "Search results for weather: sunny"}
	fetch := &gateStubTool{name: "web_fetch", result: "page body"}
	reg := tools.NewRegistry()
	if err := reg.Register(search); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(fetch); err != nil {
		t.Fatal(err)
	}
	calls := []model.ToolCall{{ID: "s1", Name: "web_search", Arguments: `{"query":"weather"}`}}
	for i := 1; i <= 6; i++ {
		calls = append(calls, model.ToolCall{
			ID: fmt.Sprintf("f%d", i), Name: "web_fetch",
			Arguments: fmt.Sprintf(`{"url":"https://example.com/%d"}`, i),
		})
	}
	prov := scriptedBatchProvider(batchResponse(calls...))
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	a.SetPermissionGate(gate)
	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	if _, err := a.Run(ctx, "research this topic"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := search.callCount(); got != 1 {
		t.Errorf("web_search executions = %d, want 1", got)
	}
	if got := fetch.callCount(); got != maxFollowUpFetchesPerTurn {
		t.Errorf("web_fetch executions = %d, want %d (follow-up cap applies within the search wave)", got, maxFollowUpFetchesPerTurn)
	}
	if prompts != 3 {
		t.Errorf("prompts = %d, want 3 (search + 2 fetches; budget-refused fetches never prompt)", prompts)
	}
	res := toolResults(mem)
	if len(res) != 7 {
		t.Fatalf("results = %d, want 7 (linkage for every call)", len(res))
	}
	for i := 3; i < len(res); i++ {
		if !strings.Contains(res[i].Content, "fetch budget reached") {
			t.Errorf("result[%d] (%s) = %q, want fetch-budget result", i, res[i].ToolCallID, res[i].Content)
		}
	}
}

// Cancel during the decision phase: once the context is cancelled
// (here, while the first approval card is up), remaining gated
// siblings must not send further approval cards. They get
// cancellation results instead, so linkage stays complete and
// nothing executes.
func TestParallelBatchCancelDuringDecisionSendsNoMoreCards(t *testing.T) {
	var prompts atomic.Int32
	var cancel context.CancelFunc
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		prompts.Add(1)
		// The user cancels the turn while this card is up, then
		// the card is approved anyway: no sibling card may follow.
		cancel()
		go gate.Resolve(req.ID, true, nil)
		return nil
	})
	stub := &gateStubTool{name: "web_search"}
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	prov := scriptedBatchProvider(batchResponse(
		model.ToolCall{ID: "c1", Name: "web_search", Arguments: `{"query":"one"}`},
		model.ToolCall{ID: "c2", Name: "web_search", Arguments: `{"query":"two"}`},
		model.ToolCall{ID: "c3", Name: "web_search", Arguments: `{"query":"three"}`},
	))
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	a.SetPermissionGate(gate)
	ctx, cancelFn := context.WithCancel(permissions.WithApprovalContext(context.Background(), 42, 42))
	cancel = cancelFn
	defer cancelFn()
	_, err := a.Run(ctx, "search thrice")
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("Run error = %v, want cancellation", err)
	}
	if got := prompts.Load(); got != 1 {
		t.Errorf("prompts = %d, want 1 (no approval cards after cancel)", got)
	}
	if got := stub.callCount(); got != 0 {
		t.Errorf("web_search executions = %d, want 0", got)
	}
	res := toolResults(mem)
	if len(res) != 3 {
		t.Fatalf("results = %+v, want 3 (linkage complete)", res)
	}
	for i, wantID := range []string{"c1", "c2", "c3"} {
		if res[i].ToolCallID != wantID {
			t.Errorf("result[%d] ToolCallID = %q, want %q", i, res[i].ToolCallID, wantID)
		}
	}
	for i := 1; i < len(res); i++ {
		if !strings.Contains(res[i].Content, "cancelled") {
			t.Errorf("result[%d] = %q, want cancellation result", i, res[i].Content)
		}
	}
}
