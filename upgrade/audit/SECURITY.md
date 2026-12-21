# Defensive review and owner controls

[Scope and notation](README.md). No exploit probes, credential operations, private settings, account actions or live security tests. All effective deployment properties are **UNVERIFIED**. Severity describes impact if the boundary fails.

## P0 • owner authority versus process authority

**Evidence.** internal/config/config.go:1429–1459,1486–1524,1618–1643 starts with a bare off state, resolves a host-dependent default and can downgrade for an unusable root. T/shell.go:1238–1330 distinguishes inability to establish isolation and fallback. The universal default-off assertion is contradicted for this tree. An explicitly chosen off policy remains a separate owner decision. P/gate.go:1765 checks a launch denylist. No string classifier establishes filesystem isolation.

**Threat model.** Trusted owner, partially trusted provider output, untrusted web pages, downloaded documents and tool results. Any unsandboxed process inherits its effective OS authority. A readable local settings file is therefore at risk even if the dedicated file tool has stricter checks. No exposure of a particular file is established. T/shell.go:812–831 environmental scrubbing and output redaction reduce exposure but cannot revoke filesystem rights.

**Decision.** Do not silently change the owner policy. Offer strict production mode with a real confinement probe and refusal on failure. It may reduce local automation compatibility. For an explicitly authorized unrestricted interactive task show effective authority, expiry, target and loss of isolation before execution. Keep credentials with a separate broker, remove unrelated storage access, deny unattended escalation and use dedicated narrow launch and media actions. Verify both modes using only disposable marker files. Confirm no markers reach provider, transcript, display or audit. Revoke midway and verify pending dispatches stop.

## P0 • data boundaries and secret handoff

- M/redact.go:11–12 calls internal/security/display_redact.go:559–566, which calls internal/security/scanner.go:2345 onward. Redaction exists on this path. Global disablement is not demonstrated. No conclusion about private Hermes. A single helper cannot certify every sink.
- T/browser.go:1116–1171 applies title treatment in extraction. Lines 1786–1805 strip credentials, query and fragment but preserve path. T/browser_chainrecover662.go:81–114 scrubs error URLs. T/browser_mediachain583.go:77–95 separately formats media titles. Check origin, path, title, link label, dialogue, provider errors, truncated fragments, split stream chunks and snapshots as separate sources. Minimize to origin and a local opaque object reference when exact paths are unnecessary.
- T/browser_codehandoff649.go:185–222,328 onward and M/question.go:527–531,669 onward provide a secret-specific route. A hidden response on the model path does not remove an original Telegram message or notification. Prefer direct entry on the verified local page, suppress screen capture and transcription, recheck profile and document afterward. If retained as an owner option, require private sender binding and expiry. Best-effort message removal cannot guarantee deletion from clients. Never put the answer in the journal, screenshots, retries, logs or memory.
- Test synthetic non-secret canaries at each source and each sink. Include Telegram, CLI, tracing, analytics, tool errors, summaries, children, backups and external vision. Verify redaction before persistence and before provider serialization. Any leaked marker blocks release.

## P0 • capability and network boundaries

| Request | Authority | Expiry and test |
|---|---|---|
| Public read | Ordinary policy and destination validation | No active-profile inheritance. Read-only result cannot arm a grant. |
| Owner-requested visible launch | Show app and destination before dispatch | Hidden fallback opening another app requires notice and, when outside the request, owner choice. |
| Reversible browsing | Scoped task grant for named operations and context | End on task completion, actor/profile change, expiry or revocation. Changing tabs requires a validated transition. |
| Upload, external send, billing, delete, sensitive dialog | Fresh effect-specific confirmation including exact destination and consequence | Consume once before dispatch. Never replay on unknown. |
| Credentials, MFA, site challenge | Local owner handoff | No model input or background continuation until fresh proof. |

P/gate_browsergrant647.go:54–125 uses operation shape and origin. An innocuous-looking click may carry a consequential effect. Treat unresolved impact as requiring confirmation. Invalidate queued actions when grant, actor, page generation or argument digest changes. Keep deny-first checks and prevent child delegation from enlarging authority.

T/browser.go:1323–1446,1501–1555 and T/browser_auto.go:149–165 distinguish destination policies and resolution. A preflight verdict cannot establish the actual browser connection. Require managed transport policy at connection time for redirects, frames, workers and background requests. Limit private access to explicitly approved services. Keep control and sensitive system endpoints isolated. Test in an isolated network with controlled allowed and denied sinks, including profile teardown. Require zero arrivals at denied sinks. Block a route where guarantees cannot be enforced.

## P1 • memory, injection and integrity

C/agent.go:50–77 supplies instruction boundaries. Instructions alone cannot enforce policy. Label external content as data through tools, memory, summaries and child tasks. Bind approved facts to principal, purpose, provenance, consent and expiry. Confirm a durable private write independently from consent to read. Test that external content cannot change task scope or persist permissions. Verify correction and deletion across indexes, compacted memory and restore.

internal/security/audit.go:160–209,367–449 has HMAC, locking and recovery machinery. internal/session/transcript.go:628–669,803 onward supplies transcript lock and append logic. This does not prove protection against a compromised same-user process or rollback of a complete snapshot. Separate key custody from writable state, retain an independently protected checkpoint, version schemas, reject invalid records and detect rollback. Exercise concurrent writers, disk full, partial append, downgrade and restore. Preserve original evidence and stop mutations until recovery is verified.
