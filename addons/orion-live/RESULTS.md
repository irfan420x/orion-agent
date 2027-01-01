# Local test results

Debian 13, Chromium 156, Playwright Python 1.62.0 and aiohttp 3.14.5. Only local fixtures were used. The MCP adapter was run as its own process. The full Orion daemon and the laptop's local modifications were outside this test.

## Headless Chromium

~~~text
test_live (test_live.Integration.test_live) ... ok
test_config_preserves_others (test_live.LocalTests.test_config_preserves_others) ... ok
test_site_validation (test_live.LocalTests.test_site_validation) ... ok

----------------------------------------------------------------------
Ran 3 tests in 16.455s

OK
PASS focus shift, stale reference, moving target, duplicate labels
PASS 20 repeated focus and click pairs
PASS wrong labels, replacement nodes, overlays and delayed reset
PASS private fields, final confirmation, site checks, tab closure and owner control
PASS one-click demo with owner handoff
PASS HTTP auth, stdio MCP, Unicode, dropdown, click, live frame, manual click/typing and resume
~~~

## Visible Chromium under Xvfb

~~~text
test_live (test_live.Integration.test_live) ... ok
test_config_preserves_others (test_live.LocalTests.test_config_preserves_others) ... ok
test_site_validation (test_live.LocalTests.test_site_validation) ... ok

----------------------------------------------------------------------
Ran 3 tests in 16.669s

OK
PASS focus shift, stale reference, moving target, duplicate labels
PASS 20 repeated focus and click pairs
PASS wrong labels, replacement nodes, overlays and delayed reset
PASS private fields, final confirmation, site checks, tab closure and owner control
PASS one-click demo with owner handoff
PASS HTTP auth, stdio MCP, Unicode, dropdown, click, live frame, manual click/typing and resume
~~~

Standalone demo launch, browser handoff and graceful shutdown passed. See TESTING.md for reproduction steps and coverage limits.
