package core

// r439 lane A passcap: Atlas 2bdd2e3e originrepair436 live
// PASS title/type/click but 72,671 tok > 25k gate. chainDone
// released the armed 25k budget at the first successful leg;
// post-chain steps burned under the 131,072 grace ceiling.

import (
	"context"
	"fmt"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// Chain succeeds on call 1; the model then keeps navigating
// (about:blank glitch recovery shape). The armed 25k budget
// must keep binding after chainDone: reserve-final wraps up
// instead of a grace-ceiling burn.
func TestPasscap439ChainDoneKeeps25k(t *testing.T) {
	tool := &armedStub434{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if len(req.Tools) == 0 {
			return final432("results title: orion agent at DuckDuckGo", 8000), nil
		}
		if call == 1 {
			return step432("c1", `{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion agent","text":"Search"}`, 8000), nil
		}
		return step432(fmt.Sprintf("c%d", call),
			fmt.Sprintf(`{"action":"navigate","url":"https://duckduckgo.com/?q=%d"}`, call), 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	if err != nil || out != "results title: orion agent at DuckDuckGo" {
		t.Fatalf("passcap task = %q, %v; want reserve-final wrap-up", out, err)
	}
	if prov.calls() > 4 {
		t.Errorf("provider calls = %d, want <=4 (chain + bounded post-chain + final; never grace burn)", prov.calls())
	}
}
