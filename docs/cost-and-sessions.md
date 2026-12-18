# 💸 Cost & sessions

> Per-chat budget, USD cost tracking, and session storage.
> Back to [README](../README.md).

## Per-turn token ceiling

One turn stops gracefully once its cumulative reported usage
reaches the per-turn ceiling — **65,536 tokens by default**
(`per_turn_token_ceiling` in `config.json`: 0 = the 65,536
default, negative = off, positive 1,000–10,000,000 = explicit).
The check runs after each provider response on every channel
(Telegram and CLI): pending tool calls are not executed and no
further provider call is made; the owner gets the partial
findings plus the usual footer (tokens + cache hit, plus the
routed model on custom aggregator turns), never a fake ok.
A final answer that itself crosses the ceiling is still
delivered. The derived history budget is likewise capped at
65,536 (half the provider window, explicit `max_history_tokens`
override unchanged).

## Per-chat budget and USD cost

Each chat gets its own daily token budget, **unlimited by default**
(`per_chat_daily_token_budget` in `config.json`, 0 = unlimited — the
default; a finite cap of 1,000–10,000,000 tokens per UTC day is
opt-in, so one Telegram chat cannot spend the daemon's whole
allowance when a cap is set). A set budget is enforced in
`runChatTurn` (`internal/app`): a pre-flight check refuses a turn
whose projected input would exceed the remaining budget, a
mid-turn check aborts after a provider response that crosses it
(it reads the main agent's usage; subagent spend is charged at turn end by the sweep
— Audit 6, F-A6-P2-6), and the turn's spend is
recorded even when the turn fails (so an over-budget turn is logged,
and the *next* turn is the one refused). Spend is persisted to
`<data_dir>/budget.json`, so a daemon restart does not reset any
chat's daily total; yesterday's spend never counts against today.
A usage alert threshold (`daily_budget_alert_threshold_tokens` in
`config.json`, 0 = disabled, 1–10,000,000) notifies the owner once
per chat per day via Telegram when that chat's usage reaches it —
an absolute token count, so it works with an unlimited budget too,
where it watches usage that nothing refuses. The "alerted today"
flag is persisted in `budget.json` alongside the usage, so a
restart never re-alerts for the same day. Side-channel provider
calls (selector, extraction, auto-compact) and finished-but-unfetched
subagent tasks are charged to the owning
chat at turn end, so they count against the same budget. Those
mechanical side calls can run on a cheaper configured tier
(`side_calls` in `config.json`, M-H5 — see
[configuration.md](configuration.md)): a failed or low-confidence
cheap result escalates once to the main model, and both attempts
are metered into the turn log's `side=` tag, so `orion stats cost`
reports the side-call TOKEN share honestly before and after
enabling the tier. The USD estimate does not split the tiers:
side tokens fold into the turn total with no separate
(provider, model) bucket and are priced at the main serving
model's rate, so the dollar figure overstates cheap-tier spend
and understates the saving — compare the token share line, not
dollars (and watch the daemon log's
`side-call … escalated to main model` lines for how often the
cheap tier needed rescuing). Metering of
`/compress` itself landed in rc11 (Audit 6, F-A6-1 — no production
caller passed the metering sink on the `/compress` path in rc10);
Audit 7 verified it live (the 218-token `/compress` summarisation
recorded in `budget.json`). The remaining gap — `/compress` is
metered but never refused at the daily limit (Audit 7, F-A7-1) —
is rc12 scope. See [SECURITY.md](../SECURITY.md) for the enforcement
points and the known metering gaps.

The owner manages the limit from Telegram (owner-only): `/budget`
shows today's usage, the current limit (or unlimited), the alert
threshold and the UTC-midnight reset; `/budget <number>` sets the
daily per-chat limit (1,000–10,000,000, applied to every chat at
once, no restart); `/budget off` sets it back to unlimited. The
change persists to `per_chat_daily_token_budget` in `config.json`
(0600), so it survives restarts. (`/বাজেট` is the Bengali alias.)

`/usage` shows the chat's day: tokens today with the
prompt/completion/subagent split, the daily budget (limit,
remaining, UTC-midnight reset), and an **estimated USD cost**
(`internal/cost` — standard on-demand list prices, USD per 1M
tokens). At startup the daemon refreshes prices from OpenRouter's
public model catalog (the provider that exposes pricing; a free
keyless GET, off the turn path) and merges it over the dated
built-in table (v2026-11-19, effective 2026-11-19), which remains
the fallback for providers with no pricing endpoint and whenever
the fetch fails. The refresh runs only when openrouter/or-free is
actually in play (or-free default/fallback, or an openrouter API
key) — a local-only config never egresses for prices — and can be
disabled entirely with `"price_refresh": false` in `config.json`
(or `ORION_PRICE_REFRESH=off`). Staleness is judged per priced
bucket by its entry's own date: when a bucket's prices are more
than 14 days old, `/usage` warns and names the bucket and date —
a live refresh does not mask dated-only providers (DeepSeek,
Anthropic, OpenAI). The
figure is an estimate, labelled as such wherever it appears:
peak/off-peak rates, batch and enterprise rates are not reflected.
Each (provider, model) bucket is priced at its own model's rate, so
a morning on `deepseek-chat` is never repriced at an afternoon
switch to another model. A model with no price in the table reports
its cost as "unknown", never $0.

Token accounting charges **provider-reported usage** wherever the
provider reports it; the `CountTokens` heuristic is only the
fallback for a provider that reports no usage (and the footer then
marks the count `(est.)`). Every turn log line carries the source
plus a reconciliation — `source=provider|estimated|mixed
estimated=<heuristic total> delta=<provider − estimated>` — so how
far the heuristic would have been off is always visible.

## Sessions

Every conversation is kept as an append-only per-session JSONL
transcript — one file per session, never rewritten:

- Telegram: `<data_dir>/chats/<chatID>/sessions/<session-id>.jsonl`
- CLI: `<data_dir>/sessions/<session-id>.jsonl`

The live session id is recorded in `sessions/current.json` under
the same root. `/new` starts a fresh session (the old transcript
stays on disk); `/sessions` lists sessions and `/resume <id or
unique prefix>` resumes one, reloading its messages into the
working history. The CLI has the same operations:
`orion sessions` (list), `orion sessions resume <id>`,
`orion sessions new`. A chat created before transcripts existed
has its turns from the legacy `memory.json` imported once into
the transcript the first time it is opened — the JSON file itself
is never deleted or modified by the migration.
