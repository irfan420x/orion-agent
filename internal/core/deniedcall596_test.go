package core

// r596 deniedcall596: varying denied payloads evade the
// identical-call guard (key includes canonical arguments) and
// the same-error stop (signature includes the echoed
// command/URL/selector), so a denied-action loop burned a
// full prompt per step without executing anything. "denied"
// is the third never-executed typed ToolError kind
// (agent_tools.go ranAndFailed=false set); r593 covers
// unknown_tool, r594 invalid_args, r592 non-JSON arguments.
// Seam: toolTurnState.recordDeniedCall596, the typed fold
// finalisation calls for every finished call
// (parallel_tools.go) with the denied flag set from
// ToolError.Kind at execution, never text-sniffed. Expected
// threshold is the literal 3 from the claim (mirrors
// maxSameErrorRepeats/maxInvalidCalls592), not recomputed
// from the implementation.

import (
	"strings"
	"testing"
)

func deniedOutcome596(s *toolTurnState, tool, payload string) {
	// Result text mirrors production's echo of the denied
	// payload, so each variant is a distinct same-error
	// signature exactly as in production.
	s.recordDeniedCall596(tool, true, true, false,
		"Error executing tool \""+tool+"\": tool \""+tool+"\" (denied): refusing "+payload)
}

func TestDeniedCall596VaryingPayloadsTripAtThree(t *testing.T) {
	s := newInvalidCallState592()
	deniedOutcome596(s, "shell_exec", "rm -rf /tmp/one")
	deniedOutcome596(s, "web_fetch", "https://example.com/two")
	if s.tripped != nil {
		t.Fatalf("tripped after 2 denied calls: %v", s.tripped)
	}
	deniedOutcome596(s, "browser", "click selector .three")
	if s.tripped == nil {
		t.Fatal("3 varying denied calls did not trip the breaker")
	}
	if !s.tripped.DeniedCall596 {
		t.Fatalf("trip not marked DeniedCall596: %+v", s.tripped)
	}
	if s.tripped.Attempts != 3 {
		t.Fatalf("Attempts = %d, want 3", s.tripped.Attempts)
	}
	if !strings.Contains(s.tripped.Error(), "denied") {
		t.Fatalf("error text does not name the denied loop: %q", s.tripped.Error())
	}
}

func TestDeniedCall596SuccessResets(t *testing.T) {
	s := newInvalidCallState592()
	deniedOutcome596(s, "shell_exec", "rm -rf /tmp/one")
	deniedOutcome596(s, "shell_exec", "rm -rf /tmp/two")
	// A permitted call succeeding is correction/progress proof.
	s.recordDeniedCall596("file_read", false, false, false, "file contents")
	deniedOutcome596(s, "web_fetch", "https://example.com/three")
	deniedOutcome596(s, "browser", "click selector .four")
	if s.tripped != nil {
		t.Fatalf("success did not reset denied count: %v", s.tripped)
	}
	deniedOutcome596(s, "shell_exec", "shutdown -h now")
	if s.tripped == nil || !s.tripped.DeniedCall596 {
		t.Fatalf("third consecutive denied call after reset did not trip: %+v", s.tripped)
	}
}

func TestDeniedCall596OtherFailuresDoNotCount(t *testing.T) {
	s := newInvalidCallState592()
	// Non-denied failures (denied=false: execution, timeout,
	// unknown_tool, invalid_args) stay with their own guards,
	// however often they fail.
	for _, tool := range []string{"file_read", "grep", "shell_exec", "browser"} {
		s.recordDeniedCall596(tool, false, true, false, "Error: variant failure for "+tool)
	}
	if s.tripped != nil {
		t.Fatalf("non-denied failures tripped denied breaker: %v", s.tripped)
	}
	deniedOutcome596(s, "shell_exec", "rm -rf /tmp/one")
	deniedOutcome596(s, "web_fetch", "https://example.com/two")
	if s.tripped != nil {
		t.Fatalf("tripped before 3 denied calls: %v", s.tripped)
	}
	deniedOutcome596(s, "browser", "click selector .three")
	if s.tripped == nil || !s.tripped.DeniedCall596 || s.tripped.Attempts != 3 {
		t.Fatalf("third denied call did not trip with Attempts=3: %+v", s.tripped)
	}
}
