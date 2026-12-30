# Local browser verification

The Chromium suite ran on Debian 13 with Chromium 156.0.8078.79, Playwright Python 1.62.0 and aiohttp 3.14.5. It used the local demo, a temporary browser profile and a local viewer. See [TESTING.md](TESTING.md) for commands.

| Chromium session | Passed | Time |
| --- | ---: | ---: |
| Headless with live viewer | 12 of 12 | 59.343 s |
| Desktop window under Xvfb | 12 of 12 | 76.311 s |

## Reproduced failures

Three new tests failed before the target changes. Each passed on both launches after the fix.

- A dropdown retained the same visible labels while an option's submitted value changed. The new check rejected the stale selection.
- A key handler changed a search box into a password input. The new check stopped before sending the input event.
- The owner took control while the browser waited for layout. A click fired after takeover on the previous build. The updated fixture recorded zero clicks.

The suite also checked 20 repeated focus and click pairs, frame and shadow controls, stale references, delayed field resets, and manual control through the viewer. Pre-existing confirmation text prevented a click. A negative message containing the expected word did not pass the exact-text check. A missing result did not trigger a second click.

## Integration and limits

In a separate local smoke test, the Go MCP manager launched the installed Python adapter in the Orion sandbox. Both modes exposed all 12 tools and rejected a mismatched mode. Both filled a Bengali name, selected Afternoon, verified the exact review message on the same tab and returned control to the owner. The previous stock adapter upgraded with its configuration unchanged and an exact backup of the old adapter.

These runs used an offline form. They did not include an external website, a provider account, a production daemon, or the user's physical laptop. Firefox input guards use the repository's simulated BiDi connection. The results cover the browser code only.
