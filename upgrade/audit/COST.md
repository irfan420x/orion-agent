# Cost audit and accounting spec

## Reproducible static components

At the [pinned SHA](README.md), concatenate raw backtick bodies of C/agent.go:50–77 in order, preserving literal backslashes and line breaks. Decode the quoted separator from C/agent_state.go:315 as a Go string. Append the raw default voice C/personality.go:35–37. Use UTF-8 bytes and Unicode code points. Independently reproduced internal/model/types.go:430–490 counting logic with Unicode letters and decimal digits, whitespace omitted, punctuation and combining marks individually, repetitive runs rounded up by fours, other short runs one and longer varied runs rounded up at two thirds. No production binary ran.

| Component | Bytes | Runes | Orion heuristic |
|---|---:|---:|---:|
| Operating instructions | 6983 | 6917 | 1569 |
| Voice boundary | 172 | 170 | 30 |
| Built-in Bengali voice | 634 | 248 | 177 |
| Combined default system content | **7789** | **7335** | **1776** |

This is exact for the stated reconstruction, not a provider token count or minimum for every mode. C/agent_state.go:310–326 allows a different voice and child role. C/agent.go:827–835 appends the skills catalog. A fresh empty-history no-skill fixture has zero historical, recalled, image and skill bytes by construction. The serialized 11-tool cost, deployed personality, recalled content, model framing, actual floor and provider cache hits are **UNVERIFIED**. docs/token-deferral-measurement.md:1–30 explicitly dates the old 8,711 schema estimate. Reusing it would distort this build.

### Exact measurement to collect

Use a recording transport inside the approved test boundary. Capture aggregate lengths only after each actual serializer. Start from the same valid minimal user request, compare cumulative prompts with instructions, voice, skills, core schemas, revealed schemas, retained history, recall, dynamic steering, tool results and images added in that order. Record deltas against the prior serialization and reconcile total to provider-reported input. Deltas depend on order and token boundaries. Distinguish payload bytes, local estimates, context occupancy and money. Report unknown for missing provider splits. Preserve no raw payloads. Stratify by model, language, role, cold/warm session and provider fallback.

### Prefix discipline — partial

C/agent.go:827–918 puts system and history before recall. C/skills.go:245–276 appends revealed schemas after core and filters by active skill. C/agent_history.go:523–615 pins windows. internal/model/anthropic.go:250–269 keeps later system content in position as user blocks and :584–622 marks cache boundaries. internal/model/openai.go:566–608 has adapter-specific cache behavior. Changes to personality, catalog ordering, active skill, compaction, history trimming and the narrowing at C/agent.go:1537–1571 can invalidate the common prefix. No byte identity across arbitrary calls is established.

Measure common prefix length in memory on two adjacent serialized calls for the same provider. Vary only recall, only a revealed tool, only a skill and only history trimming. Record first differing component without content. Keep ordering deterministic. Separate profiles for tool-free chat, narrow actions and general planning. Do not pay for a larger prefix solely to improve hit ratio. Keep safety instructions and task identity explicit even under compaction.

## Which counters pay for what?

- C/agent_state.go:24–94,107–151 sanitizes and accumulates usage. C/sidecall.go:119–139 meters returned side spend even after errors. C/agent.go:729–782 folds side usage into the turn. Do not add it again when reading inclusive totals. Saturation prevents arithmetic wrap. It cannot determine an unreported charge.
- C/turnceiling.go:65–122,155–205 handles interactive grace and adds side and child totals. C/browserbudget314.go:74–104 applies a distinct simple rule only under the default ceiling policy and excludes side tokens. A simple counter can pass while the owner all-in counter fails. Scope login grace to an explicit workflow and retain every stricter owner limit.
- C/agent.go:1453–1467 prechecks a later ordinary step before history selection and final tool narrowing. The projected maximum can be larger than the next request. First call and forced final are outside this condition. Postchecks at :1800–1850 cannot unspend an earlier request. Preserve the caller, move final reservation to provider dispatch.
- Weather recognition bypasses automatic compaction, both recall paths and completion-triggered extraction at C/agent.go:842,895–917,1073–1081. The older reported side spike is **UNVERIFIED** on this tree. If 24,823 includes 17,003 side tokens, the remainder is 7,820 and the side share is 68.5%. Trace intent misses, late prior extraction and retry escalation separately. C/recall_v2.go:43–67,687 onward already bounds selector input. Do not assume all 17,003 belong to that selector.

## Patch order

1. Stamp root task, initiating turn and attempt before creating any goroutine. Account asynchronous work to its origin, including late completion after the owner reply. Derive the final footer from settled usage plus labeled provisional usage. Reconcile through an edit to the same message if needed.
2. Share an atomic reservation ledger across main, children, retry, fallback, selector, extraction, compaction, vision and final. Reserve bounded input plus maximum output before dispatch, reject estimates above remaining allowance, settle once, carry uncertain billing through restart. Child allocations count once. See [worked example](../TOKENS.md).
3. If capacity is low, drop optional stale media, select a smaller subtree, compact closed history and keep grants, evidence and pending effects outside model memory. Stop locally if still over. A local formatter must report known work with zero additional provider requests.
4. internal/model/failover.go:125–155 and internal/model/freepool.go:145–181 separate provider errors and transport attempts. For 400 validate schema and tool-pair ordering, never resend identical invalid content. For 429 honor server delay within deadline and reserve each retry. For 402 stop the paid route and ask the owner before changing provider or spend. For malformed calls issue one structured repair only before any effect. For midstream loss quarantine incomplete calls, reconcile observed state and send local evidence. A provider switch is an owner decision.
5. Compare full vs narrow tools, compact vs full observation and selector enabled vs skipped independently. Include failures in cost per verified completion. Reject any change increasing false success or losing an approval. [Benchmarks](ACCEPTANCE.md).

Additional guard evidence — internal/model/hugecap620.go:6–41 and internal/model/anthropic.go:129–155 address implausible counters and cache fields. Test negative, missing, extreme, conflicting and streamed cumulative counts separately. Preserve a sanitized anomaly flag and conservative reservation when accounting is uncertain.
