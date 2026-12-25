package core

// directtimeout1344 (Flag4): a direct (greet1341) turn runs
// foreground with no detach ack, so its provider call must be
// bounded as ONE total budget and a timeout must end in one
// graceful fallback reply — not N x step-timeout across
// failover attempts, and not the raw deadline error.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// blockingProvider1344 never answers; it only returns when
// its context ends, like a hung provider honouring ctx.
type blockingProvider1344 struct{ calls int }

func (p *blockingProvider1344) Name() string { return "blocking1344" }
func (p *blockingProvider1344) Chat(ctx context.Context, _ model.ChatRequest) (*model.ChatResponse, error) {
	p.calls++
	<-ctx.Done()
	return nil, ctx.Err()
}
func (p *blockingProvider1344) Stream(ctx context.Context, req model.ChatRequest, _ func(string) error) (*model.ChatResponse, error) {
	return p.Chat(ctx, req)
}

func blockingAgent1344(t *testing.T, timeoutSecs int) (*Agent, *blockingProvider1344) {
	t.Helper()
	prov := &blockingProvider1344{}
	cfg := testConfig(10)
	cfg.TimeoutSeconds = timeoutSecs
	return newTestAgent(t, cfg, prov, tools.NewRegistry(), newFakeStore()), prov
}

// Hung provider on a direct turn: bounded by the existing
// per-step timeout (here 1s), one graceful fallback reply,
// no error surfaced to the user.
func TestDirectTimeout1344FallbackReply(t *testing.T) {
	agent, prov := blockingAgent1344(t, 1)
	start := time.Now()
	out, err := agent.Run(context.Background(), "hi")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Run direct hung provider: err = %v, want graceful fallback, no raw error", err)
	}
	if out != directTimeoutReply1344 {
		t.Fatalf("Run = %q, want the one fallback reply %q", out, directTimeoutReply1344)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("direct turn took %v, want bounded near the 1s step timeout", elapsed)
	}
	if prov.calls != 1 {
		t.Fatalf("provider calls = %d, want 1", prov.calls)
	}
}

// The direct budget reuses the existing step bound and caps
// it for a trivial foreground turn: never above the cap,
// never above a smaller configured step timeout.
func TestDirectTimeout1344BudgetCap(t *testing.T) {
	if got := directBudget1344(120 * time.Second); got != directTurnCap1344 {
		t.Fatalf("directBudget1344(120s) = %v, want cap %v", got, directTurnCap1344)
	}
	if got := directBudget1344(5 * time.Second); got != 5*time.Second {
		t.Fatalf("directBudget1344(5s) = %v, want the smaller configured bound 5s", got)
	}
	if directTurnCap1344 <= 0 || directTurnCap1344 >= 120*time.Second {
		t.Fatalf("directTurnCap1344 = %v, want a positive bound below the 120s step default", directTurnCap1344)
	}
}

// Normal lane unchanged: a non-direct turn that times out
// still returns the honest provider error, no fallback text.
func TestDirectTimeout1344NormalLaneUnchanged(t *testing.T) {
	agent, _ := blockingAgent1344(t, 1)
	out, err := agent.Run(context.Background(), "please write a long report about everything")
	if err == nil {
		t.Fatalf("Run normal hung provider: out = %q, want timeout error", out)
	}
	if out == directTimeoutReply1344 || !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("normal lane = (%q, %v), want raw deadline error, no direct fallback", out, err)
	}
}

// User cancellation is not a provider timeout: /stop during
// a direct turn keeps the cancelled error, no fallback reply
// pretending the provider timed out.
func TestDirectTimeout1344UserCancelNotFallback(t *testing.T) {
	agent, _ := blockingAgent1344(t, 30)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	out, err := agent.Run(ctx, "hi")
	if err == nil {
		t.Fatalf("Run cancelled direct turn: out = %q, want cancelled error", out)
	}
	if out == directTimeoutReply1344 {
		t.Fatalf("cancelled direct turn returned the timeout fallback %q", out)
	}
}

// union1349 (Vega residual): an immediate provider
// DeadlineExceeded — the direct budget has NOT expired — is
// an honest provider error, not a graceful timeout success.
// Only actual budget expiry takes the fallback reply.
func TestDirectTimeout1349ImmediateDeadlineNotFallback(t *testing.T) {
	prov := &fakeProvider{
		chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
			return nil, context.DeadlineExceeded
		},
	}
	cfg := testConfig(10)
	cfg.TimeoutSeconds = 30
	agent := newTestAgent(t, cfg, prov, tools.NewRegistry(), newFakeStore())
	out, err := agent.Run(context.Background(), "hi")
	if err == nil {
		t.Fatalf("Run immediate deadline: out = %q, want provider error", out)
	}
	if out == directTimeoutReply1344 {
		t.Fatalf("immediate deadline returned the timeout fallback %q", out)
	}
	if !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("err = %v, want deadline error", err)
	}
}
