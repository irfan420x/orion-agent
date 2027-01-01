package core

// Round 289 lane A checkpoints, unioned r317 lane B onto main
// 1ad169da with Vega b4fb0e47 FIX-NEEDED: tiers/notice/log follow
// effectiveTurnCeiling(flowActive), not the base ceiling, and the
// r314 simple-browser 25k steering is not double-fired. Root cause:
// muse-notes/browser-budget317b-rootcause.md. Seam: pure tier
// classifier/notice + Agent.Run with a scripted provider (same
// seam as r222/r249/r289/r314).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestBudgetCheckpointTier289(t *testing.T) {
	cases := []struct{ used, ceiling, want int }{
		{0, 65536, 0},
		{32767, 65536, 0},
		{32768, 65536, 50},
		{49151, 65536, 50},
		{49152, 65536, 75},
		{65536, 65536, 75},
		{90000, 65536, 75},
		// Effective (grace) ceiling: 50% of base is only 25%.
		{32768, 131072, 0},
		{65535, 131072, 0},
		{65536, 131072, 50},
		{98304, 131072, 75},
		{50000, 0, 0},  // disabled ceiling: inert
		{50000, -1, 0}, // disabled ceiling: inert
		{-5, 65536, 0},
	}
	for _, c := range cases {
		if got := budgetCheckpointTier(c.used, c.ceiling); got != c.want {
			t.Errorf("budgetCheckpointTier(%d,%d) = %d, want %d", c.used, c.ceiling, got, c.want)
		}
	}
}

func TestBudgetCheckpointNotice289(t *testing.T) {
	n := budgetCheckpointNotice(50000, 65536, 10000)
	// Marker prefix: stripped from transcripts like soft notices.
	if !isSoftBudgetNotice(model.Message{Role: "user", Content: n}) {
		t.Errorf("notice not recognised as strippable cost note: %q", n)
	}
	for _, want := range []string{"50000", "65536", "76%", "10000", "~1 more step"} {
		if !strings.Contains(n, want) {
			t.Errorf("notice missing %q: %q", want, n)
		}
	}
	// Planning guidance, not a stop order: tools remain available.
	for _, want := range []string{"batch", "cheapest", "login", "blocker"} {
		if !strings.Contains(strings.ToLower(n), want) {
			t.Errorf("notice missing guidance %q: %q", want, n)
		}
	}
	if strings.Contains(n, "no further tool calls") {
		t.Errorf("checkpoint must not claim tools are gone: %q", n)
	}
}

// Loop (non-flow): 10k/step tool turn. Cumulative 40k (61% of
// 65,536) before call 5 -> 50% checkpoint rides call 5 once, tools
// still offered; 50k (76%) before call 6 -> 75% checkpoint; 60k
// used + 10k next prompt hard-stops before call 7 (r384), no
// third checkpoint copy and no crossing call.
// Per-step log lines carry prompt/cumulative/ceiling accounting.
func TestBudgetCheckpointLoop289(t *testing.T) {
	tool := &ceilingTool{}
	var noticesAt []int
	var noticeTexts []string
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		seen := 0
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "Budget checkpoint") {
				seen++
				if call == 5 || call == 6 {
					noticeTexts = append(noticeTexts, m.Content)
				}
			}
		}
		noticesAt = append(noticesAt, seen)
		if len(req.Tools) == 0 {
			r := textResponse("answer from evidence")
			r.Usage = model.Usage{PromptTokens: 10000, TotalTokens: 10000}
			return r, nil
		}
		return usageToolResponse(fmt.Sprintf("c%d", call), 10000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = 65536 // explicit: hard stop (default now extends on progress)
	var logBuf bytes.Buffer
	a.SetLogger(log.New(&logBuf, "", 0))
	_, err := a.Run(context.Background(), "browser task many steps")
	var cerr *TurnCeilingError
	if !errors.As(err, &cerr) || cerr.Ceiling != 65536 || cerr.Used != 60000 {
		t.Fatalf("turn err = %v, want TurnCeilingError 65536/60000", err)
	}
	// Calls 1-4: no checkpoint (cum <=30k <50% before call 4).
	// Call 5: one (50%). Call 6: two in history (50+75, each once).
	// No call 7: hard stop before the ceiling.
	want := []int{0, 0, 0, 0, 1, 2}
	if fmt.Sprint(noticesAt) != fmt.Sprint(want) {
		t.Errorf("checkpoint notices per call = %v, want %v", noticesAt, want)
	}
	joined := strings.Join(noticeTexts, "\n")
	if !strings.Contains(joined, "40000") || !strings.Contains(joined, "50000") {
		t.Errorf("checkpoint notices missing cumulative accounting: %q", joined)
	}
	logs := logBuf.String()
	for _, wantLog := range []string{
		"step 1: usage prompt=10000",
		"cumulative=10000",
		"step 6: usage prompt=10000",
		"cumulative=60000",
		"ceiling=65536",
		"budget checkpoint 50%",
		"budget checkpoint 75%",
	} {
		if !strings.Contains(logs, wantLog) {
			t.Errorf("per-step log missing %q; logs:\n%s", wantLog, logs)
		}
	}
}

// Vega b4fb0e47 union test: a complex browser (click) flow at
// 15k/step runs under the 131,072 grace ceiling. No checkpoint at
// 45k/60k (past 50% of the 65,536 base, under 50% of effective);
// the 50% checkpoint rides the call after 75k cumulative and names
// 131072. Per-step log names the grace ceiling from step 1
// (pending interactive call), never the base.
func TestBudgetCheckpointFollowsEffectiveCeiling317(t *testing.T) {
	tool := &browserStubTool289{}
	var noticesAt []int
	noticeText := ""
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		seen := 0
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "Budget checkpoint") {
				seen++
				noticeText = m.Content
			}
		}
		noticesAt = append(noticesAt, seen)
		if call <= 6 {
			r := toolCallResponse(fmt.Sprintf("click-%d", call), "browser",
				fmt.Sprintf(`{"action":"click","selector":"#submit-%d","expect_origin":"https://example.com"}`, call))
			r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
			return r, nil
		}
		r := textResponse("logged in and verified")
		r.Usage = model.Usage{PromptTokens: 15000, TotalTokens: 15000}
		return r, nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	var logBuf bytes.Buffer
	a.SetLogger(log.New(&logBuf, "", 0))
	out, err := a.Run(context.Background(), "log in to the site")
	if err != nil || out != "logged in and verified" {
		t.Fatalf("login flow = %q, %v; want completed login, nil", out, err)
	}
	// Used before calls 1-7: 0,15k,30k,45k,60k,75k,90k. 50% of
	// effective = 65,536, crossed only before call 6.
	want := []int{0, 0, 0, 0, 0, 1, 1}
	if fmt.Sprint(noticesAt) != fmt.Sprint(want) {
		t.Errorf("checkpoint notices per call = %v, want %v (no checkpoint at 50%% of base)", noticesAt, want)
	}
	if !strings.Contains(noticeText, "75000") || !strings.Contains(noticeText, "131072") {
		t.Errorf("checkpoint notice = %q, want 75000 of effective 131072", noticeText)
	}
	logs := logBuf.String()
	for _, wantLog := range []string{
		"step 1: usage prompt=15000",
		"ceiling=131072",
		"budget checkpoint 50%: 75000 used of 131072 ceiling",
	} {
		if !strings.Contains(logs, wantLog) {
			t.Errorf("per-step log missing %q; logs:\n%s", wantLog, logs)
		}
	}
	if strings.Contains(logs, "ceiling=65536") {
		t.Errorf("flow log named base ceiling 65536; logs:\n%s", logs)
	}
}

// Dedup vs r314: a simple read-only browser flow gets the 25k
// steering only — never the general ceiling checkpoint on top.
func TestBudgetCheckpointSimpleFlowDedup317(t *testing.T) {
	tool := &browserStubTool289{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "Budget checkpoint") {
				t.Errorf("call %d: general checkpoint double-fired in simple flow", call)
			}
		}
		if len(req.Tools) == 0 {
			r := textResponse("page title read")
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		return simpleBrowserStep314(fmt.Sprintf("nav-%d", call), "navigate", call, 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open the page and tell me the title")
	if err != nil || out != "page title read" {
		t.Fatalf("simple browser task = %q, %v; want forced final delivered", out, err)
	}
}

// Innocent: disabled ceiling -> no checkpoint, turn unchanged.
func TestBudgetCheckpointInnocent289(t *testing.T) {
	tool := &ceilingTool{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "Budget checkpoint") {
				t.Errorf("call %d: checkpoint with ceiling disabled", call)
			}
		}
		if call <= 6 {
			return usageToolResponse(fmt.Sprintf("c%d", call), 10000), nil
		}
		return textResponse("finished"), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.cfg.PerTurnTokenCeiling = -1
	if out, err := a.Run(context.Background(), "long task ceiling off"); err != nil || out != "finished" {
		t.Fatalf("disabled-ceiling turn = %q, %v; want finished, nil", out, err)
	}
}
