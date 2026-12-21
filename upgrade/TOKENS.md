# Token burn · measurement and control

[Plan](../upgradeplan.md) · [S09/S10](FINDINGS.md) · [Scenario goals](ACCEPTANCE.md)

## Establish a denominator

The earlier seven-task report gives 27,782 for a general answer, 69,144 for Downloads, 55,764 for Firefox, 26,898 for the destination, an unpriced ceiling stop for login, 31,737 for title and 7,284 for summary. The six reported numbers sum to **218,609**. Treat this as a partial sum only if counters were per task. If they were cumulative or overlapping, reconstruct by request ID. Missing login usage is unknown. No dollar estimate is justified without model, date, cache and provider usage. [Older measurement](../docs/token-deferral-measurement.md) describes a different tool inventory.

## Locate the cost before tuning

| Symptom | Competing explanations | Measurement and action |
|---|---|---|
| Simple answer expensive | Long resumed chat, standing memory, catalog or an unnecessary second call | Replay clean vs resumed with a recording provider. Compare prefix, selected memory and schemas. Permit pure chat with zero tools for clearly conversational requests. Retain a route to tools for ambiguous/time-sensitive questions. |
| Folder or browser repeats | Launch accepted but no path/window evidence, stale seat, provider replans the same instruction | Compare dispatch count to unique observations. Resolve session once per generation. Run bounded local evidence checks inside one operation. Return a capability reason on failure. |
| Page title unexpectedly expensive | HTTP fallback, repeated full text or image, wrong context | Observe one live title + URL + document ID locally. Block when unavailable. Never issue a fetch to fill missing tab evidence. |
| Ceiling before login | Prior large prompt used as a floor, full catalog projected before narrowing, or real budget depleted | Log pre-selection estimate, actual selected payload estimate, available allowance and normalized charge. Recompute after selection. Stop if still unaffordable. |
| Large multi-agent totals | Child and parent both report the same usage or each repeats full history | Link attempts to one root task. Send a short goal, constraints and evidence references. Deduplicate accounting by provider attempt, never by identical text. |

At baseline internal/core/agent.go:1453–1467 checks subsequent ordinary calls. Lines 1537–1565 can change definitions later. internal/core/turnceiling.go:184–205 uses a previous prompt and an estimate. Lines 1800–1850 also contain post-call controls. Trace actual provider dispatch through internal/model/fallback.go, failover.go, openai.go and anthropic.go, including stream interruption. Existing limits and deferred tool discovery must be characterized before changing defaults.

## One ledger for each root task

1. Assign actor, root task, turn, step, provider attempt, parent attempt, purpose and dispatch ID. Keep step timing separate from the time waiting for approval. Log counts and reason codes only. Do not persist raw messages or screenshots to measure size.
2. Build the final provider request after history compaction, tool selection, image eviction and provider serialization. Count fixed instructions, memory/skills, current goal, prior tool pairs, new observations, schemas, image cost and output allowance separately. Measure serialization overhead. Use a calibrated upper bound when the tokenizer is unavailable. Rebuild and reserve again if model or request changes.
3. Atomically check context fit, per-turn allowance, parent/task allowance, daily policy and monetary cap independently. Available equals limit less settled usage and outstanding reservations. Reserve estimated input plus bounded output for each dispatch, including first, final, auxiliary vision, summarization, retries and failover. Allocate child capacity once against parent. Reject conflicting reservations under concurrency. Respect smaller explicit owner limits.
4. Example in tokens — 25,000 available at start, 14,000 settled, 3,000 pending leaves 8,000. A 6,500 input plus 2,000 output cannot fit. Reduce optional history, preserving decisions and proof. A 4,200 input plus 2,000 output can fit. If 5,100 settles, remaining capacity is 2,900 while the other reservation remains pending. Release the unused 1,100 only once.
5. Normalize provider counters. Separate uncached input, cache read, cache write, output, reasoning and media according to whether already included. A cached subset of input must never be added twice. Version per-model prices and currency. Missing prices remain unknown. Separate logical tokens from money and context occupancy. Reconcile by request ID. A dropped stream after dispatch may have been billed. Keep a conservative provisional charge pending reconciliation, including after restart.
6. Reserve enough room for a compact status when possible. On exhaustion return local evidence, unresolved action, blocked reason and a non-secret resume reference. Never retry an uncertain effect to regenerate a response. A resumed turn revalidates actor, grant, context and remaining limits.

## Reduce repeated context

Keep stable instructions and schema ordering for cache reuse. Measure hit rate by model. Select small tool groups by intent with bounded discovery. Avoid sending the same payload in both tool results and narrative. Return changed accessible elements, URL, title, modal state and remaining targets. Request a bounded subtree for missing detail. If accessibility fails, permit one redacted region image when authorized. Discard old image bytes as soon as safe. Track capture quota per task separately from shared hourly quota. A capture denied by the desktop should not trigger repeated vision calls.

Preserve outstanding tool call/result pairs, user corrections, pending permissions, the last verified state and unknown effects across compaction. Never summarize secrets. Cache immutable observations only within their document generation. Invalidate on navigation, focus change, update, profile change or user intervention. Stop repeated identical attempts with no new evidence. For transient read failures try one bounded retry with backoff within budget, then explain what blocked progress.

## Experiment and decision

Replay the seven fixtures with the same built binary, input language, provider/model, context length, enabled skills, permission settings and profile seed. Separate cold/warm and clean/resumed. Record baseline then vary one factor per run — catalog selection, history, delta observations, vision, local verification and retry handling. Start with a deterministic recording provider, then use owner-budgeted live samples. For p95 collect at least 30 observations per reported cell and disclose sample size and raw counts. Label smaller samples exploratory.

Report task success, false success, blocked and unknown separately, calls per task, input/output/cache, estimated share, spend per verified task including failed attempts, p50/p95 latency, and ceiling stops with headroom. No verified tasks means cost per success is undefined. Compare [provisional targets](ACCEPTANCE.md) only within like-for-like cells. Reject savings accompanied by lost evidence, missed tasks, disclosure, wrong-tab effects or more false successes. Revert the individual optimization and retain the accounting trail.
