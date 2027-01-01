# Orion Agent engineering review

[Reviewed merge 80caf146](https://github.com/irfanpc420/orion-agent/commit/80caf146bcfb006c902f81d9a080a951dd0d3184)

**Recommendation** — Use this revision for integration testing. Gate unattended writes on two fixes. A repeated Telegram update can start the same turn twice. A Live browser action can also lose its outcome across a crash. Both problems occur at the boundary between accepting work and recording completion.

[Proposed Telegram patch](telegram-claim.patch) · [Test summary](suite.json) · [Focused race tests](focused-race.txt) · [Routing and cache observations](observations.txt)

## What changed

The fork's previous head was `c81e8892`. It had 15 unique commits and lacked 69 upstream commits. The merge includes [upstream 46645c23](https://github.com/irfan420x/orion-agent/commit/46645c2367cd5ba64b8b046b5e98e74f4c2e789f) as its second parent. After fetching the result, Git counted 16 fork-only commits including the merge and zero missing upstream commits. The published tree matches the tested index.

Eight conflicts were resolved across a change of 486 files relative to the previous fork. Normal turns use upstream tool discovery. Explicit Live turns keep the fork's stable MCP definitions. The merge preserves the OpenRouter model preference within a turn and cache coverage accounting. Telegram location dispatch uses a single FIFO ticket. A subagent that ignores cancellation retains capacity until the executor actually returns, including late usage accounting.

## Verification

| Check | Result |
|---|---|
| Go 1.27.5 on Linux amd64 | Build, vet, gofmt and whitespace checks passed |
| Full shuffled Go run | **5,849 passed · 5 skipped · 3 failed** across 5,857 top-level cases |
| Focused Go race detector | 15 selected tests passed in six packages |
| Chromium Live add-on | 7 of 7 passed headless on local fixtures, including 20 focus and click pairs, Unicode, overlays, replaced targets, handoff and stale references |

The first failure was the Telegram case below. The other two also failed on unmodified upstream in the same Cloud environment. [The sandbox control](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/sandbox/seccomp_test.go#L593-L604) observed different permissions for unshare and pivot_root than the host calibration. [The JavaScript smoke test](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/tools/code_exec_test.go#L52-L65) could not find Node inside the sandbox. The host Node binary lives under /opt. Rerun both on the deployment image with the intended sandbox and runtime before release. No sandbox controls were relaxed. [The suite summary](suite.json) lists individual skips and shuffle seeds.

The review traced message delivery, tool routing, browser actions, restart recovery and model selection. The repository has 1,736 tracked Go files including tests. This was a targeted review of those paths alongside a repository-wide test run. It did not cover every line. No personal device, live Telegram bot, external account submission or paid model call was used.

## 1 · High · A repeated Telegram update can run twice

[Claim and completion](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/messaging/telegram_stream.go#L486-L548) · [Dispatch](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/messaging/telegram_stream.go#L2351-L2375) · [Existing test](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/messaging/busy_test.go#L371-L409)

**Observed.** The shuffled suite recorded `first, second, second` during an interrupt. The messaging package passed a fresh run. The single test also passed 15 consecutive times on each revision. That pattern warrants checking scheduling, even when the race detector is quiet.

A poll checks whether the ID is already decided. Before it claims the ID, the earlier handler can finish, mark it decided and clear its in-flight flag. The later claim checks only the in-flight flag. Each map access holds the lock, yet the combined decision can be stale.

| Local fake, five runs per cell | Existing claim | With proposed guard |
|---|---:|---:|
| Upstream | 4 duplicates | 0 duplicates |
| Merged fork | 4 duplicates | 0 duplicates |

[Merged fork runs](telegram-merged.txt) · [Upstream runs](telegram-upstream.txt)

The Go overlay delays a competing claim while the first handler finishes. It leaves the test assertion and both maps intact. These are forced scheduling results, not a production frequency estimate. The controlled test demonstrates a possible mechanism for the original failure.

**Change to test next.** Check `decided[id] || inFlight[id]` under the claim lock. The included one-line patch passes `git apply --check` and the scheduled probe. It remains separate from the merge. Add a channel-controlled test for both callback and message dispatch. Require one handler, one reply and a monotonic offset. Test cancellation before semaphore acquisition as well.

## 2 · High · Live restart recovery can lose the truth about a write

[Intent before dispatch](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/core/agent_tools.go#L426-L441) · [Completion](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/core/agent_tools.go#L558-L568) · [Replay rules](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/core/agent_tools.go#L640-L669) · [Resume test](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/core/exactlyonce_resume_test.go#L3-L12)

**Verified locally.** A valid native browser click qualifies for a durable intent before execution. The same decision helper returns false for Live click, type and select. The read policy allows Live look, status, tabs and wait_text to replay. Reopening a temporary journal returned the earlier `old-page` value for the same Live look key.

**Risk.** A restart after a remote action succeeds but before completion is saved can leave Orion unsure whether a retry is safe. A stale observation can also give a false picture of the current tab. The existing resume test covers a successful recorded write followed by an interrupted reply. The probe did not cause a real duplicate website write.

**Acceptance test.** Use a fake remote counter and interrupt at three boundaries. Before dispatch, allow a safe first attempt. After dispatch with no receipt, report an unknown outcome and reconcile with the remote service before any retry. After a recorded receipt, return that receipt. Check that the counter never exceeds one and all resumed observations read the current document. Use a receiver idempotency key where supported. A local journal alone cannot establish the outcome of a remote write.

## 3 · High · A request to avoid Live can select Live exclusively

[Phrase matching](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/core/live_browser.go#L17-L21) · [Turn selection](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/core/agent.go#L954-L969) · [Definitions](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/core/agent.go#L1431-L1438)

A fake provider captured the first tool list. Counts refer to this fixture. The test inspected tool availability and never clicked a site.

| Prompt | Adapter present | Adapter absent |
|---|---|---|
| Calculate 21 plus 21 | 11, includes calculator | 11, includes calculator |
| Do not use the live browser. Calculate 21 plus 21 | 12 Live only | 0 |
| Explain the phrase 'live browser' in Bengali | 12 Live only | 0 |
| লাইভ ব্রাউজিং করো | 12 Live only | 0 |

**Fix.** Give explicit browser selection priority. Treat a quoted mention or prohibition as discussion or exclusion. Preserve ordinary tools for unrelated work. On a genuine Live request with no adapter, explain the missing capability and avoid an unrequested fallback. Cover English and Bengali, including mixed-language prompts, on small models as well as larger models.

[Browser startup and status](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/addons/orion-live/engine.py#L105-L136) also show why requesting headless mode cannot prove it is active. Startup selects visibility. Status exposes connection and owner. Report the actual mode and check it before claiming the requested session is available. The [click result](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/addons/orion-live/targets.js#L168-L186) proves dispatch only. Verify the site's resulting state before reporting completion.

## 4 · Medium · Free model ranking can reward invalid arguments

[Scoring](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/model/freepool.go#L813-L827) · [Validation and counters](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/model/freepool.go#L899-L940) · [Preferred model](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/model/freepool.go#L864-L876)

A fixture tool required a string city. The quality counter accepted `{"city":"Dhaka"}`, `{}` and `{"city":7}`. It rejected `[]`. The current metric measures a recognized name and a JSON object. It cannot tell whether the requested operation was usable. Execution may still reject the arguments.

Keep separate counters for parseable calls, schema-valid calls and successfully completed tasks. Attribute permission denials, unavailable services and owner takeovers separately. Preserve price, modality, context and cooldown checks before any model preference. Compare task completion, wrong-tool rate, retries and p95 latency by model on the same fixtures. Keep the number of attempts visible for small samples.

## 5 · Medium · A cache log can turn unknown coverage into full coverage

[Usage accumulation](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/model/types.go#L195-L226) · [Turn conversion](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/app/chats.go#L854-L862) · [Log fallback](https://github.com/irfanpc420/orion-agent/blob/80caf146bcfb006c902f81d9a080a951dd0d3184/internal/app/chats.go#L1135-L1140)

The standard mixed fixture preserved 1,000 covered tokens with 9,000 unknown. In the edge fixture a reported split had zero prompt tokens and a second call had 9,000 unknown. Usage correctly computed zero covered. The logger emitted `cache_prompt=9000` through its legacy fallback. The real-world frequency is unknown.

Represent coverage presence separately from its numeric value. Test the full path from usage through log parsing and cost reporting. Display measured cache hits divided by covered tokens, alongside coverage divided by total prompt tokens. When coverage is zero, report unknown. Compare the first call with subsequent calls on the same model before tuning prompt prefixes. This test cannot establish the cache hit rate of a particular OpenRouter account.

## Release sequence

1. **Messaging and recovery** — land the atomic claim and deterministic regression together. Then apply a shared read and write policy to native and Live tools and run the three restart checks.
2. **Browser UX** — add negative and quoted prompts, report actual mode, and test owner transfer in a visible Ubuntu session. Require the intended field to change and every other field to stay unchanged.
3. **Provider metrics** — validate argument schemas, preserve unknown coverage, and replay a fixed task set across low-cost models. Compare results against this revision with identical tools and budgets.

## Reproduction

The patch is a proposal. It has not been applied to Orion. To check it and rerun the probes, use this checkout with Python 3, Go and the project dependencies available. From the repository root, run the following commands.

```sh
audit=upgrade/audit/80caf146
git apply --check "$audit/telegram-claim.patch"
python3 "$audit/review_probe.py"
python3 "$audit/telegram_probe.py"
```

The first check tests whether the patch applies and leaves the checkout unchanged. The [review probe](review_probe.py) records routing, journaling and metering observations. The [Telegram probe](telegram_probe.py) compares the original and proposed guards using temporary Go overlays. The original condition can fail by design. Inspect the individual results for both variants, since timing can vary between runs. Files ending in `.go.txt` are test inputs that stay outside ordinary Go package discovery.
