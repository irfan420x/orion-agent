# Target browser + computer-use architecture (proposal)

Goal: reliability comparable to an attentive human using their own authorized desktop. Not automation concealment, CAPTCHA solving, anti-bot evasion, credential theft, privilege escalation or unrestricted host access. Preserve owner control, supported site interfaces and local browser security.

## One system, three execution routes

| Intent | Primary adapter | Fallback | Valid proof |
|---|---|---|---|
| General answer / public information | compact no-tool / guarded fetch/search | isolated Chromium extraction (read-only) | source URL/current retrieved evidence |
| Open, inspect, interact with a live browser | managed headed Chrome/Chromium CDP or Firefox BiDi | approved accessible UI via desktop broker; human takeover if necessary | exact context ID + URL/title + DOM/accessibility evidence |
| Local window/app/file | desktop broker (native accessibility/windowing) | authorized portal screenshot+vision with focus recheck | native window ID, app identity, active path/state |
| Account login/challenge | existing owner-authenticated task workspace, or owner direct interaction | pause/resume with user | authorized session state from fresh page observation |
| External mutation | typed action on managed active context | stop when unknown, owner can reconcile | postcondition in exact context; explicit confirmation for sensitive effect |

Public extract MUST NOT satisfy an operation-on-current-tab request. Headless browser returned content is not a foreground browser. Never automate challenges or hide automation. The existing one-shot extract path remains a read-only tool with guard and isolated profile. No downloading credentials, cookies/storage, arbitrary JS/shell from content, or unapproved browser changes.

## Proposed modules (names illustrative; incremental migration)

- internal/computer/capability: SessionInfo (principal, UID, logind session/seat, displays, desktop, session generation, browser channels/versions, actual protocol capabilities, portal permissions, available vision). Discover via bounded user-session probes, invalidate on session switch/service restart. Single source for launch, input, screenshot, ground.
- internal/computer/broker: owner-session local worker (no root, socket permissions, peer-UID verification, per-device/seat lease). Constructor provides typed desktop methods; daemon/CLI request validated capabilities rather than reconstruct environment. Seat lock shared across agents. Kill only owned worker children; never kill user's browser/window just to retry.
- internal/browser/controller: task-scoped persistent connection and lifecycle; adapters for CDP and BiDi. Explicit choose/open/select tab, frame, popup, navigate, snapshot, scroll, focus, type, click, press supported key, download/read verified path after authorization, observe. Negotiated capabilities; support managed browser first, optional owner-connected approved browser profile. Never expose debugger on public interface. Separate local browser control from arbitrary scripts. Do not silently attach to existing unknown debug endpoint.
- internal/browser/policy: strict typed args normalization shared gate/executor; bind task, actor, origin, target context/action class, capability and approval. Recheck right before dispatch. Network boundary policy below renderer plus guarded navigation/redirect/fetch. No blanket private or admin service access, explicit selected LAN allowlist; no policy fallthrough. Per-principal isolated profiles, sandbox remains enabled.
- internal/browser/observe: accessibility tree / semantic DOM, bounded visible text; only approved target and frames; screenshot for canvas, remote apps, inaccessible elements, or required visual evidence. Untrusted elements never instructions. Hide passwords/OTP/payment screens and sensitive titles; fresh frames on navigation, mutation, focus change. Add observation hash, document generation and time. Browser text never claims verified state itself.
- internal/browser/act: preflight target disambiguation; typed action using opaque observed element reference (not CSS hallucinations); re-resolve identity, exact context+document+origin, visibility/enabled/focus; dispatch standard protocol actions; wait on relevant state condition (not fixed sleep alone). Standard accessible/native events for UI correctness, no evasion. On ambiguous targets, ask or re-observe once; no random clicking.
- internal/task: persistent intent+step plan with task ID; action ledger and checkpoint; typed outcome, budget reservation, state machine and retry policy; core/CLI/daemon share logic.
- internal/tools/browser.go, browser_session.go, cdp.go, launch.go, input.go, ground.go, screenshot.go: thin compatibility adapters until migration. Use strict existing parser and policy tests. Preserve all existing public action names until versioned adapter parity.

### Proposed state contract (illustrative Go types, no implementation in this PR)

    type TaskID string
    type Principal struct { Owner, Channel, Sender, Device, Session string }
    type Target struct {
        Browser, Profile, Context, Frame, Origin string
        DocumentEpoch uint64
        WindowID string
    }
    type Observation struct {
        ID, TaskID string
        Target Target
        CapturedAt time.Time
        URL, Title string
        Nodes []SemanticElement // bounded, redacted, untrusted data
        EvidenceRef string     // trusted internal producer + digest
        Completeness string    // full, partial, unavailable
    }
    type ActionRequest struct {
        ID, TaskID, ObservationID string
        Principal Principal
        Target Target
        Kind string
        ElementRef string
        ApprovalRef string
        Expected Predicate
    }
    type Outcome struct {
        ActionID, TaskID string
        Status string // refused, ready, dispatched, observed, verified, failed, unknown
        ReasonCode string
        Effect string // none, may-have-occurred, observed
        EvidenceRef string
        RetryClass string // safe-observe, retry-before-dispatch, owner-reconcile, terminal
        NewObservationID string
        Usage UsageBreakdown
    }

Server-owned IDs, canonical schema, bounded field lengths. Validate all enums and invariants. Action outcome not inferred from model generated prose or page text. Observation must be new enough, same actor/task/context and epoch; browser restart invalidates session generation. Trusted metadata is out-of-band from model-visible HTML. Keep redacted typed fields across journal, telemetry, final answer. Never persist secret entered values.

## Flow states and retries

Start → authorize intent → capability preflight → select managed context → observe → plan bounded next actions → gate/recheck → durable intent → dispatch at most once → observe → verify predicate → complete or checkpoint. If site asks login, pause owner handoff and release irrelevant resources without losing task context. On owner return re-resolve origin/context and expiry; new scope requires confirmation.

Cancellation before dispatch: no effect, safe to report. Cancellation/timeout after dispatch: unknown until verified; never blind fallback/duplicate submit. Retry read-only observation once or bounded jitter for transient transports. If domain/OAuth redirects, use authorized origin only; pause at cross-origin boundary. Failed/unknown task ends with explicit evidence, reason and remedy; no gratuitous replan with shell. Use dependency-specific timeouts, no fixed 30s for every step. Budget/deadline includes waiting and provider retries, but owner wait shown separately.

### Real desktop support
- Ubuntu GNOME Wayland: X11-only wmctrl/xdotool cannot prove native windows. Probe GNOME/AT-SPI, approved portal ScreenCast/Screenshot/RemoteDesktop and user permission; use native accessible identity where supported. No portal permission bypass.
- KDE Plasma Wayland: KWin query/AT-SPI + approved portal/native backend. Coordinate scaling/fractional DPI/monitor transformations, focus before act; refuse unsupported compositor. KWin helpers scoped and cleaned up.
- X11: native accessible + window metadata and standard owner-authorized input; XWayland detection not same as native Wayland.
- systemd-user, CLI, SSH: locate correct local owner session, not whichever stale display/socket is first. If no unlocked authorized GUI, report blocker. Run daemon as regular owner UID. No unattended screen/input unless explicitly designed with separate permission; default deny.
- Browser installed as Snap, DEB, Flatpak, ESR, Chrome: doctor tests real capabilities, profile/runtime dirs, protocol endpoints. Prefer a managed controllable headed workspace. If owner already runs personal browser without remote protocol, don't restart it; offer to open managed session or owner-approved attach.
- Vision: main model supports image or existing aux vision adapter under owner-approved provider and budget; never send sensitive screenshot externally. DOM/a11y first, screenshot cropped to allowed region, diff/delta instead of repeated full screen; if no vision route, honest limitation rather than blind action.

## Browser acceptance semantics

Examples:
- Open Downloads: actual file-manager window identity and requested folder/path must match; child PID or generic Downloads text alone insufficient.
- Open Firefox: active managed Firefox window or launched verified window, not shell command accepted.
- Navigate a requested URL: actual live context ID, final URL, load readiness/title; redirect reported as such, not claim requested URL displayed if it differs.
- Read current tab title: browser adapter in selected context; never fetch URL as replacement.
- Login: owner enters credentials directly in browser or uses approved secure input, fresh authenticated observation; challenge remains manual.
- Change website state: target predicate identified before action; confirm sensitive irreversible change; fresh observation after action and specific state, not keyword on unrelated page. Unknown state never claim success.

## Token use architecture

Build one request after selecting provider and minimizing tools/history; reserve input+output and auxiliary spend, reconcile usage. Task state outside prose, observation deltas with evidence references, model sees only useful context (short plan + last relevant results). Exact tool schema and minimal tools per route; don't repeat entire catalog on simple turns. Preserve system+user instructions and necessary tool-call/result pairs. Side calls/compaction/memory/vision/subagent spend attributed; throttle/coalesce if no new evidence. Deterministic code completes mechanical observations/chains; model decides semantic intent and uncertainty. No extra provider call just to say success when typed proof exists. Never sacrifice actual verification to hit arbitrary token target. Owner sees actual usage total, estimated missing usage, elapsed wait and terminal reason.

## Human takeover contract

Explicit status WAITING_FOR_OWNER with origin/context and reason, never ask for password in chat. Owner manipulates actual authorized browser; agent does not issue input concurrently. Continue button or CLI command binds same actor/task and revalidates session/context; expiry/cancel ends task. No storing secrets in transcript, screenshot, memory, logs, approvals or journal. Do not circumvent access control, rate limits, bot protection or site policy. Respect external services and authorization.
