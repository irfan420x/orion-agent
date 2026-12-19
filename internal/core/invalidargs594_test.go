package core

// r594 invalidargs594: varying schema-invalid values (valid
// JSON object, typed invalid_args, never executed) evade the
// identical-call guard (key includes arguments) and the
// same-error stop (signature includes the echoed bad value),
// so a schema-invalid loop burned a full prompt per step.
// Seam: toolTurnState.recordInvalidArgs594, the typed-flag
// fold at finalisation (parallel_tools.go), mirroring r593.
// Expected threshold is the literal 3 from the claim
// (mirrors maxSameErrorRepeats), not recomputed from the
// implementation.

import (
	"strings"
	"testing"
)

func newInvalidArgsState594() *toolTurnState {
	return &toolTurnState{
		failures:  map[string]int{},
		lastFail:  map[string]string{},
		successes: map[string]bool{},
		errCounts: map[string]int{},
	}
}

func TestInvalidArgs594VaryingBadValuesTripAtThree(t *testing.T) {
	s := newInvalidArgsState594()
	s.recordInvalidArgs594("todo", true, true, false,
		`Error executing tool "todo": tool "todo" (invalid_args): unknown status "doing"`)
	s.recordInvalidArgs594("file_read", true, true, false,
		`Error executing tool "file_read": tool "file_read" (invalid_args): path "/tmp/a" is a directory, not a file`)
	if s.tripped != nil {
		t.Fatalf("tripped after 2 invalid-args calls: %v", s.tripped)
	}
	s.recordInvalidArgs594("web_fetch", true, true, false,
		`Error executing tool "web_fetch": tool "web_fetch" (invalid_args): max_bytes must be between 1 and 262144, got 999999`)
	if s.tripped == nil {
		t.Fatal("3 varying schema-invalid calls did not trip the breaker")
	}
	if !s.tripped.InvalidArgs594 {
		t.Fatalf("trip not marked InvalidArgs594: %+v", s.tripped)
	}
	if s.tripped.Attempts != 3 {
		t.Fatalf("Attempts = %d, want 3", s.tripped.Attempts)
	}
	if !strings.Contains(s.tripped.Error(), "invalid") {
		t.Fatalf("error text does not name the invalid-args loop: %q", s.tripped.Error())
	}
}

func TestInvalidArgs594SuccessResets(t *testing.T) {
	s := newInvalidArgsState594()
	s.recordInvalidArgs594("todo", true, true, false, "invalid_args one")
	s.recordInvalidArgs594("todo", true, true, false, "invalid_args two")
	s.recordInvalidArgs594("todo", false, false, false, "ok")
	s.recordInvalidArgs594("grep", true, true, false, "invalid_args three")
	s.recordInvalidArgs594("grep", true, true, false, "invalid_args four")
	if s.tripped != nil {
		t.Fatalf("success did not reset invalid-args count: %v", s.tripped)
	}
	s.recordInvalidArgs594("grep", true, true, false, "invalid_args five")
	if s.tripped == nil || !s.tripped.InvalidArgs594 {
		t.Fatalf("third consecutive invalid-args call after reset did not trip: %+v", s.tripped)
	}
}

func TestInvalidArgs594OtherFailuresDoNotCount(t *testing.T) {
	s := newInvalidArgsState594()
	// Execution/timeout/denied failures (flag false) stay with
	// the identical-call/same-error guards and neither count
	// nor reset the consecutive invalid-args count.
	for i := 0; i < 4; i++ {
		s.recordInvalidArgs594("shell_exec", false, true, false, "execution failure variant")
	}
	if s.tripped != nil {
		t.Fatalf("non-invalid-args failures tripped the breaker: %v", s.tripped)
	}
	s.recordInvalidArgs594("todo", true, true, false, "invalid_args one")
	s.recordInvalidArgs594("shell_exec", false, true, false, "execution failure")
	s.recordInvalidArgs594("todo", true, true, false, "invalid_args two")
	if s.tripped != nil {
		t.Fatalf("tripped before 3 invalid-args calls: %v", s.tripped)
	}
	s.recordInvalidArgs594("todo", true, true, false, "invalid_args three")
	if s.tripped == nil || !s.tripped.InvalidArgs594 || s.tripped.Attempts != 3 {
		t.Fatalf("interleaved execution failure disturbed the count: %+v", s.tripped)
	}
}
