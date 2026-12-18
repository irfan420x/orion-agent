package core

// r436 lane C: Atlas 4948eea live FAIL 36,509 tok,
// "expect_origin snapshot invalid x2", type/click/title NOT
// done (armedbudget434 main 55ae816d). Exact step shape
// UNVERIFIED; whole expect_origin-stray/malformed class.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/model"
)

func run436(t *testing.T, steps ...string) (*clickRepairStub432, *fakeProvider, string, error) {
	t.Helper()
	tool := &clickRepairStub432{}
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= len(steps) {
			return step432("s", steps[call-1], 8000), nil
		}
		return final432("results title read", 8000), nil
	}}
	a, _, _ := budgetTestAgent(t, prov, tool)
	a.RestoreRevealedTools([]string{"browser"})
	out, err := a.Run(context.Background(), armedInput432)
	return tool, prov, out, err
}

func wantChain436(t *testing.T, exec []string) {
	t.Helper()
	if len(exec) != 1 {
		t.Fatalf("executions = %d, want 1 lean chain (%v)", len(exec), exec)
	}
	p, err := browserargs.Parse([]byte(exec[0]))
	if err != nil || p.Action != "navigate" || p.Value != "orion agent" || p.Text != "Search" ||
		strings.Contains(exec[0], "expect_origin") {
		t.Errorf("exec = %s parsed=%+v err=%v, want navigate+value+text chain, no expect_origin", exec[0], p, err)
	}
}

// Snapshot scoped by expect_origin is Parse-invalid and had no
// repair case: x2 tripped the fail loop, legs never ran. It
// must become the one-call chain bound to that origin.
func TestOriginRepair436SnapshotExpectOriginChain(t *testing.T) {
	tool, prov, out, err := run436(t,
		`{"action":"snapshot","expect_origin":"https://duckduckgo.com"}`)
	if err != nil || out != "results title read" || prov.calls() != 2 {
		t.Fatalf("snapshot-origin task = %q, %v calls=%d, want chain+final in 2 calls (<25k at 8k/step)", out, err, prov.calls())
	}
	wantChain436(t, tool.executed())
}

// Navigate+expect_origin: synth kept the stray field, emitted
// a Parse-invalid chain and consumed its once (cs.done).
func TestOriginRepair436NavigateExpectOriginChain(t *testing.T) {
	tool, _, _, err := run436(t,
		`{"action":"navigate","url":"https://duckduckgo.com/","expect_origin":"https://duckduckgo.com"}`)
	if err != nil {
		t.Fatalf("navigate-origin task: %v", err)
	}
	wantChain436(t, tool.executed())
}

// Plain extract+expect_origin (no model legs) likewise.
func TestOriginRepair436ExtractExpectOriginChain(t *testing.T) {
	tool, _, _, err := run436(t,
		`{"action":"extract","url":"https://duckduckgo.com/","expect_origin":"https://duckduckgo.com/"}`)
	if err != nil {
		t.Fatalf("extract-origin task: %v", err)
	}
	wantChain436(t, tool.executed())
}

// Malformed non-empty expect_origin on legs canonicalizes:
// path/query form and bare host both bind to the same origin
// the card shows; the tool re-checks the tab.
func TestOriginRepair436MalformedLegOrigin(t *testing.T) {
	tool, _, _, err := run436(t,
		`{"action":"type","value":"orion agent","expect_origin":"https://duckduckgo.com/?q=x"}`,
		`{"action":"click","text":"Search","expect_origin":"duckduckgo.com"}`)
	if err != nil {
		t.Fatalf("malformed-origin legs: %v", err)
	}
	exec := tool.executed()
	if len(exec) != 2 {
		t.Fatalf("executions = %d, want 2 (%v)", len(exec), exec)
	}
	for _, e := range exec {
		if !strings.Contains(e, `"expect_origin":"https://duckduckgo.com"`) {
			t.Errorf("exec = %s, want canonical expect_origin", e)
		}
	}
}

// Cross-origin expect_origin on navigate refuses repair AND
// must not consume synth's once: the next plain navigate
// still becomes the chain.
func TestOriginRepair436CrossOriginRefusedSynthKept(t *testing.T) {
	tool, _, _, err := run436(t,
		`{"action":"navigate","url":"https://duckduckgo.com/","expect_origin":"https://evil.example"}`,
		`{"action":"navigate","url":"https://duckduckgo.com/"}`)
	if err != nil {
		t.Fatalf("cross-origin then plain navigate: %v", err)
	}
	exec := tool.executed()
	// Cross-origin call never executes (refused pre-exec);
	// only the plain navigate's synth chain runs.
	if len(exec) != 1 || strings.Contains(exec[0], "evil") {
		t.Fatalf("executions = %v, want only ddg chain, cross-origin refused", exec)
	}
	p, perr := browserargs.Parse([]byte(exec[0]))
	if perr != nil || p.Value != "orion agent" || p.Text != "Search" {
		t.Errorf("chain exec = %s parsed=%+v err=%v, want synth chain (once not consumed)", exec[1], p, perr)
	}
}

// Unit seams: copied Origin line, scroll origin, snapshot
// strip after chain done (never re-type/re-click).
func TestOriginRepair436UnitShapes(t *testing.T) {
	s := &toolTurnState{}
	s.cf.armed = true
	s.cs = chainSynth409{value: "orion agent", label: "Search"}
	got := s.repairStandalone432("browser",
		`{"action":"click","text":"Search","expect_origin":"Origin: https://duckduckgo.com (pass exactly this as expect_origin)"}`)
	if !strings.Contains(got, `"expect_origin":"https://duckduckgo.com"`) {
		t.Errorf("copied Origin line repair = %s, want canonical origin", got)
	}
	s2 := &toolTurnState{}
	s2.cf.armed = true
	s2.cs = chainSynth409{value: "orion agent", label: "Search"}
	got = s2.repairStandalone432("browser",
		`{"action":"scroll","direction":"down","expect_origin":"https://duckduckgo.com/html/"}`)
	if !strings.Contains(got, `"expect_origin":"https://duckduckgo.com"`) || !strings.Contains(got, `"direction":"down"`) {
		t.Errorf("scroll repair = %s, want canonical origin, direction kept", got)
	}
	s3 := &toolTurnState{}
	s3.cf.armed = true
	s3.cf.chainDone = true
	s3.cs = chainSynth409{value: "orion agent", label: "Search", done: true}
	got = s3.repairStandalone432("browser",
		`{"action":"snapshot","expect_origin":"https://duckduckgo.com","max_chars":2000}`)
	p, err := browserargs.Parse([]byte(got))
	if err != nil || p.Action != "snapshot" || p.Value != "" || p.Text != "" {
		t.Errorf("post-chain snapshot repair = %s parsed=%+v err=%v, want plain snapshot, no re-chain", got, p, err)
	}
	// Plain valid snapshot: byte-identical (no repair).
	s4 := &toolTurnState{}
	s4.cf.armed = true
	s4.cs = chainSynth409{value: "orion agent", label: "Search"}
	if got := s4.repairStandalone432("browser", `{"action":"snapshot"}`); got != "" {
		t.Errorf("valid snapshot repair = %s, want untouched", got)
	}
}
