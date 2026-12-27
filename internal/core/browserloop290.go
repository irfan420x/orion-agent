package core

// Round 290 browser-first: screenshot/ground alternating-loop progress
// detection (residual named in r289 ceiling status).
//
// Census (muse-notes/browser-loop-290-rootcause.md): identical-success
// dedup excludes screenshot/ground (live state), the fail-loop guard only
// arms on identical FAILURES (a success clears it), and the same-error
// stop only counts failure texts — so alternating successful observations
// with unchanged evidence and no intervening action burned the whole
// shared capture quota (15/turn default, 150 full) plus a prompt+image
// resend per step before anything stopped it. A repeated capture is not
// new evidence when the evidence is unchanged (hint != proof).
//
// Guard: an observation success whose normalised evidence signature
// matches the last one for the same tool+arguments, with no intervening
// progress, is a no-progress repeat. Two repeats (two full
// screenshot+ground cycles, unchanged) arm refusal; a backstop of
// maxConsecutiveObservations observation successes regardless of
// arguments/evidence wording bounds region-zoom evasion and aux-vision
// description rewording. Any successful non-observation tool is progress
// and resets the guard; changed evidence resets the repeat count;
// observation failures stay with the existing fail guards.
//
// Refusal shape mirrors dedup: the first refused observation gets a
// short steering stub, executes nothing (no capture charge, no approval
// card, no image tokens), and is not a failure. A further observation
// request with still no intervening progress trips FailLoopError
// (ObservationLoop) and ends the turn honestly instead of burning steps
// to the token ceiling.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

const (
	// maxNoProgressObsRepeats arms refusal: screenshot, ground,
	// screenshot (repeat 1), ground (repeat 2) — the next observation
	// is refused. Two full unchanged cycles is enough evidence that
	// observing again unchanged will not move the task.
	maxNoProgressObsRepeats = 2
	// maxConsecutiveObservations is the backstop: this many
	// observation successes in a row with no intervening action,
	// whatever the arguments or evidence wording, and the next is
	// refused. Legit observe-act flows reset on every action.
	maxConsecutiveObservations = 8
)

// obsLoopState is the per-turn observation-loop state, embedded in
// toolTurnState and only touched from the run loop's sequential phases.
type obsLoopState struct {
	// signatures holds the last evidence signature per tool+args key.
	signatures map[string]string
	// repeats counts consecutive no-progress repeats (unchanged
	// evidence, no intervening progress).
	repeats int
	// consecutive counts observation successes since the last
	// progress (successful non-observation tool).
	consecutive int
	// refused is set once the steering stub has been given; the next
	// observation request without intervening progress trips.
	refused bool
}

// observationTool reports whether name is a desktop observation tool
// whose success alone is not progress.
func observationTool(name string) bool {
	switch permissions.NormalizeToolName(name) {
	case "screenshot", "ground":
		return true
	}
	return false
}

// volatileEvidenceKeys are result-JSON fields that differ on every
// capture even when the screen is unchanged (ids, timestamps, file
// paths, timings, encoded size). They are not evidence; the remaining
// fields (focused window, elements, coverage, description, dimensions)
// are.
var volatileEvidenceKeys = map[string]bool{
	"snapshot_id":  true,
	"taken_at":     true,
	"file":         true,
	"media_file":   true,
	"media_tag":    true,
	"size_bytes":   true,
	"tree_walk_ms": true,
	"tree_age_ms":  true,
}

// evidenceSignature hashes the normalised evidence in one observation
// result. JSON results have volatile keys stripped recursively before
// re-marshalling (map keys marshal in sorted order, so field order
// cannot fake a change); non-JSON text is whitespace/case folded. The
// hash bounds what the turn state retains per key.
func evidenceSignature(resultText string) string {
	normalised := ""
	var decoded any
	if err := json.Unmarshal([]byte(strings.TrimSpace(resultText)), &decoded); err == nil {
		if stripped, err := json.Marshal(stripVolatileEvidence(decoded)); err == nil {
			normalised = string(stripped)
		}
	}
	if normalised == "" {
		normalised = normaliseErrorSignature(resultText)
	}
	sum := sha256.Sum256([]byte(normalised))
	return hex.EncodeToString(sum[:])
}

func stripVolatileEvidence(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if volatileEvidenceKeys[k] {
				continue
			}
			out[k] = stripVolatileEvidence(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = stripVolatileEvidence(val)
		}
		return out
	default:
		return v
	}
}

// recordObservationSuccess folds one successful call into the guard.
// Called from recordOutcome's success branch only; failures never reach
// here (the fail-loop/same-error guards own them, and a failed action
// is not progress, so the streak stands).
func (s *toolTurnState) recordObservationSuccess(toolName, arguments, resultText string) {
	if !observationTool(toolName) {
		// Progress: the world may have changed. Reset fully, like
		// the dedup set clears on a non-dedupable success.
		s.obs = obsLoopState{}
		return
	}
	if s.obs.signatures == nil {
		s.obs.signatures = map[string]string{}
	}
	key := failKey(toolName, arguments)
	sig := evidenceSignature(resultText)
	if prev, seen := s.obs.signatures[key]; seen && prev == sig {
		s.obs.repeats++
	} else {
		// New or changed evidence is information, not a loop.
		s.obs.repeats = 0
		s.obs.signatures[key] = sig
	}
	s.obs.consecutive++
}

// checkObservationLoop decides one observation call in the decision
// phase, before the gate and execution. stub=true answers with
// observationLoopStubResult without executing; a non-nil error is the
// tripped guard (the caller refuses and ends the turn with it).
// Non-observation tools are never decided here.
func (s *toolTurnState) checkObservationLoop(toolName, arguments string) (stub bool, loopErr *FailLoopError) {
	if !observationTool(toolName) {
		return false, nil
	}
	if s.obs.repeats < maxNoProgressObsRepeats && s.obs.consecutive < maxConsecutiveObservations {
		return false, nil
	}
	if !s.obs.refused {
		s.obs.refused = true
		return true, nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:            tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:        s.obs.consecutive,
			ObservationLoop: true,
		}
	}
	return false, s.tripped
}

// observationLoopStubResult steers tool choice, like dedupStubResult:
// act on the evidence already in context, change the approach, or
// answer — observing the unchanged screen again is not progress.
func observationLoopStubResult(toolName string) string {
	return fmt.Sprintf("[no-progress observation loop: %s was not executed — repeated screenshot/ground captures this turn returned unchanged evidence with no intervening action, so another capture adds no new information. Act now on the evidence already above (input, launch or browser), change the approach or arguments, wait via another tool if the screen needs time, or answer. Do not repeat screenshot/ground unchanged; a further unchanged observation request stops the turn.]",
		tools.BoundEchoedName(permissions.NormalizeToolName(toolName)))
}

// trippedGuardReason is the honest one-line reason a tripped guard
// stopped the turn, for sibling-refusal results. The fail-loop wording
// ("already failed N times") is wrong for the observation loop, whose
// captures succeeded — they just stopped being evidence.
func trippedGuardReason(e *FailLoopError) string {
	if e != nil && e.NetworkGateDenial && e.DeniedTool != "" {
		return fmt.Sprintf("the network-denial guard (the owner declined the network tool call %q this turn)", e.DeniedTool)
	}
	if e != nil && e.NetworkGateDenial {
		return fmt.Sprintf("the network-denial guard (approval for tool %q could not be requested this turn)", e.Tool)
	}
	if e != nil && e.DesktopFailFast {
		return "the desktop fail-fast guard (launch and browser both failed this turn; observation retries refused)"
	}
	if e != nil && e.NavRepeat {
		return "the repeat-navigate dedup guard (identical plain navigate to the already-open page requested again after a dedup warning)"
	}
	if e != nil && e.RepeatVerdict {
		return fmt.Sprintf("the same-verdict action-loop guard (%d identical actions returned the identical non-progress verdict)", e.Attempts)
	}
	if e != nil && e.ObservationLoop {
		return fmt.Sprintf("the observation-loop guard (%d consecutive screenshot/ground captures returned unchanged evidence with no intervening action)", e.Attempts)
	}
	if e != nil && e.RepeatSuccess1182 {
		return fmt.Sprintf("the repeat-success guard (tool %q already succeeded %d times this turn with identical arguments and an unchanged result)", e.Tool, e.Attempts)
	}
	return fmt.Sprintf("the fail-loop guard (tool %q already failed %d times this turn with identical arguments)", e.Tool, e.Attempts)
}
