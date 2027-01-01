package core

// ToolDiagnostic is derived from trusted dispatch signals. It contains no
// arguments, tool output or provider-supplied advice. Zero means no hint.
type ToolDiagnostic struct {
	Code, Stage, Effect, Next string
}

func uncertainBrowserDiagnostic() ToolDiagnostic {
	return ToolDiagnostic{"browser.effect_unknown", "dispatch", "possible", "Inspect the current page only. Do not repeat the write."}
}

func invalidProposalDiagnostic() ToolDiagnostic {
	return ToolDiagnostic{"schema.invalid", "preflight", "none", "Correct the arguments using the offered schema."}
}

func (p *preparedToolCall) classifyResult(emptySearch bool) ToolDiagnostic {
	switch {
	case p.diagnostic.Code != "":
		return p.diagnostic
	case p.gateDenied:
		return ToolDiagnostic{"approval.blocked", "approval", "none", "Stop this action. Do not switch tools to bypass the gate."}
	case emptySearch:
		return ToolDiagnostic{"search.empty", "execution", "none", "No matches in this search. Do not repeat it unchanged."}
	case p.result.ExitCode != nil && *p.result.ExitCode == 127:
		return ToolDiagnostic{"process.exit_127", "execution", "unknown", "Check command availability and PATH before proceeding."}
	case p.unknownTool593:
		return ToolDiagnostic{"tool.unknown", "preflight", "none", "Check the available tool names."}
	case p.invalidArgs594:
		return ToolDiagnostic{"arguments.invalid", "validation", "unknown", "Check the arguments and current state before proceeding."}
	}
	return ToolDiagnostic{}
}

// Annotate only the model-facing copy after hooks, journaling, failure
// accounting and admission. Never evict evidence or split a hint to fit.
func (s *toolTurnState) annotateResult(p *preparedToolCall, d ToolDiagnostic, capBytes int) {
	if d.Code == "" || p.result.Truncated {
		return
	}
	hint := "\n[Orion " + d.Code + " stage=" + d.Stage + " effect=" + d.Effect + "] " + d.Next
	if len(hint) > min(capBytes-len(p.result.Text), s.stepBudget-s.stepUsed, s.turnBudget-s.turnUsed) {
		return
	}
	s.stepUsed += len(hint)
	s.turnUsed += len(hint)
	p.result.Text += hint
}
