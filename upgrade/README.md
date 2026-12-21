# Orion A–Z stability and owner-authorized computer/browser operation audit

**Audit date:** 2026-12-21 (SGT) · **Baseline:** [f4cc692349e9d19ec96d06c83da2ff74de1a8276](https://github.com/irfan420x/orion-agent/commit/f4cc692349e9d19ec96d06c83da2ff74de1a8276) · main / v0.2.0-rc25.

**Decision:** DO NOT declare stable or promote another feature slice until baseline CI and live acceptance lanes pass. Planning/review deliverable only; no runtime change. "Full access" means the authenticated owner delegates normal authorized actions on their session, not root, bypassing authentication/anti-bot controls, exposing credentials, or disabling isolation. Stop at site challenges; request owner interaction and report observed state.

## How to use this directory

1. Read [FINDINGS.md](FINDINGS.md) for code-grounded issues, confidence and location.
2. Implement [ROADMAP.md](ROADMAP.md) in order. Use [BROWSER_DESKTOP_DESIGN.md](BROWSER_DESKTOP_DESIGN.md) as the architecture contract.
3. Verify [TOOL_AND_PACKAGE_PLAN.md](TOOL_AND_PACKAGE_PLAN.md) and [ACCEPTANCE.md](ACCEPTANCE.md). Do not merge or call a task successful based solely on unit tests or PIDs.
4. Complete pinned file census: [census.json](census.json). Each TSV is a content-derived checklist: every tracked baseline path appears exactly once with blob ID, size, physical lines, role, symbols, parser/lexical status, review signals, optional same-stem test peer, and next verification.
   - Tools (437 paths): [01](01-tools-01.tsv), [02](01-tools-02.tsv), [03](01-tools-03.tsv), [04](01-tools-04.tsv).
   - Core (264 paths): [01](02-core-01.tsv), [02](02-core-02.tsv), [03](02-core-03.tsv).
   - Remaining repository (919 paths): [01](03-rest-01.tsv), [02](03-rest-02.tsv), [03](03-rest-03.tsv), [04](03-rest-04.tsv), [05](03-rest-05.tsv), [06](03-rest-06.tsv), [07](03-rest-07.tsv), [08](03-rest-08.tsv), [09](03-rest-09.tsv).
5. [CI_EVIDENCE.md](CI_EVIDENCE.md) records actual GitHub results, not declaration counts.

## Verified and open

| Evidence | Result |
|---|---:|
| Tracked files, exact SHA-1 verified | 1,620 / 1,620 |
| Tracked bytes / physical lines read | 16,051,528 / 414,023 |
| Go implementation / Go test files | 374 / 1,157 |
| Tools paths / Go implementation / test files | 437 / 129 / 297 |
| Core paths / Go implementation / test files | 264 / 67 / 197 |
| Go lexical package/delimiter scan | 1,531 / 1,531 |
| Python AST / JSON / shell syntax / SVG XML | 9 / 6 / 3 / 2 passed |
| Upstream main CI at audit | **FAIL: gofmt** |
| 15 upstream main CI runs sampled | **15 failed** |
| Go build/vet/tests/race/live browser in this audit | **NOT RUN** (Go 1.27 compiler unavailable in audit workspace; latest corresponding CI steps skipped) |

All baseline files were read from pinned Git object tree and scanned, including tests, fixtures, embedded Python, CSS/JS/HTML, services, docs, historical logs and assets. Lexical checks are not a Go grammar/type checker. 5,353 top-level Test-name declarations were detected, not a run census (build tags/subtests/skips matter); README's 4,230 badge isn't proof. Same-stem association is a filename heuristic, not measured coverage. Review signals are triage hints, not vulnerabilities. Focused manual source tracing covers key registration, CLI/app wiring, core loop, result path, grants, browser protocol/session, desktop discovery and launch verification, journal/budget seams with specific evidence. It is **not** a human line-by-line semantic review of 414k lines. Remaining semantic per-file sign-off, Go execution, Linux desktop matrix, browser/provider/service E2E and longitudinal stability tests are mandatory and incomplete. The audit did not exercise Orion against a live desktop or account.

## Executive assessment

Orion has substantial architecture (Go daemon + CLI, per-chat agents, model failover, strict browser args, gate, registry, sandbox, bounded results, memory, journal and extensive tests). Critical gap: end-to-end task state and quality gates, not simply model intelligence or Ubuntu. Browser operations depend on short-lived connections to the first Firefox browsing context; GUI environment, remote protocol availability, UI postcondition verification, stale identities, budget projection and permission identity all influence completion. Rapid round-numbered hotfixes touch the same large files; red main CI means those fixes are unproven together.

Prioritize typed task/observation/action/outcome, a persistent scoped browser controller, session capability discovery, explicit end-state verification, safe failure/resume and measurable budgets. Preserve strict parsing, protection and ownership. Replace overlapping heuristics only under characterization tests. Never delete safeguards to improve pass rate.

**Owner's seven-task symptoms (reported historically, not reproduced):** ordinary answer worked; Downloads not verified; Firefox window not verified; Groq URL not verified; login stopped by ceiling; title returned from fetch, not actual tab; final response worked. Current code has mitigations for earlier failures. Reproduce on exact deployed SHA and collect redacted traces before claiming root cause for those runs.
