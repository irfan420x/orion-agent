<p align="center">
  <img src="docs/assets/orion-hero.svg" alt="Orion — model-agnostic OS agent" width="100%">
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.27%2B-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go 1.27+">
  <img src="https://img.shields.io/badge/version-v0.2.0--rc25-8B5CF6?style=for-the-badge" alt="v0.2.0-rc25">
  <img src="https://img.shields.io/badge/tests-3%2C610-22D3EE?style=for-the-badge" alt="3,610 tests">
  <img src="https://img.shields.io/badge/packages-37%2F37-3B82F6?style=for-the-badge" alt="37/37 packages">
  <img src="https://img.shields.io/badge/license-MIT-EC4899?style=for-the-badge" alt="MIT">
  <img src="https://img.shields.io/badge/platform-Linux%20%7C%20macOS-14172B?style=for-the-badge" alt="Linux | macOS">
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
Telegram gateway with streaming replies and a 26-command menu, Discord adapter, CLI chat, and a localhost control UI. Rapid messages coalesce over a 2s quiet window into one turn (commands/callbacks/media never wait; `ORION_MESSAGE_DEBOUNCE_MS` overrides, 0 disables), and plain-text documents (.md/.txt/.json/.csv/.log, ≤2 MiB, delimited as untrusted data) are read into the turn — other types get an honest unsupported-type reply naming the type. Proactive watchers (`/watch morning|news|price`, owner-only, off by default, quiet hours + best-effort change-only messages) ride the cron scheduler as unattended, tool-less turns. Location tools (place search/nearby, geocode, route over OpenStreetMap) obtain the owner's location only with consent — Telegram share button (`/location`), control-UI browser geolocation, or CLI `--origin`/`/location <place>` — kept in memory for 30 minutes (sender-scoped; shared-origin calls prompt for approval every time and are never cached), sent only to the map provider for the asked query, never tracked; declining falls back to naming a place.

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

## 🏗️ Architecture

<p align="center">
  <img src="docs/assets/orion-architecture.svg" alt="Orion architecture" width="100%">
</p>

## 📊 By the numbers

| | |
|---|---|
| **Language** | Go (single static binaries: `orion` + `oriond`) |
| **Tests** | 3,610 total · 37/37 packages green |
| **Providers** | DeepSeek · OpenRouter · Anthropic · OpenAI · Ollama · any OpenAI-compatible |
| **Channels** | Telegram · Discord · CLI · localhost control UI |
| **Memory** | Typed, provenance-tracked, per-chat isolated (JSONL sessions) |
| **License** | MIT — use it, copy it, modify it |

> **Status: v0.2.0-rc25.** The Go core, agent loop, tools, memory, security,
> Telegram gateway, CLI channel, subagents, skills, and CLI are fully built
> and tested (3,610 tests total — 3,606 pass, 0 fail, 4 skip; 37/37 packages). The TypeScript desktop/web UI is v0.2 only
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

37/37 packages, 3,610 tests total (3,606 passing, 0 failing, 4 skipped).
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
