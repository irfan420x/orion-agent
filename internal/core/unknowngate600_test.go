package core

// r600 unknowngate600 (Vega FAIL-FIX ffe49b9d): gated hallucinated
// names are denied in prepareToolCall (gateDenied, not failed) and
// never reach execution, so the r593 fold received
// (unknown=false, failed=false) and reset. Seam: the typed folds
// finalisation calls, plus unknownGateDenial600, the typed
// classification prepareToolCall uses to flag an unclassified gate
// denial. Threshold literal 3 from the r593 claim.

import "testing"

func TestUnknownGate600UnclassifiedNames(t *testing.T) {
	for _, name := range []string{"play_song", "music_player", "youtube_play"} {
		if !unknownGateDenial600(name) {
			t.Fatalf("%q not flagged unclassified gate denial", name)
		}
	}
	for _, name := range []string{"browser", "file_read", "mcp__srv__tool"} {
		if unknownGateDenial600(name) {
			t.Fatalf("classified %q flagged unclassified", name)
		}
	}
}

func TestUnknownGate600GatedNamesTripAtThree(t *testing.T) {
	s := newInvalidCallState592()
	// Production gated shape: unknown flag set at prepare,
	// failed=false, gateDenied=true.
	for _, name := range []string{"play_song", "music_player"} {
		s.recordUnknownCall593(name, true, false, true, "Error: permission denied for tool")
	}
	if s.tripped != nil {
		t.Fatalf("tripped after 2 gated unknown calls: %v", s.tripped)
	}
	s.recordUnknownCall593("youtube_play", true, false, true, "Error: permission denied for tool")
	if s.tripped == nil || !s.tripped.UnknownCall593 || s.tripped.Attempts != 3 {
		t.Fatalf("3 gated unknown calls did not trip UnknownCall593 at 3: %+v", s.tripped)
	}
}

func TestUnknownGate600KnownDenialDoesNotReset(t *testing.T) {
	s := newInvalidCallState592()
	s.recordUnknownCall593("play_song", true, false, true, "denied")
	s.recordUnknownCall593("music_player", true, false, true, "denied")
	// Owner declines a known gated tool: not success, no reset,
	// and not itself an unknown call.
	s.recordUnknownCall593("shell_exec", false, false, true, "denied by owner")
	s.recordUnknownCall593("youtube_play", true, false, true, "denied")
	if s.tripped == nil || !s.tripped.UnknownCall593 {
		t.Fatalf("known gate denial reset unknown count: %+v", s.tripped)
	}
	// Success still resets.
	s2 := newInvalidCallState592()
	s2.recordUnknownCall593("play_song", true, false, true, "denied")
	s2.recordUnknownCall593("music_player", true, false, true, "denied")
	s2.recordUnknownCall593("browser", false, false, false, "page opened")
	s2.recordUnknownCall593("youtube_play", true, false, true, "denied")
	s2.recordUnknownCall593("song_search", true, false, true, "denied")
	if s2.tripped != nil {
		t.Fatalf("success did not reset unknown count: %v", s2.tripped)
	}
}

func TestUnknownGate600SiblingFoldsDenialNoReset(t *testing.T) {
	s := newInvalidCallState592()
	s.recordInvalidArgs594("todo", true, true, false, "invalid_args one")
	s.recordInvalidArgs594("todo", true, true, false, "invalid_args two")
	s.recordInvalidArgs594("shell_exec", false, false, true, "denied by owner")
	s.recordInvalidArgs594("grep", true, true, false, "invalid_args three")
	if s.tripped == nil {
		t.Fatal("gate denial reset invalid-args count")
	}
	s2 := newInvalidCallState592()
	s2.recordDeniedCall596("shell_exec", true, true, false, "denied one")
	s2.recordDeniedCall596("shell_exec", true, true, false, "denied two")
	s2.recordDeniedCall596("file_write", false, false, true, "denied by owner")
	s2.recordDeniedCall596("shell_exec", true, true, false, "denied three")
	if s2.tripped == nil {
		t.Fatal("gate denial reset denied-call count")
	}
}
