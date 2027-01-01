# No provider-limit stop (Irfan, 2027-01-01)

Standing order: no provider/token limit stop anywhere in Orion,
including subagents. Try alternatives (provider / model / key /
route) first; stop only on repeated failure with no alternative left.

## Audit of every hard stop

| Stop | Class | Disposition |
|---|---|---|
| Per-turn ceiling, built-in default 65,536 | limit | Progress-extendable checkpoint (fix/token-ceiling) |
| Per-turn ceiling, explicit owner config >0 | owner-explicit | Kept: owner's own instruction, documented exception |
| Subagent role budget (default 30,000, presets 30k/60k) | limit | FIXED: advisory log once, never stops the child |
| Plain subagent | limit | Inherits ceiling rules above; failover chain inherited |
| Per-chat daily budget | owner-explicit | Default 0 = unlimited; finite cap only if owner sets it |
| Daily budget alert threshold | warning | Info-only, never refuses |
| Credential pool 401/403/429 | alternative | Rotates every key once |
| Credential pool 402 billing | limit | FIXED: rotates keys (billing is per-key) |
| Provider failover 402/429/etc | alternative | Chain order, cooldown bench |
| Failover: all alternatives benched | limit | FIXED: benched-but-untried provider is tried |
| Failover: next provider unbuildable | limit | FIXED: skipped, next candidate tried |
| Free pool max_attempts default 4 | limit | FIXED: default tries every ranked model; explicit value respected |
| Free pool all cooling down | repeated-failure | Honest 429 after every model failed; no paid fallback (cost safety) |
| Simple-browser budget 25,000 | limit (cost guard) | Kept with reserve/chain-final: read-only evidence flow only, complex flow uses ceiling rules; residual for Vega/Atlas |
| Max steps (40 default, role step cap) | safety | Loop bound, not a provider limit; repeated-failure guard stops earlier; partial findings delivered |
| Background review token budget 4,000 | side-call cost | Bounds a background side call's prompt, never stops user work |
| Room token budget (default 20,000) | owner-explicit feature | Room is created with a budget as its defining bound; kept, documented exception |
| Same-error fail loop (3 repeats) | repeated-failure | Kept: exactly the ordered stop condition |
| Tool budget / result caps | safety | Truncation with preview, work continues |
