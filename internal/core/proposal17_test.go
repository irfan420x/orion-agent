package core

// F17 single validation seam: model proposal -> schema/identity/
// origin validation -> existing permission gate -> execution ->
// result. A malformed proposal gets a specific, bounded correction
// result and never reaches approval; the approved bytes are the
// proposed bytes and the executed bytes; a denial executes nothing
// and synthesizes no substitute; an origin mismatch is distinct
// from both. Sensitive argument values never reach the log.

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

type proposalStub17 struct {
	mu       sync.Mutex
	name     string
	params   map[string]any
	executed []string
}

func (s *proposalStub17) Name() string        { return s.name }
func (s *proposalStub17) Description() string { return "test tool " + s.name }
func (s *proposalStub17) RiskClass() permissions.Class {
	return permissions.Classify(s.name)
}
func (s *proposalStub17) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: s.name, Description: s.Description(), Parameters: s.params}
}
func (s *proposalStub17) Execute(_ context.Context, args json.RawMessage) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.executed = append(s.executed, string(args))
	return "ok:" + s.name, nil
}
func (s *proposalStub17) executedArgs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.executed...)
}

func fileWriteStub17() *proposalStub17 {
	return &proposalStub17{name: "file_write", params: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":    map[string]any{"type": "string"},
			"content": map[string]any{"type": "string"},
		},
		"required": []string{"path", "content"},
	}}
}

// approvingGate17 records every approval request and approves it.
func approvingGate17(record *[]permissions.ApprovalRequest, mu *sync.Mutex) *permissions.Gate {
	var gate *permissions.Gate
	gate = permissions.NewGate(permissions.NewRuleStore(""), func(_ context.Context, req permissions.ApprovalRequest) error {
		mu.Lock()
		*record = append(*record, req)
		mu.Unlock()
		go func() {
			time.Sleep(5 * time.Millisecond)
			gate.Resolve(req.ID, true, nil)
		}()
		return nil
	})
	return gate
}

func TestF17MalformedCorrectionThenExactProposalExecutes(t *testing.T) {
	stub := fileWriteStub17()
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	const corrected = `{"path":"notes.txt","content":"hello"}`
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1: // missing required "content": malformed proposal
			return toolCallResponse("call-1", "file_write", `{"path":"notes.txt"}`), nil
		case 2:
			return toolCallResponse("call-2", "file_write", corrected), nil
		default:
			return textResponse("done"), nil
		}
	}}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	var mu sync.Mutex
	var approvals []permissions.ApprovalRequest
	a.SetPermissionGate(approvingGate17(&approvals, &mu))
	var logBuf bytes.Buffer
	a.SetLogger(log.New(&logBuf, "", 0))

	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	out, err := a.Run(ctx, "please do the task")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "done" {
		t.Fatalf("Run = %q, want done", out)
	}
	// The malformed proposal never reached approval: exactly one
	// approval request, for the corrected proposal, byte-identical
	// to what the model proposed and what executed.
	mu.Lock()
	defer mu.Unlock()
	if len(approvals) != 1 {
		t.Fatalf("approval requests = %d, want 1 (malformed proposal must not be approved): %+v", len(approvals), approvals)
	}
	if approvals[0].Tool != "file_write" || approvals[0].Arguments != corrected {
		t.Errorf("approved = %s %s, want file_write %s", approvals[0].Tool, approvals[0].Arguments, corrected)
	}
	if got := stub.executedArgs(); len(got) != 1 || got[0] != corrected {
		t.Errorf("executed = %v, want exactly [%s]", got, corrected)
	}
	// The correction result names the specific defect.
	found := false
	for _, m := range mem.allMessages() {
		if m.Role == "tool" && strings.Contains(m.Content, `missing required parameter "content"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("no specific correction result naming the missing parameter: %+v", mem.allMessages())
	}
}

func TestF17DeniedValidProposalExecutesNothing(t *testing.T) {
	stub := fileWriteStub17()
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	rules := permissions.NewRuleStore("")
	if err := rules.Set("file_write", permissions.ActionDeny); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return toolCallResponse("call-1", "file_write", `{"path":"notes.txt","content":"hello"}`), nil
		}
		return textResponse("blocked"), nil
	}}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	a.SetPermissionGate(permissions.NewGate(rules, nil))

	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	out, err := a.Run(ctx, "please do the task")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "blocked" {
		t.Fatalf("Run = %q, want blocked", out)
	}
	if got := stub.executedArgs(); len(got) != 0 {
		t.Errorf("executed = %v, want none after denial", got)
	}
	found := false
	for _, m := range mem.allMessages() {
		if m.Role == "tool" && strings.Contains(m.Content, "permission denied") {
			found = true
		}
	}
	if !found {
		t.Errorf("no denial result in memory: %+v", mem.allMessages())
	}
}

func TestF17OriginMismatchDistinctNoApprovalNoExecution(t *testing.T) {
	stub := &proposalStub17{name: "browser", params: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action":        map[string]any{"type": "string"},
			"expect_origin": map[string]any{"type": "string"},
			"steps":         map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		},
	}}
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return toolCallResponse("call-1", "browser",
				`{"action":"chain","expect_origin":"https://example.com","steps":[{"navigate_url":"https://other.example/page"},{"assert_text":"Done"}]}`), nil
		}
		return textResponse("stopped"), nil
	}}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	var mu sync.Mutex
	var approvals []permissions.ApprovalRequest
	a.SetPermissionGate(approvingGate17(&approvals, &mu))

	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	if _, err := a.Run(ctx, "please do the task"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(approvals) != 0 {
		t.Errorf("approval requests = %d, want 0 (origin mismatch must fail validation first)", len(approvals))
	}
	if got := stub.executedArgs(); len(got) != 0 {
		t.Errorf("executed = %v, want none", got)
	}
	found := false
	for _, m := range mem.allMessages() {
		if m.Role == "tool" && strings.Contains(m.Content, "origin_mismatch") &&
			!strings.Contains(m.Content, "permission denied") {
			found = true
		}
	}
	if !found {
		t.Errorf("no distinct origin_mismatch result: %+v", mem.allMessages())
	}
}

func TestF17RepeatedMalformedProposalsBounded(t *testing.T) {
	stub := fileWriteStub17()
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		// Varying malformed proposals: each misses "content".
		return toolCallResponse("call", "file_write", `{"path":"notes`+string(rune('0'+call))+`.txt"}`), nil
	}}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(10), prov, reg, mem)
	var mu sync.Mutex
	var approvals []permissions.ApprovalRequest
	a.SetPermissionGate(approvingGate17(&approvals, &mu))

	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	_, err := a.Run(ctx, "please do the task")
	if err == nil {
		t.Fatal("Run succeeded, want the bounded-correction breaker to stop the turn")
	}
	if got := stub.executedArgs(); len(got) != 0 {
		t.Errorf("executed = %v, want none", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(approvals) != 0 {
		t.Errorf("approval requests = %d, want 0", len(approvals))
	}
}

func TestF17SensitiveArgumentNotLoggedOrEchoed(t *testing.T) {
	stub := fileWriteStub17()
	reg := tools.NewRegistry()
	if err := reg.Register(stub); err != nil {
		t.Fatal(err)
	}
	a := newTestAgent(t, testConfig(5), &fakeProvider{}, reg, newFakeStore())
	var logBuf bytes.Buffer
	a.SetLogger(log.New(&logBuf, "", 0))

	const secret = "s3cr3t-marker-17"
	// Malformed JSON carrying a sensitive value, and a schema-invalid
	// proposal carrying one: neither may reach the log or the
	// correction result.
	for _, args := range []string{
		`{"path":"x","content":"` + secret + `"`, // truncated JSON
		`{"path":"` + secret + `"}`,              // missing content
	} {
		res, denied := a.executeTool(context.Background(),
			model.ToolCall{ID: "c", Name: "file_write", Arguments: args})
		if denied {
			t.Errorf("args %s: gate denial reported for a validation failure", args)
		}
		if strings.Contains(res, secret) {
			t.Errorf("correction result echoes sensitive argument: %q", res)
		}
		if !strings.Contains(res, "Correct") {
			t.Errorf("result %q is not a specific correction instruction", res)
		}
	}
	if strings.Contains(logBuf.String(), secret) {
		t.Errorf("log contains sensitive argument value:\n%s", logBuf.String())
	}
	if got := stub.executedArgs(); len(got) != 0 {
		t.Errorf("executed = %v, want none", got)
	}
}
