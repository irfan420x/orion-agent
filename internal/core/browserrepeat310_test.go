package core

// r310 lane B: same browser/input action + same non-progress verdict
// repetition stop. Seam: Agent.Run with scripted provider + stub
// browser tool returning verdict text (verified=no etc.), mirroring
// browserloop290_test.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

type verdictStubTool struct {
	name  string
	calls atomic.Int32
	text  func(n int32) string
}

func (s *verdictStubTool) Name() string                 { return s.name }
func (s *verdictStubTool) Description() string          { return "verdict stub" }
func (s *verdictStubTool) RiskClass() permissions.Class { return permissions.ClassDestructive }
func (s *verdictStubTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: s.name, Description: "verdict stub", Parameters: map[string]any{"type": "object"}}
}
func (s *verdictStubTool) Execute(_ context.Context, _ json.RawMessage) (string, error) {
	return s.text(s.calls.Add(1)), nil
}

const typeArgs310 = `{"action":"type","selector":"#q","value":"hello","expect_origin":"https://example.com"}`

func browserCall310(id, args string) model.ToolCall {
	return model.ToolCall{ID: id, Name: "browser", Arguments: args}
}

// Two identical actions returning the same verified=no verdict execute
// (one transient retry allowed); the third identical call is refused
// with a steering stub and does not execute. Observing (screenshot)
// resets, so the same action may execute again after new evidence.
func TestRepeatVerdictSameActionSameVerdictRefusedThenObservationResets(t *testing.T) {
	browser := &verdictStubTool{name: "browser", text: func(int32) string {
		return "Browser session (firefox): typed into <input> #q. verified=no (field holds 0 chars, expected 5); snapshot to see the field, do not submit blindly."
	}}
	shot := &obsStubTool{name: "screenshot"}
	a, mem := obsAgent(t, stepProvider(
		browserCall310("1", typeArgs310),
		browserCall310("2", typeArgs310),
		browserCall310("3", typeArgs310), // refused: stub, no execution
		obsCall("4", "screenshot"),
		browserCall310("5", typeArgs310), // executes again after observation
	), browser, shot)
	out, err := a.Run(context.Background(), "fill the form")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil (first refusal is a stub)", out, err)
	}
	if got := browser.calls.Load(); got != 3 {
		t.Fatalf("browser executed %d times, want 3 (2 + 1 after screenshot; refused repeat must not execute)", got)
	}
	_, texts := toolMessageBytes(mem)
	if len(texts) != 5 {
		t.Fatalf("tool results = %d, want 5 (linkage complete)", len(texts))
	}
	if !strings.Contains(texts[2], "same-verdict") || !strings.Contains(texts[2], "was not executed") {
		t.Fatalf("refused result = %q, want same-verdict steering stub", texts[2])
	}
}

// Stubborn repeat after the stub trips the typed loop error.
func TestRepeatVerdictStubbornRepeatTrips(t *testing.T) {
	browser := &verdictStubTool{name: "browser", text: func(int32) string {
		return "Browser session (firefox): scroll down did not move the page (scrollY 900 -> 900 of 900). verified=no; do not repeat the same scroll."
	}}
	args := `{"action":"scroll","direction":"down","expect_origin":"https://example.com"}`
	a, _ := obsAgent(t, stepProvider(
		browserCall310("1", args), browserCall310("2", args),
		browserCall310("3", args), // stub
		browserCall310("4", args), // trips
		browserCall310("5", args), // never reached
	), browser)
	_, err := a.Run(context.Background(), "scroll to the bottom")
	var loopErr *FailLoopError
	if err == nil || !strings.Contains(err.Error(), "same-verdict") {
		t.Fatalf("Run err = %v, want same-verdict FailLoopError", err)
	}
	if !errors.As(err, &loopErr) || !loopErr.RepeatVerdict {
		t.Fatalf("err = %#v, want FailLoopError{RepeatVerdict:true}", err)
	}
	if got := browser.calls.Load(); got != 2 {
		t.Fatalf("browser executed %d times, want 2 (refusals never execute)", got)
	}
}

// Progress verdicts and changed verdict evidence are not repetition:
// verified=yes repeats (pagination-style), a changed held-length, and
// different arguments all execute.
func TestRepeatVerdictProgressAndChangedVerdictNotRefused(t *testing.T) {
	yes := &verdictStubTool{name: "browser", text: func(int32) string {
		return "Browser session (firefox): typed into <input> #q. verified=yes (field holds the typed 5 chars)."
	}}
	a, _ := obsAgent(t, stepProvider(
		browserCall310("1", typeArgs310), browserCall310("2", typeArgs310), browserCall310("3", typeArgs310),
	), yes)
	// union1347: multi-word input — "fill" alone is greet1341
	// direct-lane shape and directsec1342 denies the restricted
	// browser batch; this test means the normal tool lane.
	if _, err := a.Run(context.Background(), "fill the form"); err != nil {
		t.Fatalf("verified=yes Run: %v", err)
	}
	if got := yes.calls.Load(); got != 3 {
		t.Fatalf("verified=yes executed %d, want 3", got)
	}

	changed := &verdictStubTool{name: "browser", text: func(n int32) string {
		return fmt.Sprintf("typed. verified=no (field holds %d chars, expected 5)", n)
	}}
	a2, _ := obsAgent(t, stepProvider(
		browserCall310("1", typeArgs310), browserCall310("2", typeArgs310), browserCall310("3", typeArgs310),
	), changed)
	if _, err := a2.Run(context.Background(), "fill the form"); err != nil {
		t.Fatalf("changed-verdict Run: %v", err)
	}
	if got := changed.calls.Load(); got != 3 {
		t.Fatalf("changed verdict executed %d, want 3 (evidence changed each time)", got)
	}

	other := &verdictStubTool{name: "input", text: func(int32) string {
		return "input click: terminal state: unknown; verified=no; do not repeat blindly — snapshot first"
	}}
	a3, _ := obsAgent(t, stepProvider(
		model.ToolCall{ID: "1", Name: "input", Arguments: `{"op":"click","x":1,"y":2}`},
		model.ToolCall{ID: "2", Name: "input", Arguments: `{"op":"click","x":3,"y":4}`},
		model.ToolCall{ID: "3", Name: "input", Arguments: `{"op":"click","x":5,"y":6}`},
	), other)
	if _, err := a3.Run(context.Background(), "click around"); err != nil {
		t.Fatalf("different-args Run: %v", err)
	}
	if got := other.calls.Load(); got != 3 {
		t.Fatalf("different args executed %d, want 3", got)
	}
}
