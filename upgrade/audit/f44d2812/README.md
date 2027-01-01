# Orion update review · f44d2812

[Reviewed merge](https://github.com/irfanpc420/orion-agent/commit/f44d281205696dfbafd392dac0f6d66251dff202) · [Previous findings](../80caf146/README.md) · [Probe output](observations.txt) · [Test summary](suite.json)

**Decision** — The Telegram duplicate-dispatch fix held under forced scheduling. Keep a human in control of consequential Live browser actions until restart handling and route selection are addressed. Check copied code against the source while the new Markdown renderer can change operators.

The fork moved from `a68f5a41` to `f44d2812` with upstream `cac250e7` as the second parent. The merge incorporated three upstream commits, resolved 11 conflicting files and changed 41 files relative to the old fork. The previous patch is historical. Its guard is now part of [Telegram dispatch](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/messaging/telegram_stream.go#L546-L567). Do not apply it again.

## Earlier review revisited

| Finding | Result at this revision | Evidence |
|---|---|---|
| Telegram dispatch | Fixed for the reproduced schedule | [Message and callback tests](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/messaging/telegram_claim_race_test.go#L68-L175) force completion between the stale poll and the claim. Both passed five runs each. The busy interrupt and background notice tests also passed five runs each. |
| Live restart recovery | Open, high priority | A native click qualifies for durable intent. Live click, type and select still do not. Reopening the journal returned an earlier Live look result for the same key. [Replay policy](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/core/agent_tools.go#L640-L669) |
| Live route selection | Open, high priority | With a fake provider, “Do not use the live browser. Calculate 21 plus 21” offered only 12 Live tools when installed, and zero tools without the adapter. The control offered 11 tools including the calculator. A quoted mention gave the same wrong route. [Route selection](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/core/agent.go#L954-L969) |
| Free model credit | Fixed for the previous argument cases | The same native Go schema accepted a valid string and rejected a missing field, a numeric city and a JSON array. [Validator](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/model/freepool.go#L900-L986) |
| Cache coverage | Fixed for the previous mixed and zero-coverage cases | The test passes usage through [logging](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/app/chats.go#L1117), parsing and aggregation. With 800 cached, 1,000 covered and 9,000 unknown, it yields 80% over 10% coverage. Zero covered with 9,000 unknown yields an unknown rate. |

**Integration detail.** Upstream's validator checks required fields supplied as `[]any`. Running the original [model probe](../80caf146/model_test.go.txt) on unmodified `cac250e7` still credited `{}` for a Go `[]string` declaration. The merge supports both forms and includes a regression assertion. It retains the eligible model preference within a turn and accepts historical `cache_prompt` logs alongside `cache_covered`. The score checks top-level argument shape. Nested constraints, actual execution and user-visible outcomes still need separate measurement. A legitimate text response when tools are available now counts as a tool attempt without tool credit.

## New behavior to address

### High for code delivery · Formatting can alter the answer

The [CLI renderer](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/messaging/markdown.go#L61-L76) strips fence markers and applies formatting substitutions to the enclosed lines. The [Telegram renderer](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/messaging/markdown.go#L24-L59) applies emphasis to text inside inline code. [Final delivery](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/messaging/delivery_f13.go#L118-L134) splits the input before rendering each chunk independently.

| Input | Observed output |
|---|---|
| Fenced Python expression `a*b*c` | CLI produced `abc`. |
| Fenced shell comment `# preserve this` | CLI lost the comment marker. |
| Inline code containing `a*b*c` | Telegram produced `<code>a<i>b</i>c</code>`. |
| Literal `2 * 3 * 4` | Both outputs lost the multiplication signs. |
| A fenced block longer than one Telegram message | The second chunk interpreted literal stars as bold and treated the closing fence as a new opening fence. |

**Recommended change.** Parse inline and fenced code before emphasis. Preserve code contents through chunking, then render each output surface. Assert that the displayed code matches the source for short and long snippets. Test arithmetic, shell comments and multiline code at both sides of the Telegram limit. These observations concern string rendering. No code was executed from a rendered answer.

### Clarify the background notice lifetime

[Notice state](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/messaging/detach.go#L119-L146) is keyed by chat ID on the gateway. A failed send releases the chat flag. Subsequent successful turns in the same chat stay quiet. If “session” means an Orion conversation, define the reset event and test a new conversation in the same chat. The review found no lost final reply in this test.

## Verification and limits

Go 1.27.5 on Linux amd64. Build, vet and formatting checks passed. All 17 selected race detector tests passed. The full shuffled run across 43 packages found **5,860 passed, 5 skipped and 2 failed** out of 5,867 top-level cases.

Both failures reproduced separately on unmodified upstream in the same Cloud environment. The [sandbox control](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/sandbox/seccomp_test.go#L593-L604) saw different permissions for unshare and pivot_root than its host calibration. The [JavaScript smoke test](https://github.com/irfanpc420/orion-agent/blob/f44d281205696dfbafd392dac0f6d66251dff202/internal/tools/code_exec_test.go#L52-L65) could not find Node inside the sandbox. Verify both on the deployment image before release.

The seven headless Chromium add-on tests passed on local fixtures, including Unicode typing, focus changes, stale references and owner handoff. These checks do not test Live recovery across a remote write. The review used no personal laptop, real Telegram bot, third-party form submission or OpenRouter account.

Run the probes from the repository root with Go dependencies available. Use this checkout including the review files. The earlier cache probe uses the previous field names.

```sh
python3 upgrade/audit/f44d2812/probe.py
go test -count=5 -run '^(TestBusyInterruptCancelsRunningTurn|TestTelegramClaimRaceMessageRunsOnce|TestTelegramClaimRaceCallbackRunsOnce|TestBackgroundNoticeOncePerChatSession)$' ./internal/messaging
```

The [driver](probe.py) uses temporary Go overlays. The cache probe asserts the expected rates. The rendering, routing, model and journal probes print observations, so a successful process exit alone does not establish correctness.
