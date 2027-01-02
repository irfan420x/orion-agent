<p align="center">
  <img src="docs/assets/orion-hero.svg" alt="Orion — model-agnostic OS agent" width="100%">
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.27.5%2B-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go 1.27.5+">
  <img src="https://img.shields.io/badge/version-v0.2.0--rc25-8B5CF6?style=for-the-badge" alt="v0.2.0-rc25">
  <img src="https://img.shields.io/badge/tests-5%2C898-22D3EE?style=for-the-badge" alt="5,898 tests">
  <img src="https://img.shields.io/badge/packages-42%2F43-3B82F6?style=for-the-badge" alt="42/43 packages">
  <a href="https://github.com/irfan420x/orion-agent/actions/workflows/ci.yml"><img src="https://github.com/irfan420x/orion-agent/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI status"></a>
  <img src="https://img.shields.io/badge/license-MIT-EC4899?style=for-the-badge" alt="MIT">
  <img src="https://img.shields.io/badge/platform-Linux-14172B?style=for-the-badge" alt="Linux">
</p>

<p align="center">
  <b>Orion is a model-agnostic OS agent that can do everything, with many subagents.</b><br>
  Built in Go. Local-first. Your machine, your model, your rules.
</p>

<p align="center">
  <a href="docs/quick-start.md"><b>🚀 Quick start</b></a> ·
  <a href="docs/configuration.md">⚙️ Configuration</a> ·
  <a href="docs/channels.md">💬 Channels</a> ·
  <a href="docs/security.md">🛡️ Security</a> ·
  <a href="docs/reference.md">📖 Reference</a>
</p>

---

## ✨ Why Orion

<table>
<tr>
<td width="33%" valign="top">

### 🧠 Any model
DeepSeek, OpenRouter, Anthropic, OpenAI, Ollama — or any OpenAI-compatible endpoint. Switch providers mid-session, keep the same history. Automatic failover when a provider dies.

</td>
<td width="33%" valign="top">

### 🤖 Subagent army
Delegate to parallel subagents (`subagent_spawn` / `list` / `result` / `stop`), multi-agent rooms, and background review loops that learn from mistakes.

</td>
<td width="33%" valign="top">

### 🛡️ Fail-closed security
Sandboxed shell by default when bwrap is available (loud warn-and-run when it is missing; `orion sandbox on|off|status`), approval cards, command denylist, symlink guards, HMAC audit log, secret redaction — and auth that refuses to start open.

</td>
</tr>
<tr>
<td width="33%" valign="top">

### 💬 Everywhere you chat
Telegram gateway with streaming replies and a 27-command menu, Discord adapter, CLI chat, and a localhost control UI. Rapid messages coalesce over a 2s quiet window into one turn (commands/callbacks/media never wait; `ORION_MESSAGE_DEBOUNCE_MS` overrides, 0 disables), and plain-text documents (.md/.txt/.json/.csv/.log, ≤2 MiB, delimited as untrusted data) are read into the turn — other types get an honest unsupported-type reply naming the type. Proactive watchers (`/watch morning|news|price`, owner-only, off by default, quiet hours + best-effort change-only messages) ride the cron scheduler as unattended, tool-less turns. Location tools (place search/nearby, geocode, route over OpenStreetMap) obtain the owner's location only with consent — Telegram share button (`/location`), control-UI browser geolocation, or CLI `--origin`/`/location <place>` — kept in memory for 30 minutes (sender-scoped; shared-origin calls prompt for approval every time and are never cached), sent only to the map provider for the asked query, never tracked; declining falls back to naming a place.

</td>
<td width="33%" valign="top">

### 🖥️ Sees & touches the desktop
Screenshot + DOM-first browser control (one-shot headless extract; existing-session navigate/snapshot/click via Firefox WebDriver BiDi on loopback 9222, separately opt-in with `browser.session.enabled`, approval-gated per action — always-allow never covers it), input scroll/chords, vision, voice in (Whisper) and out (TTS, opt-in: config `text_to_speech` + per-chat `/voice`, both default off, Telegram/oriond only).

</td>
<td width="33%" valign="top">

### 💸 Honest about cost
Per-turn usage logging, per-chat budgets, live price refresh, prompt-cache-aware context compression. No 59k-token surprises.

</td>
</tr>
</table>

[Continuing a large project](docs/project-recovery.md) covers interrupted file work, token budgets and safe browser recovery.

## Start Orion with one command

Run the command for your system in a regular user terminal. It downloads [Orion bd3512ac](https://github.com/irfanpc420/orion-agent/tree/bd3512ac9fdf9f54ac72ee6b805c2cd12b313aa9), checks the archive, builds Orion and opens chat. Git and a system Go installation are optional. Review the [Linux](https://github.com/irfanpc420/orion-agent/blob/8df9e535817404e3751fc7a28ff6a60bc5d2f12f/get.sh) or [Windows](https://github.com/irfanpc420/orion-agent/blob/8df9e535817404e3751fc7a28ff6a60bc5d2f12f/get.ps1) bootstrap before running downloaded code.

**Linux with Bash**

```bash
launcher=$(curl -qfsSL https://raw.githubusercontent.com/irfanpc420/orion-agent/8df9e535817404e3751fc7a28ff6a60bc5d2f12f/get.sh) && bash -c "$launcher"
```

**Windows x64 with PowerShell**

```powershell
& ([scriptblock]::Create((Invoke-RestMethod 'https://raw.githubusercontent.com/irfanpc420/orion-agent/8df9e535817404e3751fc7a28ff6a60bc5d2f12f/get.ps1')))
```

Choose **1** for the OpenRouter free pool with your own key or **2** for a running local Ollama model. Linux reuses an existing configuration. Read [first launch, verification and recovery](docs/one-command.md) for prerequisites and options.

### From a checkout

From this repository's root, run `bash start.sh` on Linux or `.\start.ps1` in Windows PowerShell.
The launcher builds Orion and opens chat. It can install a checksum-verified Go toolchain for the current user.
Use `bash start.sh --check` or `.\start.ps1 -Check` to build and verify without a model account.

## Windows x64 preview

[Build and use the Windows preview](docs/windows.md) for native chat, interactive web requests and a local JSON Lines worker. Linux remains the full desktop and daemon target.

## Orion Live for Linux

Watch Orion browse in a temporary Chromium session, take over to complete a private step, then return control. The optional [Orion Live add-on](addons/orion-live/README.md) connects through Orion’s sandboxed MCP adapter. Firefox uses a separate session. The add-on is disabled until you install it.

Try a local form before connecting Orion. From the repository root run

```sh
bash addons/orion-live/start.sh --demo
```

The first run downloads the Python dependencies and Chromium. Open the private link on the same computer and choose **Play demo**. Use a single trusted operator for this shared session. See [installation](addons/orion-live/README.md#connect-orion), [agent instructions](addons/orion-live/ORION_PROMPT.md) and [browser checks](addons/orion-live/TESTING.md).

## 🏗️ Architecture

<p align="center">
  <img src="docs/assets/orion-architecture.svg" alt="Orion architecture" width="100%">
</p>

## Sandbox (shell_exec)

`shell_exec` is confined by the sandbox (Linux namespaces +
chroot, with a seccomp filter when the `orion-seccomp` launcher
is installed) **by default when bwrap is available**. When bwrap
is missing the default is warn-and-run: the sandbox stays off,
startup prints a loud warning naming bwrap, and `shell_exec`
runs unconfined, protected by the command denylist and the
permission gate. An explicit `sandbox.enabled` in config — on
or off — always wins over the default, `ORION_SANDBOX=on|off`
wins over both, and `orion sandbox on|off|status` is the toggle.
When the sandbox is on but cannot be established on the host,
`shell_exec` refuses the command (fail-closed) instead of
running it unsandboxed, unless
`sandbox.allow_unsandboxed_fallback=true` is set explicitly.
Detected network/script forms (curl/git/package installs,
script files, launch argv) need fresh approval every time with
the destination/script named first, metadata/loopback
destinations are refused outright, and script approvals are
hash-bound — a **heuristic** friction + disclosure layer,
**not containment**: only the sandbox contains egress, and
public curl/git via shell fails contained while it is on with
`allow_network=false`. Detail: [SECURITY.md](SECURITY.md)
("Sandbox mode (shell_exec)" and "Egress and script
execution") and [docs/security.md](docs/security.md).

## 📊 By the numbers

| | |
|---|---|
| **Language** | Go (single static binaries: `orion` + `oriond`) |
| **Tests** | 5,898 total · 42/43 packages |
| **Providers** | DeepSeek · OpenRouter · Anthropic · OpenAI · Ollama · any OpenAI-compatible |
| **Channels** | Telegram · Discord · CLI · localhost control UI |
| **Memory** | Typed, provenance-tracked, per-chat isolated (JSONL sessions) |
| **License** | MIT — use it, copy it, modify it |

> **Status: v0.2.0-rc25.** The Go core, agent loop, tools, memory, security,
> Telegram gateway, CLI channel, subagents, skills, and CLI are fully built
> and tested (5,898 tests total — 5,893 pass, 0 fail, 5 skip in the reference environment; 42/43 packages). The TypeScript desktop/web UI is v0.2 only
> (see [LANGUAGE_DECISION.md](LANGUAGE_DECISION.md)).

---

## 📚 Documentation

| Guide | What's inside |
|---|---|
| [🚀 Quick start](docs/quick-start.md) | Install, configure a provider, run Orion + Telegram, run the tests |
| [⚙️ Configuration](docs/configuration.md) | Every config key, size caps, debug endpoint, localhost control UI |
| [💬 Channels](docs/channels.md) | Discord channel (opt-in), sending files over Telegram |
| [🛡️ Security](docs/security.md) | Shell sandbox, MCP confinement, safety model |
| [💸 Cost & sessions](docs/cost-and-sessions.md) | Per-chat budget, USD cost tracking, session storage |
| [📖 Reference](docs/reference.md) | CLI commands, full tool list, repo layout |
| [🏗️ Architecture](ARCHITECTURE.md) | System design in depth |
| [🔒 Security policy](SECURITY.md) | Reporting and guarantees |

## Tests

42/43 packages, 5,898 tests total (5,893 passing, 0 failing, 5 skipped in the reference environment).
The reference environment is the CI shape: ubuntu-latest, Go taken
from `go.mod`, `TMPDIR=/tmp`, `DISPLAY`/`WAYLAND_DISPLAY` unset. The
pass/skip split varies by host (extra tests skip where optional
services are absent), so the counts are not a CI-status claim: the
live CI badge at the top of this README and GitHub Actions show
current CI state, and CI failures are recorded in
[docs/test-flake-census.md](docs/test-flake-census.md).
Run the suite with `go test ./...` or `make test` — details in
[Quick start](docs/quick-start.md#tests).
CI (`.github/workflows/ci.yml`) runs gofmt, `go vet ./...`,
`go build ./...` and the full suite (`go test -timeout 20m ./...`)
on every push and pull request, with the Go version taken from
`go.mod` and read-only permissions.

## License

MIT — see [LICENSE](LICENSE). The repository is public
(https://github.com/irfan420x/orion-agent); the MIT license permits
use, copying, modification, and distribution, including commercial
use, under its terms.

## Contributors

- [@irfan420x](https://github.com/irfan420x) — creator
- [@Irfan430](https://github.com/Irfan430) — contributor
