# Staged-update runbook — Orion daemon on irfan-x

**Status:** written 2026-12-11 from the procedure as proven live that day
(systemd cutover, unit re-installs, a binary swap with fallbacks kept, and
three config-only restarts). Follow it top to bottom; do not improvise a
shorter path. Where a fact was not proven, this runbook says so explicitly
(UNVERIFIED / pending) instead of asserting it.

## Purpose and scope

Update the live Orion daemon — new binary, config-only change, or unit-file
change — and prove afterwards that Telegram polling is healthy. The shape is
always the same:

```
build → verify (suites) → stage (fallbacks kept first) → restart → polling check
```

A deploy is **not** proven by a banner alone. It is proven by the
post-restart verification in §6, including the full 2-minute polling check.

Variants: binary update (§3–§6), config-only change (§7), unit-file change
(§8). All three end with the same restart + verification.

## Live layout (as proven 2026-12-11)

| Thing | Value |
|---|---|
| Host | laptop `irfan-x`, reached with `ssh -F /home/hatch/.ssh/config irfan-x` (always the `-F` form; plain `ssh irfan-x` can silently miss the proxy config) |
| Unit | systemd **user** unit `orion`, installed at `~/.config/systemd/user/orion.service`, repo copy `deploy/systemd/orion.service` (the single shipped unit) |
| Binaries | `/home/irfan/.orion/bin/oriond` (daemon) and `/home/irfan/.orion/bin/orion` (CLI) |
| Fallbacks | previous binaries kept beside them as `oriond.prev-<prev-sha>` / `orion.prev-<prev-sha>`; previous installed unit as `~/.config/systemd/user/orion.service.prev-<prev-sha>` (§8) |
| Deployed-sha marker | `~/.orion/bin/DEPLOYED` — written at staging (§3), completed in §6.4, read in §1. **Does not exist yet** (checked 2026-12-11, M-B5b): the first deploy following this version of the runbook creates it, and it is the source of truth for `<prev-sha>` from then on |
| Digest manifests | `~/.orion/bin/DEPLOYED.manifest` (live pair) and `~/.orion/bin/PREV.manifest` (`.prev-<prev-sha>` pair) — SHA-bound sha256+size per binary, created/verified with `tools/deploymanifest` (§1/§3/§9). A filename or marker line alone never proves identity; a manifest mismatch aborts the deploy/rollback |
| Config | `/home/irfan/.orion/config.json`, mode `0600`; backups `config.json.bak-<milestone>-<yyyymmdd>` beside it |
| Logs | journal only: `journalctl --user -u orion`. oriond writes all log lines to stderr; under systemd there is **no log file** |
| Linger | enabled (`loginctl show-user irfan -p Linger` → `Linger=yes`), so the unit starts at boot and survives logout |
| Source tree on laptop | `~/orion-fix-hermes-gaps` (plain rsynced tree, no `.git`) |
| Go toolchains | VM: `~/go1.27.4/bin/go`; laptop: `~/go-sdk/go/bin/go` (not on PATH) |
| Health endpoint | `http://127.0.0.1:6060/debug/poll-health` on the laptop (loopback only; §6.3) |

Placeholders below: `<prev-sha>` = commit the live binary was built from
(read from `~/.orion/bin/DEPLOYED`, §1 — `--version` prints no sha, so it
cannot answer this), `<new-sha>` = commit being deployed, `<tag>` = a short
unique label for temp dirs, `<pid>` = the daemon pid you just read. Replace
them before running.

## Hard rules (every variant, no exceptions)

1. **Instance counts.** Before any restart: VM `oriond` count **0**, laptop
   count exactly **1**. Two instances polling the same Telegram token cause
   409 conflicts and break the bot. The VM bot stays off.
2. **Secrets.** Never print, paste, or record secret values (tokens, API
   keys). Config diffs report changed key *paths* only. `orion config show`
   masks secrets; keep it that way in anything you save.
3. **Fallbacks before replacement.** Keep the previous binaries (or a config
   backup, or the installed unit file, §8) *before* touching the live ones,
   so rollback (§9) is always a restore, never a rebuild.
4. **Budget.** The per-chat daily budget is unlimited by default
   (`per_chat_daily_token_budget` 0; a finite cap is opt-in) and the
   usage alert threshold is info-only — it never refuses a turn.
   Telegram verification turns still spend real provider tokens, so
   do not burn them on checks the journal/CLI can answer. For
   verification turns, use the CLI with a scratch `HOME` instead of
   Telegram.
5. **Sandbox hardening.** Do **not** add `ProtectSystem` or `PrivateTmp` to
   the user unit: both create a mount namespace in which the bwrap sandbox
   probe fails on this host (Ubuntu 26.04,
   `kernel.apparmor_restrict_unprivileged_userns=1`), leaving
   `sandbox unavailable`, refusing code_exec/MCP confinement and
   an enabled `shell_exec` sandbox (KA default-on when bwrap is
   available). Only
   `NoNewPrivileges=true` is kept; it was verified harmless to the probe.
   (Full evidence: header of `deploy/systemd/orion.service`.)
6. **Config changes need a restart.** Editing `config.json` alone changes
   nothing in the running daemon; every config-only update ends with
   `systemctl --user restart orion` + §6 verification.

## 1. Preconditions

- The change is committed in the worktree (binary/unit variants) or is a
  single, named config field (config variant). Know `<prev-sha>` and
  `<new-sha>`. `<prev-sha>` comes from the deployed-sha marker on the
  laptop — `--version` prints only the release version, no commit:

```sh
ssh -F /home/hatch/.ssh/config irfan-x 'cat ~/.orion/bin/DEPLOYED; ls ~/.orion/bin/*.prev-*'
```

  The marker's `sha=` line is `<prev-sha>`; cross-check it against the
  fallback filenames beside it (the newest `*.prev-<sha>` pair should be
  the deploy before the live one). When `DEPLOYED.manifest` exists,
  verify the live pair against it before trusting `<prev-sha>` —
  `go run ./tools/deploymanifest verify -manifest ~/.orion/bin/DEPLOYED.manifest -dir ~/.orion/bin -sha <prev-sha>`
  must exit 0; a mismatch means the live bytes are not the recorded
  build, so stop and record that instead of deploying over it. **First deploy under this runbook
  version only:** the marker does not exist yet (checked 2026-12-11), so
  take `<prev-sha>` from the most recent deploy record (§6.4 of the last
  deploy) and cross-check it against the `*.prev-*` fallback chain and
  the live binaries' mtimes; note in the record that it was derived this
  way. That deploy creates the marker in §3, and every deploy after it
  reads `<prev-sha>` from the marker — inference is not load-bearing
  again.
- Record the current live state before touching anything (on the laptop
  unless noted):

```sh
pgrep -c oriond            # VM: must print 0
ssh -F /home/hatch/.ssh/config irfan-x 'pgrep -c oriond'   # laptop: must print 1
ssh -F /home/hatch/.ssh/config irfan-x \
  'systemctl --user is-enabled orion; systemctl --user is-active orion;
   systemctl --user show orion -p MainPID -p NRestarts -p ActiveState -p SubState;
   stat -c "%a %n" ~/.orion/config.json'
```

  (`pgrep -c` exits 1 when the count is 0; the printed number is what
  matters.) Expected: `enabled`, `active`, `ActiveState=active`, `SubState=running`,
  config mode `600`. Note the current `MainPID` as the old pid, and confirm
  its exe: `readlink /proc/<pid>/exe` → `/home/irfan/.orion/bin/oriond`.
  If any of this is off, stop and fix that first — do not deploy onto a
  broken baseline.

## 2. Build and verify (suites before staging)

`GOTMPDIR` must be under `/tmp` (never `/home`) and `TMPDIR` unset, on both
hosts; use a fresh `<tag>` per run so concurrent runs cannot clean each
other's temp dirs.

VM (in the worktree):

```sh
cd ~/workspace/orion-fix-hermes-gaps
mkdir -p /tmp/gotmp-<tag>
env -u TMPDIR GOTMPDIR=/tmp/gotmp-<tag> ~/go1.27.4/bin/go test ./... -count=1 -v
```

Sync the tree to the laptop and run the suite there too. The laptop tree is
a plain mirror (no `.git`); `--delete` means anything laptop-only inside
`~/orion-fix-hermes-gaps` is removed by the sync — keep nothing precious
there.

```sh
rsync -a --delete --exclude=.git -e 'ssh -F /home/hatch/.ssh/config' \
  ~/workspace/orion-fix-hermes-gaps/ irfan-x:orion-fix-hermes-gaps/
ssh -F /home/hatch/.ssh/config irfan-x \
  'cd ~/orion-fix-hermes-gaps && mkdir -p /tmp/gotmp-<tag>-laptop &&
   env -u TMPDIR GOTMPDIR=/tmp/gotmp-<tag>-laptop ~/go-sdk/go/bin/go test ./... -count=1 -v'
```

Pass bar on **both** hosts: exit 0, **42/42 packages ok, 0 FAIL**. Record the
exact PASS / FAIL / SKIP counts from the `-v` output; skip counts differ by
host environment, so record them rather than expecting a fixed number. Do
not stage anything on a red suite. Doc counts are
reference-environment-qualified and are not a CI-status claim; CI
failures are recorded in `docs/test-flake-census.md` and current CI
state is the live CI badge in the README / GitHub Actions.

Counts are **top-level only** (subtests print indented `--- PASS` lines and
are not counted — this matches the README total). Save each run's output
and count with:

```sh
grep -c '^--- PASS' <suite-log>; grep -c '^--- FAIL' <suite-log>; grep -c '^--- SKIP' <suite-log>
```

Expected laptop skips while pprof is enabled live: the three
disabled-endpoint tests (`TestDaemonDebugEndpointDisabled` in `cmd/orion`
and `cmd/oriond`, `TestTelegramPollDebugEndpointDisabled` in `cmd/orion`)
dial 127.0.0.1:6060 expecting refusal, but the live daemon's pprof endpoint
owns that port on the deploy host (§6.2/§6.3 require it up, and hard rule 1
forbids stopping the daemon to free it). Those three tests therefore
**skip** when something already listens on 6060 before they start — that
skip on the laptop is expected, not a failure, and the laptop suite is
green with them among the skips. The **VM suite is the full gate** for
those three: no listener there, so they must run and pass on the VM. If
they fail (rather than skip) on the laptop, or fail/skip on the VM, the
suite is red — do not stage.

## 3. Stage the new binaries (laptop)

Build on the laptop from the synced tree. Build to staging names inside the
bin dir, then rename into place (the atomic temp+rename pattern `install.sh`
uses) — never write directly over the live binary path.

```sh
ssh -F /home/hatch/.ssh/config irfan-x
cd ~/orion-fix-hermes-gaps
mkdir -p /tmp/gotmp-<tag>-build
env -u TMPDIR GOTMPDIR=/tmp/gotmp-<tag>-build ~/go-sdk/go/bin/go build \
  -o ~/.orion/bin/.stage-oriond-<new-sha> ./cmd/oriond
env -u TMPDIR GOTMPDIR=/tmp/gotmp-<tag>-build ~/go-sdk/go/bin/go build \
  -o ~/.orion/bin/.stage-orion-<new-sha> ./cmd/orion
~/.orion/bin/.stage-oriond-<new-sha> --version
```

Keep the fallbacks **before** replacing anything, then swap:

```sh
cp -p ~/.orion/bin/oriond ~/.orion/bin/oriond.prev-<prev-sha>
cp -p ~/.orion/bin/orion  ~/.orion/bin/orion.prev-<prev-sha>
~/go-sdk/go/bin/go run ./tools/deploymanifest create -sha '<prev-sha>' \
  -out ~/.orion/bin/PREV.manifest \
  ~/.orion/bin/oriond.prev-<prev-sha> ~/.orion/bin/orion.prev-<prev-sha>
mv -f ~/.orion/bin/.stage-oriond-<new-sha> ~/.orion/bin/oriond
mv -f ~/.orion/bin/.stage-orion-<new-sha>  ~/.orion/bin/orion
~/go-sdk/go/bin/go run ./tools/deploymanifest create -sha '<new-sha>' \
  -out ~/.orion/bin/DEPLOYED.manifest \
  ~/.orion/bin/oriond ~/.orion/bin/orion
printf 'sha=%s\nstaged_at=%s\n' '<new-sha>' "$(date -Is)" > ~/.orion/bin/DEPLOYED
ls -l ~/.orion/bin/oriond ~/.orion/bin/orion \
      ~/.orion/bin/oriond.prev-<prev-sha> ~/.orion/bin/orion.prev-<prev-sha>
cat ~/.orion/bin/DEPLOYED
```

The `DEPLOYED` marker is written here, as part of staging, so the next
deploy reads `<prev-sha>` from it in §1 (`--version` carries no sha).
§6.4 adds the new pid to it once verification passes; a rollback (§9)
rewrites it to `<prev-sha>`. Config-only (§7) and unit-file (§8) updates
do not change the binary, so they leave the marker untouched.

Note: the proven staged updates replaced `oriond` + `orion` only.
`install.sh` also builds an `orion-seccomp` launcher that must sit beside
the `orion` binary; the 2026-12-11 updates did not record touching it. If a
change touches the sandbox launcher, treat its staging as **UNVERIFIED** by
this runbook and verify explicitly before deploying.

## 4. Pre-restart re-check

Immediately before restarting, re-confirm the hard-rule counts (state may
have changed during the build):

```sh
pgrep -c oriond            # VM: 0
ssh -F /home/hatch/.ssh/config irfan-x 'pgrep -c oriond'   # laptop: 1
```

## 5. Restart

```sh
ssh -F /home/hatch/.ssh/config irfan-x 'date "+%Y-%m-%d %H:%M:%S"; systemctl --user restart orion'
```

Note the restart time **as read on the laptop** (the `date` output above,
laptop-local time); §6 reads the journal from that moment. Do not note the
time on the VM and paste it into a laptop `journalctl`: the VM clock is UTC
and the laptop is +08, so a VM-noted time silently selects the wrong
journal window (and can pass the polling check on an empty one).

## 6. Post-restart verification (the deploy rule)

All of §6.1–§6.3 must pass. If any fails, go to §9 (rollback) — do not
declare the deploy done and do not stack another change on top.

### 6.1 Process and unit

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'pgrep -c oriond;
   systemctl --user is-enabled orion; systemctl --user is-active orion;
   systemctl --user show orion -p MainPID -p NRestarts -p ActiveState -p SubState'
ssh -F /home/hatch/.ssh/config irfan-x 'readlink /proc/<pid>/exe'
pgrep -c oriond            # VM: still 0
```

Expected: laptop count exactly **1**, VM **0**; unit `enabled` / `active` /
`running`; `MainPID` is a **new** pid (different from the old one recorded
in §1); exe is `/home/irfan/.orion/bin/oriond`; `NRestarts` as expected for
a manual restart (0 after a manual restart in the proven runs; it counts
supervisor-initiated restarts, e.g. the kill test showed `NRestarts=1`).

### 6.2 Journal lines and the 2-minute polling check

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'journalctl --user -u orion --since "<restart time>" --no-pager'
```

`<restart time>` is the literal laptop-local string noted in §5
(`YYYY-MM-DD HH:MM:SS` as printed by `date` on the laptop) — not a
VM-clock time; see §5 for the timezone trap.

The new pid's startup lines must include:

- Banner: `oriond running as @Fnff_bot (provider or-free, model or-free); version …; pid <pid>; data dir /home/irfan/.orion; config /home/irfan/.orion/config.json`
  (provider/model as configured; pid must match §6.1).
- `oriond: sandbox available (ordering bwrap)` — if this instead says
  `sandbox unavailable`, the deploy is not healthy even if polling works;
  see hard rule 5 before anything else.
- `budget: daily usage alert threshold <threshold> tokens per chat (owner notified once per chat per day)`
  (when the threshold is configured, as it currently is; the number
  is whatever `daily_budget_alert_threshold_tokens` is set to).
- `oriond: debug pprof listening on 127.0.0.1:6060` (when
  `debug.pprof_enabled` is true, as it currently is; a bind failure logs a
  warning and the bot keeps running without the endpoint — treat a missing
  line as a failed check until explained).
- `oriond: telegram poll: allowed_updates filter set to [message callback_query]`
  (appears within roughly the first minute in the proven runs).

Then wait the **full 2 minutes** from the restart and re-read the journal
for the whole window. Pass bar: **0 malformed-response errors and 0
error/failed/panic lines**, pid unchanged, count still 1. Normal polling
does not log per-`getUpdates` lines, so polling health is evidenced by the
filter-set line + zero errors + process alive + §6.3 — absence of errors in
a window with no inbound updates is the proven standard, and it is also its
limit: it does not by itself prove a live turn works.

### 6.3 Health endpoint

Run on the laptop itself (loopback only by construction; unreachable via
LAN/Tailscale — a refused connection from another host is expected, not a
failure):

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'curl -s -w "\nhttp_code=%{http_code}\n" http://127.0.0.1:6060/debug/poll-health;
   ss -tlnp | grep :6060'
```

Pass bar: HTTP 200 **and** a body with `healthy=true` **and** a *recent*
`last_completed` timestamp (seconds old, not the zero time
`0001-01-01T00:00:00Z`). The socket must be owned by `oriond` on
`127.0.0.1:6060` only.

Warnings, all proven or code-verified 2026-12-11:

- **HTTP 200 ≠ healthy.** The status is always 200 when the route exists;
  health is in the body (`healthy=` / `reason=`). Unhealthy reasons include
  `polling not started`, `rebuilding poll transport`,
  `backing off after transient poll error`,
  `<n> consecutive poll timeout(s)`, and
  `no completed poll for >= <interval>`. A refused/non-200 response means
  the endpoint is disabled or the daemon is down, not poll ill-health.
- **First-120s window.** For up to 120s after the poll loop starts,
  `healthy=true` can appear with `last_completed=0001-01-01T00:00:00Z`
  (watchdog baseline is loop start). Right after a restart, require a
  recent `last_completed`; if it is still zero, wait and re-check rather
  than passing the deploy.
- **CLI-owned port 404s.** CLI entrypoints (`orion daemon`,
  `orion telegram poll`) share port 6060 without the poll-health route: if a
  CLI instance owned the port, `/debug/poll-health` would 404 while pprof
  answered. Normally `oriond` owns it (check the `ss` owner). Do not
  misdiagnose that 404 as a daemon failure.
- Port is `debug.pprof_port` in config; `0` means the default 6060. The
  same loopback port also serves `/debug/pprof/` runtime profiles
  (`seconds` capped at 30).

### 6.4 Record

Write down: `<prev-sha>` → `<new-sha>`, old pid → new pid, suite counts
(VM + laptop), fallback filenames, restart time, polling-window result,
health-endpoint body. Never record secret values. Leave the fallback
binaries in place after a successful deploy. For a binary update, complete
the deployed-sha marker with the verified new pid and confirm it names
`<new-sha>` (it was written at staging, §3):

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'printf "pid=%s\n" "<pid>" >> ~/.orion/bin/DEPLOYED; cat ~/.orion/bin/DEPLOYED'
```

## 7. Config-only variant

Proven pattern (fallback providers, budget alert threshold, health
endpoint — all 2026-12-11): one named field, backup first, programmatic
only-field-changed diff, restart, §6 verification. No suites, no binary
swap.

1. Pre-checks (§1), including config mode `600` and the field's current
   value read programmatically (non-secret fields only).
2. Backup, mode preserved:

   ```sh
   ssh -F /home/hatch/.ssh/config irfan-x \
     'cp -p ~/.orion/config.json ~/.orion/config.json.bak-<milestone>-<yyyymmdd> &&
      stat -c "%a %n" ~/.orion/config.json ~/.orion/config.json.bak-<milestone>-<yyyymmdd>'
   ```

3. Edit exactly the one field with a targeted in-place replacement; do not
   reformat the rest of the file, and never print secret values while
   doing it.
4. Verify programmatically against the backup: a recursive key/value diff
   must report **only** the intended key path as changed (report paths,
   not secret values), and untouched fields you care about (e.g.
   `default_provider`, `fallback_providers`, budget fields) still hold
   their previous values. Confirm mode is still `600` on both files.
5. Restart (§5) and verify (§6). Additionally confirm the change took
   effect from the strongest available evidence: a journal startup line if
   one exists (e.g. the budget-threshold and pprof lines in §6.2), and/or
   `~/.orion/bin/orion config show` for fields it prints
   (`fallback_providers`, `per_chat_daily_token_budget`,
   `daily_budget_alert_threshold_tokens`, `debug_pprof` — enabled with
   the effective port, or `(disabled)`). Note: `config show` does not
   print every field —
   absence from `config show` is not proof the field is unset; the config
   diff + journal are the ground truth.

Rollback for this variant: restore the backup over `config.json`
(preserving mode `0600`), restart, re-verify (§9).

## 8. Unit-file variant

Proven pattern (2026-12-11, twice): copy the repo unit over the installed
one, prove byte-identity, `daemon-reload`, restart, §6 verification. (The
preservation step below was added 2026-12-11, M-B5b, because §9 promised
unit rollback with nothing preserved to restore; it has not yet been
exercised in a live unit update.)

Preserve the currently installed unit **before** replacing it, so the §9
unit rollback is a restore of this exact file (same `*.prev-<prev-sha>`
pattern as the binaries; `<prev-sha>` from §1):

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'cp -p ~/.config/systemd/user/orion.service \
         ~/.config/systemd/user/orion.service.prev-<prev-sha> &&
   ls -l ~/.config/systemd/user/orion.service \
         ~/.config/systemd/user/orion.service.prev-<prev-sha>'
```

(If the installed unit is missing, `cp` fails — stop: that contradicts the
§1 baseline, and there would be nothing to roll back to.) Then replace it:

```sh
scp -F /home/hatch/.ssh/config \
  ~/workspace/orion-fix-hermes-gaps/deploy/systemd/orion.service \
  irfan-x:.config/systemd/user/orion.service
ssh -F /home/hatch/.ssh/config irfan-x \
  'sha256sum ~/.config/systemd/user/orion.service \
             ~/orion-fix-hermes-gaps/deploy/systemd/orion.service;
   systemctl --user daemon-reload && systemctl --user restart orion'
```

The two sha256 values must match (sync the tree first per §2 if the laptop
copy may be stale; or fetch the installed copy back and `cmp` it against the
repo file). Then run §6 in full — in particular the
`sandbox available (ordering bwrap)` line, which is how a hardening
regression (hard rule 5) shows up.

`install.sh --systemd` also installs this same unit (rendering `ExecStart`
for the install prefix, enabling it, and enabling linger), but it was
**not** the path used for the proven laptop updates; the manual copy above
is. Do not substitute an unproven path mid-deploy.

Restart policy in the unit: `Restart=always` + `SuccessExitStatus=42` +
`RestartSec=5s`, `StartLimitBurst=12` in 60s. oriond exits 42 on `/restart`;
`always` restarts on any exit, covering both 42 and a clean-signal kill —
the SIGTERM kill test proved the supervisor brings the bot back
(`NRestarts=1` observed). Two honesty notes:

- Whether listing 42 in `SuccessExitStatus` keeps `/restart` cycles out of
  the failure rate-limit (burst) counting is **UNVERIFIED** and must not be
  stated as fact. The policy stands on the kill test and on restarting
  after a clean exit being the safer failure mode for an always-up daemon.
- A live Telegram `/restart` turn returning the bot live was still
  **pending verification** as of 2026-12-11 (owner-chat budget); the exit-42
  path is verified by configuration plus the kill test, not yet by a live
  `/restart`. Confirm it on the first opportunity the budget allows, and
  record the result.

## 9. Rollback

Trigger: any §6 failure — above all, polling errors (malformed-response or
otherwise) in the 2-minute window, a missing/wrong banner or sandbox line,
`healthy=false` or a stale `last_completed` beyond the first-120s window,
or a pid/count anomaly.

Diagnosis shortcut: if Telegram polling fails while the Telegram API itself
answers (a `getMe` control check returning ok, done without printing the
token), the binary is at fault — roll back, do not debug forward on the
live bot.

Binary rollback — verify the fallback bytes first; a
`PREV.manifest` mismatch (wrong/corrupted/dirty `.prev` pair) aborts
the rollback, it never restores unverified bytes:

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'cd ~/orion-fix-hermes-gaps && ~/go-sdk/go/bin/go run ./tools/deploymanifest verify \
     -manifest ~/.orion/bin/PREV.manifest -dir ~/.orion/bin -sha <prev-sha>'
ssh -F /home/hatch/.ssh/config irfan-x \
  'cp -p ~/.orion/bin/oriond.prev-<prev-sha> ~/.orion/bin/.stage-oriond-rollback &&
   mv -f ~/.orion/bin/.stage-oriond-rollback ~/.orion/bin/oriond &&
   cp -p ~/.orion/bin/orion.prev-<prev-sha> ~/.orion/bin/.stage-orion-rollback &&
   mv -f ~/.orion/bin/.stage-orion-rollback ~/.orion/bin/orion &&
   systemctl --user restart orion'
```

After a binary rollback, rewrite the deployed-sha marker to name the
restored commit, so §1 of the next deploy reads the truth:

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'printf "sha=%s\nstaged_at=%s\n" "<prev-sha>" "$(date -Is)" > ~/.orion/bin/DEPLOYED;
   cat ~/.orion/bin/DEPLOYED'
```

(§6.4 then appends the restored daemon's pid, as after any deploy.)

Config rollback: restore `config.json.bak-<milestone>-<yyyymmdd>` over
`~/.orion/config.json` (mode `0600`), restart. Unit rollback: restore the
preserved unit from §8 over the installed one, prove byte-identity against
the preserved copy, `daemon-reload`, restart:

```sh
ssh -F /home/hatch/.ssh/config irfan-x \
  'cp -p ~/.config/systemd/user/orion.service.prev-<prev-sha> \
         ~/.config/systemd/user/orion.service &&
   cmp ~/.config/systemd/user/orion.service \
       ~/.config/systemd/user/orion.service.prev-<prev-sha> &&
   systemctl --user daemon-reload && systemctl --user restart orion'
```

After any rollback, run §6 in full on the restored state, and record what
failed, what was restored, and the verification result. Keep the failed
binary/config available for diagnosis; do not overwrite the fallback you
just restored from. (No rollback was needed in the 2026-12-11 updates; this
section is the standing procedure, exercised only if a check fails.)

## Checklist (tear-off)

- [ ] §1 baseline recorded; VM 0 / laptop 1; unit enabled/active/running; config `600`; `<prev-sha>` read from `~/.orion/bin/DEPLOYED` (first runbook deploy: derived per §1)
- [ ] Suites green VM + laptop (42/42 pkgs, 0 FAIL; the 3 disabled-endpoint tests skip on the laptop while pprof is live, run+pass on the VM); exact top-level counts recorded
- [ ] Tree rsynced (`--exclude=.git`, `-F` ssh); binaries built on laptop to staging names
- [ ] Fallbacks `*.prev-<prev-sha>` kept **before** swap (or config backup `*.bak-…`, or preserved unit `orion.service.prev-<prev-sha>`); `PREV.manifest` + `DEPLOYED.manifest` created at staging and `DEPLOYED` marker written (binary variant)
- [ ] Counts re-checked immediately before restart
- [ ] `systemctl --user restart orion`; restart time noted from the laptop clock
- [ ] New pid, exe `/home/irfan/.orion/bin/oriond`, unit enabled/active/running, `NRestarts` sane
- [ ] Journal: banner (@Fnff_bot, correct pid) + `sandbox available (ordering bwrap)` + budget-threshold line + `debug pprof listening on 127.0.0.1:6060` + poll filter-set line
- [ ] Full 2-minute polling window: 0 malformed, 0 error/failed/panic, pid stable
- [ ] Health endpoint: 200 **and** `healthy=true` **and** recent `last_completed`; `ss` shows oriond on `127.0.0.1:6060`
- [ ] Record written (shas, pids, counts, window, health body; no secrets); fallbacks left in place; `DEPLOYED` completed with new pid (binary variant)
