# Orion Security

Orion is MIT-licensed (see [LICENSE](LICENSE)); the repository is
public at https://github.com/irfan420x/orion-agent.

## Denylist — the rule that matters most

On 2026-11-13 a denylist test ran a live `rm -rf /` and destroyed
the system. That must never happen again. The rules below are
non-negotiable.

1. **Never run a live destructive command in any test or script.**
   Denylist tests call `IsBlockedCommand()` with strings only.
   They never execute the command.
2. **One canonical implementation.** `IsBlockedCommand` lives only
   in `internal/security/security.go`. Every other package delegates
   to it. No duplicate copies that can disagree.
3. **Token-based blocking.** The command is tokenized (quotes and
   escapes honoured); the binary basename is resolved, so `/bin/rm`,
   `/usr/bin/rm`, `./rm` and plain `rm` all match `rm`. `sudo`,
   `env`, `nice`, `time` wrappers are stripped before matching.
   Segments split on `;`, `|`, `&&` are each checked.
4. **Blocked patterns include:**
   - `rm -rf /`, `rm -rf /*`, `rm --no-preserve-root`, any
     recursive `rm` (`-r`/`-R`/`-rf`) — recursive rm is blocked
     outright; plain `rm <explicit file>` is allowed.
   - `mkfs*`, `shred`, `wipe`, `fdisk`, `parted`, `blkdiscard`,
     `reboot`, `shutdown`, `halt`, `poweroff`, `init`,
     `systemctl`, `service`.
   - `dd` writing to a device (`of=/dev/...`), and `dd` without an
     explicit safe target.
   - `chmod 777` / `chmod 7777` (any target), and any `chmod` of a
     system path whatever the mode (`chmod 644 /etc/shadow`,
     `chmod 4755 /bin/sh`, `chmod u+s /bin/bash` — Audit 4).
   - Empty commands.
   - Redirect and file-operation targets reached through a variable
     or command substitution (`f=/etc/passwd; echo x > $f`,
     `cp /tmp/x $f`, `echo x > $(echo /etc/passwd)` — Audit 4):
     targets are expanded through the recorded assignments and an
     unresolvable `$` expansion or a substitution target is refused.
5. **Shell tool enforcement.** `shell_exec` calls
   `IsBlockedCommand` before spawning anything and returns a
   `denied` ToolError. It also runs in its own process group with
   SIGKILL on timeout, so a timed-out command cannot linger.
6. **No test may delete, format, or overwrite anything outside a
   temp dir created by `t.TempDir()`.**

## Sandbox mode (shell_exec)

Confinement for `shell_exec`, **on by default when bwrap is
available** (owner option KA, superseding the 2026-12-14
default-off in the bwrap-available case only), on top of the
denylist and permission gate — it exists because the denylist
cannot see what aliased/dynamic interpreter code, a bare
interpreter, a script file, or stdin will do. The sandbox can;
the denylist still runs first, so a blocked command is refused
before anything is spawned. When bwrap is missing the default
is **warn-and-run**: the sandbox stays off, startup prints a
LOUD warning naming bwrap, and `shell_exec` runs unconfined
rather than refusing every command on a host that cannot
confine it. An explicit `sandbox.enabled` in config — on or
off — always wins over the default (an owner's explicit off is
never flipped), `ORION_SANDBOX=on|off` wins over both, and
`orion sandbox on|off|status` is the toggle (`status` and
`orion config show` print the state, its source, and the
one-line warning while off). A default- or env-derived state is
never cemented into the config file by an unrelated save, so
the default re-resolves against the host on every load. An
unconfined run is logged every time, so the loss of confinement
is visible per command. The permission gate for sensitive
actions is unaffected by this default.

**Review rule (F-04.1):** with the sandbox as the containing
layer, the denylist is layer two. Every denylist change — and
every newly found bypass class — is reviewed by asking first:
*would the sandbox have caught it?* If yes, the denylist gap is
defense-in-depth debt, not a containment breach, and is
prioritised as such; if no (or the sandbox is off), it is a
live exposure. The blocked/allowed seed tables are wired as
fuzz corpus for `FuzzIsBlockedCommand` with a secret-path
invariant, so new constructions are checked against that rule
mechanically.

The `code_exec` tool (P2-8d, python/javascript snippets) uses the
same sandbox with a forced posture: sandbox always on, network
always off, unsandboxed fallback never — the `shell_exec`
default or an operator opt-out does not weaken it, and if the sandbox cannot be
established the snippet is refused, not run. Only the sandbox
root and the seccomp settings come from config. The snippet is
denylist-screened first (gate and tool), approval-gated as
destructive, plan-mode refused, and excluded from subagent child
registries.

### What the denylist cannot see (open when the sandbox is off)

F-A23W2-16. The denylist is a static, string-level check over the
command text; it has three documented bypass classes
(`internal/security/security.go`, "Deliberate limits (documented,
not oversights)"), and the sandbox is the only layer that contains
them:

1. **Unresolvable variable** — an operand whose variable cannot be
   resolved statically (`cat $X/.orion/config.json` with `$X`
   unassigned, including a bare relative operand after an
   unresolvable `cd $X`/`popd`); the denylist cannot prove where
   it points.
2. **String concatenation inside an interpreter** — a path built
   dynamically in Python/Node/etc. never appears as a literal
   operand.
3. **File-descriptor read** — a shell that reads the file without
   naming it (`cat <&3` after an earlier open).

Symlink aliases are resolved before the sensitive-path check
(M-F3, reads and write targets, including chained/relative/
intermediate links, non-existent tails, glued input redirection
`cat <~/.orion/...`, glob/brace components checked on every
match (`[!...]` negation and `[[:alpha:]]` POSIX classes
included), `cd`-relative, bare relative and `$PWD`/`$OLDPWD`
targets resolved against the statically-known working
directories — including parameter-expansion operator forms
(`${PWD:-/tmp}/...`, `${HOME:-/tmp}/...`, `${x:+...}`,
`${x%pat}`, nested and bash forms, checked on both branches;
a malformed or over-bound expansion of a known variable is
refused) and `~+`/`~-`, statically-known assignment capture
(for-loop list values, `set --`/`shift`/function-call
positional parameters, conditional (`&&`/`||`), subshell and
if/elif/else/case branch reassignment unioned instead of
replaced, `getopts` OPTARG capture, assignment prefixes on
function calls and before POSIX special builtins (they
persist in dash, unlike a prefix before a regular command),
word-splitting at the use site (a quoted expansion does not
split) and into positional parameters (`set -- $x` and
function calls assign one positional per split field, empty
fields from leading/doubled non-whitespace IFS delimiters
included so indices do not shift; a trailing delimiter makes
no extra field, and `read`/array capture split the same way;
an explicit tab/newline IFS, including `IFS=$'\t'` and an
eval-assigned one (`eval 'IFS=$t'` with a tab in `t`), and a
literal tab/newline in a quoted captured value split the
same way; several possible IFS values split per
alternative), `"$*"`/`"$@"` join capture (the
IFS-first-character separator, space when IFS is unset,
none when empty, empty fields preserved, so re-splitting
the joined value indexes its fields),
assignments/positionals from a statically-known `eval`
string (including eval code held in a variable, with quoted
whitespace in the code preserved), function bodies (normally or eval-defined, including
definitions inside if/elif/for/while/until bodies and bash
`time f()` definitions, unioned with any prior definition,
a conditional `unset -f` keeping the prior body possible,
and `unset` carrying both -f and -v keeping the function
and the variable) re-checked at each call
site with call-time state, trap actions, background
compounds and coproc commands checked with the final state
(a non-EXIT trap's assignments/eval effects also propagate
into subsequent segments — `trap 'x=$HOME' DEBUG;
cat $x/...`, `trap 'eval "$c"' ERR` — while an EXIT trap
fires after them and does not propagate),
bash nameref (`declare -n ref=x`) aliasing in both
directions including deep chains (resolved, or failing
closed past the chain bound),
heredoc/herestring `read`
capture including `while read` loops and process-substitution
producers, `printf -v` format suffixes, array assignment
including explicit indices, and
command substitution with a static echo/printf/`pwd`/`eval`
producer (producer whitespace, leading space included,
preserved in plain, append and concatenated assignments —
glued backtick/quoted/literal producer concatenation,
multi-argument `printf -v` (including its `--` flag
terminator, as in `getopts --`, the glued `printf -vx` and
array-element `printf -v x[1]` targets, and multi-argument
eval-code building) and other arguments after a
producer, a single unquoted backtick producer element
splitting into successive array elements, whole-array copy
(`b=("${a[@]}")`) preserving elements and indices,
whole-array slice/substitution (`${a[@]:1}`,
`${a[@]/tmp/etc}`) preserving the element sequence, scalar
whole-array join (`b="${a[*]}"`) captured at assignment
time, eval code copied through another variable, array
element, positional parameter or for-loop variable,
whole-array join through `read`/`mapfile`/a producer
(`read b <<< "${a[*]}"`, `b=$(echo "${a[*]}")`), an
`IFS=/` join separator preserved through trim/substring
and `##*` trim uses, eval code through an operator-word/
indirect/substring-length copy (`e="${u:-$c}"`,
`n=c; e="${!n}"`, positional/special left-hand side,
indirect-through-element/positional, subscript-expression
element and indirect-assign forms included:
`e="${1:-$c}"`, `e="${@:-$c}"`, `d=(c); e="${!d[0]}"`,
`f(){ echo "${!1}"; }; e=$(f c)`, `d=(x c); i=1;
e="${!d[i]}"`, `n=u; e="${!n:=$c}"` assigns through the
indirect name, substring-length tail `${!d[0]:0:${#c}}`,
empty-array keys default `d=(); e="${!d[@]:-$c}"`,
nameref-to-array/element `declare -n r=d; e="${r[0]}"`,
prefix/postfix subscript inc/dec and compound-assign
(`+=`, `&=`, `|=`, …) side effects recorded for later
uses in a subscript, slice, `$((...))`, `((...))` or
`let` (`d=(x c); i=0; e="${!d[++i]}"`,
`e="${d[i++]}"; f="${!d[i]}"`, `((i+=1)); f="${!d[i]}"`,
including a trap-action copy `trap 'f="${!d[++i]}"'
DEBUG; eval "$f"`, a parenthesized compound assign
`if (( (i-=1)<9 ))`, a plain-element copy with a
side-effect subscript `e="${d[++i]}"; eval "${!e}"`, a
slice side effect in an array element `a=("${v:i++:1}")`,
a trap action held in a variable, array element,
`printf -v`/`read`/`mapfile` value or positional, or
copying in two steps, old-style `$[i&=1]`, and a newline
(or CRLF/line continuation) inside `((...))`/`$((...))`/
`$[...]` treated as whitespace, `if (( (i-=1)` split
across lines included, an empty-init for-header
`for ((; i<2; i+=1))` with empty clauses in any position,
space/tab before `]` in old-style `$[i+=1 ]`, and trap
code-string shapes beyond the quoted assignment — unquoted
`f=${!d[++i]}`, leading-space, `:; f=...`,
`declare`/`export f=...`, `eval "${!d[++i]}"`, printf
format-built `printf -v t 'f="%s"' '${!d[++i]}'` and
explicit-index element `a=([0]='f=...')` — through those
channels) and the nameref assign-operator side
effect, through a subscript too (`declare -n r=u;
e="${r:=$c}"; eval "$u"`, `e="${r[0]:=$c}"`) included), an `IFS=`-prefixed
read and a function producer (`f(){ echo "$c"; }; e=$(f)`), leading-whitespace
glued code, direct-`eval` quoted-first glued code and
backtick-append eval-code building with the quote split
across appends, herestring
`read` and array-append split
included — and
in backtick form, trailing newlines stripped as the shell
strips them; eval code held in a variable, positional
parameter or array element keeps its quoted whitespace
through every capture channel, `eval --` included); a value read from a file or the terminal, an
unknown `eval` argument, and `getopts` with no known
positionals stay in the unresolvable-variable class, and
read capture past 512 distinct heredoc lines fails closed) — and statically-known
in-command `ln -s` targets), so
`ln -s ~/.orion /tmp/l; cat /tmp/l/config.json` is refused; only a
symlink swapped between check and exec (TOCTOU), or created
through an unresolvable path, remains, contained by the sandbox
when it is on. Glob expansion, the possible-cwd union and
the captured possible-values union are bounded, and
overflowing any of them is refused (fail-closed) for the
affected operands, not waved through; the same holds for
the 64-reading producer-continuation bound — a command
with more than six producer-continuation boundaries is
refused fail-closed. Checker cost is
bounded by the 64 KiB command cap (heredoc body lines are
checked as segments and read capture itself is capped at
512 distinct lines, above; a pathological command with very
many branch definitions can still take seconds within the
bound, superlinear in the number of definitions), and
command/process substitution nesting past 16 levels is
refused fail-closed up front (nested producer substitution
otherwise re-derives every deeper level at every ancestor:
a depth-100 nest took minutes before this bound, and is
refused in microseconds with it; no realistic command nests
substitutions that deep), so a
command past 64 KiB —
the same cap `code_exec` applies to its code — is refused
fail-closed instead of being checked for tens of seconds.
No realistic agent command approaches that bound; a larger
script belongs in a file written with the file tools.

With the sandbox on, the chroot contains all three: the sensitive
paths are simply not inside it. With the sandbox off, a shell
command can read `~/.orion/config.json` (Telegram token, API keys),
`~/.ssh`, and `~/.gnupg` through any of them. Running with the
sandbox off (explicit off, or the KA warn-and-run default when
bwrap is missing) therefore prints a LOUD startup
warning naming all three classes and why the sandbox is off
(`Config.SandboxDisabledWarning`, printed by oriond and by `orion
daemon`, `orion telegram poll`, `orion run`, and `orion chat`) — the
warning is deliberate and the limits stay as documented; turn
the sandbox on (`orion sandbox on`) to close the classes.

### Mechanism (surveyed on this VM, 2026-11-13)

- `bwrap` and `firejail` are **not installed**; `systemd-run
  --user` has no D-Bus (`Failed to connect to bus`). The only
  container mechanism this host offers is **Linux namespaces**,
  and those work (`unshare -rm`, `unshare -rmn` succeed as root).
- The sandbox is therefore built from namespaces directly, with no
  new dependency (`internal/sandbox`, stdlib only): the child is
  started with `CLONE_NEWNS`, `CLONE_NEWIPC` (its own SysV IPC
  namespace), `CLONE_NEWUTS` (its own hostname), `CLONE_NEWPID`
  (its own PID namespace — see "PID namespace" below), and —
  unless `allow_network` is set — `CLONE_NEWNET` (a network
  namespace whose only interface is a down loopback: no network at
  all). Under the default ordering (userns-after-clone, tried
  first — see "PID namespace" and the F-A21-3 dual-ordering probe
  below) the user namespace is **not** created by the clone: the
  wrapper mounts `/proc` first and only then drops into a fresh
  user namespace with `unshare --user --map-root-user` (agent
  uid/gid mapped to root inside), immediately before running user
  code — see "PID namespace" for why the order matters. Under the
  fallback ordering (userns-at-clone) the clone **does** create it
  (`CLONE_NEWUSER` plus uid/gid mappings) and the wrapper skips
  the late switch. Either way the end state is the same as
  creating it at clone time.
- Inside the namespaces a wrapper builds a chroot root under
  `<root>/.orion-root` and runs the command there as `/bin/sh -c`
  with cwd `/work`:
  - `/usr` bind-mounted **read-only** (`ro,nosuid,nodev`); `/bin`,
    `/sbin`, `/lib`, `/lib64` are symlinks into it (merged-/usr).
  - `/etc` is a **minimal copy** of `passwd, group, hosts,
    resolv.conf, nsswitch.conf` — never bind-mounted: the host
    `/etc` contains runtime submounts (including a credentials
    tmpfs at `/etc/hatch/credentials`) and the bind is refused
    inside a nested user namespace.
  - `/dev` is the harmless nodes (`null, zero, full, random,
    urandom, tty`) bind-mounted individually; `/dev` itself is
    never bound (tmpfs with submounts, same refusal).
  - `/tmp` is a per-run tmpfs (`nosuid,nodev,noexec`) that vanishes
    with the namespace; `<root>/work` is bind-mounted read-write
    as `/work` — the only persistent writable place.
  - The chroot root itself is remounted read-only (`--rbind`, which
    replicates the submounts — a plain self-bind drops them).
  - `/proc` is a real procfs for the new PID namespace (see "PID
    namespace" below): `ps` and `ls /proc` work, but only ever show
    namespace processes. `/sys` is an empty directory: no host
    kernel information leaks in.
- Environment: the usual scrubbed env, plus `HOME=/work`,
  `TMPDIR=/tmp`, `PATH` set to the in-sandbox directories.
- Result: even `rm -rf /` inside can only destroy the sandbox's
  own contents. Proven by `TestSandboxContainsDestructiveCommand`
  and `TestShellExecSandboxContains` (temp dirs only, canary file
  outside the root survives, canary inside `/work` is destroyed).

### PID namespace

Added 2026-11-13 (v0.2 hardening). The sandboxed child is started
with `CLONE_NEWPID`, so it is PID 1 in its own PID namespace: it
cannot see host processes (`ls /proc` shows only namespace PIDs)
and cannot signal them (`kill -0 <host-pid>` fails with ESRCH).
Proven live by `TestSandboxPIDNamespaceIsolatesHost` (host canary
`sleep`, known PID) and `TestSandboxProcReflectsNamespace`.

**Why the user namespace moved out of the clone.** `/proc` must be
mounted for the PID namespace to be observable (`ps`, `ls /proc`).
On this host the kernel (7.0.0-44-generic, custom) refuses procfs
mounts from inside a nested user namespace: every variant was
tried and fails with EPERM — single clone with
`CLONE_NEWUSER|CLONE_NEWPID`, two-stage `unshare` (user namespace
first, then PID namespace inside it), `subset=pid` and plain
mounts, `/proc` and arbitrary mountpoints, even mounting proc for a
PID namespace owned by the cell's user namespace from inside a
nested one. The same mount succeeds from the cell's user namespace
(no nested user namespace). So, under the default ordering
(userns-after-clone, tried first), the user namespace is **not**
created at clone time *on this host*. The wrapper instead runs
first as the agent's uid in the host user namespace, mounts
`/proc` (and everything else), `pivot_root`s, detaches the old
root, and only then drops into a fresh user namespace with
`unshare --user --map-root-user` immediately before running user
code. On a plain host the probe's fallback ordering
(userns-at-clone, F-A21-3) does the opposite: the clone creates
the namespace (`CLONE_NEWUSER` plus uid/gid mappings) and the
wrapper skips the late switch — which is why the "not created at
clone time" claim holds only for the default ordering, not
unconditionally. The end state is identical to creating it at
clone time — root inside its own user namespace, capabilities
only over its own namespaces.

**The mount namespace follows the user namespace.** The mount
namespace is created by the clone, so it is owned by the host user
namespace; after the switch the process would hold no capabilities
over it and could not mount anything at all — not even a tmpfs on
`/tmp` inside its own namespace. That would also void the seccomp
control test (mounts would be blocked with or without the filter,
so the filter's blocking would be unprovable). So the switch is
immediately followed by a fresh mount namespace (`unshare
--mount`, a copy of the prepared one), owned by the new user
namespace: the process owns its mount namespace again, exactly as
when the user namespace was created at clone time, and seccomp —
not the lack of a capability — is what restricts mounts.

**`/proc` contents.** Mounted with `subset=pid` when the kernel
supports it (5.8+): `/proc` then contains only per-process entries
plus `self`/`thread-self` — no `/proc/sys`, `/proc/kcore`,
`/proc/kallsyms` or `/proc/sysrq-trigger` at all. On older kernels
the fallback is a plain proc mount with `/proc/sys` bound
read-only. Either way a sandboxed process sees only its own
namespace's processes, and `/proc/sys` is not writable.

**PID 1 reaping.** The user shell is PID 1 (the `exec` chain
preserves the PID through the wrapper, the `unshare` switch and the
seccomp launcher). It reaps orphaned children through its normal
wait loop — proven by `TestSandboxPID1ReapsOrphans` (a grandchild
orphaned onto PID 1 leaves no zombie). PID 1 exiting kills the
whole namespace, so nothing can linger after the command ends.

**Fail-closed decision (explicit).** There are three layers, and
none of them degrades silently:
1. The PID namespace is requested atomically with the other
   namespaces in the single `clone` — if its creation fails the
   clone fails, the child never starts, and the command never runs.
   There is no code path where the PID namespace is silently
   missing. (`TestPrepareRequestsPIDNamespace` pins the flags.)
2. The wrapper exits 126 before running any user code if the
   `/proc` mount fails (or any other setup step fails).
   (`TestSandboxWrapperRefusesWithoutProc` proves it by running
   the wrapper where the mount is refused.)
3. Availability is probed up front: `sandbox.Available()` runs a
   trivial command through the full wrapper, including the PID
   namespace and the `/proc` mount. If the host cannot do it, the
   sandbox reports unavailable and an opted-in `shell_exec`
   REFUSES the command rather than running it unsandboxed —
   fail-closed when enabled (see
   "Limits" below). Only an explicit opt-in
   (`sandbox.allow_unsandboxed_fallback=true`) restores the old
   warn-and-run behaviour. The probe is a once-per-process
   capability decision, not a per-command silent downgrade.

This makes `unshare(1)` (util-linux, in `/usr`) a sandbox
availability dependency alongside `python3`: if it is absent the
wrapper fails before user code runs and the probe reports the
sandbox unavailable.

### Config

```json
{ "sandbox": { "root": "~/.orion/sandbox", "allow_network": false, "allow_without_seccomp": false } }
```

Env overrides: `ORION_SANDBOX=on`/`off`, `ORION_SANDBOX_ROOT=<path>`.
Default root is `<data_dir>/sandbox`; the sandbox defaults
**on when bwrap is available** and warn-and-run off when bwrap
is missing (owner option KA). The example above deliberately
omits `enabled`: copying an explicit `"enabled": false` would
cement the sandbox off. An explicit `sandbox.enabled` in
config — on or off — always wins over the default, and
`orion sandbox on|off|status` is the toggle. While the sandbox
is off, `shell_exec` runs unsandboxed, protected by the
denylist and the permission gate, and every such run is
logged. The installer never overwrites an existing config.
`root` must be an absolute path, never `/` or inside a system tree (`/etc`, `/usr`,
`/proc`, …). Commands run with cwd `/work` (the root's `work/`
subdir on the host), so files the agent writes persist there
between runs; `/tmp` does not.

### Limits

- **Availability is host-dependent.** Nested uid/gid mapping is
  blocked for unprivileged users on this VM (the cell itself is a
  user-namespaced container), so the sandbox only works when the
  agent runs as root, or on a host that allows unprivileged user
  namespaces. Under the default ordering the wrapper does all of
  its mounts before the user-namespace switch, while running as
  the agent's uid in the host user namespace, so as a non-root
  agent the very first mount fails — but that failure no longer
  ends the probe: it falls back to the userns-at-clone ordering,
  which needs no privilege beyond creating a user namespace
  (verified live on the laptop, F-A21-3). The probe reports the
  sandbox unavailable when neither ordering works — and a
  first-ordering failure that cannot be an ordering problem
  (anything other than EPERM / wrapper exit 126) reports
  unavailable without trying the second ordering (F-A22-13).
  `sandbox.Available()` probes the real mechanism (a trivial
  command through the full wrapper) and caches the result. When
  sandbox mode is on but unavailable — or setup fails — `shell_exec`
  REFUSES the command (fail-closed) instead of running it
  unsandboxed; only an explicit
  `sandbox.allow_unsandboxed_fallback=true` restores the old
  warn-and-run behaviour (warning logged, result marked
  `[warning: sandbox ...]`). The same fail-closed rule covers a
  missing seccomp filter: when the sandbox is enabled and the
  filter is not disabled but no usable `orion-seccomp` launcher
  can be found (or the launcher probe/staging fails), the command
  is REFUSED unless the operator explicitly opted into unfiltered
  runs with `sandbox.allow_without_seccomp=true` (Audit 3,
  F-A3-1). The two opt-ins govern different degradations and
  neither implies the other: the fallback opt-in covers a sandbox
  that cannot be established at all, the filter opt-in covers
  "sandboxed without syscall filtering" — a missing filter is
  refused even with the fallback opt-in set, because letting it
  run the command fully unsandboxed would be a worse degradation
  than sandboxed-without-filter. An opted-in unfiltered run is
  logged on every command, naming the opt-in, so the loss of
  filtering is visible per command, not once per process.
- The sandbox confines the **filesystem, network, and syscall
  surface**, not the process's own capabilities in the abstract:
  the sandboxed process is root inside its own user namespace, so
  without the seccomp filter it can unmount/remount things *inside*
  its namespaces — but after `pivot_root` it holds no fd or path to
  anything outside the new root, so there is nothing to escape to.
  (The pivot replaces the earlier plain chroot, which was escapable
  via a cwd held outside it.)
- The wrapper `pivot_root`s into the new root and detaches the old
  (host) root. The detach calls `umount2(2)` directly via `python3`
  (present in the new root through the `/usr` bind mount; the
  syscall number is arch-dependent) instead of the `umount` CLI:
  the direct syscall is proven and never depends on `/proc` or
  libmount — the CLI was strace-proven (2026-11-13) to fail opening
  `/proc/mounts` back when `/proc` was not mounted at all, and
  there is no reason to re-prove it now that the namespace's own
  `/proc` exists. If `python3` is unavailable the wrapper exits
  126 and the sandbox is unavailable rather than running with the
  host root visible — which also makes `python3` a sandbox
  availability dependency.
- A sandboxed command cannot see the agent's real working
  directory or workspace — only `<root>/work`. Point `root` at a
  project directory's parent (or copy files in) when a command
  needs project files.
- Seccomp filter: see "Seccomp filter" below. When a usable
  `orion-seccomp` launcher is installed, sandboxed commands run
  under a syscall filter (default-allow + blocklist); without it
  the command is refused (fail-closed, Audit 3 F-A3-1) unless
  the operator opted in with `sandbox.allow_without_seccomp=true`
  (then it runs with namespace/pivot_root containment only and
  every degraded run is logged) or disabled the filter outright
  with `sandbox.disable_seccomp=true`.

### Seccomp filter

Feasibility (surveyed on this VM, 2026-11-13): the kernel
supports seccomp (`Seccomp: 2` in `/proc/self/status`);
`libseccomp2` 2.5.5 is installed but the `-dev` headers are
absent, and the module has no Go dependencies, so neither
`libseccomp-golang` (cgo + `libseccomp-dev`) nor
`golang.org/x/sys/unix` is used. The filter is pure-stdlib Go: a
hand-rolled classic-BPF program installed with raw `seccomp(2)` +
`prctl(PR_SET_NO_NEW_PRIVS)`. No cgo, no new dependency. Proven
live by `TestSeccompLauncherBlocksSyscalls`.

Design (`internal/sandbox/seccomp.go`):

- Default ALLOW with an explicit blocklist of escape-relevant
  syscalls (50 on amd64; arm64 47): mounts (`mount`, `umount2`,
  `pivot_root`, `chroot`, and the whole new mount API `fsopen`/
  `fsconfig`/`fsmount`/`fspick`/`open_tree`/`move_mount`/
  `mount_setattr`), host control (`reboot`, `swapon`/`swapoff`,
  `kexec_load`, `kexec_file_load`, `init_module`/`finit_module`/
  `delete_module`, `clock_settime`/`settimeofday`/`adjtimex`/
  `clock_adjtime`, `sethostname`/`setdomainname` — the sandbox
  has its own UTS namespace (so hostname changes are contained
  there anyway) but shares the host clock, so clock syscalls are
  blocked outright), keyrings (`keyctl`,
  `add_key`, `request_key`), kernel attack surface (`ptrace`,
  `bpf`, `perf_event_open`, `userfaultfd`, `fanotify_init`),
  chroot escape via file handles (`open_by_handle_at`,
  `name_to_handle_at`), namespace escape (`setns`, `unshare`),
  host info/control (`syslog`, `iopl`, `ioperm`, `acct`,
  `quotactl`, `vhangup`), cross-process memory
  (`process_vm_readv`/`process_vm_writev`), the io_uring surface
  (`io_uring_setup`/`io_uring_enter`/`io_uring_register`),
  `modify_ldt`, and `seccomp` itself. `clone3` is additionally
  denied with ENOSYS (below), for 51 denied in total on amd64.
  A default-deny allowlist was considered and rejected: the
  sandbox must run arbitrary user tools, and enumerating every
  syscall any tool might need is fragile — one missing number
  silently breaks a legitimate command. The dangerous set is small
  and enumerable; the namespaces + pivot_root remain the primary
  containment.
- `clone(2)` is allowed, but only when its flags carry no
  namespace-creation bit (`CLONE_NEWNS`/`NEWUTS`/`NEWIPC`/
  `NEWUSER`/`NEWPID`/`NEWNET`/`NEWCGROUP`/`NEWTIME`, checked by
  BPF on the flags argument). `clone3` is denied with ENOSYS (not
  EPERM): glibc's `posix_spawn` retries with `clone(2)` on ENOSYS,
  so process-spawning tools keep working; EPERM would break them.
  `clone3`'s flags live in a pointed-to struct BPF cannot
  dereference, so it is denied outright. Proven by
  `TestSeccompCloneFlagProbe` and the `posix_spawn` case in
  `TestSeccompLauncherBlocksSyscalls`.
- A syscall in an unexpected architecture (e.g. a 32-bit compat
  binary, whose numbers differ) fails with ENOSYS.
- `mknod`/`mknodat` are deliberately not blocked: the kernel
  already refuses device-node creation inside the sandbox (EPERM
  on both `/work` and the `/tmp` tmpfs, probed 2026-11-13), while
  fifos (`mkfifo`) need `mknod` and are legitimate.
- Tables are per-architecture (amd64, arm64), verified against
  the kernel headers (`asm/unistd_64.h`, `asm-generic/unistd.h`)
  and cross-checked against Go's `syscall` package where the
  constants exist (`TestSeccompTableMatchesKernelHeaders`,
  `TestSeccompTableMatchesStdlib`). Any other `GOARCH` fails
  closed: the launcher exits 126 instead of running the command
  unfiltered.

Mechanism: Go's `os/exec` has no pre-exec hook, so the filter is
installed by a tiny helper binary, `orion-seccomp`
(`internal/sandbox/cmd/launcher`, built `CGO_ENABLED=0` so it is
static and runs inside the new root), which installs the filter on
itself and execs the target command — filters persist across
`execve`. `Prepare` stages the helper into the new root
(`<root>/.orion-root/orion-seccomp`, atomically) and the wrapper
execs through it when present. Discovery: `Config.SeccompLauncher`,
`$ORION_SECCOMP_LAUNCHER`, `orion-seccomp` next to the running
binary, then `PATH`. Config: `seccomp_launcher` (explicit path),
`disable_seccomp` (opt out even when a launcher is available —
a deliberate choice, never a refusal), `allow_without_seccomp`
(opt into running WITHOUT the filter when no usable launcher
exists; default false). When no usable launcher is found (or the
kernel probe fails, or staging fails) and neither the opt-in nor
the disable is set, `Prepare` refuses with an error wrapping
`sandbox.ErrSeccompUnavailable` that names the opt-in, and
`shell_exec` refuses the command (`denied`) — the old
graceful-fallback behaviour (run unfiltered, warn once) is gone
(Audit 3, F-A3-1; `TestSeccompMissingLauncherRefused`,
`TestShellExecSandboxRefusesWithoutSeccompLauncher`). The
availability probe (`sandbox.Available()`) is unaffected: it runs
with `DisableSeccomp: true`, so it never logs a misleading
"seccomp filter unavailable" warning
(`TestPrepareWithDisabledSeccompLogsNoWarning`).

Open: none — `install.sh` and the `Makefile` build and install
`orion-seccomp` alongside `orion`/`oriond`, so in a normal install
the filter is active whenever a usable launcher is present. The
host cell itself already runs under a seccomp filter that blocks a
subset (`swapon`, `kexec`, `bpf`, `userfaultfd`, `setns`,
`settimeofday`, `syslog` on this VM); the sandbox filter is the
portable layer that blocks the rest on any host.

## Egress and script execution (heuristic, not containment)

Policy used to be per-tool, not per-destination: the same
loopback/metadata destination refused via `web_fetch`/browser was
reachable via `shell_exec`/`launch` whenever the sandbox was off
or `allow_network` was on, and a script file was approved by
filename only. The egress/script work (slices 1–5) adds
**friction + disclosure** on top of the denylist and permission
gate. It is a **heuristic** layer, labelled as such everywhere it
is claimed: detection is not containment, and only the sandbox
(empty network namespace) contains egress today. A sandbox egress
proxy would be containment; it is a separate, not-yet-built
contract, and nothing here claims it.

What landed:

- **Absolute-refusal set (pre-prompt, no rescue).** A detected
  destination in the metadata/loopback set — cloud metadata
  addresses (including `169.254.169.254`, the link-local metadata
  range, `100.100.100.200`, `fd00:ec2::254`,
  `metadata.google.internal`) and loopback (`127.0.0.0/8`, `::1`,
  `localhost`, `0.0.0.0/8` forms), including integer/hex/octal,
  IPv4-mapped, userinfo and trailing-dot spellings, in
  destination position — is refused typed `denied` before any
  card. No always-allow rule, `--yes`, or approval tap rescues
  it; the refusal reason names the category only, never the
  literal. Innocent literals stay innocent: `echo 127.0.0.1` and
  grepping a doc for a metadata address are not refused.
- **Fresh approval for detected network/script forms.** Known
  network binaries and subcommands (`curl`, `wget`, `git clone`,
  package installs, URL/host literals, shell-open forms such as
  `xdg-open <url>`, interpreter/script forms) prompt **every
  time**, with the destination/script identity first on the card.
  An always-allow earned on a benign command never covers them
  and tapping always-allow on one does not persist. Unattended
  turns deny them; CLI `--yes` auto-approves only with the
  logged notice, and the absolute set still denies.
- **Hash-bound script identity.** A script form's approval binds
  the resolved path, SHA-256 hash and scan verdict; the exec
  seam re-resolves and compares before spawn, so approve-X-run-Y
  (file changed between card and exec) is denied with no spawn.
  A script carrying a blocked payload or a metadata literal is
  refused; a loopback literal inside a script is disclosed on
  the card. Forms that cannot be bound — module (`-m`), stdin,
  remote code, `make` includes, Go packages — are labelled
  **unbound** on the card, never silently claimed bound. An
  oversize file past the 1 MiB scan cap is still hash-bound
  (streamed SHA-256, re-checked at exec) with verdict
  `oversize unscanned`: the scan is skipped, the identity is
  bound. The `file_write` card shows the labelled content hash
  of the resulting file, so write → run hash comparison is
  possible; the `file_edit` card shows old/new operand hashes,
  not a resulting-file hash.
- **Launch parity.** `launch` binary/app argv is judged as a
  detector segment token-wise (never joined): the absolute set
  refuses, script argv is hash-bound, and the denylist applies
  with the same token rules as shell (`bash`/`ssh`/`rm -rf`/
  `chmod 777` via launch are refused, not merely approvable).
  A plain public http/https launch keeps its previous rule
  behaviour. Residual, named: operator-installed desktop-entry
  `Exec` argv and `kind=file` handler choice are outside this
  judgement — no broader "route-around closed" claim is made.
- **Trusted egress CIDRs are bounded.** `trusted_egress_cidrs`
  (empty by default) excepts deployment gateway/LAN ranges from
  the `web_fetch`/browser SSRF guard, checked before refusals —
  so an unbounded entry would disable the guard. Entries are
  rejected at load/parse, naming the rule, when they (a) /0 in
  either family, (b) intersect loopback, (c) intersect a
  cloud-metadata address, (d) are broader than /8 (IPv4) or /16
  (IPv6), (e) intersect `0.0.0.0/8` or `::/128`, (f) intersect
  link-local, or (g) multicast. IPv4-mapped spellings are
  normalised before the IPv4 rules. Trusted ranges affect the
  fetch/browser guard only; they do not widen shell egress.
- **Proxy trust (declared, fail-closed; F-23).** When a proxy
  is selected for a fetch URL (e.g. from `HTTPS_PROXY`),
  `web_fetch`/`web_search`/location use it only if the operator
  declared it in `trusted_proxies` (hostname, `host:port`, IP,
  or CIDR entries) — a separate declaration from
  `trusted_egress_cidrs`, whose ranges are fetchable targets.
  Empty by default: an undeclared proxy, loopback/private
  included, is refused with a named reason before any dial, so
  a local egress proxy must be declared explicitly (e.g.
  `"127.0.0.1:3128"`) or fetches through it stop working.
  `/0`/wildcard/URL entries are rejected at load. The declared
  proxy host is resolved once, validated against the
  declaration, and pinned for the dial; proxy selection is
  re-checked on every redirect hop. Accepted residual for a
  declared proxy: the SSRF pre-check still resolves and judges
  the target, but the dial goes to the proxy and proxy-side
  resolution is trusted by declaration — the pinned-IP dial
  that defeats DNS rebinding without a proxy cannot pin what
  the proxy resolves. With no proxy selected, the direct
  pinned path is unchanged.
- **Child and MCP postures.** A subagent child shell requires
  the contained posture (sandbox on, `allow_network=false`);
  with `allow_network=true` child shell is denied naming the
  flag, and the spawn card's `sandbox_network=`/`shell=` fields
  agree. The one unbound detected-form run is the
  child-contained marker under re-verified contained posture.
  MCP servers keep the host network namespace by design (see
  MCP confinement below) and `"sandbox": false` is fully
  unconfined; both are disclosed, not changed by this work.
- **Operator-configured sinks are out of scope.** Model
  providers, Telegram/Discord, speech, image generation, cost
  refresh, location and search backends use operator-configured
  destinations, not model-chosen ones; this section governs
  model-chosen destination/effect via shell, script, launch and
  trusted-CIDR bounds and does not claim those sinks.

Posture matrix (egress/script view; "heuristic" = the
friction + disclosure layer above):

| # | Posture | Egress/script |
|---|---|---|
| M1 | Sandbox on, `allow_network=false` | Contained (empty netns). Innocent public curl/git via shell **fails contained** here — correct, not a bug |
| M2 | Sandbox on, `allow_network=true` | Host network; absolute-refusal set + fresh approval (heuristic) |
| M3 | Sandbox off (explicit / warn-and-run) | Host network + filesystem; same heuristic layer; startup warning names egress/script |
| M4 | Sandbox on, establishment fails, fallback off | Refused fail-closed |
| M5 | Establishment fails, `allow_unsandboxed_fallback=true` | Runs unconfined; result warning names egress/script + heuristic label |
| M6 | `code_exec`, any config | Forced contained posture; `allow_network=true` does not weaken it |
| M7 | Child shell | Contained only; `allow_network=true` ⇒ denied naming the flag |
| M8 | MCP default / `"sandbox": false` | Host network by design / fully unconfined (disclosed) |
| M9 | Unattended / tool-less / child network tools | Denied |
| M10 | CLI `--yes` | Fresh set auto-approved with logged notice; absolute set still denies |
| M11 | Browser guard refusal | Terminal denied; shell-open/launch routes judged as above; desktop-entry residual named |
| M12 | Trusted CIDRs set | Bounded fetch/browser exception only; shell unaffected |
| M1a/M2a | + seccomp filter applied | Netns posture as M1/M2 plus syscall filter |
| M1b/M2b | + filter disabled/opted out | Netns posture as M1/M2, **no syscall filter**; degraded run logged per command |
| M4b | Seccomp launcher missing, no opt-in | Refused fail-closed even with fallback on |
| M6b | `code_exec` with seccomp opt-ins | M6 network/filesystem posture; filter per opt-ins (M1a or M1b, never bare M1) |

Stated non-goals of the heuristic layer: variable/substitution-
built destinations, DNS names resolving into the absolute set,
configured git remotes without a URL literal, and script-internal
egress past the scan. Owner live proof of these legs is prepared
in [docs/egress-proof.md](docs/egress-proof.md); suite-green does
not close it.

## Secret handling

- `security.RedactSecrets` / `ScanSecrets` detect OpenAI keys,
  Anthropic keys, GitHub tokens, AWS keys, Telegram bot tokens,
  Bearer tokens, private-key blocks, and generic
  `api_key/token/password/secret` assignments, replacing values
  with `[REDACTED]`.
- The CLI masks secrets in `orion config show`.
- Audit entries and logs pass through the redactor.
- Bot tokens and API keys live only in `~/.orion/config.json`
  (0600) or environment variables. They are never committed,
  never printed, never logged, and never appear in tests
  (tests use fake values like `sk-testfakekey123`).
- `.gitignore` excludes `.env`, `config.json/yaml`, `.orion/`.

## Audit log

`~/.orion/audit.jsonl` is append-only JSON lines with a SHA-256
hash chain: each entry's hash covers the previous hash, sequence,
timestamp, actor, action, and detail. `Verify()` recomputes the
whole chain; any tampering (byte flip, deletion, reorder) fails
verification. The log is created 0600 in a 0700 directory.

New entries are v2: the chain hash is HMAC-SHA256 keyed by a
persistent 32-byte audit key (the audit key file, 0600, stored
separately from the log; generated with `crypto/rand` on first
open, never logged or printed). Recomputing the chain after
tampering requires the key, and verification with a different key
fails — so unlike the legacy v0 unkeyed SHA-256 chain (accepted on
read, never produced on write), a v2 chain cannot be silently
rewritten by anyone with only write access to the log. After every
successful append the log also advances a signed head checkpoint
(`<log>.head`, 0600) recording the tip sequence number and hash,
authenticated with the same key; `Verify()` rejects a log whose
last entry is behind the head or whose entry at the head's
sequence no longer matches it, so clean truncation of the tail is
detected. Legacy v0 entries are a prefix only: a v0 entry after
the first v2 entry or past the head's sequence is rejected as a
forged append / downgrade (the unkeyed hash is recomputable by
anyone with log-write access), and a non-empty log under an
existing key with no head file fails verification rather than
degrading to chain-only — head deletion is how truncation or a
full downgrade would hide. Only an empty log, or a pure-legacy
log with no key at all (never opened by a v2 build), verifies
headless. The head is a checkpoint, not a separate trust root:
deleting it together with the key and rewriting the log as pure
legacy is indistinguishable from a never-migrated log, and losing
the key orphans the whole v2 chain (a wrong-length key file is an
error, never silently replaced). Append applies the same rule
under the cross-process lock: if an authentic head contradicts the
on-disk log — ahead of it (entries truncated away, even if this
process's own tip survives because another writer appended past
it) or recording a different hash at its sequence — the append is
refused rather than regressing the head and laundering the
truncation into a log that verifies. An absent head still
self-heals (a failed head update after a durable entry is
recreated by the next append), so head-deleted plus
truncate-to-the-running-tip, and a corrupt head (overwritten by
the next append), remain residuals: protect the head file like
the log itself.

**Operator recovery — bricked audit log.** Two crash windows leave
a shape that is indistinguishable from tampering and therefore
fails closed on the next open: a crash after the first-ever entry
is fsynced but before its head checkpoint is written, and a crash
during legacy migration after the key is created but before the
head is written over the legacy tip. Both leave key + non-empty
log + no head — exactly the head-deletion shape above — so the
daemon refuses to open the log rather than write a fresh head over
an unverified tip. This does not stop the bot: startup logs
`audit: disabled (<error>)` and it continues unaudited until the
log is recovered and the bot restarted, so treat that log line as
an operator action item, not background noise. Recovery is
archive-and-start-fresh: stop the bot, move the log
(`~/.orion/audit.jsonl`), its head (`~/.orion/audit.jsonl.head`,
if present) and the key (`~/.orion-keys/audit.key`) aside together
— archive, never delete, and keep the key with the log or the
archived chain can never be verified — then restart; a fresh key,
log and head are created, and `orion audit verify` should report
OK on the new log. Do not "fix" it by deleting only the head or
only the key to force the old log open: that destroys the
checkpoint/key the chain's evidence depends on. If tampering
rather than a crash is suspected, the archived files are the
evidence — preserve them untouched for investigation before
starting fresh.

## Telegram authorisation

- `telegram_allowed_chats` in config lists the chat IDs that may
  drive the agent. The gateway drops messages from any other chat
  before the handler (and the agent, and its tools) ever sees them,
  and logs the dropped chat's ID so an operator who has not
  allowlisted themselves yet can find it in the daemon log. When
  the list is empty, the daemon refuses to start polling at all
  unless `telegram_owner_id` is set (owner-only) or
  `allow_all_telegram_chats=true` is set explicitly in config —
  an empty allowlist must never silently mean "everyone". The
  gateway itself also fails closed (`IsChatAllowed`/
  `IsSenderAllowed` refuse every non-owner chat when no allowlist
  is configured, P0 #9), so enforcement does not depend on the
  startup guard alone. Set the allowlist (send `/whoami` to the
  bot to learn your chat ID) before exposing the bot.
- Gateway errors never leak the bot token: `*url.Error` embeds the
  request URL (which contains the token), so errors are wrapped in
  a redacting error type (`[redacted]` in `Error()`; `Unwrap()` is
  preserved for `errors.Is`/`errors.As`).

## Telegram controls: permission gate, per-chat isolation, owner tier, daily budget

### Permission gate (`internal/permissions`, `internal/app`)

Destructive and network tools never run on Telegram without approval
when a gate is installed. Tools are classified (`permissions.Classify`)
into three explicit classes (46 built-in tools): **destructive** (9) —
`browser`, `code_exec`, `file_edit`, `file_write`, `input`, `launch`,
`shell_exec`, `subagent_spawn`, `text_to_speech`; **network** (13) —
`cron_once`, `cron_schedule`, `geocode`, `ground`, `image_generate`,
`place_nearby`, `place_search`, `reverse_geocode`, `route`,
`screenshot`, `weather`, `web_fetch`, `web_search`, and every
`mcp__<server>__<tool>` (an MCP server is an external process with
unknown capabilities); **safe** (24) — an explicit allowlist:
`ask_user_question`, `calculator`, `cron_cancel`, `cron_enable`,
`cron_list`, `datetime`, `enter_plan_mode`, `exit_plan_mode`,
`file_list`, `file_read`, `glob`, `grep`, `process_list`, `self_setup`,
`skill`, `subagent_list`, `subagent_result`, `subagent_stop`,
`task_create`, `task_get`, `task_list`, `task_update`, `todo_write`,
`tool_search` — these run without prompting. A name in none of the
three maps is not safe: it classifies destructive (fail-closed) and
cannot be registered, so an unclassified tool can neither register
nor run. When the model calls a gated tool, the daemon sends a
Telegram card with Approve / Deny / Always / Never buttons and blocks
the turn for up to **90 s** (`permissions.DefaultTimeout`). Approve
runs the call once; Always/Deny persist a per-tool rule in
`permissions.json` (0600) under the data dir; on timeout or cancel
the gate edits the card in place (text → "⏰ Expired…", keyboard
removed) so a dead card never looks live. Every prompt, tap, and
outcome is logged with the request ID. The shell denylist stays
absolute: a denylisted command can never be approved, gate or no gate.

Wiring (verified in rc11, Audit 7 §1.4): the gate is installed by `oriond`
(`cmd/oriond/main.go`, `SetPermissionGate`) and applied per chat
(`internal/app/chats.go`), and by `orion daemon` and `orion telegram poll`
(`cmd/orion/main.go`) via the shared `wireGate` helper
(`app.NewPermissionGate`), with `orion telegram poll` using the
per-chat handler — so all three Telegram entrypoints run gated and
per-chat-isolated. (Fixed in rc12, Audit 7 F-A7-P2-2: oriond now
uses the same shared gate constructor — the prompter, expiry hook,
and callback handler live in `internal/messaging` and are shared by
all three entrypoints, so the wirings cannot drift apart again.)
CLI runs (`orion run`, `orion chat`) install the same gate with a
terminal approver (audit F-03): destructive/network tools prompt
`[y/N]` on stderr and the answer is read from the same stdin
scanner the chat REPL uses, so prompt and REPL never steal each
other's lines; only `y`/`yes` approves, and no standing rule is
persisted from the terminal. `--yes` auto-approves gated calls
for scripts (each approval logged; the denylist, unclassified
tools, unattended turns and the egress absolute-refusal set
still deny before the approver).
Without `--yes`, a non-TTY stdin fails closed: gated calls are
denied promptly with a reason naming `--yes`, safe tools still
run. The CLI gate carries no rule store and no pending-card
store, so a Telegram "always allow" (including a legacy global
rule) never silently auto-approves a CLI call and a CLI run
never restores or expires Telegram approval cards. Decisions
land in the same hash-chained audit log. `orion tools exec`
installs the same CLI gate (F-26): destructive/network tools
prompt on the terminal, `--yes` auto-approves with the denylist
and the egress absolute-refusal set still applying, non-TTY
stdin denies gated calls, and safe tools never prompt; execs
reaching the gate are audit-logged (tool + outcome), while an
unknown tool or invalid JSON returns before the gate with no
audit entry and nothing executed. `orion subagent run` children
already run under the deny-by-default child gate.

### Per-chat isolation (`internal/app`, `internal/messaging`)

Each Telegram chat gets its own agent, history, provider/model
override, session memory, usage, and pause flag, under
`<data_dir>/chats/<chatID>/`; transcripts live under
`chats/<chatID>/sessions/<session-id>.jsonl`. `/new`, `/model`,
`/pause`, `/undo`, `/compress`, `/save`, `/status`, `/memory` act on
the caller's chat only. Long-term facts and typed memories stay
shared — they are the user's knowledge base, not per-chat state.
Per-chat command-framework state (title, footer preference, pause
flag, usage totals) persists in `<data_dir>/sessions.json` (0600).
Subagent tasks are attributed to their owning chat at spawn, so one
chat's turn-end sweep can never charge another chat's tasks.

### Owner tier and sender check (`internal/messaging`)

The gateway checks the **sender**, not just the chat:
`IsSenderAllowed` is enforced for messages and for approval-button
callbacks, and a message from a non-allowlisted sender is dropped
before the handler (and the agent, and its tools) ever sees it; the
dropped chat's ID is logged so the operator can find it. The **owner**
is the explicit `telegram_owner_id` when set (recommended, so
reordering the allowlist can never silently transfer ownership);
when unset it falls back to the first positive entry of
`telegram_allowed_chats` for backward compatibility, and the
startup log names which source was used. Daemon-wide operations
are owner-only — `/restart` refuses non-owners — and approval taps
are accepted only from the requesting sender or the owner. The
owner always passes the gateway checks, so `telegram_owner_id`
alone (empty allowlist) is a complete fail-closed configuration.
If neither is set there is no owner and owner-only operations are
refused for everyone. `allow_all_telegram_chats`
is a first-time-setup opt-in only: it auto-disables 10 minutes after
daemon start, with a loud startup warning, and must never be left on
in a running deployment.

### Per-chat daily budget (`internal/budget`, `internal/app`, `internal/cost`)

Each chat gets its own token budget per UTC day — **unlimited by
default** (`per_chat_daily_token_budget` in config, 0 = unlimited,
the default; a finite cap of 1,000–10,000,000 tokens is opt-in).
Enforcement of a set budget lives in `runChatTurn`: a pre-flight
check refuses a turn whose projected input would exceed the remaining
budget, a mid-turn check aborts after a provider response that
crosses it, and the turn's spend is recorded even for failed turns
(an over-budget record is logged; the *next* turn is refused).
Usage persists to `<data_dir>/budget.json` (auto-save on every
record, atomic temp-file + rename), so a daemon restart does not
reset any chat's daily total. `/usage` shows the chat's day —
tokens with the prompt/completion/subagent split, the budget limit
and remaining, and an estimated USD cost from the versioned price
table (`internal/cost`, v2026-11-19; original rates checked
2026-11-13, cache-hit rates added 2026-11-19) — an estimate,
never the bill,
and "unknown" for a model with no price, never $0.

Metering (landed in rc11, verified live by Audit 7 §1.2): **F-A6-1** —
`/compress` is metered — the metering sink is threaded into the
production path, and Audit 7's live proof recorded the 218-token
`/compress` summarisation in `budget.json`; **F-A6-P2-6** — the
mid-turn check reads the main agent's usage and is blind to subagent
spend during the turn (charged at turn end by the sweep instead);
**F-A6-P2-7** — timed-out subagent tasks, and tasks finishing after
the last turn, are charged by the turn-end sweep. Known remaining
gap (Audit 7, F-A7-1, rc12 scope): `/compress` is metered but never
refused — a chat already at its daily limit can still run `/compress`
repeatedly and the spend is only recorded, so the pre-flight refusal
at the daily limit is the rc12 fix; likewise the F-A7-2 sweep holes
(late usage from a ctx-ignoring executor, and the sweep-window race)
are rc12 scope.

## MCP confinement (`internal/mcp`)

MCP servers configured in `<data_dir>/mcp.json` run **confined by
default** under the same sandbox mechanism as `shell_exec`
(MCP confinement does not follow the `shell_exec`
KA default): new mount/PID/IPC/
UTS namespaces, a pivot_root into a chroot holding only `/usr`
(read-only) and the sandbox work dir, and the `orion-seccomp` filter.
A sandboxed server cannot read `~/.orion/config.json` (the DeepSeek
key, the Telegram token), `~/.ssh`, or the home directory; `HOME` is
`/work`, `TMPDIR` is `/tmp`, and its environment is scrubbed (no
`ORION_*`, `*_API_KEY`, `*_TOKEN`, `*_SECRET*`, `*_PASSWORD*`, or
credential-bearing proxy vars). Confinement is fail-closed: an
unavailable sandbox, a server binary not visible inside the chroot
(it must live under `/usr`), or a missing seccomp launcher refuses
the server at start — it never silently runs unsandboxed. Servers
keep the host network namespace (they are network-class by design;
every `mcp__` tool needs approval — see the permission gate above),
and the line reader kills a server past the 16 MiB cap, so a
newline-less flood cannot OOM the daemon. MCP results are delimited
in the prompt; treat MCP-originated text as untrusted third-party
data. The system prompt carries the same warning on every turn
(`internal/core/agent.go` — the line predates rc10; it is already
present in rc9), and each MCP tool result carries its own
per-result untrusted-data warning (`internal/mcp/tool.go`).

Opt-out is per server and explicit: `"sandbox": false` in `mcp.json`
runs that server fully trusted, like a hook — it can read the
agent's config and home directory, and the daemon logs the opt-out.
**Per-server work dirs (Audit 6, F-A6-P2-14, fixed in rc11):** each
sandboxed MCP server gets its own work dir
(`<data_dir>/sandbox-mcp-<name>/work`, i.e. its own `/work`) instead
of sharing `shell_exec`'s `<data_dir>/sandbox/work` — a server can
only read files under its own `/work`, never files a shell turn or
another server left behind. Do not leave secrets in a server's
`/work`. `ScrubEnv` redacts by value shape as well as by name
(Audit 6, F-A6-P2-20, fixed in rc11): a secret-shaped *value* —
`sk-` / `sk-ant-` keys, `ghp_` / `github_pat_` tokens, `AKIA`
keys, Telegram-token shape, JWTs, private-key blocks — is dropped
whatever the variable is named (`internal/tools/shell.go`,
`secretValuePatterns`), on top of the name-based rules. The
daemon's env normally holds no secrets (config is file-based), so
this is defence in depth.

## Access mode (default / full)

One shared owner setting, config `access_mode` (`default` when
absent), toggled with `orion access-mode default|full|status`
(restart to apply; Telegram/UI are later adapters over the same
setting). **Default** is strong security: file/search confinement
(cwd + temp roots, tier-1 sensitive entries refused with a plain
full-access fallback message) and the shell/code sensitive-read
denylist leg all apply. **Full** is full access: Orion acts as
the laptop's main user — file/search roots widen to `/`, tier-1
sensitive paths enter, and the shell/code sensitive-read leg is
skipped, and `shell_exec` runs as the main-user shell without
sandbox confinement (host home and network; an explicit mode
decision, not `allow_unsandboxed_fallback` — every such run is
logged). Full does **not** remove the critical controls: the
permission gate still asks before destructive/network tools,
destructive denylist patterns and `/proc`-sensitive reads stay
hard-blocked in both modes, the shell environment stays
secret-scrubbed, `code_exec` stays always-sandboxed, and
subagent children stay in default mode (sandboxed). Default
mode's sandbox posture is unchanged: on by default when bwrap
is available, fail-closed when it cannot be established.

Desktop (computer-use) in full mode: the shared ground +
screenshot + input budget lifts from 15 calls/turn and 120/hour
(default) to 150/turn and 1200/hour (full) — one pool across the
three tools and across parent and subagent children, who share
it and cannot reset or mint their own — and the grounding
snapshot TTL lifts from 60 s to 10 min. Both bounds stay finite
in full mode: a runaway loop still stops. Named exceptions that
stay in both modes: sensitive windows (password manager, bank /
payment, one-time-code) refuse capture and action even in full
mode, because captured screen content is sent to the model
provider; input depends on the ydotool daemon and, on
Plasma/unknown Wayland, on KWin window enumeration (failing
closed without it) — a platform limit, not a mode gate; the 1 s
per-tool minimum interval stays; and computer-use stays off in
unattended (cron) turns.

## File-tool confinement

- File tools (`file_read`, `file_write`, `file_edit`, `file_list`)
  are confined to the working directory and the OS temp directory
  in default access mode (full access widens roots to `/`, see
  Access mode above).
  Symlinks are resolved before the check, so a link cannot smuggle
  a path out of bounds. `$HOME/.orion`, `$HOME/.ssh`, and
  `$HOME/.gnupg` are never reachable in default mode, even under
  an allowed root.
- Writes are atomic (temp file + rename), 0600; edits preserve the
  file's existing mode. Writes are capped at 1MB; `file_list` caps
  output at 200 entries and reports the total.

## Other hardening

- All HTTP clients have timeouts; all tool outputs are capped
  (shell 64KB, web fetch 256KB default, file read 1MB).
- Config files are written 0600; memory files 0600 in a 0700 dir.
- The agent loop has a max-step budget and per-iteration timeouts
  and honours context cancellation.
- File tools refuse directory paths where a file is expected and
  cap reads.
- Tool output is redacted (`RedactSecrets`) at the registry before
  it reaches the model, so a file or command that surfaces a secret
  does not leak it into the conversation. The secret scanner itself
  never redacts ordinary prose (`Basic training`, `Bearer
  authentication` are left alone — the token must look like a real
  token).
- `shell_exec` runs with a scrubbed environment (no `ORION_*`,
  `*_API_KEY`, `*_TOKEN`, `*_SECRET*`, `*_PASSWORD*` variables),
  and its output buffer is capped while the command runs, so a
  flooding command cannot exhaust memory.
- `web_fetch` refuses non-public targets (loopback, RFC1918,
  link-local, multicast) and re-checks every redirect target
  (SSRF guard), unless the address falls in a configured
  `trusted_egress_cidrs` range (deployment egress gateways;
  empty by default, in which case the check is strict). URL
  credentials are redacted from error messages.
- Config `Save` never persists an environment-supplied API key or
  Telegram token: file values are restored for secrets that still
  hold their env value; a deliberately changed secret persists.
- Audit hashes are length-prefixed per field (old-format logs still
  verify via a v1 fallback on read; new entries always use the new
  format).
