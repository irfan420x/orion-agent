# 🚀 Quick start

> Install, configure, run — plus how to run the test suite.
> Back to [README](../README.md).

## Quick start

> **Go toolchain:** Orion needs Go 1.27+ — install it from
> https://go.dev/dl and put it on PATH. (On this VM/container Go
> 1.27.4 lives at `~/go1.27.4/bin/go` because `/usr/local` does not
> survive restores here; use `export PATH=$PATH:/home/hatch/go1.27.4/bin`
> in every shell, or `~/go1.27.4/bin/go` directly.) `install.sh`
> finds the toolchain itself (PATH, then `~/go1.27.4/bin/go`).

```sh
# 0. Get the code (the repo is public, MIT-licensed — no access needed):
git clone https://github.com/irfan420x/orion-agent.git
cd orion-agent

# 1. Install — builds orion + oriond, installs to /usr/local/bin
#    when writable, otherwise ~/.local/bin; writes a default
#    ~/.orion/config.json only if none exists (never overwrites).
./install.sh
#    ./install.sh --help            usage
#    ./install.sh --prefix DIR      install to DIR/bin
#    ./install.sh --systemd         also install + enable the oriond
#                                   systemd user unit (see below)
#    make install                   same, via the Makefile
#    make build                     just build ./bin/orion{,d}

# 2. Configure a provider — pick one:
orion config set-provider ollama        # local, no key (default;
#    needs Ollama running with a model pulled, e.g. `ollama pull qwen2.5:0.5b`)
orion config set-provider deepseek      # hosted, needs a key
orion config set-api-key deepseek <YOUR_DEEPSEEK_API_KEY>
orion config set-provider openai
orion config set-api-key openai <YOUR_OPENAI_API_KEY>
orion config set-provider anthropic
orion config set-api-key anthropic <YOUR_ANTHROPIC_API_KEY>
#    Tip: a key passed on the command line lands in shell history and
#    the process list — prefer stdin: orion config set-api-key deepseek - < deepseek-key.txt
orion config show                       # secrets are masked
orion status                            # provider, tools, memory, Telegram

# 3. Run
orion version                           # version + build info
orion run "what time is it in Singapore?"
orion chat                              # interactive CLI chat

# 4. Telegram — set the bot token, verify it, then poll:
orion config set-api-key ...            # (no CLI setter for the token;
#    set telegram_token in ~/.orion/config.json, or export
#    ORION_TELEGRAM_TOKEN=<YOUR_TELEGRAM_BOT_TOKEN>)
#    Also set telegram_allowed_chats in ~/.orion/config.json to your
#    chat ID(s) and telegram_owner_id to your user ID — oriond,
#    `orion telegram poll` and `orion daemon` refuse to start with
#    an empty allowlist and no owner unless
#    allow_all_telegram_chats=true is set explicitly (any chat could
#    otherwise drive the agent; the gateway itself fails closed).
#    Without telegram_owner_id the owner falls back to the first
#    telegram_allowed_chats entry. Send /whoami to the bot to learn
#    your chat ID.
orion telegram test                     # verify the token (getMe)
orion telegram poll                     # start the gateway (foreground)
orion daemon                            # same, via the orion CLI
oriond                                  # standalone daemon binary
#    Testing without Telegram: oriond, `orion daemon` and
#    `orion telegram poll` all honour ORION_TELEGRAM_BASE_URL to point
#    at a self-hosted Bot API server (or a local fake for testing —
#    see `oriond --help`).

`orion telegram poll` and `orion daemon` are turn-only: they run the
same gated, per-chat-isolated agent loop as `oriond`, but they have
no slash-command framework — `/restart`, `/new`, `/model`, `/help`
and the rest go to the agent as plain text, not as commands.
`/restart` owner-only therefore holds vacuously there (there is no
`/restart` command to refuse, only a text turn about restarting).
`oriond` is the only entrypoint with the full command framework —
the 27-command `/` menu below. Use `oriond` for a bot that answers
`/commands`.

While a turn runs, the bot streams a live "💻 terminal" card into
the chat (one message, edited in place): each tool call appears as
a block with its command, file writes as ✍️ lines, repeats collapse
to (×N). Displayed commands are redacted, so secrets never leak
into the chat. The final reply is a structured message in your
language, with a runtime footer — the footer shows tokens +
cache hit, plus the routed model on custom aggregator turns
(steps, duration and trust state are recorded in
the daemon
turn log, not shown in the footer; `footer_trust_state` now controls
only that log stamp), which you can toggle with `/footer`. On
`oriond`, the `/` menu offers 27 commands
(`/help`, `/new`, `/sessions`, `/resume`, `/stop`, `/status`, `/model`,
`/usage`, `/budget`, `/busy`, `/voice`, `/watch`, `/undo`, `/retry`, `/pause`, `/agents`, `/title`, `/compress`,
`/save`, `/restart`, `/rules`, `/whoami`, `/footer`, `/memory`, `/skills`, `/location`, `/access`); per-chat
command state (title, footer preference, pause flag, usage totals, busy-input mode, voice-reply toggle)
persists in `~/.orion/sessions.json`, while conversation transcripts
persist separately as per-session JSONL files (see [Sessions](cost-and-sessions.md#sessions)).

Voice: with `speech_to_text` enabled in config, a Telegram voice note is
transcribed (Groq Whisper, Bengali by default — `speech_to_text.language`
`"auto"` lets the endpoint detect Bengali/English, `"bn"`/`"en"` force one
language) and runs as a normal turn.
`/voice on` (owner-only, per chat, persisted, default off; oriond +
Telegram only — the `orion` CLI entrypoint and Discord answer
unavailable) also speaks the reply to voice-note turns — but only while
`text_to_speech` is enabled in config (default off; `/voice` never enables
synthesis itself, and turning config TTS off afterwards makes voice
replies silently text-only again, explained by `/voice` status). The
text reply is always sent first; the spoken reply obeys the same MEDIA
delivery policy as `MEDIA:` files (`media.enabled` / `media_allow_dirs`),
a synthesis/upload failure adds an honest Bengali note (remaining chunks
still speak), and audio the model already delivered via `MEDIA:` is
never spoken twice. Currency/math symbols (৳ $ € £ + = × ÷) are spoken
as Bengali words; decimals stay intact.

While a turn runs, a new message from the same chat is acknowledged
at once instead of waiting silently: the bot sends a short status
message and handles the new message according to the chat's busy-input
mode — **interrupt** (default) cancels the running turn and redirects
it to the new message, **queue** runs the new message after the current
task finishes, **steer** joins the new message into the running turn at
the next step boundary. Change the mode with `/busy queue`, `/busy
steer`, or `/busy interrupt` (`/busy` alone shows the current mode).
Proactive watchers: `/watch morning|news|price on ...` (owner-only,
off by default, oriond + Telegram only) enables a preset that messages
you on a schedule — a daily morning briefing, or news/price updates
only when something changed (`below=<amount>` for a price ceiling;
dedupe is best-effort — a reworded repeat may occasionally slip
through). Quiet hours (default 23:00-07:00 in the watcher's timezone;
times are UTC unless `tz=` is set) never message, each watcher has a
daily token allowance (`budget=`, pre-checked before each run with
spend measured after it), and `/watch list` / `/watch <preset> off`
show and stop them (off also stops a run in flight). Watcher turns
are unattended and tool-less: the daemon fetches the preset's fixed
query and every tool call in the turn is denied, so untrusted search
content can never act; no watcher exists until the owner enables one.

Queued messages run in arrival order. Commands (`/stop`, `/busy`, …)
never trigger busy handling. If the running turn is waiting on a plan
decision, interrupt degrades to queue so the plan card is not orphaned;
if it is waiting on a question, the question card is visibly cancelled.

`/model auto` selects server-side model selection: it resolves to the
`or-free` aggregator cascade when or-free is actually set up (the
default provider or in `fallback_providers`; its virtual `or-free`
model cascades across live free models), else to OpenRouter's
`openrouter/auto` model when openrouter carries an API key; with
neither set up it is an honest error, never a guessed model (a user
alias named `auto` still wins). `/model` explains which target
`auto` resolves to; which model(s) actually served each turn — the
concrete model behind the virtual route, as reported by the
provider, listing every serving model on a multi-step turn — is
recorded in the daemon turn log and `/usage`; the reply footer
shows tokens + cache hit, plus the routed model on custom
aggregator turns. Usage is recorded
per (provider, serving model)
step bucket, so each step is priced at its own model's rate.

# Run oriond as a service (systemd user unit, orion.service):
./install.sh --systemd                  # installs + enables + starts the unit
systemctl --user status orion
journalctl --user -u orion -f
```

No install step needed for development — `go build ./...` and
`go test ./...` work from the repo root, and `make build` puts
fresh binaries in `bin/`.

## Tests

42/43 packages, 5,913 tests total (5,909 passing, 0 failing, 4 skipped in the reference environment)
(recount in the working tree after the Audit 22 fix batch, the
provider-auto context-window change, the cron tool, the behavior fix, the busy-input acknowledgement, the computer-use M3 input tool, 2026-11-15, and the Audit 23 fix batch, 2026-11-16, and the Audit 23 fix follow-up batch, 2026-11-17, and the Audit 23 F-A23W2-9 element re-check, 2026-11-17, and the provider-switching fallback chain, 2026-11-19, and the M-A1 per-turn usage logging fix, 2026-12-11, and the M-B1b config-show fallback_providers line, 2026-12-11, and the M-B3b config-show budget lines, 2026-12-11, the M-B4b config-show debug_pprof line, 2026-12-11, and the M-C1 generic custom provider, 2026-12-11, and the M-C2 live context-window detection, 2026-12-11, and the M-C3 credential pool / rotation, 2026-12-11, and the M-C4 Telegram reply streaming, 2026-12-11, and the M-C6 session-persistent tool reveals, 2026-12-11, and the M-C7 head+tail tool-result truncation, 2026-12-11, and the M-C8 answer-from-search fetch budget, 2026-12-11, and the M-C9a image generation tool, 2026-12-11, and the TTS explicit toggle + Indic Bengali backend, 2026-12-11, and the M-C9d sandboxed code_exec tool, 2026-12-11, and the STT Groq Whisper voice input, 2026-12-11, and the /budget off form + download-log token redaction, 2026-12-11, and the unlimited-by-default daily budget + download build-path redaction pin, 2026-12-11, and the M-D2 curated default skills, 2026-12-12, and the M-D1 background-review loop, 2026-12-12, and the M-D3 typed-memory backfill, 2026-12-12, and the M-D4 repeated-mistake feedback loop, 2026-12-12, and the M-E2 input scroll+drag ops, 2026-12-12, and the M-E3 input key chords, 2026-12-12, and the M-E2/E3 review fix round 1, 2026-12-12, and the M-E3 review fix round 2, 2026-12-12, and the M-E7 multi-agent rooms, 2026-12-12, and the M-E7 review fix round 1, 2026-12-12, and the M-E1 Discord channel adapter, 2026-12-12, and the M-F4 cron_once one-shot jobs, 2026-12-12, and the M-F7 per-job cron timezone, 2026-12-12, and the M-F8 dedicated error log, 2026-12-12, and the M-F8 review fix round 1, 2026-12-12, and the M-F6 screenshot Wayland backend chain, 2026-12-12, and the M-F6 review fix rounds 1-2, 2026-12-12, and the M-F3 symlink denylist + M-F9 persistent approval cards, 2026-12-12, and the P0 #9 Telegram auth fail-closed + explicit owner, 2026-12-12, and the P0 #2/#6 file_edit truncation + CAS/lock data-loss fixes, 2026-12-12, and the P0 #3 calculator unary-minus/power precedence fix, 2026-12-12, and the P0 #5 MCP-delimiter follow-up, 2026-12-12, and the M-G1 failure-trace baseline + golden set, 2026-12-12, and the M-I2 hybrid retrieval + fix round 1, 2026-12-12, and the M-I1 memory write pipeline + M-I4 skill lifecycle merge reconcile, 2026-12-13; rc25 clean-clone baseline was 1,389 total / 1,385 passing).
42 of the 43 packages carry tests; `internal/taskid` is the one package
without test files. Total and passing counts are stated separately above.
The reference environment is the CI shape: ubuntu-latest, Go taken
from `go.mod`, `TMPDIR=/tmp`, `DISPLAY`/`WAYLAND_DISPLAY` unset; the
pass/skip split varies by host, so the counts are
not a CI-status claim — the live CI badge in the README and GitHub Actions show
current CI state, and CI failures are recorded in
[test-flake-census.md](test-flake-census.md). Run the suite with
`go test ./...` or `make test`.
