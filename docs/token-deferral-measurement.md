# Token measurement: Dhaka weather question (2026-12-11)

> **Historical measurement (2026-12-11) — figures below are as
> measured then and are NOT current.** Core tools are now 11,
> classified tools 46; see ARCHITECTURE.md and
> `internal/tools/tool_search.go`. Do not cite the token figures
> below as current costs.

Question: `আজ ঢাকার আবহাওয়া কেমন?` — same question on both runs.
Method: Orion's own `model.CountTokens` over the exact JSON the
provider sends, plus a recording provider wrapper on the laptop
(live run through the local or-free aggregator, scratch HOME, no
personality file, no skills, no permission gate — CLI-equivalent).
Provider-reported usage is ground truth; CountTokens is Orion's
conservative estimator and overcounts JSON (see calibration).

## Static per-call prompt (CountTokens, wire JSON)

| Component | Tokens |
|---|---|
| System prompt (built-in personality; no `personality.md` on the laptop) | 1,284 |
| User question | 15 |
| All tool definitions (see below) | 8,711 |
| Static total per call | 10,010 |

## Tool definitions (CountTokens, wire JSON, per tool)

DefaultRegistry (27 tools): 7,609. `skill` (late-registered): 379.
Subagent tools ×4 (late-registered by app.Build): 723.
Daemon total: **32 tools, 8,711 tokens**. (The "28 tools" audit
figure is DefaultRegistry + skill; it omits the subagent tools.)

| Tool | Tokens | Tool | Tokens |
|---|---|---|---|
| input | 767 | task_update | 245 |
| ground | 586 | cron_cancel | 219 |
| screenshot | 554 | cron_enable | 217 |
| ask_user_question | 427 | file_edit | 201 |
| web_fetch | 420 | web_search | 197 |
| enter_plan_mode | 418 | subagent_spawn | 309 |
| skill | 379 | datetime | 179 |
| cron_schedule | 374 | file_write | 164 |
| todo_write | 334 | shell_exec | 163 |
| glob | 322 | cron_list | 159 |
| task_create | 251 | calculator | 139 |
| file_read | 135 | task_get | 133 |
| file_list | 123 | exit_plan_mode | 119 |
| subagent_result | 184 | process_list | 72 |
| subagent_stop | 131 | | |

## Live per-call composition (BASE code, 32 defs, laptop)

| Call | System | Tools | History+user | Tool results | Provider prompt |
|---|---|---|---|---|---|
| 1 | 1,284 | 8,296* | 15 | 0 | 8,585 |
| 2 | 1,284 | 8,296* | 101 | 704 | 9,354 |
| 3 | 1,284 | 8,296* | 209 | 1,132 | 9,815 |
| 4 | 1,284 | 8,296* | 424 | 1,398 | 10,155 |
| 5 | 1,284 | 8,296* | 626 | 1,980 | 10,710 |

\* Tools column is the definitions as a JSON array (CountTokens);
the wire form (each wrapped in `{"type":"function",...}`) is 8,711.
Turn: **49,619 tokens, prompt 48,619, cached 44,740, 5 steps,
5 provider calls** (36.0s). An earlier 28-def run of the same
question measured 51,158 tokens / 5 steps — run-to-run variance
in fetched pages dominates the results portion; the static part
is the deterministic part.

## Decomposition (provider-reported)

- Prompt sum 48,619 over 5 calls. Static (call-1 prompt, no
  results yet) 8,585/call → ~42,925 (88%) is re-sent every call.
- Tool results + history growth: ~5,694 (12%).
- Tool definitions are ~87% of the static prompt (CountTokens
  share), i.e. ~77% of the whole prompt sum. Every extra step
  re-sends ~8.6k static tokens — steps, not results, are the cost.

## Calibration

CountTokens overcounts the provider's tokenizer on JSON:
call-1 static is 10,010 by CountTokens vs 8,585 provider-reported
(~15% high). Savings below are quoted in CountTokens and are
therefore upper bounds; provider-realised savings run ~15% lower.

## Deferral split (what this branch implements)

Core (sent every call, 15 tools): web_search, web_fetch,
file_read, file_write, file_edit, file_list, shell_exec,
calculator, datetime, skill, ask_user_question, grep, glob,
process_list, tool_search — 3,552 tokens (CountTokens; the
tool_search schema itself is 165). The system prompt grows by
65 tokens for the one-paragraph tool_search note (1,284 → 1,349).
Deferred (via tool_search, 18 tools): input, ground, screenshot,
enter_plan_mode, exit_plan_mode, cron_cancel, cron_enable,
cron_list, cron_schedule, task_create, task_get, task_list,
task_update, todo_write, subagent_spawn, subagent_list,
subagent_result, subagent_stop — 5,324 tokens.
Net saving per call: 10,010 → 4,916 static tokens (CountTokens),
i.e. **5,094/call (~51%)**, ~4,400/call provider-realised —
~22,000 prompt tokens over a 5-call turn (~40% of the prompt
sum). A turn that needs a deferred tool pays one tool_search
round-trip instead.

## Live re-run on the deferral binary (M-A2, 2026-12-11)

The claimed live saving (49,619 → 40,328) had no source in the
worktree. Re-run on the M-A1 binary (commit `53fa66a`, deferral +
per-turn usage logging), same question, same method — with one
deviation: the recording provider wrapper the BASE run used was
not re-run, so this run has only the `turn usage` totals and no
per-call breakdown; per-call figures below are therefore
estimated, not measured.

Question (doc wording, per the brief — the brief's wording
"আজকে বাংলাদেশ এর আবহাওয়া কেমন" differs; the measurement doc's
wording was used): `আজ ঢাকার আবহাওয়া কেমন?`

Method: laptop, CLI binary `/tmp/orion-ma2-bin/orion` rebuilt
from the worktree synced at commit `53fa66a` (same 16,434,006
bytes as the M-A1 binary); scratch HOME `/tmp/orion-ma2-test`
with the M-A1 scratch config copied verbatim (provider `or-free`
at `http://127.0.0.1:8791/v1`, model `or-free`, no key, budget
100,000); no personality file, no skills, no permission gate.
Live bot (pid 133858) and live config (`~/.orion`) untouched.
Run: `HOME=/tmp/orion-ma2-test /tmp/orion-ma2-bin/orion run
"আজ ঢাকার আবহাওয়া কেমন?"`, exit 0, ~24 s wall clock.
Scratch log: `/tmp/orion-ma2-test/.orion/oriond.log`.
Session: `/tmp/orion-ma2-test/.orion/sessions/20261211-064935-d0e62c55.jsonl`.

`turn usage` line (exactly 1 in the scratch log), verbatim:

```
orion: 2026/12/11 14:49:55 app: chat 0: turn usage tokens=36640 prompt=35535 completion=1105 cached=27192 steps=6 latency=20.841824106s model=or-free provider=or-free
```

### Before / after (provider-reported)

| | BASE (pre-deferral, 32 defs) | Re-run (deferral binary) | Change |
|---|---|---|---|
| Total tokens | 49,619 | **36,640** | −12,979 (−26%) |
| Prompt tokens | 48,619 | **35,535** | −13,084 (−27%) |
| Cached tokens | 44,740 (92% of prompt) | **27,192** (77% of prompt) | −17,548 |
| Completion tokens | — (not recorded for BASE) | **1,105** | — |
| Steps / provider calls | 5 | **6** | +1 |
| Latency | 36.0 s | **20.8 s** | −15.2 s |
| Avg prompt per call | 9,724 | **5,922** | −3,802 (−39%) |

Turn behaviour (from the session file): 5 tool calls, all core
tools — `web_search`, `web_fetch`, `web_fetch`, `web_search`,
`web_fetch` — then the final Bengali answer (24.7°C, max 24.9°C,
min 16°C, humidity 51%, wind 4.1 km/h, rain 0%). No `tool_search`
call and no deferred tool was needed, so the deferral cost zero
extra round-trips on this turn.

### Verdict

**The exact figure 40,328 is NOT confirmed** — the re-run
measured **36,640 total tokens**, lower than claimed. **The
saving the claim stands for is confirmed on this single run**
(directionally confirmed): prompt tokens fell
27% in total and 39% per call despite one extra step, and the
per-call prompt (5,922) is in line with the projected static
saving (10,010 → 4,916 CountTokens, ~4,400 provider-realised).
The realised per-call saving (3,802) is below the projected
4,400 because this run fetched bulkier pages — estimated
results+history share ~29% of the prompt sum vs 12% in BASE
(estimate: static ≈ 4,200/call provider-realised × 6 calls;
per-call figures are not in the `turn usage` line, only totals).
Point figures for a live turn are not reproducible run-to-run:
the re-run took 6 steps vs BASE's 5, fetched different pages,
and the or-free aggregator may serve a different underlying
:free model each run. Treat 36,640 as one measured data point,
not a new canonical figure.

### Telegram re-run: PENDING

Not run: the daily budget for chat 7429947930 is exceeded
(103,054/100,000) until the reset at **08:00 SGT Dec 12**.
To be run after the reset, on the live (deferral) bot, same
question; record its `turn usage` line here when done.

## Catalog addendum (M-C5 / P2-5, 2026-12-11)

The historical measurement above is unchanged. Since it was
taken, `tool_search`'s description gained a browsable catalog of
the 18 deferred tools (name + one-line purpose, generated from
the registry) so the model finds a tool by purpose instead of
guessing a keyword. Same method (CountTokens over the wire JSON
`{"type":"function",...}`, full registry as in app.Build),
measured immediately before and after the change on the same
tree: `tool_search` 167 → **360** tokens, the 15 core
definitions 3,568 → **3,761** — the catalog adds **193
tokens/call**, inside the ~600 guardrail and ~4% of the ~5,100
tokens/call deferral cut. (The 167/3,568 pre-catalog figures
differ slightly from the 165/3,552 above because other
milestones touched core descriptions after the original
measurement.) Static per-call cost on the original basis is
therefore ~4,916 + 193 ≈ **5,109 tokens** (CountTokens). The
bound is pinned by `TestToolSearchCatalogTokenBudget`.
