# Platform readiness and diagnostic playbook

[Plan](../upgradeplan.md) · [S07, S11 and S12](FINDINGS.md)

Linux is the baseline. This is a proposed qualification matrix, not evidence of native support. Identify the actual running desktop, packaging, compositor and service context. A distribution name alone cannot determine whether a window is controllable.

## Shared discovery

Trace internal/tools/desktop_sessionenv300.go, sessionenv549.go, launch.go, ground.go, input.go and screenshot_portal.go through cmd/orion and cmd/oriond. Record the build digest, UID, active seat/session, session generation, desktop, display protocol, lock state, presence and reachability of the user bus, portal backend, accessibility support, file manager, browser package and available control protocol. Record availability only for private paths and sockets. Check stale values even when variables are set. Compare the exact same task from the terminal and the running service.

Use a desktop companion in the signed-in user's session. Authenticate local requests and bind each to the selected seat and actor. Route launch, observation and input through the same resolver. Invalidate on logout, user switch, lock, suspend, screen layout change or compositor restart. Cancel pending input when ownership changes. Never guess display numbers or borrow another user's session. Separate capabilities for window discovery, capture, input, browser control, file access and shell isolation.

| Proposed lane | Likely obstacle to test | Remediation and release witness |
|---|---|---|
| Ubuntu GNOME Wayland, Firefox Snap and alternative native package | Service starts before login, portal approval, package-specific profile visibility, running Firefox without BiDi | Probe user session, portal and actual protocol handshake separately. Offer a managed profile. Verify Nautilus location and Firefox context on cold and warm starts. A denied portal must end once with a reason. |
| Kali or Debian Plasma Wayland | KWin scripting or helper unavailable, Dolphin reuses a tab, fractional scaling | Probe KWin interface version and AT-SPI independently. Resolve active Dolphin tab location and window identity. Test 100/150% two-monitor move between observation and click. Reacquire geometry before action. |
| Fedora GNOME or KDE | Policy or namespace denial, portal backend mismatch across desktops | Record the denied capability and sanitized system diagnostic. Use supported packaging and user services. Keep host protections enabled. Confirm GUI read-only work can continue while shell is unavailable. |
| Mint Cinnamon, XFCE or Plasma X11 | Missing X authority, stale window IDs, title collisions and focus theft | Verify connection as active user, pair window ID with process and accessibility state. Check target again immediately before dispatch. Switch focus during test and expect zero stray keystrokes. |
| Arch or CachyOS rolling updates | Browser protocol, compositor or helper version changes independently | Maintain last-tested combinations. Run protocol, portal and input fixtures after updates. Disable just the failing adapter and report its version. |
| SSH, server, container and system service | No graphical session, missing bus, isolated filesystem or wrong UID | Provide CLI/files and supported isolated extraction. Mark interactive desktop unavailable until an authorized companion is attached. Confirm zero GUI launch loops. Test SSH with and without an active local seat. |
| WSL / WSLg | Linux GUI availability does not establish control of the Windows host | Distinguish Linux paths, GUI surfaces and Windows host operations. Permit only detected capabilities. Require separately authorized native broker for host windows. Test host Downloads versus Linux Downloads. |
| Native Windows, future port | POSIX locks, signals, process groups, Linux service and sandbox assumptions | First isolate platform primitives. Plan native file locks, Job Objects, per-user session process, UI Automation and OS capture consent. Separate service session from desktop. Test Unicode paths, file sharing violations, locked session, elevation boundary and process-tree cancellation. |
| Native macOS, future port | Linux procfs and service assumptions, Accessibility and screen permission, application identity | Plan signed user LaunchAgent, native process/file identity, Accessibility and ScreenCaptureKit adapters. Treat permissions independently. Verify revoke/regrant, Retina, Spaces, app restart and secure input without automatic retries. |
| Android and iOS, optional remote clients | Mobile lifecycle, background suspension and app isolation | Keep execution on paired host by default. Bind approvals to device and task with expiry. Test offline reconnect, duplicate delivery, stolen session revocation and notification privacy. Native control needs independent feasibility work. |

## Portability prerequisites

Baseline examples include syscall.Flock in cmd/orion/main.go:194, cmd/oriond/main.go:1245 and internal/filelock/filelock.go:147, process group termination in internal/hooks/hooks.go:666 and internal/mcp/client.go:916, cgroup checks in cmd/oriond/selfheal.go:205 and descriptor-path assumptions in internal/messaging/media_fd.go. Audit installer, paths, signals, permissions, atomic replacement, locking, subprocess cleanup and secure storage together. Build separate OS implementations with explicit unsupported results. Cross-compilation is an early diagnostic. Require native execution and denial tests before advertising support.

## Troubleshooting the reported failures

1. **Downloads** — resolve the owner's configured downloads directory, including localized names, symlinks within authorized roots and non-default locations. Distinguish missing path, missing handler, reused tab and hidden window. Require location evidence from the actual window. A PID or generic title is inconclusive.
2. **Firefox** — inventory installed channels and running profile. Distinguish executable present, window present, protocol reachable and correct tab attached. A normal browser without a control connection can satisfy an open-window task only with window proof. Keep personal profiles intact.
3. **Website/login** — check live context before spending model tokens. Distinguish offline, proxy, certificate failure, redirect, consent screen, sign-in requirement, site challenge and policy denial. Preserve legitimate redirects and require owner interaction for challenges. Re-observe the selected document on return.
4. **Screen/input** — test portal cancellation, focus theft, scaling, keyboard layout, Bengali text composition, hidden password fields and monitors with negative origins. Prefer semantic actions. If no reliable target exists, pause with the concrete missing capability.
5. **Resource limits** — repeat on representative 8 GB and 32 GB Linux machines with one browser then multiple tasks. Track RSS, CPU, open descriptors, browser children, queue wait and disk growth. Cap background tasks and profile concurrency, clear stale handles, keep one writer per seat. Never terminate an unrelated browser to recover capacity.

Qualify the owner's actual machine first. Run cold/warm, CLI/daemon, allowed/denied and restart cases separately. Publish supported, degraded, unsupported and untested per capability. A working browser protocol does not certify native desktop control.
