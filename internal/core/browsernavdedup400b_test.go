package core

// r400 lane B navdedup400b: Atlas 4c621087 live-fail — reserve396
// deployed (main 3ec05db7), model navigated twice plain instead of
// ONE chain navigate+type+click, reserve forced final, provider
// 400, type/click/title NOT done, 14125 tokens. Root cause: the
// tool description already steers the chain but nothing enforces
// it — browser is not dedupable (side effects) and the r310 repeat
// guard arms only on non-progress verdicts, so an identical plain
// navigate re-executes, spends the r396 continuation as a second
// simple step, and reserve-final strips tools before type/click
// can latch the flow complex. Seam: Agent.Run with the r314
// scripted provider + browser stub, plus guard unit boundaries.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Live shape at the r396 numbers: navigate (8627 prompt, 8755
// used), continuation step wasted on the identical plain navigate
// (stubbed, not executed, no simple-step charge), exactly one
// recovery continuation grants the type step, which latches
// complex, then the final answers with the title.
func TestNavDedup400bRepeatNavigateStubbedRecoveryGrantsType(t *testing.T) {
	tool := &browserStubTool289{}
	navArgs := `{"action":"navigate","url":"https://duckduckgo.com/"}`
	stubSeen := ""
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "already navigated") {
				stubSeen = m.Content
			}
		}
		switch call {
		case 1:
			r := toolCallResponse("nav-1", "browser", navArgs)
			r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8755}
			return r, nil
		case 2:
			if len(req.Tools) == 0 {
				r := textResponse("forced final before repeat")
				r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8627}
				return r, nil
			}
			// The live failure: identical plain navigate again.
			r := toolCallResponse("nav-2", "browser", navArgs)
			r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8627}
			return r, nil
		case 3:
			if len(req.Tools) == 0 {
				r := textResponse("forced final, type never ran")
				r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8627}
				return r, nil
			}
			return simpleBrowserStep314("nav-3", "type", 3, 8627), nil
		default:
			r := textResponse("results title read")
			r.Usage = model.Usage{PromptTokens: 8627, TotalTokens: 8627}
			return r, nil
		}
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "search duckduckgo and tell me the results title")
	if err != nil || out != "results title read" {
		t.Fatalf("nav-twice recovery = %q, %v; want stub then type then title", out, err)
	}
	if prov.calls() != 4 || tool.calls.Load() != 2 {
		t.Errorf("calls/executions = %d/%d, want 4/2 (navigate, stub, type, final; repeat not executed)",
			prov.calls(), tool.calls.Load())
	}
	if !strings.Contains(stubSeen, "ONE") || !strings.Contains(stubSeen, "chain") {
		t.Errorf("dedup stub = %q, want it to demand chaining in ONE call", stubSeen)
	}
}

// Guard boundaries: only an identical PLAIN navigate is stubbed.
// A chain navigate (selector+value+text), a different URL, and a
// repeat after an intervening observation success all execute; a
// further identical repeat after the stub trips the loop guard.
func TestNavDedup400bGuardBoundaries(t *testing.T) {
	plain := `{"action":"navigate","url":"https://duckduckgo.com/"}`
	chain := `{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion","text":"Search"}`
	other := `{"action":"navigate","url":"https://example.com/"}`
	snap := `{"action":"snapshot"}`

	s := &toolTurnState{}
	s.recordOutcome("browser", plain, false, false, "navigated verified=yes")
	if stub, loopErr := s.checkNavDedup400b("browser", chain); stub || loopErr != nil {
		t.Errorf("chain navigate stubbed/tripped = %v/%v, want executed", stub, loopErr)
	}
	if stub, loopErr := s.checkNavDedup400b("browser", other); stub || loopErr != nil {
		t.Errorf("different-url navigate stubbed/tripped = %v/%v, want executed", stub, loopErr)
	}
	if stub, loopErr := s.checkNavDedup400b("browser", plain); !stub || loopErr != nil {
		t.Fatalf("identical plain navigate stub/trip = %v/%v, want stub once", stub, loopErr)
	}
	if stub, loopErr := s.checkNavDedup400b("browser", plain); stub || loopErr == nil {
		t.Errorf("repeat after stub stub/trip = %v/%v, want loop trip", stub, loopErr)
	}

	s2 := &toolTurnState{}
	s2.recordOutcome("browser", plain, false, false, "navigated verified=yes")
	s2.recordOutcome("browser", snap, false, false, "snapshot text")
	if stub, loopErr := s2.checkNavDedup400b("browser", plain); stub || loopErr != nil {
		t.Errorf("repeat after snapshot stubbed/tripped = %v/%v, want executed (observation intervened)", stub, loopErr)
	}
}
