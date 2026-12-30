# Browser verification

## Routing and task recovery

Run these from the repository root. They use a fake provider and temporary on-disk journals. The crash test exits a child process after a fixture click and reopens the journal before retrying with a new ref and a different tool.

```sh
go test -count=1 -race ./internal/core -run 'Test(LiveRoutingAndDiscovery|JournalRefreshesBrowserObservations|BrowserMutationJournalSurvivesCrashBeforeResult)'
```

The browser suite below runs against Chromium in both modes. It covers owner takeover during animation frames, option values reused under the same label, an input repurposed on keydown, a stale success message and a negative message containing the requested word. The transport test checks mode mismatch and a newly visible exact message through the installed stdio adapter.

## Historical investigation of the native browser

Reviewed the browser tool source in [irfanpc420/orion-agent at 3fa74e0](https://github.com/irfanpc420/orion-agent/tree/3fa74e0cdde1cbf89ed07fb281c36abc5b6c9a6a/internal/tools) and compared the target logic with [irfan420x/orion-agent at c3f9687](https://github.com/irfan420x/orion-agent/tree/c3f968728974b57724e5c5f56f53acc422c8f4d1/internal/tools).

- [Target selection](https://github.com/irfanpc420/orion-agent/blob/3fa74e0cdde1cbf89ed07fb281c36abc5b6c9a6a/internal/tools/browser_session.go#L1683-L1703) tries exact names and then substring matches. In a local fixture, Save resolved to Save as draft. Two exact Details buttons were refused. The existing tool already performs useful ambiguity, visibility and stability checks.
- [Pointer dispatch](https://github.com/irfanpc420/orion-agent/blob/3fa74e0cdde1cbf89ed07fb281c36abc5b6c9a6a/internal/tools/browser_trusted312.go#L122-L153) probes a position before dispatching pointer actions. In a local page where the first button disappears on hover, a pointer press at the original center reached the second button.
- [Typing](https://github.com/irfanpc420/orion-agent/blob/3fa74e0cdde1cbf89ed07fb281c36abc5b6c9a6a/internal/tools/browser_humantype564.go#L153-L209) can send a whole sequence of keys to the focused context after probing a field. In a local form moving focus on input, abc landed as a and bc in two fields. The existing readback can flag a mismatch after dispatch. This specific path applies to eligible short ASCII input.

The investigation executed the original JavaScript probe fragments on local fixtures in Chromium and modeled the following pointer and keyboard actions with Playwright. It did not run the complete Go daemon, Firefox BiDi transport, a user's laptop, or a production service. These are plausible failure modes. Diagnosing a particular live incident requires a reproduction on that installation.

## Repeat the add-on checks

After the first start, stop the server so port 17861 is free. Run in the package folder.

```sh
.venv/bin/python -B -m unittest discover -s tests -v
LIVE_VISIBLE=1 xvfb-run -a .venv/bin/python -B -m unittest discover -s tests -v
```

Set LIVE_CHROMIUM to a trusted system Chromium executable to use it in the test. For a private screenshot of the synthetic viewer set LIVE_PREVIEW to a local PNG path. The visible test requires Xvfb and xauth, or use an active desktop display without xvfb-run.

The suite checks a local fixture, 20 additional focus-change and click pairs, changed names, replaced controls, overlays, delayed resets, private fields, handoff, site validation, tab closure and stale references. It launches a second browser for the viewer and a real Python stdio subprocess for JSON-RPC initialize, tools/list and tools/call. It uses a temporary data directory and substitutes the host path for the /work mount. This verifies the message flow independently of Orion’s namespace setup. No real accounts, logins or remote site submissions are tested.
