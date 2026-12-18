package core

// r487 lane A chaingrant487: Atlas union485 retest FAIL
// 1b4a1e93 homepage title only 15054, repeat variance (exact
// prompt/trace UNVERIFIED). Code-verified class: chainIntent459
// (detfinal459/480/484) is wider than arming
// (chainForceIntent404) — tap/scroll/log-in/go-to-results-page/
// login-koro turns withhold the deterministic homepage final
// yet chainGrant416 required cf.armed, so after the dedup/
// recovery grant was spent reserve-final stripped tools and
// the provider delivered the homepage title, action undone.
// Fix: the bounded-once chain grant also fires on
// chainIntent459. No arming/synth/refusal widening.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// reserveScript487: plain navigate (executes, unarmed), repeat
// navigate (dedup stub), snapshot on the recovery grant, then
// chain if tools are offered at call 4, else the forced
// homepage-title final. A third plain navigate would trip the
// repeat-navigate loop guard instead of reaching the reserve.
func reserveScript487(toolsAtCall4 *int) *fakeProvider {
	return &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		mk := func(r *model.ChatResponse) (*model.ChatResponse, error) {
			r.Usage = model.Usage{PromptTokens: 8000, TotalTokens: 8000}
			return r, nil
		}
		switch call {
		case 1, 2:
			return mk(toolCallResponse("cg-r", "browser",
				`{"action":"navigate","url":"https://duckduckgo.com/"}`))
		case 3:
			return mk(toolCallResponse("cg-r3", "browser",
				`{"action":"snapshot"}`))
		case 4:
			*toolsAtCall4 = len(req.Tools)
			if len(req.Tools) == 0 {
				return mk(textResponse("homepage title only, action not done"))
			}
			return mk(toolCallResponse("cg-r4", "browser",
				`{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion agent","text":"Search"}`))
		default:
			return mk(textResponse("results title read"))
		}
	}}
}

func TestChainGrant487UnarmedIntentReserveGrant(t *testing.T) {
	input := "open duckduckgo.com in the browser, go to the results page, tell me the title"
	if chainForceIntent404(input) {
		t.Fatalf("precondition: %q armed, want unarmed chain-intent class", input)
	}
	if !chainIntent459(input) {
		t.Fatalf("precondition: chainIntent459(%q) = false, want true", input)
	}
	tool := &chainSynthStub409{}
	toolsAtCall4 := -1
	a, _, _ := budgetTestAgent(t, reserveScript487(&toolsAtCall4), tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), input)
	if err != nil || out != "results title read" {
		t.Fatalf("reserve task = %q, %v; want chain executed then title", out, err)
	}
	if toolsAtCall4 == 0 {
		t.Errorf("call 4 was tool-free (reserve-final ate the unarmed chain intent), want chain grant")
	}
	if !strings.Contains(tool.lastArgs(), `"value":"orion agent"`) {
		t.Errorf("executed args = %s, want the chain to have executed", tool.lastArgs())
	}
}

// Open-only innocent: no chain intent, no grant — reserve-final
// still governs exactly as before.
func TestChainGrant487OpenOnlyNoGrant(t *testing.T) {
	input := "open duckduckgo.com in the browser and tell me the page title"
	if chainIntent459(input) {
		t.Fatalf("precondition: chainIntent459(%q) = true, want innocent", input)
	}
	tool := &chainSynthStub409{}
	toolsAtCall4 := -1
	a, _, _ := budgetTestAgent(t, reserveScript487(&toolsAtCall4), tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), input)
	if err != nil || out != "homepage title only, action not done" {
		t.Fatalf("open-only task = %q, %v; want reserve-final unchanged", out, err)
	}
	if toolsAtCall4 != 0 {
		t.Errorf("tools at call 4 = %d, want 0 (no grant on open-only turn)", toolsAtCall4)
	}
}
