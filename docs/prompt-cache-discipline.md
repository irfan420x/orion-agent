# Prompt-cache discipline (M-H2, 2026-12-12)

> **Historical measurement (2026-12-12) — figures below are as
> measured then and are NOT current.** Core tools are now 11,
> classified tools 46; see ARCHITECTURE.md and
> `internal/tools/tool_search.go`. Do not cite the token figures
> below as current costs.

Goal: pin a byte-stable request prefix — `[tools][system prompt]
[history]` — with volatile content last, so provider prompt
caches can actually hit. This doc is the audit record: every
cache invalidator found in prompt assembly, what was fixed,
what is genuine change, the reveal-vs-cache tradeoff measured,
and what remains unproven (no live provider calls were made;
the VM bot is off by owner order and no Anthropic key is
configured — hit rates below are economics from the provider
pricing shape, not live measurements).

## The stable prefix, measured

Method: `model.CountTokens` over the wire JSON (same method as
`docs/token-deferral-measurement.md`; overcounts JSON ~15% vs a
provider tokenizer, so token figures are upper bounds).
Pinned by `TestRevealCacheTradeoffMeasurement` (tools) and
`TestStablePrefixTwoTurnsByteIdentical` (core).

| Component | Size |
|---|---|
| Core tools (15, sent every call; one of them is `tool_search`, whose description embeds the deferred-tool catalogue — the 23 deferred names, counted in this figure) | 3,874 tok |
| System prompt (built-in personality; skill catalogue excluded — it appends to this prompt only when skills are registered, name-sorted) | 1,447 tok |
| Stable prefix total | ~5,321 tok |
| Full tool set (38 tools = 15 core + 23 deferred, what no-deferral would send) | 12,099 tok |
| Deferred tail deferral keeps off the wire (23 tools) | 8,225 tok/call |
| One typical reveal (`cron_list`) appended to the tail | +226 tok |

## Invalidator audit

| # | Invalidator | Verdict |
|---|---|---|
| 1 | Anthropic: **no `cache_control` sent at all** — explicit caching never requested, stable prefix re-priced in full every call | **Fixed**: up to 3 breakpoints (last stable tool, system block, last message block once a turn is multi-step) |
| 2 | Anthropic: volatile recall/typed-memory system messages (placed after history *because* they change per turn) were hoisted and joined into the top-level system prompt — per-turn churn at the very front of the prefix | **Fixed**: only the *first* system message extracts (the stable prompt); every later system message rides in position as a user text block. "Leading" was not a safe test — empty history (first turn) or a trim that drops all history makes recall leading-adjacent (fix round 1, F1) |
| 3 | Reveal mutates `tools[]` mid-session | **Mitigated, measured below**: revealed tools append sorted after the core; re-reveal is a byte-level no-op; the tools breakpoint sits on the last *core* tool (`ChatRequest.StableTools`), so a reveal changes only the tail |
| 4 | Skill catalogue churn | None found: catalogue is name-sorted, registration-order independent, reloads only on explicit `ReloadSkills`; pinned by test |
| 5 | Deferred-tool catalog (`tool_search` description) churn | None found: generated from the name-sorted registry; changes only when a tool registers (MCP at build, before turns) — genuine change |
| 6 | Timestamps / volatile bytes in system or tool definitions | None found: no dates, paths, or counts in any definition or the system prompt (the compaction summary timestamp is written once into history, then stable) |
| 7 | JSON map-key ordering in tool parameters | None: Go's `json.Marshal` sorts map keys |
| 8 | Recall placement (OpenAI-compatible wire) | Already correct: recall rides after history, before the question; order preserved verbatim |
| 9 | History window slides (`maxRecentMessages` = 10, budget trim drops oldest) | Genuine, documented: once the window is full, message 2 changes every turn, so history cache hits stop at the system breakpoint. Window policy is M-H6 scope; the tools+system prefix still hits |
| 10 | Active-skill tool filtering flips `tools[]` mid-turn and back next turn | Genuine (a restriction the model must see); the unfiltered prefix is unchanged, so its cache entry can hit again next turn |
| 11 | Reveal eviction at the 10-tool cap flips the tail | Genuine and rare; bounded by the cap that keeps the tail from re-inflating |
| 12 | Screenshot eviction rewrites earlier image messages as text | Genuine necessity (bounded images); affects only image turns |
| 13 | Personality / provider / model switch | Genuine change; new prefix, new cache entry |
| 14 | Stream vs non-stream request shape (`stream`, `stream_options`) | Present in the JSON after messages/tools; whether automatic caches key on it is **unproven** |

## Breakpoint placement (Anthropic)

Up to three of the four allowed breakpoints, each on the last
byte-stable content at its cadence:

1. **Last stable (core) tool** — caches the core tools prefix;
   a reveal appends after it and does not move it.
   `ChatRequest.StableTools` carries the boundary: negative =
   unspecified (whole list stable), zero = no tool stable (no
   tools breakpoint — e.g. a skill filter that kept only
   revealed tools), beyond the list clamps (fix round 1, F3).
2. **System block** — caches tools + system (identity, rules,
   personality, skill catalogue). Only the first system
   message extracts into it; recall never does (F1 above). A
   whitespace-only prompt produces no system block at all.
3. **Last message block**, only once the turn is already
   multi-step — the request ends with (or contains, after a
   merged reminder) a tool result. Within a multi-step turn
   the conversation grows append-only, so the next step
   re-reads this prefix instead of re-pricing history + tool
   results. The initial user turn deliberately gets **no**
   last-message breakpoint (fix round 1, F2): marking it pays
   the 1.25x write premium on the whole
   history+recall+question delta beyond the system breakpoint,
   and a single-step turn — the common case — never re-reads
   it, so the premium is pure loss every turn. Honest
   economics of the gated version: let D be that delta. A
   single-step turn now pays nothing extra. A two-step turn
   marks at step 2 and still wastes the 0.25xD premium if the
   model then answers. From step 3 on, each re-read saves
   ~0.90xD against uncached pricing, so one re-read more than
   covers the write premium. The gate is a bet that a turn
   which already executed a tool is likelier to continue than
   a fresh question is to need tools at all. Tool-less side
   calls (memory selector, extraction, compaction) never
   carry a tool result, so their volatile transcripts stay
   uncached by the same gate; their small stable system
   prompt still carries breakpoint 2 (below the cacheable
   minimum on most models it is simply ignored).
   Empty/whitespace blocks never carry a breakpoint: the mark
   walks back to the last block with actual content (F4).

TTL is the 5-minute ephemeral default (conversation cadence);
the 1-hour TTL's 2x write premium is not paid.

## Reveal vs cache, per provider class

Economics use the documented Anthropic shape (cache read
0.10x input, 5-minute write 1.25x) and OpenAI automatic-cache
read 0.50x. CountTokens figures from the table above.

**Anthropic (explicit breakpoints).** Steady state per call,
tools portion only, in input-token equivalents:

- No deferral, all 38 tools cached: 12,099 × 0.10 ≈ **1,210**
- Deferral, core cached, nothing revealed: 3,874 × 0.10 ≈ **387**
- Deferral + one revealed tool, steady state:
  387 + 226 × 0.10 ≈ **410** (corrected in fix round 1, F6:
  the revealed tail is *not* permanently uncached — after the
  flip, the system breakpoint's prefix includes the tail, so
  the tail reads at 0.10x like the core. 613 would be the
  figure only if the tail never entered any cached prefix.)

Deferral wins even against a perfectly cached full tool set,
because the deferred tail (8,225 tok) is large. A reveal event
does flip the *system* breakpoint's prefix (it includes the
tools tail), so the flipped portion — revealed tail + system
prompt — re-writes once: (226 + 1,447) × 1.25 ≈ 2,091 vs a
~167 read, i.e. **≈1,924 extra equivalents once per reveal**,
amortised over the session by reveal persistence — about 2.3
calls' worth of the deferral saving
((12,099 − 3,874) × 0.10 ≈ 823/call). The core-tools
breakpoint prefix itself does not change, and from the next
call on the tail is cached (the 410 steady state above).
**Verdict: no provider gate.** Gating reveal off (or sending
all tools) on Anthropic would cost more than the flip. This
holds because reveals persist for the session; if reveals
flipped every turn, the math would reverse.

**Automatic-cache providers (OpenAI, DeepSeek, OpenRouter,
or-free, custom).** No breakpoints to place; the discipline is
byte order, which the assembly already keeps: stable system,
history, volatile recall, question, and tools with the core
first and reveals appended. DeepSeek/OpenAI cache splits are
already parsed and reported per turn. Whether each provider
includes `tools[]` in its cached prefix, and at what position,
is provider-specific and **unproven** here; the append-only
tail is the best shape under either answer. **Verdict: no
gate.** One exception (E): OpenRouter with an `anthropic/*`
model gets an explicit `cache_control` breakpoint on the stable
system prefix, because OpenRouter forwards breakpoints to
Anthropic, whose caching is explicit — without it that route
never caches however stable the prefix. Volatile recall
sections never carry the mark; every other OpenAI-compatible
route sends no `cache_control` field at all.

**Proving a cached=0 (E).** Parsed counts cannot distinguish
"provider reported zero" from "provider reported nothing" in
the log after the fact. `ORION_DEBUG_USAGE=1` logs each call's
**raw usage object verbatim** (`raw usage provider=… usage={…}`,
or `usage=absent`), so a zero hit is provable provider-side
before anyone claims the cache is or is not working. Anthropic
accounting note: `input_tokens` is only the *uncached* part —
the prompt total is `input + cache_read + cache_creation`
(fixed in E; treating input as the total clamped real hits
away).

**Ollama (local).** No cache pricing; prefix stability is
cost-irrelevant. No claim made about KV reuse.

## Unproven (needs live measurement when a funded provider /
the bot is available)

- Anthropic live cache-hit rate with the new breakpoints, and
  whether the core-tools breakpoint still hits after a reveal
  appends to the tail (prefix-match semantics assumed, not
  observed).
- `cache_control` acceptance on a `tool_result` last block
  (documented shape; not exercised live).
- Cache-write tokens (`cache_creation_input_tokens`) are
  counted in the prompt total (E) but priced at the plain
  input rate, not the 1.25x write premium — cost reports
  slightly understate the first call after a prefix change.
- OpenRouter `anthropic/*` cache_control forwarding is the
  documented shape, wire-pinned by unit test, not exercised
  live; the raw-usage debug log (`ORION_DEBUG_USAGE=1`) is
  how a live zero would be proven provider-side.
- Automatic-cache providers: tools-in-prefix behaviour and
  stream-flag keying (invalidator 14).
- Golden-set regression: no live run (bot off); the change is
  wire-shape only, covered by unit tests, and the recall text
  the model sees is unchanged in content and position — only
  its Anthropic role framing moved from system to user block.
