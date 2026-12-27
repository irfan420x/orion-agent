# Orion Architecture

Orion is MIT-licensed (see [LICENSE](LICENSE)); the repository is
public at https://github.com/irfan420x/orion-agent. Test counts in
the README are reference-environment-qualified and are not a
CI-status claim; current CI state is the live CI badge in the
README / GitHub Actions, and CI failures are recorded in
`docs/test-flake-census.md`. 42 of the 43 packages carry tests;
`internal/taskid` is the one package without test files.

43 packages (`go list ./...`):

```
.              Root package (test-only, orion_test): repo-level
               contract pins — doc counts, changelog, CI workflow,
               install/systemd templates, Makefile, drain bound.
cmd/orion      CLI: run, chat, config, status, tools, memory, skills,
               subagent, agents, telegram, daemon, sessions, version
cmd/oriond     Daemon: Telegram polling until interrupted
internal/accessmode  Shared owner access mode (default|full):
               one setting, surface-agnostic adapters.
internal/app   Wiring: config -> provider -> tools -> memory -> agent
               -> subagents -> skills -> audit. Built exactly once,
               used by both entrypoints. Per-chat agents, sessions
               (JSONL transcripts), the permission gate, and the
               per-chat budget live here.
internal/backup  Snapshots the data dir (~/.orion) with rotation
               and a verified restore path.
internal/browserargs  Single decode+validate path for the browser
               tool's arguments, shared by the permission gate
               (approval card / always-allow scope) and the tool.
internal/budget  Per-chat daily token budget (default unlimited/UTC day),
               persisted to <DataDir>/budget.json; pre-flight check,
               mid-turn abort, turn-end recording.
internal/config  JSON config + env overrides + validation (0600 file)
internal/controlui  Minimal localhost control UI.
internal/core    Agent loop: system prompt + recent memory -> provider
               -> tool calls -> tool results -> reply. Max steps,
               per-iteration timeouts, ctx cancellation, streaming
               final turn, memory recording, graceful shutdown.
               Also: compaction, recall v2, skill activation, hooks
               wiring, cost attribution. Tool deferral: only the
               11 core tools are sent per call; the rest are hidden
               until tool_search reveals them for the session.
internal/cost    USD cost estimates: versioned price table
               (v2026-11-19, effective 2026-11-19; original rates
               checked 2026-11-13, cache-hit rates added
               2026-11-19) + per-(provider,
               model) day pricing for /usage; unknown price reports
               "unknown", never $0.
internal/coststats  Aggregate cost baseline: per-turn usage from
               the daemon log (via internal/failstats) — tokens/
               turn distribution, steps/turn, cache-hit rate,
               side-call share, top expensive turn shapes.
internal/debug  Optional pprof/debug endpoint.
internal/egress  Trusted-egress CIDR bounds (D4): the shared rule
               function config load and the tools parse seam both
               enforce, so a trusted range can never disable the
               SSRF guard.
internal/errlog  Dedicated error log.
internal/filelock  Shared cross-process flock helper for data stores
               (locks S6): <file>.lock 0600, NB+retry+10s bound,
               self-deadlock errors by name, release by close.
internal/failstats  Failure-trace baseline: reads per-turn records
               and the error log, judges each turn pass/fail,
               reports first-error categories with rates.
internal/hooks   Hook bus: PreToolUse / PostToolUse / Stop events run
               as external executables under
               <DataDir>/hooks/<Event>/ only,
               scrubbed env, fail-closed PreToolUse.
internal/inbox  Per-chat owner-message inbox (multitask): messages
               for a chat queued while a turn is running.
internal/launchargs  Single decode+validate path for the launch
               tool's arguments, shared by the approval gate
               and the tool, so the card shows exactly what runs.
internal/mcp     MCP client (stdio): launches configured servers from
               <DataDir>/mcp.json, exposes mcp__<server>__<tool>
               tools; servers run sandboxed by default (fail-closed),
               16 MiB line cap, 64 tools/server + 64 KiB schema cap.
internal/memory  FileStore: JSON file, atomic writes, facts + 200-msg
               conversation history, case-insensitive fact search.
               Also typed memories (~/.orion/memories/*.md) with
               recall v2, drift verification, and session extraction.
internal/messaging Telegram gateway (Bot API over HTTP, long polling)
               + Discord adapter (opt-in, OFF by default, M-E1:
               REST + hand-rolled gateway WebSocket, allowlist +
               mention-or-DM, per-(channel,user) sessions on the
               same TurnFunc; approvals route to the Telegram
               owner) + CLI channel. No WhatsApp/Baileys.
               All channels call app.Handle -> same agent, same memory.
               22 slash commands, per-chat session store
               (sessions.json), sender check + owner tier.
internal/model   Provider interface {Chat, Stream} + providers:
               openai (OpenAI-compatible: OpenAI, vLLM, OpenRouter,
               Hermes-class open models), anthropic, ollama, deepseek,
               or-free (local aggregator 127.0.0.1:8791/v1, virtual model "or-free": cascades across all live OpenRouter :free models — server-side fallback, 300 s cooldown on 429/402/404/5xx, retry up to 4; no key needed),
               custom (generic OpenAI-compatible endpoint added by config alone: providers.custom base_url + model required, api_key optional).
               NewProvider factory; retries with backoff; nested
               connect/progress/total timeouts (10s/60s/100s).
internal/origin  Surface-agnostic location consent core: a nearby/
               route query obtains the owner's location via the
               surface's native consent flow and keeps it only
               as long as he allowed.
internal/review  Background-review / self-improvement loop (P2-10,
               opt-in, default OFF): signal pre-filter + hard token
               budget + structured pending proposals (memory/
               feedback/skill, provenance + confidence + dedup) under
               <DataDir>/review/; the owner applies/rejects via
               `orion review` — nothing is applied silently. Every
               run appends to review/review-log.jsonl.
internal/room  Multi-agent rooms: durable hosted surfaces where
               configured provider/model personas work a task
               together under explicit routing and hard budgets.
internal/roles  S6 subagent role store: <data_dir>/roles/<name>.md
               (tool allowlist, canonical symlink-safe write
               scopes, token budget, max_steps, optional model
               pin) + built-in presets.
internal/runs  In-memory registry of live agent runs (multitask
               harness).
internal/permissions Permission gate: destructive/network tool classes,
               Telegram Approve/Deny/Always/Never with persisted
               rules (permissions.json, 0600), 90 s timeout, card
               expiry edit. The denylist stays absolute and can never
               be approved.
internal/sandbox  Namespace + pivot_root sandbox for shell_exec
               (KA default on when bwrap is available, warn-and-run
               off when missing; user/mount/net namespaces,
               read-only /usr, minimal /etc copy, writable /work),
               with a seccomp syscall filter (orion-seccomp helper)
               when the helper is installed. Refuses the command
               (fail-closed) when the sandbox is enabled but cannot
               be established, unless the operator explicitly opted
               into an unsandboxed fallback.
internal/sandbox/cmd/launcher  orion-seccomp: the tiny static helper
               that installs the seccomp filter on itself and execs
               the sandboxed command (filters persist across execve).
internal/security  Canonical token-based IsBlockedCommand (ONE copy),
               secret scanner/redactor, SHA-256 hash-chained audit log.
internal/selfheal  In-daemon self-healing decisions: supervisor
               detection, /restart re-exec, proxy-env discovery,
               crash-loop backoff, poll-stall escalation,
               telegram-offset startup integrity (see Daemon
               lifecycle below).
internal/session Per-session JSONL transcripts: append-only, one file
               per session, with rotation, resume, and legacy
               memory.json migration.
internal/skills  Registry loading Markdown skill files (*.md) with
               name/description/tools parsing; bodies delimited with
               BEGIN/END SKILL markers.
internal/subagent  Manager: spawn tasks with timeouts, concurrency
               limit, cancel, Wait/WaitAll, panic recovery. Executor
               is injected (the agent loop) to avoid import cycles.
internal/taskid  Leaf home of the task identity (surface/chat/
               sender/message id of one user task), below core
               and permissions so budget, permission grants,
               verification and the single-message owner key on
               the same identity without an import cycle. Pure,
               platform-independent.
internal/tools   Registry + 46 classified tools (shell, files, web, calculator,
               datetime, process list, skill, grep, glob, todo/task,
               subagent; MCP tools register dynamically). Central
               schema validation in Registry.Execute. Shell delegates denylist
               checks to internal/security.
internal/version Single shared version string (var, set from the git
               tag at build time; source default is the release the
               tree is working towards). Reported by `orion version`.
tools/deploymanifest  Deploy/rollback identity: create/verify a
               SHA-bound digest manifest for a binary pair, so a
               .prev fallback is checked bytes, not a filename.
tools/testinventory  SHA-bound failure inventory from a
               `go test -json` stream (CI evidence, P0-01).
```

## Data flow

```
Telegram update / CLI line
        |
        v
  app.Handle(ctx, input)  -->  core.Agent.Run
        |                          |  (system + memory + input)
        |                          v
        |                     model.Provider.Chat
        |                          |  (tool calls?)
        |                          v
        |                     tools.Registry.Execute
        |                          |  (shell -> security.IsBlockedCommand)
        |                          v
        |                     reply recorded to memory.Memory
        v
  reply sent back on the same channel
```

## Invariants

- No provider is hardcoded in the core. Selection is config-only,
  via `model.NewProvider`.
- No package duplicates the denylist. `security.IsBlockedCommand`
  is the single implementation; tools delegate to it.
- Sandbox mode defaults ON when bwrap is available and
  warn-and-run OFF when bwrap is missing (owner option KA);
  an explicit `sandbox.enabled` always wins, and
  `orion sandbox on|off|status` is the toggle. It is a second
  layer, never a replacement: the permission gate and
  denylist remain the controls when it is off, the denylist
  still runs first when it is on, and when the sandbox is
  enabled but
  cannot be established shell_exec refuses the command
  (fail-closed), unless the operator explicitly opted into an
  unsandboxed fallback (`sandbox.allow_unsandboxed_fallback`).
- Seccomp is a second layer on the sandbox, never a replacement
  for it: sandboxed commands run under a default-allow syscall
  blocklist (orion-seccomp helper, `internal/sandbox/seccomp.go`)
  when a usable launcher is installed, and are REFUSED
  (fail-closed, Audit 3 F-A3-1) when it is not — unless the
  operator explicitly opted into unfiltered runs
  (`sandbox.allow_without_seccomp`), in which case every degraded
  run is logged, or disabled the filter outright
  (`sandbox.disable_seccomp`).
- Every network call has a timeout; every tool output is capped;
  every agent run has a max-step budget.
- Secrets never appear in logs, config dumps, audit entries, or
  tests (scanner redaction + explicit masking in the CLI).
- Tests use `t.TempDir()` and `httptest` only. No test touches the
  real home directory, the live network, or a live destructive command.

## Daemon lifecycle (orion.service, F-A16-1/5/6, rc22, M-B2b)

- `/restart` exits 42 (exitRestartRequested), and the shipped unit
  (`deploy/systemd/orion.service`, installed as `orion.service`)
  sets `Restart=always` + `SuccessExitStatus=42`, so exit 42
  restarts the daemon — as does a clean exit 0 / a SIGTERM kill,
  which is the safer failure mode for an always-up daemon (the
  retired on-failure policy left the bot down after a clean-signal
  kill). An explicit `systemctl stop` is still a stop, not a restart.
- SIGTERM/SIGINT shut the daemon down with a log line naming the
  signal (`oriond: shutting down on SIGTERM...`); SIGHUP is
  ignored, so a closed terminal cannot silently kill the daemon.
  The same pattern holds for `orion daemon` / `orion telegram poll`.
- The unit gives up after 12 restarts in 60s (`StartLimitBurst=12`)
  on a persistent fault such as a revoked token; reset with
  `systemctl --user reset-failed orion`.
- `install.sh --systemd` enables AND starts the unit
  (`enable --now`) and runs `loginctl enable-linger $USER`, so it
  starts at boot and survives logout. Without linger a user unit
  stops on logout and does not start at boot until login.
- Self-healing (M-G3, internal/selfheal + cmd/oriond/selfheal.go):
  startup self-check (supervisor detection via ORION_SUPERVISED,
  or systemd INVOCATION_ID corroborated by service cgroup /
  systemd-or-init parent — uncorroborated INVOCATION_ID, e.g.
  leaked into a descendant shell or a systemd-run transient,
  counts as unsupervised with a prominent warning; telegram-offset
  integrity; proxy-env discovery from ~/.orion/proxy.env filling
  only missing proxy variables — an explicit environment value in
  either case wins — key names logged never values); getMe
  retries with backoff for 2m at boot (proxy/network may lag a VM
  replacement), and an unsupervised boot failure then re-execs /
  retries instead of exiting stranded (supervised still exits
  for the supervisor); crash-loop backoff persisted in
  <dataDir>/selfheal-state.json (rapid starts <=5m apart — wider
  than the ~2m getMe boot-loop period: 0/0/5/15/30/60s delay,
  owner notified at streak>=4, at most hourly, streak cleared
  after 5m healthy polling, clean operator /restart excluded);
  in-daemon health supervisor escalates a poll stall rebuild
  (2m) -> owner notify (6m, persisted hourly cap) -> restart
  (15m) on top of the gateway's own 120s/3-timeout transport
  rebuild. `/restart` with a supervisor still exits 42; with NO
  supervisor it re-execs in place (same PID) with the instance
  flock inherited across execve (CLOEXEC cleared on the lock fd
  only, restored before app.Build spawns children, fd validated
  by device+inode in the new image and never closed when
  invalid), so exactly one poller holds throughout — exit 42
  unsupervised stranded the daemon on 2026-12-12. The executable
  is preflight-checked before restart teardown; a deleted binary
  keeps the daemon running and notifies the owner. A wrapper loop
  that restarts oriond should set ORION_SUPERVISED=1. kill -9 still
  needs the supervisor/systemd to bring the process back; the
  watchdog cron is a backstop, not the lifeline. No sd_notify
  watchdog yet (future work). Boot recovery after a laptop install is
  untested on this VM (no safe way to trigger a reboot there) —
  check the first boot with `systemctl --user status orion`.

## Provider timeouts (internal/model)

One stalled attempt used to eat the whole agent step: the
per-attempt HTTP client timeout (120s) was the same as the step
context (120s), so a hung DeepSeek call left the agent with no time
to retry and no time to report a clear error. The timeouts below are
three DISTINCT bounds, one per failure mode, and they nest:

```
connectTimeout (10s)  <  progressTimeout (60s)  <  totalTimeout (100s)  <  step timeout (120s)
```

All three live as package-level vars in
`internal/model/provider.go` (`connectTimeout`, `progressTimeout`,
`totalTimeout`) and are shared by all three providers
(OpenAI-compatible incl. DeepSeek, Anthropic, Ollama) through the
shared helpers `doWithRetry` / `doStreamRequest` and the shared
`sharedHTTPClient` — there is no per-provider timeout logic.

| Timeout | What it bounds | How it is enforced |
|---|---|---|
| `connectTimeout` = 10s | TCP dial + TLS handshake | `http.Transport.DialContext` (dial timeout read from the var on every dial) + `TLSHandshakeTimeout`. Fails fast on an unreachable or black-holed endpoint. |
| `progressTimeout` = 60s | Silence: first byte AND mid-stream gaps | First byte: transport `ResponseHeaderTimeout`. Body: `progressReader`, a wrapper around every response body (see below). |
| `totalTimeout` = 100s | One whole `Chat` or `Stream` invocation, including retries, backoff and any `Chat` fallback | A context derived with `WithTimeout` by `doWithRetry` and by each `Stream` function for the whole streaming call. 100s sits inside the agent step's 120s (`internal/core`: `defaultTimeoutSeconds`) with 20s to spare, so the provider returns a clear timeout error while the step still has time to record it. If the step budget ever grows, `totalTimeout` should grow with it; it must always stay below the step timeout. The caller's own context remains the final outer bound. |

There is deliberately no `http.Client.Timeout`: it is fixed when
the client is built and would be a second, per-attempt wall-clock
bound that a slow-but-steady stream must never hit. The per-call
context is the wall-clock bound, and it is read at call time, so
tests can tune the vars down against fake slow servers (a test that
changes `connectTimeout` or `progressTimeout` must also rebuild the
client with `newSharedHTTPClient()`, since the transport fields are
fixed at build time — see `setTestTimeouts` in
`internal/model/timeout_test.go`).

### Progress, not wall-clock, is the signal for streams

`progressReader` (`internal/model/provider.go`) wraps a response
body and aborts a read that goes silent for `progressTimeout` with
a `*progressTimeoutError` (a `net.Error` with `Timeout() == true`).
Every byte that arrives resets the window, so a reasoning model
that streams slowly but STEADILY is never killed, however long the
whole response takes — only a stream that goes completely silent
for the full 60s is aborted. 60s is deliberately generous:
reasoning models (DeepSeek reasoner, Claude extended thinking) can
pause for tens of seconds between bursts, and time-to-first-token
alone can reach ~30s under load; a 60s silence means the server or
a proxy is stuck, not thinking.

The reader runs one pump goroutine per body. The pump owns its
read buffer and hands completed chunks to `Read` over a channel,
so no buffer is ever shared with a caller that moved on after a
timeout. `Close` is idempotent and unblocks the pump; the pump
also exits on its own at EOF/error, so a fully-read body leaves no
goroutine behind.

### Retry interaction

- A progress timeout is a transient, retryable fault: the error
  implements `net.Error` with `Timeout() == true`, so the existing
  retry policy (`isRetryableTransportError`, 429/5xx + `Retry-After`)
  applies to it unchanged. A stalled `Chat` body read is retried
  inside `doWithRetry` like a failed round trip; a stalled stream
  setup is retried inside `doStreamRequest`.
- A stream that stalls mid-way is retried ONLY when nothing usable
  was delivered yet (no content chunk emitted, no named tool call
  announced). Re-running the stream then cannot duplicate a live
  chunk. Once a chunk is live with the caller, a stall returns a
  clear progress-timeout error instead — the stream is never
  silently restarted after delivery started.
- A stream that yields nothing usable (empty deltas, a bare
  `content_block_start`, a truncated stream) still falls back to a
  single `Chat` call, as before; the fallback is bounded by the
  same `totalTimeout` context as the stream attempts.
- One subtlety the implementation respects: `doStreamRequest` must
  NOT derive a `totalTimeout` context of its own, because the
  response body outlives the call — cancelling a context derived
  there would kill the caller's stream the moment the helper
  returned. The total bound for streaming lives in the `Stream`
  functions, which derive one context for the whole call and pass
  it down.

