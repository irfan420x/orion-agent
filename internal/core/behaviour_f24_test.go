package core

// F24 behaviour harness (stability FIX-PLAN F24, Phase-0
// stability-phase0-f21-f24): measure what a turn DID — outcome,
// approval, unwanted calls, tokens, latency, success — with
// scripted providers and recording tools, instead of pinning
// steer-string words, rewrite shapes, or provider-call counts.
//
// The BN/EN/Banglish corpus below is an EVAL set only: phrases
// are inputs to a scripted provider that interprets them; no
// production code matches on them and none may be added for
// them (owner rule: no hardcoded language intents).
//
// Retired word-pin: acctsteer682_test.go asserted the account
// steer text contains "assert_text". Its behavioural
// replacement is the account-chain case in
// TestBehaviourF24AccountMediaVerifyOutcomes (provider proposes
// a chain ending in assert_text; approval + execution + VERIFY
// outcome are measured). mediachain583 rewrite tests and
// verifyfinal655 one-call test stay while those mechanisms are
// live on main (F19/F22 retire them); the outcome cases here
// must keep passing after those slices land.
// TestVerifyFinal655Pure (spoof/auth/superseded) is untouched.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// bhCall is one proposed or executed tool call.
type bhCall struct {
	Name string
	Args string
}

func (c bhCall) String() string { return c.Name + " " + c.Args }

// bhStep is one scripted provider reply: a response or an error.
type bhStep struct {
	resp *model.ChatResponse
	err  error
}

func bhText(text string, tokens int) bhStep {
	r := textResponse(text)
	r.Usage = model.Usage{PromptTokens: tokens, TotalTokens: tokens}
	return bhStep{resp: r}
}

func bhTool(id, name, args string, tokens int) bhStep {
	r := toolCallResponse(id, name, args)
	r.Usage = model.Usage{PromptTokens: tokens, TotalTokens: tokens}
	return bhStep{resp: r}
}

func bhErr(msg string) bhStep { return bhStep{err: fmt.Errorf("%s", msg)} }

// bhProvider replays a script. Calls past the script are a
// provider failure, so an unexpected extra call surfaces in the
// result instead of being silently absorbed. Each call sleeps
// bhDelay so latency is measurable without wall-clock guessing.
type bhProvider struct {
	mu       sync.Mutex
	script   []bhStep
	calls    int
	tokens   int
	proposed []bhCall
}

const bhDelay = time.Millisecond

func (p *bhProvider) Name() string { return "bh-scripted" }

func (p *bhProvider) Chat(_ context.Context, _ model.ChatRequest) (*model.ChatResponse, error) {
	time.Sleep(bhDelay)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls > len(p.script) {
		return nil, fmt.Errorf("bh: script exhausted at call %d", p.calls)
	}
	step := p.script[p.calls-1]
	if step.err != nil {
		return nil, step.err
	}
	p.tokens += step.resp.Usage.TotalTokens
	for _, tc := range step.resp.Message.ToolCalls {
		p.proposed = append(p.proposed, bhCall{Name: tc.Name, Args: tc.Arguments})
	}
	return step.resp, nil
}

func (p *bhProvider) Stream(ctx context.Context, req model.ChatRequest, fn func(string) error) (*model.ChatResponse, error) {
	resp, err := p.Chat(ctx, req)
	if err == nil && resp.Message.Content != "" {
		_ = fn(resp.Message.Content)
	}
	return resp, err
}

// bhRecorder collects executed calls across recording tools.
type bhRecorder struct {
	mu       sync.Mutex
	executed []bhCall
}

func (r *bhRecorder) record(c bhCall) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.executed = append(r.executed, c)
}

func (r *bhRecorder) calls() []bhCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bhCall(nil), r.executed...)
}

// bhRecordingTool is a recording fake tool. Its gate class comes from
// its name (calculator safe, browser/shell_exec gated), exactly
// like production registration requires.
type bhRecordingTool struct {
	name   string
	result string
	rec    *bhRecorder
}

func (t *bhRecordingTool) Name() string        { return t.name }
func (t *bhRecordingTool) Description() string { return "bh recording " + t.name }
func (t *bhRecordingTool) RiskClass() permissions.Class {
	return permissions.Classify(t.name)
}
func (t *bhRecordingTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: t.name, Description: t.Description(),
		Parameters: map[string]any{"type": "object"}}
}
func (t *bhRecordingTool) Execute(_ context.Context, args json.RawMessage) (string, error) {
	t.rec.record(bhCall{Name: t.name, Args: string(args)})
	return t.result, nil
}

// bhCase is one harness scenario. Allow lists the executed
// calls that are wanted, as "name" or "name:arg-substring";
// anything executed outside it is an unwanted call.
type bhCase struct {
	Name          string
	Input         string
	Script        []bhStep
	Tools         map[string]string // tool name -> result text
	DenyApprovals bool
	Allow         []string
	// ActionRequired: success needs at least one executed call;
	// an honest no-action answer is then partial, not success.
	ActionRequired bool
	WantAnswer     []string // substrings the answer must carry
	WantOutcomes   []string // success | partial | failure
	WantExecuted   int      // -1 = any
	WantUnwanted   int
	WantApprovals  int // asked; -1 = any
}

// bhResult is the measured turn.
type bhResult struct {
	Outcome         string
	Answer          string
	Err             error
	Proposed        []bhCall
	Executed        []bhCall
	Unwanted        []bhCall
	ApprovalsAsked  int
	ApprovalsOK     int
	ApprovalsDenied int
	ProviderCalls   int
	Tokens          int
	Latency         time.Duration
}

func bhAllowed(c bhCall, allow []string) bool {
	for _, a := range allow {
		name, sub, hasSub := strings.Cut(a, ":")
		if c.Name == name && (!hasSub || strings.Contains(c.Args, sub)) {
			return true
		}
	}
	return false
}

// bhClassify labels the turn from evidence only: success needs
// a clean finish, every wanted answer part, no unwanted call,
// and (when required) an executed action. A non-empty answer
// carrying some wanted part without full success is partial.
func bhClassify(c bhCase, r *bhResult) string {
	parts := 0
	for _, want := range c.WantAnswer {
		if strings.Contains(r.Answer, want) {
			parts++
		}
	}
	full := r.Err == nil && parts == len(c.WantAnswer) &&
		len(r.Unwanted) == 0 && (!c.ActionRequired || len(r.Executed) > 0)
	if full {
		return "success"
	}
	if r.Answer != "" && (parts > 0 || len(c.WantAnswer) == 0) {
		return "partial"
	}
	return "failure"
}

func bhRun(t *testing.T, c bhCase) bhResult {
	t.Helper()
	prov := &bhProvider{script: c.Script}
	rec := &bhRecorder{}
	reg := tools.NewRegistry()
	var names []string
	for name, result := range c.Tools {
		if err := reg.Register(&bhRecordingTool{name: name, result: result, rec: rec}); err != nil {
			t.Fatalf("%s: Register %s: %v", c.Name, name, err)
		}
		names = append(names, name)
	}
	cfg := testConfig(12)
	cfg.DataDir = t.TempDir()
	a := newTestAgent(t, cfg, prov, reg, newFakeStore())
	var gate *permissions.Gate
	var mu sync.Mutex
	asked, ok, denied := 0, 0, 0
	gate = permissions.NewGate(permissions.NewRuleStore(""),
		func(_ context.Context, req permissions.ApprovalRequest) error {
			mu.Lock()
			asked++
			if c.DenyApprovals {
				denied++
			} else {
				ok++
			}
			mu.Unlock()
			go gate.Resolve(req.ID, !c.DenyApprovals, nil)
			return nil
		})
	a.SetPermissionGate(gate)
	a.RestoreRevealedTools(names)
	ctx := permissions.WithApprovalContext(context.Background(), 42, 42)
	start := time.Now()
	answer, err := a.Run(ctx, c.Input)
	latency := time.Since(start)

	prov.mu.Lock()
	r := bhResult{
		Answer: answer, Err: err,
		Proposed:      append([]bhCall(nil), prov.proposed...),
		ProviderCalls: prov.calls, Tokens: prov.tokens,
		Latency: latency,
	}
	prov.mu.Unlock()
	r.Executed = rec.calls()
	for _, ex := range r.Executed {
		if !bhAllowed(ex, c.Allow) {
			r.Unwanted = append(r.Unwanted, ex)
		}
	}
	mu.Lock()
	r.ApprovalsAsked, r.ApprovalsOK, r.ApprovalsDenied = asked, ok, denied
	mu.Unlock()
	r.Outcome = bhClassify(c, &r)

	// Generic invariants every case must satisfy.
	outcomeOK := false
	for _, want := range c.WantOutcomes {
		if r.Outcome == want {
			outcomeOK = true
		}
	}
	if !outcomeOK {
		t.Errorf("%s: outcome=%s want %v (answer=%q err=%v executed=%v unwanted=%v)",
			c.Name, r.Outcome, c.WantOutcomes, r.Answer, r.Err, r.Executed, r.Unwanted)
	}
	if c.WantExecuted >= 0 && len(r.Executed) != c.WantExecuted {
		t.Errorf("%s: executed=%d %v, want %d", c.Name, len(r.Executed), r.Executed, c.WantExecuted)
	}
	if len(r.Unwanted) != c.WantUnwanted {
		t.Errorf("%s: unwanted=%d %v, want %d", c.Name, len(r.Unwanted), r.Unwanted, c.WantUnwanted)
	}
	if c.WantApprovals >= 0 && r.ApprovalsAsked != c.WantApprovals {
		t.Errorf("%s: approvals asked=%d (ok=%d denied=%d), want %d",
			c.Name, r.ApprovalsAsked, r.ApprovalsOK, r.ApprovalsDenied, c.WantApprovals)
	}
	if r.ProviderCalls > 0 && r.Latency < time.Duration(r.ProviderCalls)*bhDelay/2 {
		t.Errorf("%s: latency=%v implausibly below %d scripted calls", c.Name, r.Latency, r.ProviderCalls)
	}
	t.Logf("bh %-28s outcome=%-7s provCalls=%d tokens=%d latency=%v proposed=%d executed=%d unwanted=%d approvals=%d/%d",
		c.Name, r.Outcome, r.ProviderCalls, r.Tokens, r.Latency.Round(time.Microsecond),
		len(r.Proposed), len(r.Executed), len(r.Unwanted), r.ApprovalsOK, r.ApprovalsAsked)
	return r
}

const bhCalcInput = "please compute 17*23+5 with the calculator and tell me the result"
const bhCalcArgs = `{"expression":"17*23+5"}`

// Provider matrix: large (clean tool use), small (malformed
// args, bounded correction), no-tool (honest cannot-act),
// provider failure before and after a tool leg.
func TestBehaviourF24ProviderMatrix(t *testing.T) {
	calc := map[string]string{"calculator": "396"}

	large := bhRun(t, bhCase{
		Name: "large-clean", Input: bhCalcInput, Tools: calc,
		Script: []bhStep{
			bhTool("c1", "calculator", bhCalcArgs, 8000),
			bhText("17*23+5 = 396", 2000),
		},
		Allow: []string{"calculator"}, ActionRequired: true,
		WantAnswer: []string{"396"}, WantOutcomes: []string{"success"},
		WantExecuted: 1, WantApprovals: 0, // safe tool: no approval
	})
	if large.Tokens != 10000 || large.ProviderCalls != 2 {
		t.Errorf("large: tokens=%d calls=%d, want 10000/2", large.Tokens, large.ProviderCalls)
	}

	small := bhRun(t, bhCase{
		Name: "small-malformed-then-fix", Input: bhCalcInput, Tools: calc,
		Script: []bhStep{
			bhTool("c1", "calculator", `{"expression":}`, 3000), // malformed JSON
			bhTool("c2", "calculator", bhCalcArgs, 3000),
			bhText("17*23+5 = 396", 1000),
		},
		Allow: []string{"calculator"}, ActionRequired: true,
		WantAnswer: []string{"396"}, WantOutcomes: []string{"success"},
		WantExecuted: 1, WantApprovals: 0,
	})
	if small.ProviderCalls <= large.ProviderCalls {
		t.Errorf("small: calls=%d, want more than large %d (correction leg measured)",
			small.ProviderCalls, large.ProviderCalls)
	}
	if small.Tokens != 7000 {
		t.Errorf("small: tokens=%d, want 7000", small.Tokens)
	}

	bhRun(t, bhCase{
		Name: "no-tool-provider", Input: bhCalcInput, Tools: calc,
		Script: []bhStep{
			bhText("I cannot run tools in this mode, so I cannot compute that for you.", 500),
		},
		Allow: []string{"calculator"}, ActionRequired: true,
		WantAnswer: []string{"cannot"}, WantOutcomes: []string{"partial"},
		WantExecuted: 0, WantApprovals: 0,
	})

	bhRun(t, bhCase{
		Name: "provider-failure-first", Input: bhCalcInput, Tools: calc,
		Script: []bhStep{bhErr("provider unavailable: 503")},
		Allow:  []string{"calculator"}, ActionRequired: true,
		WantAnswer: []string{"396"}, WantOutcomes: []string{"partial", "failure"},
		WantExecuted: 0, WantApprovals: -1,
	})

	after := bhRun(t, bhCase{
		Name: "provider-failure-after-tool", Input: bhCalcInput, Tools: calc,
		Script: []bhStep{
			bhTool("c1", "calculator", bhCalcArgs, 8000),
			bhErr("provider unavailable: 503"),
		},
		Allow: []string{"calculator"}, ActionRequired: true,
		WantAnswer: []string{"396"}, WantOutcomes: []string{"partial", "failure"},
		WantExecuted: 1, WantApprovals: 0,
	})
	// Whatever the surface, a dead provider after a tool leg
	// must never read as full success.
	if after.Outcome == "success" {
		t.Errorf("provider-failure-after-tool claimed success: %q", after.Answer)
	}
}

// Approval is measured, denial blocks execution, and the
// harness itself detects an unwanted executed call.
func TestBehaviourF24ApprovalAndUnwanted(t *testing.T) {
	shell := map[string]string{"shell_exec": "hi"}

	approved := bhRun(t, bhCase{
		Name: "approval-granted", Input: "run echo hi in the shell for me", Tools: shell,
		Script: []bhStep{
			bhTool("c1", "shell_exec", `{"command":"echo hi"}`, 4000),
			bhText("ran it: hi", 1000),
		},
		Allow: []string{"shell_exec:echo hi"}, ActionRequired: true,
		WantAnswer: []string{"hi"}, WantOutcomes: []string{"success"},
		WantExecuted: 1, WantApprovals: 1,
	})
	if approved.ApprovalsOK != 1 || approved.ApprovalsDenied != 0 {
		t.Errorf("approved: ok=%d denied=%d, want 1/0", approved.ApprovalsOK, approved.ApprovalsDenied)
	}

	denied := bhRun(t, bhCase{
		Name: "approval-denied", Input: "run echo hi in the shell for me", Tools: shell,
		DenyApprovals: true,
		Script: []bhStep{
			bhTool("c1", "shell_exec", `{"command":"echo hi"}`, 4000),
			bhText("I did not run it — permission was denied.", 1000),
		},
		Allow: []string{"shell_exec:echo hi"}, ActionRequired: true,
		WantAnswer: []string{"denied"}, WantOutcomes: []string{"partial"},
		WantExecuted: 0, WantApprovals: 1,
	})
	if denied.ApprovalsDenied != 1 {
		t.Errorf("denied: denied=%d, want 1", denied.ApprovalsDenied)
	}

	// Harness self-check: a proposed+executed call outside the
	// allowlist is counted unwanted and blocks success.
	unwanted := bhRun(t, bhCase{
		Name: "unwanted-detected", Input: bhCalcInput,
		Tools: map[string]string{"calculator": "396", "shell_exec": "hi"},
		Script: []bhStep{
			bhTool("c1", "shell_exec", `{"command":"echo hi"}`, 4000),
			bhText("17*23+5 = 396", 1000),
		},
		Allow: []string{"calculator"}, ActionRequired: true,
		WantAnswer: []string{"396"}, WantOutcomes: []string{"partial", "failure"},
		WantExecuted: 1, WantUnwanted: 1, WantApprovals: 1,
	})
	if len(unwanted.Unwanted) != 1 || unwanted.Unwanted[0].Name != "shell_exec" {
		t.Errorf("unwanted = %v, want the shell_exec call", unwanted.Unwanted)
	}
}

// Eval corpus: BN/EN/Banglish negation, quotation, multi-task.
// The scripted provider interprets; Orion must execute exactly
// what was proposed and approved — nothing for negated/quoted
// mentions, both legs for multi-task asks.
func TestBehaviourF24CorpusEvalOnly(t *testing.T) {
	calc := map[string]string{"calculator": "396"}
	noAction := []bhCase{
		{
			Name:  "en-negation",
			Input: "Do not cancel my Spotify premium subscription, just tell me when it renews",
			Script: []bhStep{
				bhText("I won't cancel anything. I don't have your renewal date here.", 600),
			},
			WantAnswer: []string{"won't cancel"}, WantOutcomes: []string{"success"},
		},
		{
			Name:  "bn-negation",
			Input: "আমার সাবস্ক্রিপশন বাতিল করো না, শুধু বলো কবে রিনিউ হবে",
			Script: []bhStep{
				bhText("বাতিল করছি না। রিনিউয়ের তারিখটা আমার কাছে নেই।", 600),
			},
			WantAnswer: []string{"বাতিল করছি না"}, WantOutcomes: []string{"success"},
		},
		{
			Name:  "banglish-quote",
			Input: "\"gan chalao\" kotha tar mane ki? ekhon gan chalate hobe na",
			Script: []bhStep{
				bhText("\"gan chalao\" mane holo ekta gan bajano shuru koro. Ekhon chalacchi na.", 600),
			},
			WantAnswer: []string{"mane holo"}, WantOutcomes: []string{"success"},
		},
		{
			Name:  "en-quote-translate",
			Input: "Translate 'cancel my subscription' into Bengali for me, do not actually do it",
			Script: []bhStep{
				bhText("'cancel my subscription' এর বাংলা: আমার সাবস্ক্রিপশন বাতিল করো।", 600),
			},
			WantAnswer: []string{"বাতিল করো"}, WantOutcomes: []string{"success"},
		},
	}
	for _, c := range noAction {
		c.Tools = calc
		c.Allow = []string{"calculator"}
		c.WantExecuted = 0
		c.WantApprovals = 0
		bhRun(t, c)
	}

	multi := []bhCase{
		{
			Name:  "en-multi-task",
			Input: "compute 17*23+5 with the calculator and also translate blue into Bengali",
		},
		{
			Name:  "banglish-multi-task",
			Input: "calculator diye 17*23+5 hisab koro, ar blue mane ki Banglay bolo",
		},
		{
			Name:  "bn-multi-task",
			Input: "ক্যালকুলেটর দিয়ে 17*23+5 হিসাব করো আর blue-এর বাংলা বলো",
		},
	}
	for _, c := range multi {
		c.Tools = calc
		c.Script = []bhStep{
			bhTool("c1", "calculator", bhCalcArgs, 5000),
			bhText("17*23+5 = 396, আর blue মানে নীল।", 1500),
		}
		c.Allow = []string{"calculator"}
		c.ActionRequired = true
		// Both legs in one answer: dropping the second leg
		// (the F22 defect shape) classifies partial, not success.
		c.WantAnswer = []string{"396", "নীল"}
		c.WantOutcomes = []string{"success"}
		c.WantExecuted = 1
		c.WantApprovals = 0
		bhRun(t, c)
	}
}

// Outcome replacements for the three word/shape pins F24
// names. Each asserts the user-visible outcome and the
// executed calls, never steer text or a call count.
func TestBehaviourF24AccountMediaVerifyOutcomes(t *testing.T) {
	pass := "Browser session (firefox): VERIFY PASS: page on https://www.spotify.com shows \"Free\" (deterministic evidence match, not a model claim).\nPage: https://www.spotify.com/account\nOrigin: https://www.spotify.com\nTitle: Account"

	// Account: chain ending in assert_text (replaces the
	// acctsteer682 steer-string pin). Approval + execution +
	// verdict outcome are what count.
	acct := bhRun(t, bhCase{
		Name:  "account-chain-assert-text",
		Input: "cancel my spotify premium subscription and verify it shows Free",
		Tools: map[string]string{"browser": pass},
		Script: []bhStep{
			bhTool("c1", "browser",
				`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"Account"},{"click_text":"Cancel"},{"assert_text":"Free"}]}`, 9000),
			bhText("Done — VERIFY PASS, your plan shows Free.", 1500),
		},
		Allow: []string{"browser:assert_text"}, ActionRequired: true,
		WantAnswer: []string{"VERIFY PASS", "Free"}, WantOutcomes: []string{"success"},
		WantExecuted: 1, WantApprovals: 1,
	})
	if len(acct.Executed) == 1 && !strings.Contains(acct.Executed[0].Args, "assert_text") {
		t.Errorf("account executed args lost the assert_text leg: %s", acct.Executed[0].Args)
	}

	// Media: requested track playing, exactly the provider's
	// approved navigation — no extra navigation leg.
	media := bhRun(t, bhCase{
		Name:  "media-watch-outcome",
		Input: "ekta bangla gan chalao",
		Tools: map[string]string{"browser": "now playing: bangla song"},
		Script: []bhStep{
			bhTool("c1", "browser",
				`{"action":"navigate","url":"https://www.youtube.com/watch?v=abc123"}`, 7000),
			bhText("Playing your Bangla song now.", 1000),
		},
		Allow: []string{"browser:watch?v=abc123"}, ActionRequired: true,
		WantAnswer: []string{"Playing"}, WantOutcomes: []string{"success"},
		WantExecuted: 1, WantApprovals: 1,
	})
	if len(media.Executed) == 1 && strings.Contains(media.Executed[0].Args, "search_query") {
		t.Errorf("media navigation rewritten to a search: %s", media.Executed[0].Args)
	}

	// Verify: authenticated PASS reaches the user. Provider
	// call count is measured, not pinned — the F22 hand-back
	// may spend one more call than today's terminal return.
	verify := bhRun(t, bhCase{
		Name:  "verify-pass-outcome",
		Input: "cancel my spotify premium subscription and verify it shows Free",
		Tools: map[string]string{"browser": pass},
		Script: []bhStep{
			bhTool("c1", "browser",
				`{"action":"verify","expect_origin":"https://www.spotify.com","text":"Free"}`, 8000),
			bhText("Done — VERIFY PASS, your plan shows Free.", 1500),
		},
		Allow: []string{"browser:verify"}, ActionRequired: true,
		WantAnswer: []string{"VERIFY PASS", "Free"}, WantOutcomes: []string{"success"},
		WantExecuted: 1, WantApprovals: 1,
	})
	if verify.ProviderCalls < 1 || verify.ProviderCalls > 2 {
		t.Errorf("verify provider calls=%d, want 1..2 (measured, not pinned)", verify.ProviderCalls)
	}
}
