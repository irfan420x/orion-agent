package core

// Exactly-once resume journey (independent verification slice):
// a local fake write tool records one synthetic action and
// succeeds, the reply is interrupted (context cancelled while the
// provider is answering, after a latest instruction was steered
// in), the process "restarts" (fresh agent, journal reloaded from
// the same directory), and the same task resumes carrying the
// latest instruction. The resumed model reconciles by re-issuing
// the original call: the journal must replay the original true
// result instead of writing a second time, and the final answer
// must carry that original receipt.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// syntheticLedgerTool is a local fake file_write: every Execute
// appends one line to a ledger file in the test's temp dir, so a
// second execution is visible as a second line even if call
// counting were bypassed. It returns a receipt naming the line
// count at write time, so a replayed result is distinguishable
// from a fresh write's result.
type syntheticLedgerTool struct {
	mu    sync.Mutex
	path  string
	calls int
}

func (t *syntheticLedgerTool) Name() string        { return "file_write" }
func (t *syntheticLedgerTool) Description() string { return "Synthetic ledger write (test fake)." }
func (t *syntheticLedgerTool) RiskClass() permissions.Class {
	return permissions.Classify(t.Name())
}
func (t *syntheticLedgerTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters:  map[string]any{"type": "object"},
	}
}
func (t *syntheticLedgerTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	var parsed struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(args, &parsed); err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls++
	f, err := os.OpenFile(t.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintln(f, parsed.Content); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %s receipt=ledger-%d", parsed.Content, t.calls), nil
}
func (t *syntheticLedgerTool) callCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.calls
}

// exactlyOnceProvider is a scriptable provider that also records
// every request, so the test can assert what the resumed model
// actually saw (latest instruction, replayed tool result).
type exactlyOnceProvider struct {
	mu       sync.Mutex
	calls    int
	requests []model.ChatRequest
	fn       func(ctx context.Context, call int, req model.ChatRequest) (*model.ChatResponse, error)
}

func (p *exactlyOnceProvider) Name() string { return "exactly-once-test" }
func (p *exactlyOnceProvider) Chat(ctx context.Context, req model.ChatRequest) (*model.ChatResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	return p.fn(ctx, call, req)
}
func (p *exactlyOnceProvider) Stream(_ context.Context, _ model.ChatRequest, _ func(string) error) (*model.ChatResponse, error) {
	return nil, fmt.Errorf("exactly-once-test provider: Stream unused")
}
func (p *exactlyOnceProvider) sawUser(text string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, req := range p.requests {
		for _, m := range req.Messages {
			if m.Role == "user" && strings.Contains(m.Content, text) {
				return true
			}
		}
	}
	return false
}
func (p *exactlyOnceProvider) toolResults() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, req := range p.requests {
		for _, m := range req.Messages {
			if m.Role == "tool" {
				out = append(out, m.Content)
			}
		}
	}
	return out
}

func TestExactlyOnceResumeAfterInterrupt(t *testing.T) {
	dir := t.TempDir()
	ledgerPath := filepath.Join(dir, "ledger.txt")
	journalDir := filepath.Join(dir, "journal")
	task := TaskIdentity{Surface: "telegram", ChatID: 4242, SenderID: 7, UpdateID: 9001}
	const original = "record the synthetic ledger entry and report its receipt"
	const latest = "latest instruction: report the original receipt exactly and do not record it again"
	writeArgs := fmt.Sprintf(`{"path":%q,"content":"synthetic-action-1"}`, ledgerPath)
	writeCall := func(id string) *model.ChatResponse {
		return toolCallResponse(id, "file_write", writeArgs)
	}

	ledger := &syntheticLedgerTool{path: ledgerPath}
	reg := tools.NewRegistry()
	if err := reg.Register(ledger); err != nil {
		t.Fatalf("Register file_write fake: %v", err)
	}

	// Run 1: the write succeeds, then the provider blocks on the
	// reply. The latest instruction is steered in while blocked,
	// then the turn is interrupted (cancel = restart stand-in).
	j1, err := NewToolJournal(journalDir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	replyBlocked := make(chan struct{}, 1)
	prov1 := &exactlyOnceProvider{fn: func(ctx context.Context, call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return writeCall("call-1"), nil
		default:
			select {
			case replyBlocked <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
	}}
	agent1 := journalTestAgent(t, prov1, reg, j1)
	ctx, cancel := context.WithCancel(WithTaskIdentity(context.Background(), task))
	errCh := make(chan error, 1)
	go func() {
		_, err := agent1.Run(ctx, original)
		errCh <- err
	}()
	select {
	case <-replyBlocked:
	case <-time.After(5 * time.Second):
		t.Fatal("run 1: provider never reached the blocked reply (write did not complete first)")
	}
	if got := ledger.callCount(); got != 1 {
		t.Fatalf("run 1: synthetic write executed %d times, want 1", got)
	}
	waitJournalRecord(t, j1, task.UpdateID, 1)
	if ok := agent1.Steer(latest, 9002); !ok {
		t.Fatal("run 1: Steer of the latest instruction during the blocked reply returned false")
	}
	cancel()
	select {
	case err := <-errCh:
		if err == nil {
			t.Error("run 1: expected an interruption error, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run 1 did not return after interrupt")
	}
	// The latest instruction must not be lost with the interrupt:
	// it is either consumed or returned for the resumed task.
	left := agent1.DrainPendingSteer()
	if len(left) != 1 || left[0].Text != latest {
		t.Fatalf("latest instruction after interrupt = %v, want exactly [%q]", left, latest)
	}
	resumeInput := left[0].Text

	// Restart: fresh agent and provider, journal reloaded from
	// the same directory, same task identity, latest instruction
	// carried into the resumed run. The resumed model reconciles
	// by re-issuing the original call, then answers from the tool
	// result it is shown.
	j2, err := NewToolJournal(journalDir)
	if err != nil {
		t.Fatalf("NewToolJournal (restart): %v", err)
	}
	prov2 := &exactlyOnceProvider{fn: func(_ context.Context, call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			return writeCall("call-1-resumed"), nil
		default:
			for _, m := range req.Messages {
				if m.Role == "tool" && strings.Contains(m.Content, "receipt=") {
					return textResponse("final: " + m.Content), nil
				}
			}
			return textResponse("final: no receipt shown"), nil
		}
	}}
	agent2 := journalTestAgent(t, prov2, reg, j2)
	reply, err := agent2.Run(WithTaskIdentity(context.Background(), task), resumeInput)
	if err != nil {
		t.Fatalf("resumed run: %v", err)
	}

	// No second write, by execution count and by ledger content.
	if got := ledger.callCount(); got != 1 {
		t.Errorf("synthetic write executed %d times across interrupt+resume, want exactly 1", got)
	}
	data, err := os.ReadFile(ledgerPath)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if lines := strings.Fields(string(data)); len(lines) != 1 || lines[0] != "synthetic-action-1" {
		t.Errorf("ledger = %q, want exactly one synthetic-action-1 line", string(data))
	}
	// Reconcile original: one journal record, holding the true
	// first result; the replay must not record again.
	recs := j2.Records(task.UpdateID)
	if len(recs) != 1 {
		t.Fatalf("journal holds %d records for the task, want 1", len(recs))
	}
	// The journal persists the result redacted (content never
	// stored verbatim), but the receipt identity must be the
	// original one: ledger-1, never a second write's ledger-2.
	if !strings.Contains(recs[0].Result, "receipt=ledger-1") || strings.Contains(recs[0].Result, "receipt=ledger-2") || recs[0].Failed {
		t.Errorf("journal record = %+v, want the original successful receipt=ledger-1", recs[0])
	}
	// Latest instruction preserved into the resumed model, and the
	// tool result it was shown is the original true result.
	if !prov2.sawUser(latest) {
		t.Error("resumed provider never saw the latest instruction")
	}
	shown := prov2.toolResults()
	foundTrue := false
	for _, r := range shown {
		if strings.Contains(r, "receipt=ledger-1") {
			foundTrue = true
		}
		if strings.Contains(r, "receipt=ledger-2") {
			t.Errorf("resumed provider was shown a second write's receipt: %q", r)
		}
	}
	if !foundTrue {
		t.Errorf("resumed provider tool results %v do not contain the original receipt", shown)
	}
	if !strings.Contains(reply, "receipt=ledger-1") || strings.Contains(reply, "receipt=ledger-2") {
		t.Errorf("resumed reply = %q, want the original receipt=ledger-1 reported", reply)
	}
}
