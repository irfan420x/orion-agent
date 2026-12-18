package core

// r442 lane A costtrim442: Vega 99273ec5 costtrim420 FIX-NEEDED —
// simple-flow escape trap. A read-only browser batch latches
// simpleBrowserFlow; exact tool_search reveals a core tool, but
// the next step's narrowing dropped it from the core prefix while
// toolDefinitionsWithStable had already deduped it out of the
// revealed tail, so the revealed tool was offered nowhere despite
// the tool_search ack saying "call directly by name". The step
// after the reveal must offer the revealed core tool exactly
// once, with unrevealed core tools still trimmed.

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

func TestSimpleFlowRevealedCoreToolOffered442(t *testing.T) {
	var step2Tools, step3Tools []string
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		var r *model.ChatResponse
		switch call {
		case 1:
			r = toolCallResponse("c1", "browser", `{"action":"navigate","url":"https://example.com/"}`)
		case 2:
			for _, d := range req.Tools {
				step2Tools = append(step2Tools, d.Name)
			}
			r = toolCallResponse("c2", "tool_search", `{"query":"web_search"}`)
		default:
			for _, d := range req.Tools {
				step3Tools = append(step3Tools, d.Name)
			}
			r = textResponse("done")
		}
		r.Usage = model.Usage{PromptTokens: 4000, TotalTokens: 4000}
		return r, nil
	}}
	cfg := testConfig(40)
	cfg.DataDir = t.TempDir()
	reg := tools.NewRegistry()
	for _, name := range []string{"shell_exec", "web_search", "file_read"} {
		if err := reg.Register(stubNamedTool420{name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.Register(&browserStubTool289{}); err != nil {
		t.Fatal(err)
	}
	searchTool, err := tools.NewToolSearchTool(reg)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(searchTool); err != nil {
		t.Fatal(err)
	}
	a := newTestAgent(t, cfg, prov, reg, newFakeStore())
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), "open https://example.com/ and tell me what you see")
	if err != nil || out != "done" {
		t.Fatalf("run = %q, %v", out, err)
	}
	// Narrowing itself stays: step 2 is browser + tool_search only.
	if len(step2Tools) != 2 {
		t.Fatalf("step2 defs = %v, want browser+tool_search only", step2Tools)
	}
	counts := map[string]int{}
	for _, n := range step3Tools {
		counts[n]++
	}
	if counts["web_search"] != 1 {
		t.Errorf("step3 defs = %v, want revealed web_search exactly once", step3Tools)
	}
	if counts["browser"] != 1 || counts["tool_search"] != 1 {
		t.Errorf("step3 defs = %v, want browser+tool_search kept", step3Tools)
	}
	for _, n := range []string{"shell_exec", "file_read"} {
		if counts[n] != 0 {
			t.Errorf("step3 defs = %v, unrevealed core %q must stay trimmed", step3Tools, n)
		}
	}
}
