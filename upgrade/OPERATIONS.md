# Operations, recovery and release ownership

[Plan](../upgradeplan.md) · [Detailed package checklist](TOOL_AND_PACKAGE_PLAN.md)

## Data and upgrade safety

- Inventory config schema, session transcripts, inbox offsets, grant store, memory, task journal, usage counters, skills, profile directory and backup format. Tag every persistent record with its schema generation and owner scope. Keep transient desktop handles and secret input out of backups.
- Before migration, quiesce writers, take a versioned encrypted backup and restore it to a disposable directory. Verify counts, hashes and file permissions. Test corrupt config, missing key, old schema and interrupted migration. Keep the original readable until validation passes. Migrate into a new generation, flush and switch atomically. Permit restart of an incomplete migration without repeating effects.
- During downgrade, stop new dispatches, reconcile in-flight effects and retain charged attempts. Restore a compatible binary, config and state generation together. Invalidate stale grants, session handles, callbacks and scheduled work. Avoid rolling back deduplication state past an external effect. If reconciliation is impossible, preserve unknown status and require operator review.
- For memory, require provenance, scope and expiry. Test correction, forgetting and removal from derived summaries and retrieval indexes. Separate external document content from owner instructions. Test backup retention and disclose what cannot be erased immediately.

## Failure drills

| Fault | Expected response | Evidence before enabling |
|---|---|---|
| Telegram approval appears dead | Correlate prompt, callback receipt, actor match, request lookup, decision, expiry and UI edit. Acknowledge delivery promptly. Expire old keyboards and distinguish transport failure from a denied grant. | Duplicate tap, delayed update, restarted daemon and wrong sender produce at most one authorized dispatch. |
| Two pollers or a restart during work | Single active instance per data directory. Stop intake, cancel children, drain writers with deadline, record pending effects. | Restart while waiting for approval, after click and before reply. No repeated external effects. |
| Provider outage or partial stream | Classify rate limit, transient network, auth, refusal, malformed response and context overflow. Bound retries and cooldown. Match fallback capabilities and data-sharing policy. | No execution of a partial tool call. Account for every attempt. Never silently route private content to a new provider. |
| Low disk, corrupt journal or read-only storage | Stop mutations when durable intent cannot be recorded. Preserve last valid state and expose bounded diagnostics. | Fill a test volume, truncate final record, restore and reconcile. No silent reset of budget or permissions. |
| Memory or file-descriptor growth | Bound queues, goroutines, traces, browser contexts, helper children and MCP sessions. Close on cancellation. | Compare warm baseline to soak and post-idle values. Record orphan counts and shutdown duration. |
| Repeated self-heal or review failure | Limit attempts per failure signature. Propose a reviewed change on a separate branch. Keep the last passing release available. | Recurrent failure opens a diagnostic and stops automation. Tests alone cannot promote an unexercised caller. |
| Scheduled task missed during downtime | Persist timezone, next occurrence, owner, deadline and deduplication key. Define skip or catch-up per task. | Test DST, clock jumps, sleep and restart. No burst of repeated notifications or expired approvals. |

## Operational dashboard

Expose per-version totals for requested, started, verified, blocked, failed, cancelled, waiting and unknown tasks. Preserve one current status per task and an ordered timeline. Count false success from independently checked fixtures. Show provider attempts, tool rounds, cache usage, headroom, spend, queue depth, latency, active children and redaction failures. Use bounded labels. Avoid private URLs, raw paths, message bodies, secrets and screen contents.

## Rollout sequence

Start with recording-only outcome comparison that cannot dispatch a second action. Enable one managed browser profile for one test owner. Expand to the first supported desktop, then the second compositor, then background tasks. Keep per-adapter switches. Stop immediately for unauthorized access, secret exposure, wrong destination or duplicate effects. Disable the affected capability, preserve sanitized evidence and roll back if shared state is affected. Run the failed fixture and adjacent denial cases before resuming.

Attach a release record with candidate SHA, binary digest, dependency versions, test environment, required and optional skips, measured costs, remaining defects, restore evidence, supported capability matrix and operator sign-off. Use [acceptance gates](ACCEPTANCE.md) for 24-hour and 72-hour stages.
