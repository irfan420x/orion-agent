package app

// Locks residual 6b (D5(i), round 226): CLI/global turns meter
// into budget bucket 0 with Check+Record like CLI /compress.
// On the pre-6b base Handle/HandleStream never touch the Budget,
// so the record/refusal/mid-turn pairs fail for that stated
// reason; the /compress and nil-Budget innocents pass on base.
import (
	"context"
	"errors"
	"testing"

	"github.com/irfan/orion/internal/budget"
	"github.com/irfan/orion/internal/model"
)

func locks226App(t *testing.T, limit int, usage model.Usage) (*App, *usageScriptProvider) {
	t.Helper()
	a := testApp(t)
	a.Budget = budget.New(limit)
	prov := &usageScriptProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		return finalUsageResponse("ok", usage), nil
	}}
	a.Provider = prov
	a.Agent.SetProvider(prov)
	return a, prov
}

// TestLocks226CLITurnRecordsBucket0 is the plan slice-6b red pair:
// a CLI turn's spend lands in bucket 0 (unlimited budget still
// records, like per-chat), on both global paths, and no phantom
// chat-0 session is created to do it.
func TestLocks226CLITurnRecordsBucket0(t *testing.T) {
	a, _ := locks226App(t, 0, model.Usage{PromptTokens: 6, CompletionTokens: 4, TotalTokens: 10})
	defer a.Close()
	if _, err := a.Handle(context.Background(), "hello"); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := a.Budget.Usage(0); got != 10 {
		t.Errorf("Budget.Usage(0) after CLI turn = %d, want 10 (CLI turn must record bucket 0)", got)
	}
	if du := a.Budget.DayUsage(0); du.Prompt != 6 || du.Completion != 4 || du.Total != 10 {
		t.Errorf("Budget.DayUsage(0) = %+v, want {Prompt:6 Completion:4 Total:10}", du)
	}
	if _, _, err := a.HandleStream(context.Background(), "again", nil); err != nil {
		t.Fatalf("HandleStream: %v", err)
	}
	if got := a.Budget.Usage(0); got != 20 {
		t.Errorf("Budget.Usage(0) after HandleStream turn = %d, want 20", got)
	}
	a.chatsMu.Lock()
	_, phantom := a.chats[0]
	a.chatsMu.Unlock()
	if phantom {
		t.Error("chat-0 session created by CLI metering; bucket 0 must not create a phantom chat session")
	}
}

// TestLocks226CLITurnRefusedOverCap: bucket 0 at 99/100 refuses
// the CLI turn pre-flight — provider never called, nothing
// recorded. Other buckets are unaffected by bucket 0's spend.
func TestLocks226CLITurnRefusedOverCap(t *testing.T) {
	a, prov := locks226App(t, 100, model.Usage{PromptTokens: 6, CompletionTokens: 4, TotalTokens: 10})
	defer a.Close()
	if err := a.Budget.RecordUsage(0, model.Usage{TotalTokens: 99}, 0); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
	if _, err := a.Handle(context.Background(), "first"); !errors.Is(err, budget.ErrBudgetExceeded) {
		t.Fatalf("Handle over cap err = %v, want ErrBudgetExceeded", err)
	}
	if got := prov.Calls(); got != 0 {
		t.Errorf("provider calls = %d, want 0 (refused CLI turn must never reach the provider)", got)
	}
	if got := a.Budget.Usage(0); got != 99 {
		t.Errorf("Budget.Usage(0) after refused turn = %d, want 99", got)
	}
}

// TestLocks226CLITurnMidTurnAbort: a CLI turn that overspends
// mid-turn aborts after the over-budget response and the spend
// that happened is still recorded, mirroring runChatTurn.
func TestLocks226CLITurnMidTurnAbort(t *testing.T) {
	a, prov := locks226App(t, 100, model.Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150})
	defer a.Close()
	if _, err := a.Handle(context.Background(), "first"); !errors.Is(err, budget.ErrBudgetExceeded) {
		t.Fatalf("overspending Handle err = %v, want ErrBudgetExceeded", err)
	}
	if got := prov.Calls(); got != 1 {
		t.Errorf("provider calls = %d, want 1", got)
	}
	if got := a.Budget.Usage(0); got != 150 {
		t.Errorf("Budget.Usage(0) after overspending turn = %d, want 150 (spend recorded)", got)
	}
}

// TestLocks226CompressThenTurnChargesOnce: CLI /compress spend
// is charged exactly once across compress + the next CLI turn.
// Pre-6b the compress side-channel fold put it in the turn's
// stats; once turns record, keeping both sinks would double it.
func TestLocks226CompressThenTurnChargesOnce(t *testing.T) {
	a := testApp(t)
	defer a.Close()
	a.Budget = budget.New(100000)
	prov := &usageScriptProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call == 1 {
			return finalUsageResponse("The user discussed the project plan and decided to proceed with the build.",
				model.Usage{PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500}), nil
		}
		return finalUsageResponse("ok", model.Usage{PromptTokens: 6, CompletionTokens: 4, TotalTokens: 10}), nil
	}}
	a.Provider = prov
	a.Agent.SetProvider(prov)
	seedGlobalHistoryRC13(t, a, 12)
	if _, _, _, err := a.Compress(context.Background(), 10); err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if got := a.Budget.Usage(0); got != 1500 {
		t.Fatalf("Budget.Usage(0) after Compress = %d, want 1500", got)
	}
	if _, err := a.Handle(context.Background(), "hello"); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := a.Budget.Usage(0); got != 1510 {
		t.Errorf("Budget.Usage(0) after compress+turn = %d, want 1510 (compress charged once, turn 10)", got)
	}
}

// TestLocks226CLICompressMeteringUnchanged is the plan innocent:
// CLI /compress metering is exactly as before 6b (records bucket
// 0, next compress refused over cap). Passes on the pre-6b base.
func TestLocks226CLICompressMeteringUnchanged(t *testing.T) {
	a := testApp(t)
	defer a.Close()
	a.Budget = budget.New(1000)
	prov := &compressScriptProvider{usage: model.Usage{PromptTokens: 1000, CompletionTokens: 500, TotalTokens: 1500}}
	a.Provider = prov
	seedGlobalHistoryRC13(t, a, 12)
	if _, _, _, err := a.Compress(context.Background(), 10); err != nil {
		t.Fatalf("Compress #1: %v", err)
	}
	if got := a.Budget.Usage(0); got != 1500 {
		t.Fatalf("Budget.Usage(0) after Compress = %d, want 1500", got)
	}
	seedGlobalHistoryRC13(t, a, 12)
	if _, _, _, err := a.Compress(context.Background(), 10); !errors.Is(err, budget.ErrBudgetExceeded) {
		t.Fatalf("Compress #2 err = %v, want ErrBudgetExceeded", err)
	}
	if got := prov.calls.Load(); got != 1 {
		t.Errorf("provider calls = %d, want 1 (second compress refused pre-flight)", got)
	}
}

// TestLocks226NilBudgetTurnRuns is the nil-Budget innocent: a
// hand-built App with no Budget runs CLI turns unbudgeted, as
// before. Passes on the pre-6b base.
func TestLocks226NilBudgetTurnRuns(t *testing.T) {
	a := testApp(t)
	defer a.Close()
	a.Budget = nil
	reply, err := a.Handle(context.Background(), "hello")
	if err != nil {
		t.Fatalf("Handle with nil Budget: %v", err)
	}
	if reply != "ok" {
		t.Errorf("reply = %q, want ok", reply)
	}
}
