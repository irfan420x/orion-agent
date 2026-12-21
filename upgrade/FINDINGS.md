# Evidence-driven audit findings

Baseline f4cc692349e9d19ec96d06c83da2ff74de1a8276. Paths/line numbers refer to baseline. P0 = release/security/irreversible-effect blocker; P1 = major correctness/reliability; P2 = maintenance/product improvement. **Confirmed** = observed source/config/CI behavior, not necessarily reproduced runtime incident. **Risk** = source-derived scenario requiring reproduction. Historical owner runs lack deployed SHA, logs and environment.

| ID | Priority / evidence | Summary |
|---|---|---|
| S01 | P0 confirmed | Main CI red, latest gofmt failure skips every substantive Go gate. |
| S02 | P0 confirmed limitation | Browser reconnects per action and always chooses first tab; no stable tab/frame identity. |
| S03 | P0 risk | Mutating browser grant keyed chat+origin/time/uses, not task or actor. |
| S04 | P0 risk | Global persistent extract profile; context-free lock waits even after cancellation. |
| S05 | P0 confirmed limitation | VERIFY FAIL and unverified launch may return nil error; typed semantic success not universal. |
| S06 | P0 risk | Journal records post-execution; input redelivery reexecutes; browser journal may replay stale evidence. |
| S07 | P0 confirmed behavior/risk | Sandbox defaults warn-and-run if bwrap unavailable. |
| S08 | P0 risk | Browser hostname resolution verdict cached; actual renderer connection not proven by this check; private access broad. |
| S09 | P1 confirmed | Ceiling exists but estimate and actual narrowed request differ; no one unified reservation for first/final/retries/side calls. |
| S10 | P1 risk | Shared capture counter resets single per-turn counter across chat agents. |
| S11 | P1 confirmed limitation | Headless extraction isn't foreground tab success; existing Firefox without BiDi is not session-controllable. |
| S12 | P1 historical + design risk | GUI discovery/verification differs across launch/screenshot/ground/input. |
| S13 | P1 risk | Secret code-only login handoff; other login methods need human takeover. |
| S14 | P1 risk | Round-specific result-text rules and large files create brittle promotion dependencies. |
| S15 | P2 confirmed | Docs/tool descriptions conflict with current approval/profile behavior. |

## S01 — restore CI before features
- .github/workflows/ci.yml:25-62: gofmt first; [job](https://github.com/irfan420x/orion-agent/actions/runs/50481557254/job/155764529276) names internal/core/maxsteps_test.go. Other 14 latest runs failed; three spot-checked at gofmt. README 4,230 badge is not current proof.
- Fix: format-only baseline PR, make ci, required exact merged tree checks, merge queue/rebase, prevent whole-file promotion. Every patch includes production caller regression. Keep skip census and artifact SHA.
- Done: exact main green, three fresh shuffled passes, no skipped mandatory jobs, live canary.

## S02 — explicit browser context
- internal/tools/browser_session.go:200-285 connects each action, defers close. :1044-1086 calls session.new/getTree and selects **tree.Contexts[0]**, not necessarily active tab. :1087-1231 event subscription/intercept on each connection, affecting all tabs during action.
- browser.go:187-229 shared chat lease, snapshot, dialog arms. browser_stale297.go binds latest snapshot by chat/origin rather than persistent tab/document epoch. Origin checks at browser_session.go:293-352 are good but same origin does not prove same document.
- Risk: popup/OAuth, same-site two tabs, owner switches focus, iframe/shadow DOM, reload, reconnect. Wrong target can pass same-origin check.
- Fix: persistent scoped controller; context/target/frame ID, document epoch and snapshot ID; recheck identity and owner focus; capture popup from event, not guessed; capabilities by browser. No arbitrary shell or coordinate clicking to make up for wrong target.
- Done: local same-origin tabs with distinct state, popup, frame, reload; 100 randomized scenarios with zero wrong-target mutations.

## S03 — scope grants to owner task
- internal/permissions/gate_browsergrant647.go:35-45,83-125: grant keyed chat+origin, 10 minutes/20 uses; no sender, task, tab, document or allowed-intent scope. Comment acknowledges subsequent type values not card-shown. gate.go:1831-1856,1914-1934: full read operations auto-allow; mutating grant consumed/created. Deny-first ordering is good; preserve it.
- browser_session.go:162-196 lease chat-only five-minute idle; app/chats.go:306-307 shares registry. Shared chat and new task scenarios must be tested (channel allowlists may mitigate specific risks).
- Fix: principal=(owner, channel, sender, device, session), task ID, allowed action set and target context/origins, expiry, usage, revocation. Fresh explicit confirmation before irreversible/sensitive effect (payments, account change, send, submit, deletion, upload); read-only UI operation not endless cards. Never grant challenge bypass or credentials; no child/unattended access by default.
- Done: other task/sender/context/origin, expired/revoked grant and sensitive operation refused with zero effects.

## S04 — browser profile isolation and cancellation
- browser_profile565.go:25-31,62-90 retains cookies in shared chrome-profile; browser.go:335-380 starts timeout then global mutex Lock (not cancellable) and later cmd.Start. Useful existing symlink checks, process group cleanup and bounded port file.
- Risk: task/chat cross-contamination, inter-process profile collision, canceled queued extract may launch before ctx recheck. Reproduce using local authorized cookie fixture.
- Fix: ephemeral anonymous default; optional named owner workspace profile, per-principal/profile process lock and cancellable semaphore, ctx before spawn; bounded retention and cleanup. Never export cookies/storage.
- Done: two isolated profiles, no shared marker; cancelled queued request starts zero processes; clean orphan scan.

## S05 — semantic outcome not transport success
- browser_session.go:395-411 discards bool from verifyState650 and returns text+nil even VERIFY FAIL. browser_verify650.go:109-129,147-161 matches origin+body text using boundary/negation; clean phrase elsewhere may not prove selected state. core/verifyfinal655.go:223+ anchors latest verdict to tool-call ID (good) but still reconstructs outcome from text.
- launch.go:934-968 returns verified or started/unverified text+nil, with repeat guard. tools/result.go:553-609 already has Failed and Truncated; registry.go:338-349 text-only Execute discards structured result. Existing FAIL-to-recover semantics deliberate; don't blindly turn every unknown into retry/error.
- Fix: typed ActionOutcome and Observation: accepted/dispatched/unknown/failed/verified/blocked, expected predicate and actual evidence reference, retry class. Core/CLI/daemon render typed envelope; separate untrusted page data. Actual URL/title in exact context, selected UI state/value and baseline/postcondition before claiming mutation. No success from PID alone.
- Done: absent/negated/explanatory text and pre-existing affordance don't produce success; FAIL metrics/footer agree; unknown never treated as retryable automatically.

## S06 — crash-safe effects and fresh observations
- core/agent_tools.go:294-321,394+ journal lookup before execution, Record afterward; :520-551 excludes input and explicitly re-runs on redelivery, though non-idempotent. Browser not excluded: logged snapshot/verify may be stale. core/tooljournal.go:317-383 identity updateID/tool/canonical args/occurrence; no durable pre-dispatch action state.
- browser_session.go:363-384,421-435,460-476 action may take effect before settle/snapshot fails. Navigate has may-have-landed classification; chain recovery browser_chainrecover662.go tracks completed/unknown legs. Extend typed handling.
- Fix: durable intent with task/action ID, target/approval digest and prepared/dispatched/observed/verified/unknown state, write before dispatch. Read-only reconcile after reconnect; don't reexecute unresolved mutation. Observations recaptured after redelivery. Secrets never persisted; bounded retention.
- Done: kill after dispatch/before journal record, deliver update again; one effect or explicit unknown, never duplicate. Exactly-once impossible for arbitrary external services; communicate uncertainty.

## S07 — fail-closed production shell
- config.go:1482-1524,1618-1643, tools/shell.go:1247-1330 and README: default sandbox off if bwrap unavailable with warning; enabled sandbox establishment failure fallback configurable. Existing namespace/seccomp/guard useful.
- Risk: operator assumes all runs sandboxed, especially systemd/user namespace constraints.
- Fix: production profile requires successful real probe before arbitrary exec; explicit owner opt-out/time-bounded authorization with UI/audit. Dedicated launch broker rather than unsandboxed shell. Run as owner UID, not root; preserve denylist/egress.
- Done: bwrap missing, namespace unavailable, seccomp fail refuses until explicit permitted alternative; no silent downgrade.

## S08 — enforce network policy at connection boundary
- browser.go:1323-1446,1501-1555 validates scheme/credentials/public IP, caches host verdict. Renderer resolves/connects independently; this check alone doesn't prove renderer destination. Full session deliberately allows private/loopback/unresolved names; browser_auto.go:149-165 special full private fallthrough. web.go separate guarded HTTP fetch not proof for browser socket.
- Risk (not demonstrated exploit): redirects, DNS changes, workers, ws/subresource/background requests and local sensitive APIs cross different surfaces. Use controlled local fixtures only.
- Fix: policy below renderer protocol, validated connection-time destination, isolated managed profile/network, explicit owner-approved local services rather than blanket localhost; protect Orion/credential/admin/metadata endpoints. Intercept scoped managed contexts and persistent until task end; stop when policy can't be enforced. No bypass or stealth.
- Done: allowed fixture reachable only in authorized mode; denied fixtures receive zero requests. Verify redirects, frames/popups, ws and teardown.

## S09 — one exact budget reservation
- core/agent.go:1453-1467 calls ceilingHardStop on step>0 and !forceFinalStep. turnceiling.go:184-205 estimates trimmed messages + a.toolDefinitions, max(lastPrompt, estimate). agent.go:1514-1587 later evicts screenshots/narrows/removes definitions. Projection can overstate narrowed request while first/forced-final bypass precheck; completion/retry reservations not explicit. Do not claim production caller missing in this SHA.
- 65,536 normal, 131,072 default interactive grace, 25,000 simple-browser and side-channel handling in browserbudget314.go are intended improvements. Preserve owner explicit limits.
- Fix: build exact request once (post image eviction, narrowed tools, provider wire format), estimate actual provider payload, reserve completion/side/retries/children before every call, reconcile actual/estimated. Chat-only no tool catalog; compact browser delta. On checkpoint save allowed resume; no silent extra spend. Separate cached/uncached billing.
- Done: oversized full catalog but small selected request fits; explicit tiny limit doesn't send unaffordable call; missing usage conservatively estimated; all legs included in aggregate.

## S10 — per-task capture budget
- app/app.go:345+ shared CaptureBudget; app/chats.go:307,2199 share a.Tools; core/agent.go:611 BeginTurn; tools/result.go:625-634 fans out; capturebudget.go:95-164 single turnCalls reset. Mutex protects memory but not logical tenant/task isolation. Child registries share without reset.
- Risk: concurrent chat B resets A, refund anonymous slot, interference; reproduce with actual two agents/fake clock.
- Fix: task/actor/session reservation IDs with exact refund, shared hourly quota separate, global desktop-seat mutation lock, lifecycle/cancel, actor-bound caches.
- Done: concurrent parents/children have separate turn counts, hourly aggregate correct, refund exactly once without effects.

## S11 — choose browsing route from intent
- browser_auto.go:26-125 headless first, nonempty content succeeds; session navigate next, OS launch last. Page title from fetch isn't current tab. browser_autolaunch.go:131-173 Firefox running without BiDi: navigate hands URL to launch, snapshot/click fail.
- Fix: goal=public extract / live operation / active tab observation, choose before auto; persistent headed CDP/BiDi for live task, OS accessibility/screenshot only for permitted local surfaces. If no control capability, ask owner to open managed browser or connect explicit profile; never close personal browser without consent or falsely claim control.
- Done: title live-tab test requires context/current title+URL from live adapter, no fetch substitution. Snap and non-snap cold/warm browser.

## S12 — desktop platform capability, not simply Ubuntu
- Historical docs/launch-session-env-rootcause-2026-12-16.md and docs/launch-cli-downloads-174-rootcause-2026-12-16.md identify env and generic title issues at old SHAs, not current live proof.
- Current mitigation desktop_sessionenv300.go:36-86 repairs missing env, sessionenv549.go:101-136 systemd user manager discovery when both displays unset; residual unknown Wayland desktop fail closed. launch.go:2086+ and :2615+ process/window verification, input.go:2806+ KWin checks, ground.go:675+ window matching, screenshot_portal.go Wayland capture.
- Fix: one active logind seat/uid/desktop/session-generation resolver for launch, ground, screenshot, input; invalidate stale env, no guessed display/DBus. KDE KWin, GNOME AT-SPI+portal, X11, unsupported/headless explicit. Folder evidence native window ID/path; existing window valid only if matches; compositor permission via user consent, no bypass.
- Done: CLI/daemon on GNOME Wayland, Plasma Wayland, X11, SSH with desktop, headless, Snap/DEB; fail once when unavailable. No repeated environment probes or retries.

## S13–S15 — auth, maintenance, documentation
- browser_codehandoff649.go:328+ owner secret code question/origin selector recheck, messaging/question.go:527+,822+ secret transport. Ordinary browser type forbids password/OTP/payment. Retain. CAPTCHA/MFA/password manager/passkey/OAuth require owner interaction; never solve challenge or expose secrets in model/logs/screenshots. Prefer direct local browser entry (messaging transport may retain messages); re-snapshot after return. Test expiry/decline/wrong actor.
- Large files: core/agent.go 2,137 lines; browser_session.go 2,083; launch 3,375; input 3,228; ground 3,030; cron 4,027. Round helpers and overlapping steering. browser_session.go:1130-1198 comments document past whole-file promotion dropping subscription wiring. Characterize then consolidate by responsibility; not delete regression tests. Rebase and union-test.
- README says session approval per action; full mode permits ordinary browser and same-origin grant. Tool description headless no login state though persistent profile retains site cookies (not owner Firefox). Update actual scopes and profile semantics; tests counts from green job, not badge. Human-like means reliable observation/action/verification and accessible owner control, no fingerprint spoofing or evasion.
