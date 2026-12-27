package core

// Network gate-denial terminal guard (weather token bloat).
//
// Root cause: a network tool denied at the approval gate was fed
// back as an ordinary tool result, so the model routed around the
// denial with other tools — live, one weather ask burned 5 steps
// x ~8.9k prompt floor = 44,629 tokens. The system prompt already
// says a denial is not routed around; this enforces it in code
// for ClassNetwork tools, keyed on the gate's TYPED decision
// source (permissions.Gate.CheckDetailed), never on reason text
// or input words:
//
//   - prompter-failed: nobody was asked and nobody can be asked
//     this turn (non-TTY CLI stdin, broken card send), so every
//     further network call would hit the same wall. The denial
//     is terminal in
//     the same batch: the turn ends with the denial notice and
//     no further provider step re-sends the prompt floor.
//   - owner-denied (prompt / prompt-never): the owner said no.
//     The model may still report in text or use safe tools, but
//     a network tool in a LATER wave/step this turn is a bypass
//     attempt: it is refused unexecuted and the turn ends
//     (capturedenial18 pattern). Siblings in the SAME wave keep
//     full per-call approval: denying one call in a batch does
//     not deny, skip the prompt for, or block the others the
//     owner is being asked about in that same batch
//     (TestParallelBatchApprovalPerCall).
//
// Other denial sources keep their existing semantics: rule,
// no-approver (the deliberate child deny-by-default gate),
// unattended, timeout, cancelled, denylist, egress-absolute,
// unclassified, tool-less, identity and child-policy denials do
// not arm or trip this guard (a scheduled/child turn still gets
// its denial fed back and can answer/report as before), and
// destructive/safe tools are untouched.

import (
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// networkDenialState is the per-turn owner-denied network state,
// embedded in toolTurnState.
type networkDenialState struct {
	ownerDeniedTool string // first network tool the owner declined in an earlier wave/step
	// pendingOwnerDeniedTool is an owner decline decided in the
	// wave currently being decided. It does NOT block same-wave
	// siblings (per-call approval preserved); it is promoted to
	// ownerDeniedTool when the wave's decision phase ends, so
	// only a later wave/step is blocked.
	pendingOwnerDeniedTool string
}

func isNetworkTool(name string) bool {
	class, known := permissions.ClassifyKnown(name)
	return known && class == permissions.ClassNetwork
}

// networkDenialSuffix distinguishes, in the denial result the
// model sees, a prompter failure (nobody was asked) from an
// owner decline (the owner said no) for network tools. Other
// tools/sources get no suffix: their denial text is unchanged.
func networkDenialSuffix(toolName, source string) string {
	if !isNetworkTool(toolName) {
		return ""
	}
	switch source {
	case "prompt-failed":
		return " [approval could not be requested (prompter failed) — this is not an owner decline; nobody was asked, so no other network tool can be approved this turn either. Do not route around this denial with another tool.]"
	case "prompt", "prompt-never":
		return " [the owner declined this network call — do not route around the denial with another network tool, a different command, or a different query; report the denial to the owner or continue without network access.]"
	}
	return ""
}

// recordNetworkDenialDecision folds one decided call in the
// decision phase (before any sibling executes): a prompter-
// failed network denial trips the turn immediately
// (siblings decided after it are refused by the tripped check);
// an owner-denied network call only PENDS the bypass block —
// same-wave siblings are still prompted per call, and the
// block arms for later waves/steps at promoteNetworkDenial.
func (s *toolTurnState) recordNetworkDenialDecision(p *preparedToolCall) {
	if !p.gateDenied || !isNetworkTool(p.tc.Name) {
		return
	}
	switch p.gateDenialSource {
	case "prompt-failed":
		if s.tripped == nil {
			s.tripped = &FailLoopError{
				Tool:              tools.BoundEchoedName(permissions.NormalizeToolName(p.tc.Name)),
				Attempts:          1,
				LastError:         boundFailText(p.gateDenialReason),
				NetworkGateDenial: true,
				GateDenialSource:  p.gateDenialSource,
			}
		}
	case "prompt", "prompt-never":
		if s.networkDenial.ownerDeniedTool == "" && s.networkDenial.pendingOwnerDeniedTool == "" {
			s.networkDenial.pendingOwnerDeniedTool = permissions.NormalizeToolName(p.tc.Name)
		}
	}
}

// promoteNetworkDenial arms the owner-denied bypass block at
// the end of a wave's decision phase: from the next wave/step
// on, a further network tool is refused unexecuted. Called
// once per wave, after every sibling in the wave was decided
// (and prompted) on its own merits.
func (s *toolTurnState) promoteNetworkDenial() {
	if s.networkDenial.ownerDeniedTool == "" {
		s.networkDenial.ownerDeniedTool = s.networkDenial.pendingOwnerDeniedTool
	}
	s.networkDenial.pendingOwnerDeniedTool = ""
}

// checkNetworkDenial decides one call in the decision phase,
// before the gate and execution: after the owner declined a
// network tool this turn, a further network tool is refused
// unexecuted and trips the turn. Safe/destructive tools and
// turns with no owner-denied network call are untouched.
func (s *toolTurnState) checkNetworkDenial(toolName string) *FailLoopError {
	if s.networkDenial.ownerDeniedTool == "" || !isNetworkTool(toolName) {
		return nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:              tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:          1,
			NetworkGateDenial: true,
			GateDenialSource:  "prompt",
			DeniedTool:        s.networkDenial.ownerDeniedTool,
		}
	}
	return s.tripped
}
