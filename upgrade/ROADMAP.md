# Implementation roadmap — stop feature churn, build a stable foundation

Plan only. Suggested priority and acceptance criteria, not claims of completed work. Milestones sized by gates, not artificial deadlines. For solo owner + AI, one vertical slice per PR, no wholesale parallel edits to same source file. Every slice adds or preserves regression tests, uses actual wiring, and includes immutable SHA and release evidence. Main remains usable; work on branches and review PRs.

| Phase | Deliverables | Exit gate |
|---|---|---|
| P0 | Re-establish release truth and reproducible environment | Green main, safe rollback, locked exact tooling |
| P1 | Trace 7 owner tasks + all tool contracts + semantic per-file reviews | Redacted reproductions; actual current failures identified |
| P2 | Typed outcomes, task/identity, budgets, journal | Unit/integration fault tests; no false success or replay mutation |
| P3 | Persistent browser controller with authorized profiles and policy | Local browser fixtures real CDP/BiDi, tabs/frames/popups + security |
| P4 | Unified desktop backend + owner handoff | GNOME/KDE/X11/systemd/CLI matrix, proof of local operation |
| P5 | Provider/permissions/memory/channel hardening + tool coverage | Every package/tool ledger sign-off, race/fault/soak |
| P6 | Benchmark and staged release | Acceptance SLOs, canary and stable criteria met |

## P0: release blocking (S01/S15)
- Branch from current main; gofmt internal/core/maxsteps_test.go; ensure format/Vet/Build/full test run at exact SHA. Resolve additional failures, not hide them. Record Go version (go.mod 1.27), OS, test seeds, skips, counts. Update README only from green results.
- Required review for production caller+test; branch protection for GitHub workflow by admin, no push-to-main promotion without green merge commit. CI separate fast gate and integrated slow/race/live fixture gate. Pin action versions appropriately; least privilege; upload redacted logs, artifacts digest, no keys.
- Retain old verified binary/config with checksum; staged rollout via docs/staged-update-runbook.md. One owner-run smoke test on current deployed artifact: version, binary hash, config mode, browser capability. Return rollback instructions on failure.
- Track baseline ledger: every path's semantic review pending unless source finding traces specific region; use one issue per package with all rows checked by reviewer. New/change file requires additional ledger entry at new SHA. A checklist item closes only with test, no issue identified with evidence, or explicit deferred item+reason+owner.

## P1: measurement, 7-task baseline
- Add safe telemetry correlated by task ID, actor hash, channel, build SHA, provider/model, main/side/subagent tokens (reported/estimated/cached), exact request/catalogue/image count, wall/cpu, approval wait, chosen route, observed context, effect/verification/unknown reason; no private URLs/credentials, raw screenshots, plaintext secrets. Preserve failure reason even at cap.
- Test hardware/environment facts via new capability/doctor command: session/seat/desktop/browser/protocol versions/network capability/sandbox/vision provider. Structured diagnostic with remediation, no repeated blind probes.
- Reproduce seven tasks listed in ACCEPTANCE on same build, same model and fresh/warm session; use local fixtures and owner-authorized browser. Compare exact task results, not just outcome ok. Record baseline p50/p95 and failure cases from 10 cold + 10 warm runs. Keep original reported values as historical, not reproduced.
- Inventory every Name/Definition/RiskClass/Execute/ExecuteResult and dynamic tools. Generate manifest from actual registry under normal and full mode, prove classification, plan/skill/child/unattended restrictions and result sanitization across CLI/daemon/control UI. All 437 tool paths have ledger entries.

## P2: foundation (S03/S05/S06/S09/S10)
- Introduce typed outcome (read/no effect, mutation dispatched, verified, blocked, failed, unknown) and observation with trusted provenance; old string-compatible rendering temporarily maintained. Migrate launch/browser/input first, then all tools. Metric no success without required postcondition. Retry by type not string/keyword. Include assertions in app/CLI rendering and review logs. Reconcile mode-safe resume.
- Task/turn manager scope across channels and child work; persistent journal intent-before-dispatch and result-after-observe. Use explicit idempotency keys where supported, otherwise unknown -> reconciliation/owner. Replayed read-only data must have valid freshness, live browser observation always refreshed. Test daemon crash between phases.
- Capture budget per task/seat; exact reservation/refund IDs; maintain global cap; distinct contexts across chat agent and children. Race tests and concurrent same-origin tests.
- Build exact trimmed+narrowed ChatRequest then reserve usage incl completion, side calls, retries and children, owner-defined ceiling. Measure wire prompts; remove duplicate heuristics only after characterization. Explicit budget status with partial proof; no more paid call just to explain stopped task. Preserve cached/estimated distinctions.
- Scope approvals by actor/task/context/origin/action/freshness, revoke at completion/cancel/session change; preserve deny-first rules and role scopes. Explicit confirmation before sensitive effect. Owner controls private destination grants and secret handoff; no secrets in output.
- Exit: tool protocol compatibility, no effect after cancel/denial, duplicate delivery crash fixtures, actual preflight budget tests, two simultaneous chat budgets correct. One independently green PR per change.

## P3: browser controller (S02/S04/S08/S11)
- Implement a dedicated controller/persistent connection lifecycle in new package; fake protocol tests FIRST, real adapter behind feature flag. Browser argument validation versioned; explicit context IDs/tabs/frames/popup ownership, live title and URL observation, document epochs. Stable target binding/element reference, stale/ambiguous refusal.
- Support Chrome/Chromium headed managed profile (CDP) and Firefox BiDi with browser-supported operations; negotiate features/versions; retain current extraction for public read. Owner-selected existing browser integration only with explicit connection authorization. No assumption first tab=active, no automatic restart or killing personal browser. Firefox running without endpoint returns capability diagnostic or offers managed workspace.
- Ephemeral public profiles or owner-scoped persistent browser workspace; cancellable admission and exclusive locks; process lifecycle/reaper; isolated network policy at connection boundary; no cookie export, no secret extraction, don't relax guards for convenience. Confirm local approved service access separately.
- Observations: DOM/a11y first, bounded delta, screenshots only when needed; verification predicates (location/title/active selector/value/visible role/component state). Include cross-origin permission transitions, popup/iframe, reload/SPA, dialogs, file picker/downloads, disconnect/renderer death and ambiguous side effects.
- Owner handoff to website for CAPTCHA, MFA, login, password manager, payment; resume exact task context with re-authorization if scope changed.
- Gate: real local fixture matrix in ACCEPTANCE, no wrong-tab/cross-owner effects; compare latency/tokens with old path; use gradual opt-in rollout. Remove old numbered branches only after full parity, maintain adapters/deprecation window.

## P4: desktop unification (S12/S13)
- capability resolver and owner-session broker (see design). Preserve least privilege and native OS permission prompts. GNOME/Plasma/X11 independent tests. Standard launch/open/inspect/close/focus contract returns typed window/path identity evidence; don't rely on PID or title only.
- Reuse AT-SPI helpers with stable references; KWin helper for authorized supported cases; X11 and portal capabilities. Figure out installed browser type and exact session environment, not distro guess. Support fractional scaling/viewport boundaries, stale geometry and focus changes with final recheck. One safe observation retry, then precise blocker.
- Keep owners' live desktop separate from background workers or isolate in explicitly managed session. No unauthorized injection, no root escalation. Service graphical-session order, diagnostics, portal consent, socket cleanup.
- Gate: headless honest failure; real Ubuntu GNOME Wayland + Kali/Debian KDE Wayland + X11 cold/warm tasks, CLI and daemon, browser Snap/DEB. Capture receipts and verified window evidence, no private screenshot artifacts.

## P5: tool/module and provider hardening
- Full checklist TOOL_AND_PACKAGE_PLAN + every ledger row. Review existing regressions, use actual registry manifest for classification/schema/denial/cancel/lifecycle tests; no hidden unregistered tools; retain unit tests and add integration.
- Model providers: bounded streaming/JSON, exact serving model, error classes/failover idempotent, no fallback after partially streamed action; missing usage estimation and payment budgets. Fixture servers simulate 429/auth/network/partial SSE/malformed tool arguments. Model matrix DeepSeek, OpenAI-compatible, Anthropic, Ollama, OpenRouter using authorized provider only for named live test.
- Memory: provenance and tenant isolation, opt-in store, no secret retention, reliable forget/restore; crash/partial write/rebase; context summarization must not erase active task/approval/unknown action.
- Messaging: Telegram/Discord/CLI/UI consistent identity, pending cards and callback answer/disconnect/expiry/restart/delivery idempotence, no duplicate turn; secret question handled outside model. Real test bot only, sandbox channels.
- Subagents: child tool allowlist, budgets/roles, cancellation and no privilege escalation, isolate worktree for coding; browser/desktop single-owner lock, don't delegate live effects by default. Cron: unattended tool-less and privilege-safe, DST/restart/duplicate execution, bounded results.
- Shell/file/system: real sandbox, bounded I/O, symlinks/TOCTOU, process lifecycle, attested config; secure backup/restore, corruption tests. Control UI auth and local-only, CSRF/cross-origin, secrets never exposed. All docs/fixtures/helpers verified.

## P6: release
- Run acceptance and soak, publish exact results including failed/blocked cases and skipped coverage. Require no unresolved P0/P1 and no known privacy/security leak. P2 explicit backlog. Report p50/p95 success/tokens/latency per environment, no claims beyond tested matrix.
- Canary owner machine with new adapter flag. Compare current stable binary and new; any false success, wrong-target action, duplicate external effect, secret leak, runaway cost, crashes or regression -> disable flag and rollback. Keep latest last-known-green checksums, backup only approved state, migration reversible. Test restore on fixture profile.
- RC then stable only after independent replay and audit. Monthly dependency/runtime matrix and regression triage; stop repeated hotfix churn. User control and error truth take precedence over feature count.

## PR template for implementation
Finding ID(s), baseline SHA, precise change (small), affected production paths, added characterization/regression tests, negative/security tests, actual local/CI receipts with exact SHA, live proof if behavior affects desktop/browser, metrics before/after, rollback, known residuals, ledger rows reviewed. Review independently; never rely on helper-only tests or self-reported "green".
