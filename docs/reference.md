# 📖 Reference

> CLI commands, the full tool list, and repo layout.
> Back to [README](../README.md).

## CLI

| Command | What it does |
|---|---|
| `orion run [--yes] "prompt"` | One agent run, print the reply. Destructive/network tools prompt for approval; `--yes` auto-approves (logged; denylist and the egress absolute-refusal set still apply), non-TTY stdin denies gated calls |
| `orion chat [--yes]` | Interactive CLI chat (same approval gate as `run`) |
| `orion config show / set-provider / set-model` | Inspect and change config |
| `orion sandbox on|off|status` | Show or set the shell_exec sandbox (default on when bwrap is available, warn-and-run off when missing; explicit choice saved to config, restart oriond to apply) |
| `orion status` | Provider, tools, memory, skills, Telegram status |
| `orion tools` / `orion tools exec [--yes] <name> '<json>'` | List / run a tool (same approval gate as `run`: destructive/network tools prompt, `--yes` auto-approves (denylist and the egress absolute-refusal set still apply), non-TTY stdin denies; execs reaching the gate audit-logged) |
| `orion memory list/add/get/search` | Long-term facts |
| `orion skills` / `orion skills search <q>` | Loaded skills with source (`~/.orion/skills/*.md`; curated builtin defaults are seeded there on first run and never overwrite user edits or deletions) |
| `orion subagent run "brief"` | Run a brief as a managed child agent |
| `orion agents` | List subagent tasks with status, duration, tokens and result summary (same view as Telegram `/agents`) |
| `orion sessions` / `orion sessions list` | List CLI sessions (transcripts, newest first) |
| `orion sessions resume <id\|prefix>` | Resume a CLI session: its transcript becomes the working history |
| `orion sessions new` | Start a fresh CLI session (old transcript stays saved) |
| `orion review run [session]` | Background-review a session into pending proposals (opt-in, applies nothing) |
| `orion review list [--all]` | List review proposals (pending, or every status) |
| `orion review apply [--force] <id>` / `reject <id>` | Approve (creates the memory/feedback/skill; never overwrites an existing memory/skill — `--force` replaces a memory only) or reject a proposal |
| `orion telegram test/poll` | Verify token / start gateway (turn-only — no slash commands; see above) |
| `orion daemon` | Telegram polling daemon (turn-only — no slash commands; see above) |
| `oriond` | Telegram polling daemon with the full slash-command framework (27-command `/` menu) |
| `orion errors [--tail N] [--level error\|warn] [--component NAME] [--grep TEXT]` | Tail/filter the dedicated error log (`~/.orion/errors.log`: structured, secret-redacted, rotated 5 MiB × 4, on by default; opt out with `"error_log": {"disabled": true}`) |
| `orion stats failures [--log PATH]` | Failure baseline (M-G1): per-turn pass/fail + first-error category rates from the daemon log's turn records, error-log categories as a separate table; aggregate only, thin-data warning under 100 judged turns. Golden set: `make golden` (offline recorded turns, `testdata/golden/`) |
| `orion stats cost [--log PATH] [--json]` | Cost baseline (M-H1): tokens/turn median+p90, steps/turn, cache-hit per provider (same-provider, reported splits only — unreported is unknown, never 0%), side-call/subagent spend share (unknown for turns predating the `side=`/`subagent=` log tags), provider-vs-estimated count split, top-10 expensive turn shapes; aggregate only, thin-data warning under 100 turns, `--json` for machine-readable output |
| `orion audit verify [--log PATH]` | Trust receipts (M-G5): recompute the HMAC hash chain of `~/.orion/audit.jsonl` and check the signed head checkpoint, read-only (safe while the daemon runs); reports entries checked and the first bad line/seq on tamper, deletion, reordering or truncation (incl. a partial last line); non-zero exit on failure; aggregate only |
| `orion audit approvals [--log PATH] [--limit N]` | Recent permission-gate decisions (time, chat, tool, decision, source — never arguments) from the verified audit log, newest last; decisions are recorded from this build onward |
| `orion version` | Print version |

## Tools (all wired into the agent)

`shell_exec` (denylist + timeout + 64KB cap; namespace/chroot
sandbox with seccomp filter — on by default when bwrap is
available, warn-and-run off when bwrap is missing, toggle with
`orion sandbox on|off|status`; see [SECURITY.md](../SECURITY.md)), `file_read`,
`file_write`, `file_edit`, `file_list`, `grep` (confined content
search — use instead of shell grep, which bypasses confinement),
`glob` (recursive glob patterns), `web_fetch`, `web_search`
(real DuckDuckGo search), `place_search` / `place_nearby` /
`geocode` / `reverse_geocode` / `route` (location tools on free
keyless OpenStreetMap — Nominatim search/geocode, Overpass nearby
POIs by category, OSRM walk/drive/bike directions; provider-
abstracted, cached, rate-limited to provider policy, fixed
provider hosts only, approval-gated as network tools, deferred
via tool_search), `weather` (structured forecast on free keyless
Open-Meteo, place names resolved through the location geocode
seam — no fixed place list or default city; the provider proposes
place/coords, explicit date range, current/daily/hourly
granularity with an hour window for part-of-day asks, timezone
and units, and the result states resolved place, timezone, date
range, units, source and retrieval time, with daily rows labelled
whole-day and any part-of-day limitation explicit; unknown place
or source failure yields no forecast numbers), `calculator` (full expression parser),
`datetime`, `process_list`, `skill` (invoke a skill from the user
data dir; lazy body load; allowed-tools enforced),
`ask_user_question` (ask the user a question mid-turn and wait for
the answer), `todo_write`
(session checklist), `task_create` / `task_get` / `task_list` /
`task_update` (durable planning tasks, per chat),
`enter_plan_mode` / `exit_plan_mode` (present a plan and work only
after the user approves it / clear a pending plan), `cron_schedule` /
`cron_once` / `cron_list` / `cron_cancel` / `cron_enable` (scheduled turns in
this chat: recurring 5-field cron expressions, UTC by default or in an
optional per-job IANA timezone stored with the job (DST-correct: a
spring-forward gap time fires at the first valid instant after the gap, a
fall-back overlap time fires once at its first occurrence; cron_list shows
the zone and next local time), plus one-shot
cron_once jobs at an absolute or relative future time that fire once — late
within a 1-hour grace window if the daemon was down, expiring after it — and
then disappear, with a persisted pre-run claim so a crash cannot double-fire;
cron_enable re-enables a disabled recurring job), `screenshot` (capture the
desktop and return the image to the model; read-only, no input;
refuses on sensitive windows and in unattended turns; backend chain
spectacle/grim/gnome-screenshot/scrot detected per session —
`docs/screenshot-wayland.md`), `launch` (open an app, file or URL on the desktop with an ordered fallback chain — for an app: its desktop entry (Exec), gtk-launch, flatpak run, snap run, the binary on PATH, then shell nohup; for a file or URL: xdg-open, gio open, a browser binary, bare nohup; detached start (setsid, stdio on /dev/null), verifies a process appeared in /proc or reports unverified, names every method tried on failure with an actionable next step, and never uses cursor-input clicks on icons to launch; deferred and approval-gated as a destructive tool),
`self_setup` (probe machine capabilities — screenshot backend, /dev/uinput, ydotoold socket — and propose owner-run setup commands for anything missing, plus a sudoers rule only where one can be genuinely scoped to a single exact command (uinput is owner-command only); read-only, never asks for a sudo password), `ground` (ground the screen: numbered-marker
screenshot plus the exact name/role/bounding box of every interactive element; read-only; stale
snapshots are refused), `input` (move the cursor, click, type or press a key on the desktop; gated as
destructive; refuses on sensitive windows and in unattended turns), `image_generate`
(generate an image from a text prompt via the configured provider's
OpenAI-compatible `/images/generations` endpoint, saved under
`~/Pictures/orion-generated` for `MEDIA:` delivery; deferred and
approval-gated as a network tool; **off by default** — enabled only by an
image_generation config section naming a provider + image model, whose
base URL and API key are reused), `text_to_speech`
(convert text to spoken audio with a local synthesizer — Indic
Tiny TTS Bengali ONNX by default, ffmpeg's flite filter as the
fallback backend, or a configured command such as espeak-ng or
piper — saved as a WAV under `~/Music/orion-generated` for
`MEDIA:` delivery; deferred and approval-gated as a destructive
(exec + file write) tool; **off by default** — enabled only by
`"enabled": true` in the text_to_speech config section), `browser` (open a page in a
one-shot headless Chromium via CDP and return its title, visible
text and links — for JS-rendered pages web_fetch cannot read;
action auto takes a public http/https URL and falls back in order:
headless extract, the Firefox session when enabled, then a real
browser window through the launch chain, naming what it tried;
throwaway profile per call, fixed extraction script, SSRF guard
with per-request interception so loopback/private targets stay
unreachable; deferred and approval-gated as a destructive
(exec + network + JS) tool; **off by default** — enabled only by
a browser config section; existing-session actions
navigate/snapshot/click/type/scroll against the operator's running Firefox
(WebDriver BiDi, loopback 9222, first tab only; no
session screenshot, CDP session, or engine/tab selection) need
the separate `browser.session.enabled` opt-in, never return
detectable field values/cookies/storage, strip URL query strings, refuse
click/type on password/OTP/payment-field pages (type fills one
editable element by selector, never submits), intercept
navigate/click/type requests so loopback/private targets fail
in-browser, navigate public https only, and prompt for
approval on every session action — an "always allow" rule
never covers the logged-in session; the session is bound to
one chat at a time by a 5-minute idle owner lease, so another
chat is refused without learning who holds it), `code_exec`
(run a python or javascript snippet inside the sandbox — always
sandboxed with no network and no unsandboxed fallback, whatever
the sandbox config says for the shell; host filesystem and
secrets unreachable, only a scratch work dir; returns exit code,
stdout and stderr; deferred and approval-gated as a destructive
tool; not config-gated — the approval gate and the forced
sandbox are the controls), `subagent_spawn`
(run a brief as a managed child agent), `subagent_list`, `subagent_result`,
`subagent_stop`, `tool_search` (its description catalogs the hidden
tools by name and purpose; searching one reveals it for the session — the
other tools are deferred, not absent). MCP servers configured in the data dir add
`mcp__<server>__<tool>` tools dynamically. Every tool result is capped at
`max_tool_result_bytes` (default 256 KiB) before it reaches the model;
see "Size caps" under [Configuration](configuration.md).

### Subagent roles (S6)

`subagent_spawn` takes a required `role` when a role store is
configured (the daemon's data dir): a role is a markdown file
`<data_dir>/roles/<name>.md` with front matter `tools` (an allowlist,
validated against the child-eligible tools), `write_scopes` (absolute
paths; canonical, symlink-safe, segment-aware; a scope overlapping
`<data_dir>` is rejected at load), `budget_tokens` (default 30000,
hard cap 150000 — above 30000 must be passed explicitly on the spawn),
`max_steps` (default 20, cap 60) and an optional `model` pin (a
configured provider route; an unresolvable pin is a loud refusal at
spawn). Presets `research`, `coding`, `engineer` and `developer` are
written on first use (existing files are never overwritten); a role
naming an unknown or non-child-eligible tool fails to load loudly.

A role child's registry is filtered to the role's tools (plus the
planning tools `task_create`/`task_get`/`task_list`/`task_update`/
`todo_write` and `tool_search` — planning lands in the parent chat's
store) and its gate is the role allowlist intersected with: safe
tools; `file_write`/`file_edit` only when the canonical target is
inside the effective write scopes; `shell_exec` only when the sandbox
is active AND its writable `<sandbox.root>/work` dir is inside those
scopes (sandbox off, or a root outside the scopes — including the
default `<data_dir>` root, which no role may name — means no shell;
nothing is narrowed implicitly). The spawn's optional `scope` may only
narrow the role's `write_scopes` (a widening or a prefix-lookalike is
refused). The spawn approval card shows the resolved role: tools,
scopes, budget, model, `shell=allowed|denied(<reason>)`,
`sandbox_network=on|off`, `planning=parent-chat` and the brief preview;
a role that names a destructive tool is prompted every time and never
honours or persists an "always allow" rule. Residuals: a symlink swap
between the gate's canonical check and the write is a TOCTOU window
(the same class as the sandbox), and `/tmp` inside the sandbox is an
ephemeral tmpfs that is not part of any declared scope.

## Layout

See [ARCHITECTURE.md](../ARCHITECTURE.md).
