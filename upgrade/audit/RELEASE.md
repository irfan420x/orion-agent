# Promotion, deployment and recovery

[CI evidence](CI.md) · [Acceptance](ACCEPTANCE.md) · [Earlier operations checklist](../OPERATIONS.md). All operational steps are proposals. No running host or staging checkout inspected.

## Order and exit gates

| Order | Work package and reason | Exit evidence |
|---|---|---|
| P0.1 | Restore measurable CI and establish a clean base. No other result is interpretable without it. | Independent formatting, build, vet, shuffled suite, race and vulnerability results on an immutable tree. Classify each failure. |
| P0.2 | Add dark accounting, one task ID, one Telegram edit path and local evidence delivery before adding features. | Inject 400, 402, 429, timeout and malformed stream after one tool. No lost evidence, additional paid final or duplicated reply. First-call, side and child accounting reconcile. |
| P0.3 | Add durable outcome, scoped authority, visibility notice, isolation and unknown-effect reconciliation. | Zero duplicate or unauthorized effects through kill, replay, expiry and restart. No marker leakage. |
| P1.1 | Deliver two small proofs through the same production path, Bengali weather and Downloads. | Correct current source and folder, Telegram and CLI results below ceilings. Preserve negative tests. |
| P1.2 | Finish persistent Firefox controller, DDG and current title before authentication work. | Cross-tab, frame, popup, focus and protocol loss suite passes. No fetch substitution. |
| P1.3 | Add owner handoff and verified subscription states. Complete GNOME screenshot and playback observers. | Fixture and owner acceptance separately recorded. No status inferred from titles or cookies. |
| P2 | Qualify Chromium and additional desktops, then deploy a limited canary. | Per-lane evidence and rollback drill. Publish support boundary. |

Defer additional channels, TypeScript UI, cosmetic motion, new agents and broad rewrites. Use new deterministic rules only when a bounded operation has a verifiable end state. No additional note-only rounds unless a new decision or evidence gap changes the patch.

## Base debt and speed

The alleged backlog count and wasted effort are **UNVERIFIED**. Capture baseline and candidate with the same compiler, seed, environment, fixtures, time zone, clean data directory and dependency versions. Join package, test name and normalized failure signature. Base-only failure is a possible fix, both is inherited only with matching cause, candidate-only is a regression until resolved. Inconsistent reproduction is flaky or environment-dependent pending isolation. A compile failure leaves dependent tests unknown. Record seed, time and first causal error. Never count skipped checks as passed.

Nova works only in staging on a reproduction and the smallest coherent behavioral change. Use the owner's two-to-three campaign limit per slice — focused failure and focused fix, then Vega's integrated independent run. Bundle base collection once per immutable base. Stop repeated reruns without a changed hypothesis. An unresolved third failure returns to diagnosis. Do not use a cap to waive a release gate. Lyra owns fixtures and research. Vega owns independent verification, Atlas alone accepts and promotes. No self-pass. Orion Core/Hermes provides comparative observations only.

Prefer rebased commits with a minimal diff. Compare the proposed patch against current main and its merge base. Rebuild the combined candidate after any sibling change. A hunk-only copy still risks losing dependencies. Require a manifest of changed caller, observer, regression and sibling invariants in the PR. Freeze a shared-file queue until the merged tree passes. Track time to first verified task, reopened regressions, changed behavior per slice and required runs per accepted behavior.

## Deployment truth

1. go.mod:3 supplies a language/toolchain series. It does not prove installed patch level. The reported 1.27.4, specific reachable standard-library vulnerabilities and pending bump are **UNVERIFIED**. Record exact compiler, scanner and database date, OS/architecture, build tags, source and binary findings, advisory IDs, reachable symbols, affected ranges and verified fixed release. Compare supported patched toolchain on the same candidate. Block an unresolved reachable critical issue. Never infer a vulnerable binary solely from the version anecdote.
2. internal/version/version.go:17–35 and cmd/oriond/main.go:149–155 allow build identity in CLI output. Require a clean isolated checkout including generated inputs, record full revision, tree, toolchain, build flags digest, module manifest and binary digest. Reject a dirty candidate even when revision matches. Compare service executable digest, CLI version and startup banner to the same manifest. A matching banner alone is insufficient.
3. cmd/oriond/main.go:1020,1245 and M/telegram.go:279 onward expose polling and local exclusion concerns. Local file locks cannot coordinate separate laptop and VM filesystems. Designate one active host. Stop and confirm old polling has ended before starting the new host. Keep standby disabled. For automated failover require a renewable exclusive lease with loss-triggered shutdown and a fenced single polling gateway. Under partition prefer stopping to simultaneous polling. On conflict suspend retries and identify the other instance before resuming.
4. Verify one inbound test update, one callback, exact message ownership and one response. Verify CLI can run a read-only nonpolling operation. Test operator restart separately from unexpected process death. cmd/oriond/main.go:44–65,1039,1181 and cmd/oriond/selfheal.go:295–308 show clean markers and restart reasons already exist. Bind markers to one process generation, expire and consume once. Correlate supervisor reason, uptime and readiness before alerting.
5. Keep a recently verified previous binary with compatible state and a restore manifest. Run a restore rehearsal in isolation. On rollback stop intake, preserve pending-effect journal, usage and deduplication high-water marks, revoke transient grants, restore matching state and binary, reacquire exactly one poller, repeat banner, CLI and Telegram checks. A rollback cannot undo a remote submission.
6. Proposed qualification — 24 hours on the owner's development host then 72 hours canary with harmless periodic work. Compare warmed memory, descriptors, goroutines, child processes, queue age, cancellation latency and failures. Stop for crashes, sustained resource growth, secret leakage, duplicate or wrong-target actions or unaccounted spend. Keep the release at RC until Atlas has reviewed the evidence.
