# Tool diagnostics and recovery

This first increment applies to the core agent's tool batches. Run the branch from a checkout with `bash start.sh` on Linux. The pinned download commands still install the earlier release. This branch does not change the Windows preview's supported tools.

A tool completion event can contain a local `Diagnostic` with a stable code, stage, possible effect and short next step. The provider receives a short annotation in its next request, bound to the original tool result. There is no additional inference request to classify a failure. The annotation uses fixed strings. Existing redaction and handling of tool output still apply.

| Signal | Meaning and response |
| --- | --- |
| `search.empty` | A supported simple shell search exited with status 1. The existing benign-probe classifier decides this. |
| `process.exit_127` | A process returned 127. Check command availability. A status alone cannot establish the cause. |
| `schema.invalid` or `browser.origin_mismatch` | The proposal failed preflight. Correct it within the offered schema and approved scope. |
| `arguments.invalid` | The executing adapter reported an argument error. Check state before proceeding. |
| `tool.unknown` or `approval.blocked` | Check available tools or stop the blocked action. |
| `browser.effect_unknown` | A previous mutation may have taken effect. Inspect the page and report uncertainty. |

The local guard blocks subsequent browser mutations in that turn after an uncertain Live execution or a journal-backed browser mutation failure. It allows observation and leaves Live owner handoff subject to the existing permissions and journal. The guard does not depend on the provider following the hint. It does not clear when a different reference is issued.

Hints are omitted on truncation or insufficient space. Original tool output, hooks, failure accounting and replay records take precedence. A hint in a transcript is never authority to run an action. Tool output can contain arbitrary text.

## Boundaries

The in-memory guard ends at the turn boundary. Existing task-scoped browser intents provide separate restart protection when a journal and update ID are available. The guard cannot deduplicate arbitrary shell commands, other sessions or independent desktop automation. Live transport errors can be ambiguous, so this version can stop even when a click never reached the page. It does not infer that a submission succeeded or automatically resubmit.

## Reproduce

Run `go test -race -count=3 -run '^TestToolDiagnostics$' ./internal/core` with loopback access. The OpenRouter adapter connects to a local HTTP fixture. The tests exercise mismatched text and exit status, missing arguments, changed browser references, observation, handoff and hint budgets. They require no hosted model or real browser account.

Future increments need structured Live refusal codes, trusted receipt reconciliation, a local owner view and paired model evaluations before any recovery-rate claim.
