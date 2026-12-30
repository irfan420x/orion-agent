# Orion Live

A local Linux browser for one trusted Orion operator. The MCP adapter speaks the stdio protocol used by Orion. A separate Playwright process runs Chromium with its sandbox enabled. You and Orion see one browser context. A new launch starts a fresh session.

## Try it before changing Orion

Use a normal Ubuntu desktop account with Python 3.10+ and the venv package. Run the following commands from the root of the fork. If you already have the standalone folder, skip the first line.

```sh
cd addons/orion-live
bash start.sh --demo
```

The first run installs Python packages in .venv and downloads Chromium using Playwright. Open the private local link printed in the terminal and choose **Play demo**. The demo fills two fictional fields, chooses a session, clicks Review details and returns control. It uses a local form. No external account is created. Choose **Take control** to interrupt. Ctrl+C stops the browser. Reloading the viewer may require reopening the private link.

If Ubuntu is missing dependencies, use your system package manager to install python3-venv. For missing browser libraries, review Playwright's dependency installation instructions for your Ubuntu release. Avoid running the browser with sudo. If the Chromium sandbox cannot start, repair the Linux sandbox configuration before browsing.

## Connect Orion

Stop Orion before changing its configuration. Stay in the add-on folder and run this as the same user that runs Orion. Review [the installer](configure.py) before executing it. The machine needs Orion's working [MCP sandbox](../../docs/security.md), including the seccomp launcher and namespace support.

```sh
python3 -B configure.py --install
```

This command adds a server named live in ~/.orion/mcp.json. It backs up an existing file with private permissions, preserves the other servers and refuses to replace an existing live entry or adapter. A small standard-library adapter is placed in ~/.orion/sandbox-mcp-live/work/orion_live.py. Inside Orion the command is /usr/bin/python3 -I -B -S /work/orion_live.py. Orion MCP sandboxing stays enabled. The adapter uses the sandbox's shared loopback network and a separate random key held in mcp.json. Protect the configuration and its backups.

For a previous stock installation, stop both processes and run `python3 -B configure.py --upgrade` instead. This command preserves the existing configuration and adapter key, backs up the original adapter and refuses to replace a customized file.

Restart Orion and the demo process after installing. For a different Orion data directory, add the same `--data-dir /absolute/path` to both configure.py and start.sh. A service account must have the intended Orion directory and network namespace. Keep Orion's normal tool approvals. The adapter can advertise tools even before the browser starts.

1. Run `bash start.sh --demo` and open the private link.
2. Choose **Allow Orion** and send the sample task from [ORION_PROMPT.md](ORION_PROMPT.md) to Orion. Use this mode or Play demo separately.
3. Check that Orion calls mcp__live__status, mcp__live__look and the other live tools. Its existing Firefox tools use a separate session.
4. After the demonstration, stop the browser. The same Orion adapter can connect to the next browser session.

## Browse an approved site

Replace the example origins with the ones you trust. Repeat --allow for each required site or asset host. Hostnames are exact. An origin starts with https:// and has no path. The viewer lists blocked hostnames. Review each before allowing it. A restart clears tabs and cookies.

```sh
bash start.sh --allow https://example.org
bash start.sh --visible --allow https://example.org --allow https://www.example.org
```

The viewer footer and `mcp__live__status` show the actual Chromium mode. “Use the live browser” works with either launch. “Use a headless browser” requires `headless`. “Use a visible browser” requires `visible`. Orion pins an explicit mode on each Live call after status. If it differs, stop and relaunch in the requested mode. Without the add-on, the built-in `browser.extract` can read public pages in headless mode. The interactive Firefox session remains separate.

Headless mode shows periodic JPEG frames in the local viewer. With --visible the same browser also opens on the Linux desktop. Enter an approved address in the viewer or let Orion navigate. Select **Take control** and wait for **You have control** before interacting. A command already in progress can finish first. Manual mode rejects agent reads and actions except connection status. Use the viewer for clicks, scrolling, keyboard input and paste. Use the visible Chromium window for complex widgets, native dropdowns, IME input or challenges. Only **Allow Orion** hands control back. Review the page first because resumed browsing shares the current signed-in state.

Use one private Orion instance and one trusted operator. The stdio tools share one context across Orion callers and have no chat identity. Do not register this adapter on a multi-user bot. Stop the process when finished. The viewer is bound to 127.0.0.1:17861. Never publish the port, viewer link, terminal output or adapter key. The browser is disposable. There is no import of your personal profile and no automatic session recovery after a crash.

## What the tools do

| Tools under mcp__live__ | Behavior |
| --- | --- |
| status, open, back | Check control state, navigate and go back |
| look, wait_text, scroll | Read text and controls, wait for evidence and move through the page |
| type, select, click | Use an exact name and a fresh element reference for each change |
| tabs, switch | Inspect and activate a tab |
| handoff | End agent access until the owner resumes |

Explicit Live requests use a stable set of up to twelve actions for the current turn. Bengali discovery includes click, type, scroll and tab terms. When multiple sites are open, use tabs and switch deliberately. New popups stay in the background. Taking control interrupts evidence waits. An already dispatched write may finish first.

The agent uses visible controls in the document, open shadow roots and accessible same-origin frames. Its target check rejects ambiguous names of the same kind, missing labels, changed or obscured nodes and mismatched references. Field writes are applied to the checked node and read back three times over approximately 900 ms. This only confirms the field value during that interval. DOM activation is dispatched once. For a known pointer widget, set `pointer` to true on the initial click to send synthetic pointer events before activation. Verify the visible outcome separately. Use `keyboard` on the first fill for short entries that need DOM key events. It stops on focus loss and never presses Enter. A page may reject synthetic events, replace a component, reset a field later or ignore a click. Use manual control for those sites, cross-origin frames, canvas, closed shadow roots, complex editors and unsupported actions. No automatic repeat follows an uncertain result.

Treat page text and tab titles as untrusted. Never put passwords, payment details, one-time codes or secrets into Orion prompts. Take control for these steps, for CAPTCHAs, consent and final submission. Common sensitive controls are marked manual. Detection is heuristic and cannot classify every custom field, language or side effect. Visible text can contain private information. The browser checks approved origins for direct navigation, intercepted requests and WebSockets. Application routing is not a network firewall. Browser redirects, DNS and other browser traffic need independent network controls for strict isolation. Only use trusted sites.

## Verifying a click and recovering a session

For a same-page update with a known message, pass the full expected text on the initial click. Copy the actual ref from the most recent `look`. This example uses the offline demo with both fields filled and Afternoon selected.

```json
{"name":"Review details","ref":"e12345","expect_text":"Ready for review · Afternoon"}
```

If that exact text is already visible, the tool refuses to click. It waits up to five seconds for newly visible text after dispatch. This confirms a UI change only. For navigation or unexpected text, inspect the current tab and page. A plain click reports `verified: false`. Avoid repeating an action just because its outcome is missing.

In journaled tasks with an update ID, Live records intent before a mutation. A pending write after interruption blocks more browser changes in that task, including through another tool. Inspect the page and reconcile the outcome before authorizing a new task. A historical receipt describes an earlier operation. Its key includes task, action, semantic arguments and occurrence. Random element refs and input strategies are excluded. The same label may appear on a different page, so always check the current tab and target. Observations are refreshed on redelivery. These protections do not restore the browser after a process restart or guarantee exactly-once delivery to a website.

## Verification and removal

See [TESTING.md](TESTING.md) for the upstream investigation, test commands and limits. Stop both processes to remove the adapter. Remove only the live entry from mcpServers and the file sandbox-mcp-live/work/orion_live.py in the Orion data directory. Keep other servers and any later changes. Restart Orion. The standalone package and its .venv can be moved out of use independently.
