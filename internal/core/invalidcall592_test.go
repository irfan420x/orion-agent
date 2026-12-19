package core

// r592 invalidcall592: varying malformed-argument payloads evade
// the identical-call guard (key includes arguments) and the
// same-error stop (signature includes the echoed payload), so a
// malformed-args loop burned a full prompt per step. Seam:
// toolTurnState.recordOutcome, the typed-outcome fold every
// finished call passes through (parallel_tools.go). Expected
// threshold is the literal 3 from the claim (mirrors
// maxSameErrorRepeats), not recomputed from the implementation.

import (
	"strings"
	"testing"
)

func newInvalidCallState592() *toolTurnState {
	return &toolTurnState{
		failures:  map[string]int{},
		lastFail:  map[string]string{},
		successes: map[string]bool{},
		errCounts: map[string]int{},
	}
}

func invalidOutcome592(s *toolTurnState, tool, args string) {
	// Result text mirrors prepareToolCall's echo of the raw
	// arguments, so each varying payload is a distinct
	// same-error signature exactly as in production.
	s.recordOutcome(tool, args, true, true,
		"Error: invalid arguments for tool \""+tool+"\": "+args+" is not a JSON object")
}

func TestInvalidCall592VaryingGarbageTripsAtThree(t *testing.T) {
	s := newInvalidCallState592()
	invalidOutcome592(s, "file_read", "{path: one}")
	invalidOutcome592(s, "grep", "[\"two\"]")
	if s.tripped != nil {
		t.Fatalf("tripped after 2 invalid calls: %v", s.tripped)
	}
	invalidOutcome592(s, "shell_exec", "not json three")
	if s.tripped == nil {
		t.Fatal("3 varying invalid-argument calls did not trip the breaker")
	}
	if !s.tripped.InvalidCall592 {
		t.Fatalf("trip not marked InvalidCall592: %+v", s.tripped)
	}
	if s.tripped.Attempts != 3 {
		t.Fatalf("Attempts = %d, want 3", s.tripped.Attempts)
	}
	if !strings.Contains(s.tripped.Error(), "invalid") {
		t.Fatalf("error text does not name the invalid-call loop: %q", s.tripped.Error())
	}
}

func TestInvalidCall592SuccessResets(t *testing.T) {
	s := newInvalidCallState592()
	invalidOutcome592(s, "file_read", "{bad one}")
	invalidOutcome592(s, "file_read", "{bad two}")
	s.recordOutcome("file_read", `{"path":"x"}`, false, false, "contents")
	invalidOutcome592(s, "grep", "{bad three}")
	invalidOutcome592(s, "grep", "{bad four}")
	if s.tripped != nil {
		t.Fatalf("success did not reset invalid count: %v", s.tripped)
	}
	invalidOutcome592(s, "grep", "{bad five}")
	if s.tripped == nil || !s.tripped.InvalidCall592 {
		t.Fatalf("third consecutive invalid call after reset did not trip: %+v", s.tripped)
	}
}

func TestInvalidCall592ValidArgsFailuresDoNotCount(t *testing.T) {
	s := newInvalidCallState592()
	// Valid JSON object arguments that fail for other reasons
	// stay with the identical-call/same-error guards; varying
	// error text keeps those from tripping here.
	for i, args := range []string{`{"path":"a"}`, `{"path":"b"}`, `{"path":"c"}`, `{"path":"d"}`} {
		s.recordOutcome("file_read", args, true, true,
			"Error: file not found variant "+string(rune('a'+i)))
	}
	if s.tripped != nil {
		t.Fatalf("valid-argument failures tripped invalid breaker: %v", s.tripped)
	}
	// Empty/null arguments are valid (parseToolArguments maps
	// them to {}), so a failure with them is not invalid-call.
	s.recordOutcome("datetime", "", true, true, "Error: clock variant x")
	s.recordOutcome("datetime", "null", true, true, "Error: clock variant y")
	if s.tripped != nil {
		t.Fatalf("empty/null arguments counted as invalid: %v", s.tripped)
	}
}
