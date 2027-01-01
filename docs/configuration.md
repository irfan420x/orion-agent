# ⚙️ Configuration

> Every config key, size caps, debug endpoint, and the localhost control UI.
> Back to [README](../README.md).

## Configuration

`~/.orion/config.json` (0600). Provider selection lives here only:

```json
{
  "default_provider": "ollama",
  "providers": {
    "openai":    { "name": "openai",    "api_key": "", "model": "gpt-4o-mini" },
    "deepseek":  { "name": "deepseek",  "api_key": "", "base_url": "https://api.deepseek.com/v1", "model": "deepseek-flash" },
    "anthropic": { "name": "anthropic", "api_key": "", "model": "claude-sonnet-4-5" },
    "ollama":    { "name": "ollama",    "base_url": "http://localhost:11434", "model": "llama3.1" }
  },
  // Any other OpenAI-compatible endpoint can be added by config alone
  // as the single "custom" provider (base_url and model required,
  // api_key optional — omit it for a local endpoint):
  //   "custom": { "name": "custom", "base_url": "http://127.0.0.1:8791/v1", "model": "or-free" }
  // then set "default_provider": "custom" (or list "custom" in
  // "fallback_providers"). An incomplete custom entry fails config load.
  // Any provider may carry several keys: "api_key" first, then
  // "api_keys": ["key-two", "key-three"] in order. An auth
  // (401/403) or rate-limit (429) rejection retries the same
  // request with the next key (one attempt per key, rotation
  // logged by key index only) before provider fallback is
  // considered; other errors never rotate. Either field alone
  // is complete, keyless providers (or-free, custom without a
  // key, ollama) are unaffected, and `orion config show`
  // reports only the key count.
  // Native free-pool router (M-H4, openrouter only, OFF unless
  // enabled): instead of one pinned model, Orion discovers
  // OpenRouter's live free pool from its catalog and rotates
  // across verifiably 0/0-priced, tool-capable models by learned
  // health (success/tool success/latency) with cooldowns. Within
  // a turn Orion prefers the previous successful model if still
  // eligible. /usage shows each catalog model's cache hit rate
  // over covered prompt tokens and coverage over all prompt tokens
  // (including estimates). Missing splits show as unknown. These
  // counters belong to the active router and reset on restart.
  // The pinned "model" is NOT a fallback while the pool is on: an
  // empty/exhausted/cooled pool or a catalog failure is an
  // error, never a paid call — and pool failures do NOT fail
  // over to another provider in the fallback chain either, so
  // a pool turn either runs on a catalog-verified free model
  // or fails. An explicit model pin (a /model switch to a
  // different model, a per-chat pin, a cron override, a room
  // member) bypasses the pool; a global or per-chat pin
  // persists pool-off with the pin, so it survives restarts
  // and bare provider switches (re-enable by editing
  // free_pool.enabled back to true). A bare per-chat pool
  // route persists no model, so it stays on the pool even
  // after the configured model changes. Internal catalog /
  // chat / stream timeouts are pool failures too — they never
  // fail over to a paid provider. Per-model stats show in
  // /usage while the pool is on. Defaults: max_attempts 0 (all ranked models)
  // (1-8 distinct models per call; credential rotation inside
  // an attempt can add one request per key, so worst case is
  // max_attempts x keys + catalog fetches, hard-capped at 32
  // total HTTP requests per call), refresh_seconds 600
  // (60-3600), cooldown_seconds 300 (10-3600), require_tools
  // true. Requires an openrouter api_key:
  //   "openrouter": { "name": "openrouter", "api_key": "...",
  //     "model": "meta/muse-ember-1.1:free",
  //     "free_pool": { "enabled": true } }
  // Image generation (off unless this section is present): name a
  // configured provider + an image model; the provider's base URL and
  // API key pool are reused for its /images/generations endpoint.
  // Optional "base_url" overrides the endpoint (e.g. a local
  // OpenAI-compatible image service, keyless) and "output_dir"
  // overrides ~/Pictures/orion-generated.
  //   "image_generation": { "provider": "openai", "model": "gpt-image-1" },
  // Text-to-speech (OFF unless "enabled": true — an absent
  // section or absent enabled field means off). The default
  // backend is "indic": Indic Tiny TTS Bengali, a local ONNX
  // model (24 kHz mono WAV, voices "female"/"male") run by the
  // Python at "python" (default ~/.orion/tts-venv/bin/python,
  // needs onnxruntime+numpy) against "model_dir" (default
  // ~/.orion/models/indic-tiny-tts-bengali). "flite" selects
  // ffmpeg's flite filter as an emergency fallback; "local"
  // with "command" runs a custom argv template with
  // {textfile}/{output}/{voice} placeholders (text also fed on
  // stdin). WAV files land under ~/Music/orion-generated
  // unless "output_dir" says otherwise.
  //   "text_to_speech": {"enabled": false, "backend": "indic", "voice": "female"},
  // Speech-to-text voice input (OFF unless "enabled": true — an
  // absent section or absent enabled field means off, and voice
  // notes then get the honest cannot-process reply with zero
  // requests). When enabled, Telegram voice notes and audio
  // files (max 10 min / 20 MiB) are transcribed by Groq Whisper
  // "whisper-large-v3" (the default model) over the
  // OpenAI-compatible endpoint and run as turns marked as voice
  // transcripts. "language" defaults to "bn" (Whisper
  // auto-detection misreads Bengali as Hindi, so Bengali is
  // forced unless you opt out); "auto" omits the language
  // parameter and lets the endpoint detect the spoken language
  // (Bengali, English, ...); an explicit code such as "bn" or
  // "en" forces that language. "base_url" may point at another
  // OpenAI-compatible transcription endpoint (keyless local
  // services allowed). The api_key is masked in config show.
  //   "speech_to_text": {"enabled": true, "api_key": "...", "model": "whisper-large-v3", "language": "bn"},
  // Browser (off unless this section is present): an empty section
  // enables the one-shot headless Chromium tool (binary
  // auto-discovered in PATH). Optional "binary" names the
  // executable; "no_sandbox": true adds --no-sandbox for hosts
  // where Chromium's sandbox cannot start.
  //   "browser": {},
  // Existing-session control is a SEPARATE opt-in (the operator's
  // logged-in Firefox; headless above never grants it). Add
  // "enabled": false at the browser level for session-only
  // operation (headless extract off):
  //   "browser": {"session": {"enabled": true}},
  // Start Firefox with --remote-debugging-port 9222 (WebDriver
  // BiDi; optional "firefox_bidi_port" overrides 9222). Actions
  // are navigate/snapshot/click/type/scroll on the first tab
  // only — no session screenshot, Chromium CDP session, or engine/tab
  // selection. action "auto" takes a public http/https URL and
  // tries in order: one-shot headless extract, the Firefox session
  // (when enabled), then a real browser window through the launch
  // chain; it is a session-class action (prompts every time) and
  // names every mode it tried in its failure. Loopback only. In
  // full access (access_mode "full") only, a refused BiDi dial
  // auto-launches the real Firefox with --remote-debugging-port
  // on the same profile, waits for the port and retries once;
  // default access never launches Firefox, and Firefox already
  // running without the port cannot be driven (navigate then
  // falls back to opening the URL through the launch chain).
  // Orion never closes or kills Firefox. Every session action prompts for approval
  // (an "always allow" rule never covers it; the snapshot card
  // names the current Firefox tab, whose host the gate cannot
  // know, while click/type/scroll cards name the origin being
  // approved (type also shows the exact value): snapshot returns
  // an Origin line, click/type/scroll require it back as
  // expect_origin, and the tool re-checks the tab is still that
  // origin immediately before acting, so a tab that has moved
  // to another site is refused — origin binds scheme/host/port,
  // not which account on that origin is signed in), session
  // navigate is public https only, and
  // navigate/click/type requests are intercepted so redirects or form
  // posts to loopback/private targets fail in-browser.
  // Residual risk, stated plainly: DNS rebinding (the browser
  // re-resolves after our check; interception validates each
  // request host, but a rebinding host can answer differently to
  // the browser); snapshot text is untrusted page content (a
  // prompt-injection carrier, never instructions); non-field
  // page text is returned as-is, so a page displaying a secret
  // in DOM text shows it in snapshot (redaction covers field
  // values, not rendered text; detectable credential-field pages
  // are refused for click/type; type never submits, click submits); click can trigger logged-in actions on
  // that site and delayed page JS after teardown is outside
  // interception; BiDi port 9222, while Firefox runs with it
  // open, is drivable by any local process; poisoned/hostile
  // teardown blanks the tab rather than releasing blocked
  // requests (visible, fail-closed), and a first private request
  // timed exactly in the intercept-removal window may reach its
  // target before blanking aborts it; guard ambiguity fails
  // closed only where detectable, so cross-origin iframes or
  // hyphenated custom elements without an open shadow root can
  // make click/type refuse / snapshot withhold on innocent pages,
  // while a closed shadow root on a non-custom host (div/span)
  // is undetectable from page script and defeats the secret /
  // credential guards (snapshot text may carry its editable
  // values; click/type may run beside a hidden credential field) —
  // closing that by construction would withhold every snapshot
  // and refuse every click/type, so it is a documented residual;
  // https-only binds the initial navigate target only (http/ws
  // subresource or http link/form downgrade to a public host is
  // not blocked); page script can still open a file picker from
  // a click handler (direct/label file-input clicks are
  // refused); NAT64 local-use 64:ff9b:1::/48 and Teredo
  // 2001::/32 are allowed by the address guard; teardown/flood
  // verdicts fail innocent public requests fast, an overflowed
  // non-blocked intercept event poisons teardown and blanks the
  // tab, and extension subresources (moz-extension:) are
  // blocked during intercepted navigate/click/type.
  // Background review (OFF unless "enabled": true): `orion review
  // run` reviews a finished CLI session and stores structured
  // PENDING proposals (memory/feedback/skill) under
  // <data_dir>/review/ — nothing is ever applied silently; the
  // owner approves with `orion review apply <id>`. token_budget is
  // a hard per-review cap (prompt estimate + max_tokens), min_turns
  // the minimum user turns, and a deterministic signal pre-filter
  // skips the model call entirely when a session holds nothing
  // durable. Every run is recorded in review/review-log.jsonl.
  //   "background_review": {"enabled": true, "token_budget": 4000, "min_turns": 3},
  // Side-call routing tier (M-H5; absent = mechanical sub-tasks
  // run on the main model with no cheap-tier validator — same
  // routing as before, though error-path metering, the config
  // show line and some error strings are new): name ONE configured
  // provider/model for the mechanical sub-tasks — memory selector,
  // session extraction, auto-compaction, /compress, background
  // review — and they run there first instead of at main-model
  // prices. The main turn never routes. Orion never picks a model
  // for you: the tier is only ever the provider/model named here
  // (a key-requiring provider needs its key configured, checked at
  // load). "model" empty = that provider's configured model;
  // naming the configured model (or omitting it) reuses the entry
  // as-is, free_pool included — so side calls can ride the native
  // free pool; naming a different model pins it for side calls
  // only and bypasses the pool. "tasks" limits routing to the
  // named sub-tasks (empty = all five; unlisted tasks stay on the
  // main model). A cheap result that is unparseable or
  // low-confidence (selector names only unknown memories,
  // extraction is prose not bullets, a summary fails the
  // preservation bar, review proposals are all low-confidence) or
  // a cheap-provider error escalates ONCE to the main model —
  // bounded, never a cascade; "escalate": false makes the cheap
  // result final. Naming the main provider/model itself is a
  // no-op (no validator, one main-model call). Unknown keys
  // inside side_calls are rejected at load, so a typo cannot
  // silently drop "tasks"/"escalate". Both attempts are metered
  // (turn log side= tag). Measure before/after with
  // `orion stats cost`: the side-call TOKEN share line is
  // computed over turns carrying the side= tag and is honest;
  // the USD estimate is not split by tier — side tokens fold
  // into the turn total and are priced at the main model's
  // rate, so dollars overstate cheap-tier spend and understate
  // the saving. Compare token share, not dollars.
  //   "side_calls": {"provider": "openrouter", "model": "vendor/cheap:free"},
  //   "side_calls": {"provider": "openrouter"},  // reuse entry + free pool
  //   "side_calls": {"provider": "ollama", "model": "tiny", "tasks": ["selector"], "escalate": true},
  // Aux vision (screenshot/ground on a text-only main model such
  // as or-free): the capture is taken first (sensitive-window
  // refusal still precedes it), then routed to this vision model,
  // whose text description is returned to the main model — image
  // bytes never reach the main model or history, and the aux
  // call's tokens count in the turn budget. Absent = auto-discovery
  // of an already-configured vision route (free-pool openrouter,
  // else a keyed deepseek-flash / Claude 4.5 / gpt-4o entry, else
  // an ollama vision entry); with no route at all, screenshot is
  // denied only the description (send_to_user still works) and
  // ground returns text elements only. The named model MUST
  // support image input. "model" empty = that provider's
  // configured model; naming a different model pins it and
  // bypasses that entry's free_pool for aux calls. Unknown keys
  // are rejected at load.
  //   "aux_vision": {"provider": "deepseek", "model": "deepseek-flash"},
  //   "aux_vision": {"provider": "openrouter", "model": "vendor/vision:free"},
  // Hybrid retrieval (OFF unless true; M-I2): typed-memory recall
  // fuses the selector leg with a local BM25 keyword leg over
  // memory bodies (pure Go, no embeddings/vector DB), protecting
  // exact names, codes and Bengali terms that live only in a
  // body and are invisible to the header-only selector. Fusion
  // is Reciprocal Rank Fusion; the injected-item cap is
  // unchanged, so token cost does not grow. When the selector
  // provider is unavailable, BM25 replaces the keyword fallback
  // outright. Golden-question measurement (24 memories, 24
  // questions, deterministic selector stand-in): recall@5
  // 0.583 current -> 0.917 hybrid (BM25 alone 0.938; see
  // internal/core/hybrid_golden_test.go for the honest reading).
  //   "hybrid_retrieval": true,
  // Multi-agent rooms (OFF unless "enabled": true; CLI-only, no
  // Telegram surface): `orion room create <id> --lead <provider>
  // --peer <name>=<provider>` hosts durable lead/peer/router
  // collaboration under <data_dir>/rooms (0600 metadata + JSONL
  // transcript, per-room hard token budget, per-agent step cap,
  // deterministic router, no tools, depth 1). `orion room say
  // <id> "..."` runs a round; @mention a peer to route to them.
  // A capped read-only memory snapshot is sent to every member's
  // provider, including peers on other providers.
  //   "rooms": {"enabled": true},
  // Discord channel (OFF unless "enabled": true — see "Discord
  // channel" below). Enabling requires token + a non-empty
  // allowed_user_ids (snowflake ids as strings); config load
  // refuses either omission. allowed_channel_ids optionally
  // restricts channels. The token is masked in config show.
  //   "discord": {"enabled": false, "token": "...",
  //     "allowed_user_ids": ["222222222222222222"],
  //     "allowed_channel_ids": []},
  "telegram_token": "",
  "telegram_allowed_chats": [],
  "telegram_owner_id": 0,
  "data_dir": "~/.orion",
  "max_steps": 40,
  "soft_step_budget": 8,
  "timeout_seconds": 120,
  "max_tool_result_bytes": 262144,
  "max_history_tokens": 0,
  "sandbox": { "root": "~/.orion/sandbox", "allow_network": false, "allow_without_seccomp": false }
}
```

`trusted_egress_cidrs` (top-level, empty by default) lists
deployment gateway/LAN ranges excepted from the
`web_fetch`/browser SSRF guard. Entries are bounds-checked at
load and out-of-bounds entries are **rejected** with an error
naming the rule: `/0` in either family (e.g. `0.0.0.0/0`),
loopback, cloud-metadata, broader than /8 (IPv4) or /16
(IPv6), `0.0.0.0/8`/`::/128`, link-local and multicast ranges
can never be trusted, so the knob cannot disable the guard.
Trusted ranges do not widen shell egress. See
[SECURITY.md](../SECURITY.md), "Egress and script execution".

`trusted_proxies` (top-level, empty by default) is the separate
operator declaration of proxies `web_fetch`/`web_search`/location
may use: hostname, `host:port`, IP, or CIDR entries (e.g.
`"127.0.0.1:3128"`). When a proxy is selected for a URL (e.g.
from `HTTPS_PROXY`) and is not declared here, the proxy path is
**refused** fail-closed with a named reason — a loopback/private
egress proxy must be declared explicitly or fetches through it
stop working. With no proxy selected, direct fetching is
unchanged. `/0`, wildcard and URL entries are rejected at load.
A declared proxy's own target resolution is trusted by
declaration. This is not `trusted_egress_cidrs`: those ranges
are fetchable targets, this list is trusted intermediaries.

`sandbox.spawn_task_budget` / `sandbox.spawn_task_ceiling` /
`sandbox.disable_spawn_task_limit` configure the Linux spawn
task limit (`RLIMIT_NPROC` via `prlimit`) for `shell_exec` and
`code_exec`: default budget 512 tasks over the measured per-UID
baseline, ceiling 2048 (0 means default). The keys apply even
when the sandbox is off; see SECURITY.md, "Limits".

Environment overrides: `ORION_PROVIDER`, `ORION_API_KEY`, `ORION_MODEL`,
`ORION_TELEGRAM_TOKEN`, `ORION_TELEGRAM_BASE_URL` (Bot API endpoint —
honoured by `oriond`, `orion daemon` and `orion telegram poll`), `ORION_DATA_DIR`, `ORION_SANDBOX` (`on`/`off`; an omitted `sandbox.enabled` defaults on when bwrap is available and warn-and-run off when bwrap is missing — toggle with `orion sandbox on|off|status`),
`ORION_SANDBOX_ROOT`, `ORION_DEBUG_USAGE` (`1` logs each
provider call's raw usage object verbatim — usage only, never
content or credentials — so a `cached=0` is provable
provider-side). Secrets are never printed:
`orion config show` masks them, and the secret scanner redacts them
from logs and audit entries.

### Soft step budget (`soft_step_budget`)

Steps are the main cost driver — every step re-sends the whole
prompt — so a turn also runs under a **soft** step budget
(`soft_step_budget`, default `0` = 8, allowed `1`–`200`). Past
it, the model gets one in-flight wrap-up notice (a cost guide,
never a limit). A **tool-heavy** turn — batching at least 2 tool
calls per soft step — escalates the budget in tiers first
(16 calls at base 8 raise it to 16 steps, 32 calls to 24, capped
below `max_steps`), so parallel work is not nagged at the base
budget. The hard cap stays `max_steps`; a turn that genuinely
needs more steps continues. Set `soft_step_budget` to any
**negative** value to turn it off (no notice, no escalation). A
value at or past `max_steps` disables it effectively too — its
notice could never fire before the hard cap ends the turn. The
reply footer shows tokens + cache hit, plus the routed model
on custom aggregator turns; steps, the pre-turn
estimate and the effective budget live in the turn-usage log,
where the plan tags
(`est_prompt=`, `soft_steps=`) are omitted when there is no plan
(a turn that failed before planning) or the budget is disabled:
absence means unknown, never zero.

### Size caps: tool results and history

Two limits keep a runaway tool or a long conversation from blowing
up the model's context window (and the daemon's memory). Both are
configurable in `config.json`; both degrade gracefully — truncate
with a marker — instead of failing the turn.

- `max_tool_result_bytes` (default `262144` = 256 KiB, allowed
  1 KiB–10 MiB): the maximum bytes of any single tool result that
  reach the model. Enforced centrally in the tool registry, so it
  covers every tool, built-in or added later. A result over the cap
  keeps its head (40% of the budget) and its tail (60%), cut at
  UTF-8 boundaries, with a
  `[truncated: omitted N bytes from the middle; showing first H bytes and last T bytes of M total bytes]`
  notice between them (the notice counts inside the cap), so the
  model sees how the result ends and knows how much middle is
  missing. Tool error text is capped the same way.
  Per-tool caps still bound memory while a tool runs. Internal
  bounds: `shell_exec` 64 KiB capture with a marker reporting the
  true total output size, `file_read` 1 MiB, `web_fetch` 32 KiB
  raw-fetch default. Model-visible budgets are smaller still:
  `web_fetch` 32 KiB, `file_read` 32 KiB, `shell_exec` 16 KiB —
  all under the global ceiling above. A file over 1 MiB is
  returned truncated with its true size, not refused.
  Lower this if your provider has a small context window; raise it
  (up to 10 MiB) if you routinely need large file reads.
- `max_history_tokens` (default `0` = auto, allowed `0` or 1K–1M):
  the token budget for the history fed to the provider on each
  step — system prompt, recent history, fact-aware recall
  injection, and in-turn messages, estimated with
  `model.CountTokens` (~4 runes/token, the same estimate the
  model layer uses for usage). With the default `0` the budget is
  derived from the active provider's declared context window:
  **half the window** (the old 32768-token budget was this same
  rule for the old, incorrect 64K DeepSeek window). Half a window
  leaves headroom for the tool definitions and the completion.
  An explicit value overrides the derivation. When the window is
  over budget the agent loop trims the oldest turns first and
  never drops the system prompt, never drops the latest user turn
  or the most recent turn, and never breaks a tool-call/tool-result
  pair (whole turns are dropped, and content is only ever cut —
  never the tool-call fields). If a single tool result alone
  exceeds the budget it is truncated head-first with a
  `[truncated for context budget …]` marker and the turn
  continues. The full transcript is still kept in memory and in
  the `MaxStepsError` transcript (minus the in-flight soft-budget
  cost note, which is not conversation); only the request window is
  trimmed. Recall counts against the same budget, so recall +
  history together stay within it: when the window is tight, the
  oldest turns pay for the recalled facts, never the system
  prompt. The 80% auto-compact / 70% warning thresholds are
  fractions of this budget, so they scale with the provider
  automatically.

  At startup Orion probes the active OpenAI-compatible provider's
  `/models` endpoint (bounded, TTL-cached; the startup log names
  the window in force) and a live-reported window overrides the
  table below — so a new model, or the local aggregator's moving
  `or-free` pool window, is detected without a code change. Any
  probe failure falls back to the table. Provider context windows
  (verified against the official provider docs on 2026-11-15;
  unknown models fall back to the provider's smallest verified
  window, and a provider that declares no window at all falls
  back to the legacy 32768-token budget):

  | Provider | Model | Window | Derived history budget |
  |---|---|---|---|
  | DeepSeek | deepseek-chat, deepseek-reasoner, deepseek-flash, deepseek-v4-pro | 1,000,000 | 500,000 |
  | OpenAI | gpt-4o, gpt-4o-mini | 128,000 | 64,000 |
  | OpenAI | gpt-4.1, gpt-4.1-mini | 1,047,576 | 523,788 |
  | Anthropic | claude-sonnet-4-5, claude-opus-4-5, claude-haiku-4-5 | 200,000 | 100,000 |
  | Ollama | llama3.1, llama3.2 | 131,072 | 65,536 |
  | Ollama | qwen2.5-0.5b, qwen2.5-7b, qwen2.5-14b | 32,768 | 16,384 |

  DeepSeek's aliases currently route to deepseek-v4-flash at a 1M
  context (the old 64K figure was stale) and retire 2026-07-24;
  the derived DeepSeek budget is therefore 500,000 tokens, not
  32768 — the faithful result of deriving half the verified
  window, with no extra ceiling. Ollama's `mistral` has no
  verified window (no official statement found) and falls to the
  32,768 unknown-model fallback. For Ollama, every chat request
  also sends `options.num_ctx` set to the declared window, so the
  server default (4096 per the current official FAQ) can never
  silently truncate a derived budget.

Switch providers without rebuilding:

```sh
orion config set-provider anthropic
orion config set-provider openai
```

**Model size / hardware:** local models run through Ollama. A real
Hermes model needs a bigger machine than a small VM: `hermes3:3b`
needs ~8 GB RAM and `hermes3:8b` needs ~16 GB. On a host with enough
RAM: `ollama pull hermes3:8b`, then set the model in config. See
[docs/E2E_LIVE_OLLAMA.md](E2E_LIVE_OLLAMA.md) for the measured
evidence (this VM has ~700 MiB free, so no Hermes model runs here).

### Debug endpoint (pprof)

The daemon exposes an optional pprof/debug endpoint (F-A3-2) so
goroutine count, heap allocation and GC behaviour are observable on
a running daemon — before rc21 these were only measurable in
scratch benchmarks. It is **off by default** and opt-in only:

```json
"debug": { "pprof_enabled": true, "pprof_port": 6060 }
```

- `pprof_enabled` (default `false`): when off, the daemon listens
  on nothing extra — behaviour is exactly as before.
- `pprof_port` (default `6060`, allowed 0–65535): `0` means the
  6060 default; an out-of-range port fails config validation at
  startup. A port that is already in use logs a loud warning and
  the daemon keeps polling without the endpoint.
- The endpoint binds **127.0.0.1 only** — never `0.0.0.0` — and
  serves only the standard `net/http/pprof` handlers under
  `/debug/pprof/` (index, `goroutine`, `heap`, `threadcreate`,
  `block`, `mutex`, `cmdline`, `profile`, `symbol`, `trace`).
  Anything outside `/debug/pprof/` gets 404. It serves no config,
  no secret, and no application data, and enabling it does not
  weaken the sandbox. The daemon logs the listen address on
  startup (`oriond: debug pprof listening on 127.0.0.1:6060`).
  Both `oriond` and `orion daemon` honour the same setting.

```sh
curl http://127.0.0.1:6060/debug/pprof/              # index
curl http://127.0.0.1:6060/debug/pprof/goroutine?debug=1
curl http://127.0.0.1:6060/debug/pprof/heap
go tool pprof http://127.0.0.1:6060/debug/pprof/heap
```

### Localhost control UI

`oriond` can serve a minimal control page (M-E6) — read-only
status (bot, provider/model, uptime, polling health, budget
today, skills count, recent turn-usage lines) and a redacted log
tail. It is **off by default** and opt-in only:

```json
"control_ui": { "enabled": true, "port": 8787 }
```

- Binds **127.0.0.1 only** (same constant-host guard as the pprof
  endpoint; a non-loopback `Host` header is refused, blocking DNS
  rebinding). No config editing, no secret display: status and
  log lines are secret-redacted before rendering.
- The read surface is **unauthenticated**: while enabled, any
  local account or process on the box can read the status page
  and the redacted log tail (only restart requires the owner
  token), so on a multi-user host enable it only if that local
  visibility is acceptable — it is off by default.
- The one mutating action, **restart**, takes the daemon's normal
  exit-42 path and requires POST + the per-boot owner token
  (printed once to the daemon log at startup, never served over
  HTTP, dead at exit) + a CSRF token; cross-origin posts are
  refused and repeated failures lock restart for the boot.
- Assets are embedded in the binary (no CDN, works offline) under
  a `default-src 'none'` CSP. Only `oriond` serves it — the CLI
  loops have no exit-42 restart. `orion config show` prints the
  `control_ui:` state line.


### OpenRouter free model and cache diagnostics

When the native free pool is enabled, each turn prefers the last successful catalog model for its next step. Eligibility, tool and vision capabilities, context limits, cooldowns and free pricing still apply. The hint is local to that turn. A pinned model and an external or-free aggregator have separate routing policies.

A successful text answer by itself no longer earns tool-call credit. The pool checks offered tool names and JSON object arguments. Execution, approvals and page outcomes still need separate evidence.

Turn logs include `cache_prompt`, the number of prompt tokens with a reported cache split. `orion stats cost` uses this denominator and shows coverage. A known zero counts as observed. Missing cache metadata stays unknown. Existing logs with only `cache_reported=1` retain the previous full-turn denominator. For example, 800 cached tokens out of 1,000 observed prompt tokens in a 10,000-token turn give 80% observed hits at 10% coverage. Pricing remains conservative for unreported prompts.
