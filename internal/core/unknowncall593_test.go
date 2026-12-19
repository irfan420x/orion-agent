package core

// r593 unknowncall593: varying hallucinated tool names evade
// the identical-call guard (key includes the name) and the
// same-error stop (signature includes the echoed name), so an
// invented-tool loop burned a full prompt per step without
// executing anything; r592 covers invalid-JSON arguments only.
// Seam: toolTurnState.recordUnknownCall593, the typed fold
// finalisation calls for every finished call (parallel_tools.go)
// with the unknown-tool flag set from ToolError.Kind at
// execution, never text-sniffed. Expected threshold is the
// literal 3 from the claim (mirrors maxSameErrorRepeats and
// maxInvalidCalls592), not recomputed from the implementation.

import (
	"strings"
	"testing"
)

func unknownOutcome593(s *toolTurnState, tool string) {
	// Result text mirrors production's double echo of the
	// supplied name, so each invented name is a distinct
	// same-error signature exactly as in production.
	s.recordUnknownCall593(tool, true, true, false,
		"Error executing tool \""+tool+"\": tool \""+tool+"\" (unknown_tool): unknown tool")
}

func TestUnknownCall593VaryingNamesTripAtThree(t *testing.T) {
	s := newInvalidCallState592()
	unknownOutcome593(s, "play_song")
	unknownOutcome593(s, "music_player")
	if s.tripped != nil {
		t.Fatalf("tripped after 2 unknown-tool calls: %v", s.tripped)
	}
	unknownOutcome593(s, "youtube_play")
	if s.tripped == nil {
		t.Fatal("3 varying unknown-tool calls did not trip the breaker")
	}
	if !s.tripped.UnknownCall593 {
		t.Fatalf("trip not marked UnknownCall593: %+v", s.tripped)
	}
	if s.tripped.Attempts != 3 {
		t.Fatalf("Attempts = %d, want 3", s.tripped.Attempts)
	}
	if !strings.Contains(s.tripped.Error(), "unknown") {
		t.Fatalf("error text does not name the unknown-tool loop: %q", s.tripped.Error())
	}
}

func TestUnknownCall593SuccessResets(t *testing.T) {
	s := newInvalidCallState592()
	unknownOutcome593(s, "play_song")
	unknownOutcome593(s, "music_player")
	// A real tool succeeding is correction/progress proof.
	s.recordUnknownCall593("browser", false, false, false, "page opened")
	unknownOutcome593(s, "youtube_play")
	unknownOutcome593(s, "song_search")
	if s.tripped != nil {
		t.Fatalf("success did not reset unknown count: %v", s.tripped)
	}
	unknownOutcome593(s, "media_open")
	if s.tripped == nil || !s.tripped.UnknownCall593 {
		t.Fatalf("third consecutive unknown call after reset did not trip: %+v", s.tripped)
	}
}

func TestUnknownCall593KnownToolFailuresDoNotCount(t *testing.T) {
	s := newInvalidCallState592()
	// Known-tool failures (unknown=false) stay with the
	// identical-call/same-error guards, however often they fail.
	for _, tool := range []string{"file_read", "grep", "shell_exec", "browser"} {
		s.recordUnknownCall593(tool, false, true, false, "Error: variant failure for "+tool)
	}
	if s.tripped != nil {
		t.Fatalf("known-tool failures tripped unknown breaker: %v", s.tripped)
	}
	// Two unknown calls after known failures still leave a
	// correction chance: known failures neither count nor reset
	// is wrong either way here — count must be exactly the
	// unknown ones, so the third unknown trips.
	unknownOutcome593(s, "play_song")
	unknownOutcome593(s, "music_player")
	if s.tripped != nil {
		t.Fatalf("tripped before 3 unknown calls: %v", s.tripped)
	}
	unknownOutcome593(s, "youtube_play")
	if s.tripped == nil || !s.tripped.UnknownCall593 || s.tripped.Attempts != 3 {
		t.Fatalf("third unknown call did not trip with Attempts=3: %+v", s.tripped)
	}
}
