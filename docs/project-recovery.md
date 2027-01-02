# Continuing a project after interruption

Check the active build with `orion version` and `oriond --version`. A running Telegram service can still be using an older binary after a checkout is updated. The one-command bootstraps print the selected source revision and start the CLI. They leave existing services alone.

## Budget and continuation

The default `per_turn_token_ceiling` of zero starts at 65,536 cumulative tokens. A successful operation that supplies new evidence can earn another window. An identical call returning the same result cannot renew the budget indefinitely. This is a duplicate check, not an assessment of the quality of the work. Explicit positive ceilings remain fixed. Projections include the selected tool catalog and the previous reported prompt as a lower bound. An answer already paid for can still arrive over the limit.

After a stopped file task, use `continue`, `resume`, `কন্টিনিউ` or `চালিয়ে যাও` in the same session. Orion reads the retained conversation before selecting the recent window. For an unfinished tool sequence it supplies the prior request and a short list of attempted file targets to the next model call. A path does not prove that a write succeeded. Verify actual file contents first. No shell commands, file bodies, approval decisions or tool outputs are copied into the continuation note.

The note is limited to 3,000 request characters plus a truncation marker and up to 12 paths. If a previous compaction discarded the request, a session was reset, or another task intervened, restate the outstanding requirement and workspace. The note does not provide unattended background execution. Child tasks stopped by the ceiling return their partial findings with the failure and usage intact.

## Browser and message recovery

If a write may have occurred before a reply was lost, use fresh read-only observations to reconcile the page. A Live handoff can yield to the owner without marking the earlier write as resolved. In a journaled task the receipt barrier persists across redelivery. An interactive guard covers the active turn. Never assume an operation failed solely because Telegram could not confirm a message.

The renderer preserves code literals and closes and reopens formatting at Telegram source boundaries. Confirmation counters continue to refer to the same original source parts.

## Verification

Run these checks from a checkout with Go 1.27.5 or later and local loopback available. The disk test writes only to a disposable test directory and uses an HTTP fixture. The preview tag exercises the portable host code on Linux.

```sh
go test -count=1 ./internal/core -run 'Test(Project|UnchangedReads|LiveOwnerTransfer|BrowserAmbiguous|DiscussionPreserves)'
go test -race -count=1 ./internal/subagent ./internal/app -run 'Test(LateUsageSettles|ChildCeiling|CacheCoverage|CanonicalCoverage)'
go test -count=1 ./internal/messaging ./internal/model ./internal/skills -run 'Test(MarkdownLiteral|ToolCreditMatches|BengaliCatalog)'
go test -count=1 -tags=orionpreview ./internal/winhost
```

The code execution tool checks for the interpreter inside its own runtime. A missing Node executable reports exit 127 and a dependency diagnostic. A Node installation in a host-only version manager may be invisible there. Keep the existing isolation settings.
