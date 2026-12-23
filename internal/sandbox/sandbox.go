// Package sandbox confines shell_exec commands to a private filesystem
// view, so code the denylist cannot see (aliased or dynamic interpreter
// code, a bare interpreter, a script file, stdin) cannot destroy data
// outside the sandbox root.
//
// Mechanism (chosen after surveying this VM on 2026-11-13):
//
//   - bwrap and firejail were NOT installed when this was first
//     surveyed (2026-11-13); systemd-run --user has no D-Bus to
//     talk to ("Failed to connect to bus"). The only container
//     mechanism this host offered then was Linux namespaces, and
//     those work: unshare -rm and unshare -rmn both succeed as root.
//     bwrap IS installed on the laptop now (and on this VM), and it
//     is the fallback backend when AppArmor blocks unprivileged
//     user namespaces entirely (see the bwrap paragraph below).
//   - So the sandbox is built from namespaces directly, with no new
//     dependency: the child is started with CLONE_NEWNS,
//     CLONE_NEWIPC (its own SysV IPC namespace: no host shared memory,
//     semaphores or message queues are visible), CLONE_NEWUTS (its own
//     hostname), CLONE_NEWPID (its own PID namespace: the sandboxed
//     process is PID 1, it cannot see or signal host processes), and
//     — unless AllowNetwork is set — CLONE_NEWNET (a network
//     namespace whose only interface is a down loopback: no network
//     at all). The user namespace is deliberately NOT created by the
//     clone: this host's kernel refuses procfs mounts from inside a
//     nested user namespace (proven 2026-11-13: every variant —
//     single clone, two-stage unshare, subset=pid or plain, /proc or
//     an arbitrary mountpoint — fails with EPERM, while the same
//     mount succeeds from the cell's user namespace), and /proc must
//     be mounted for the PID namespace to be observable. So the
//     wrapper mounts /proc first, while still running as the agent's
//     uid in the host user namespace, and only then drops into a
//     fresh user namespace with `unshare --user --map-root-user`
//     (agent uid/gid mapped to root inside) immediately before
//     running user code. The end state is identical to creating the
//     user namespace at clone time — root inside its own user
//     namespace, with no capabilities over any host namespace — but
//     the ordering is what makes the /proc mount possible. See
//     SECURITY.md ("PID namespace") for the full reasoning, the
//     experiments, and the fail-closed rules.
//   - Inside the namespaces a small shell wrapper (run before any
//     user code) makes mounts private, then builds a chroot root
//     under <root>/.orion-root: /usr bind-mounted read-only, a
//     minimal /etc copied from a small allowlist (never bind-mounted:
//     the host /etc contains runtime submounts, including a
//     credentials tmpfs, and bind-mounting it is refused in a nested
//     user namespace), the harmless device nodes (/dev/null, zero,
//     full, random, urandom) bind-mounted individually, a tmpfs on
//     /tmp, and <root>/work bind-mounted read-write as /work. It also
//     mounts a fresh procfs on /proc, tied to the new PID namespace,
//     so `ps` and `ls /proc` show only namespace processes (see the
//     /proc paragraph below). The chroot root itself is remounted
//     read-only (via --rbind, which replicates the submounts — a plain
//     self-bind drops them), and /work is remounted nodev+nosuid so no
//     device node created there can ever be opened. The command then
//     runs as /bin/sh -c inside the chroot with cwd /work, HOME=/work,
//     TMPDIR=/tmp, and the agent's scrubbed env — after the wrapper
//     has dropped into the fresh user namespace (see above), so the
//     user code runs as root inside its own user namespace and never
//     as the agent's uid in the host user namespace.
//   - That ordering is tried FIRST, but it is not the only one
//     (F-A21-3): the probe also tries a second ordering — the user
//     namespace created BY the clone (CLONE_NEWUSER with uid/gid
//     mappings, so the child starts as root inside its own user
//     namespace and holds CAP_SYS_ADMIN over the namespaces the
//     same clone creates) — when the first ordering fails. On a
//     plain host an unprivileged user has no CAP_SYS_ADMIN, so the
//     first clone dies with EPERM and only the second ordering can
//     work; on this VM's kernel the second ordering's /proc mount
//     fails, so only the first can work. A wholesale swap to the
//     second ordering would break the VM sandbox, so the probe
//     tries both and caches whichever works for the process
//     lifetime (see Available/Ordering); if neither works the
//     sandbox stays unavailable and shell_exec refuses commands
//     (fail-closed). The probe tries the second ordering on ANY
//     first-ordering failure, not only EPERM: a wrapper-stage
//     failure (e.g. the /proc mount) is ordering-dependent too,
//     and a second probe is cheap — the fail-closed outcome is
//     the same either way.
//   - A third backend, bwrap (F-A24-1, 2026-12-11): on the laptop
//     (Ubuntu 26.04) AppArmor blocks unprivileged user namespaces
//     entirely — both unshare orderings fail with EPERM at the
//     uid_map write — so the probe tries bwrap next, which creates
//     the user namespace in a way AppArmor allows (proven live on
//     the laptop: the bwrap probe succeeds while `unshare --user -r
//     true` fails). bwrap is native: it creates the namespaces and
//     the filesystem view itself from explicit binds only (system
//     trees read-only, the copied /etc, a fresh /dev with the
//     allowlist nodes, a fresh /proc for the new PID namespace, a
//     tmpfs on /tmp, the work dir read-write) — the host root is
//     never visible, so no chroot or pivot is needed and none is
//     attempted. The sandboxed process runs with NO capabilities at
//     all (the bwrap user namespace grants none on such hosts), so
//     no in-namespace mount, pivot, or unshare would work there;
//     the command runs directly under bwrap, through
//     /orion-seccomp when a launcher is staged. bwrap's init is
//     PID 1 and the command is PID 2; /proc is bwrap's full procfs,
//     not subset=pid, so /proc/kcore, /proc/kallsyms and
//     /proc/sysrq-trigger are present (but unreadable/unwritable:
//     the process has no capabilities). /tmp is a bwrap tmpfs
//     bounded to 256M via --size, matching the unshare backend.
//   - A plain chroot is escapable on its own: a process with
//     CAP_SYS_CHROOT (uid 0 in its user namespace) can chroot to a
//     subdirectory while its cwd is outside it, walk up past the
//     old root, and chroot again onto the host filesystem (proven by
//     TestSandboxChrootEscapeBlocked). So the wrapper does not
//     chroot at all: it pivot_roots into the new root and then
//     lazily unmounts the old (host) root with umount2(MNT_DETACH)
//     via python3 ctypes — umount(8) cannot do it, because libmount
//     needs /proc/mounts and /proc is deliberately not mounted.
//     After the pivot and detach, the process root IS the new root
//     and there is no host mount left to walk to, so the escape is
//     structurally closed. (An earlier setpriv capability-dropping
//     plan was abandoned once the pivot was proven to work.) The
//     seccomp filter, when its launcher is installed, blocks
//     chroot/mount as a further layer.
//   - The only writable places inside are /work (which persists on
//     the host at <root>/work) and /tmp (a per-run tmpfs that
//     vanishes with the namespace, size-bounded to 256M so filling
//     it cannot consume host RAM without bound — Audit 3 found
//     it unbounded before the size=, defaulting to 50% of RAM).
//     /home, /etc, /usr and every other host path are either
//     absent or read-only, so even `rm -rf /` inside can only
//     destroy the sandbox's own contents.
//   - /proc is a real procfs for the new PID namespace, mounted by
//     the wrapper before the pivot (see above for why it must be
//     mounted before the user-namespace switch). It is mounted with
//     subset=pid when the kernel supports it (kernel 5.8+): then
//     /proc contains only per-process entries plus self/thread-self
//     — no /proc/sys, /proc/kcore, /proc/kallsyms or
//     /proc/sysrq-trigger at all. On older kernels the fallback is a
//     plain proc mount with /proc/sys bound read-only. Either way a
//     sandboxed process sees only its own namespace's processes:
//     host PIDs do not exist there (kill -0 on one fails with
//     ESRCH), and the namespace init — the user shell itself, PID 1
//     — reaps orphaned children through its normal wait loop
//     (proven by TestSandboxPID1ReapsOrphans: dash reaps an orphan
//     reparented to it). /sys stays an empty directory: no host
//     kernel information leaks in.
//   - On top of the namespaces, a seccomp filter (see seccomp.go)
//     denies escape-relevant syscalls — mounts, namespace creation,
//     kernel modules, reboot, keyrings, BPF, host clock/hostname
//     changes, cross-process memory access — to the sandboxed
//     command. It is applied by a tiny helper binary, orion-seccomp,
//     exec'd by the wrapper after the pivot_root; when the helper is
//     unavailable and the filter is not explicitly disabled,
//     Prepare refuses the command (fail-closed, Audit 3 F-A3-1)
//     unless the operator explicitly opted into unfiltered runs
//     with sandbox.allow_without_seccomp=true, in which case
//     every degraded run is logged. Seccomp is a second layer
//     on top of the namespaces, never a replacement for them.
//
// Limits (see SECURITY.md for the full list):
//
//   - Nested uid/gid mapping is blocked for unprivileged users on
//     this VM (the cell itself is a user-namespaced container; writing
//     uid_map as nobody fails with EPERM), so the sandbox only works
//     when the agent runs as root, or on a host that allows
//     unprivileged user namespaces. With the default ordering the
//     wrapper does all of its mounts before the user-namespace
//     switch, while running as the agent's uid in the host user
//     namespace, so as a non-root agent the very first mount fails;
//     the probe then tries the userns-at-clone ordering, which
//     needs no privilege beyond creating a user namespace. When
//     neither ordering works the probe reports the sandbox
//     unavailable. Available() probes the real mechanism and reports
//     false otherwise; shell_exec then refuses the command
//     (fail-closed) unless the operator explicitly opted into an
//     unsandboxed fallback with sandbox.allow_unsandboxed_fallback=true.
//   - /sys is an empty directory inside: no host kernel information
//     leaks in. /proc, by contrast, is a real procfs for the new PID
//     namespace (see above) — tools that need it (ps, /proc/self/…)
//     work, but only ever see namespace processes.
//   - The sandbox is an ADDITIONAL layer, never a replacement: the
//     token-based IsBlockedCommand denylist still runs first.
package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Config controls sandbox mode for shell_exec. The production
// default is resolved by internal/config at load (owner option
// KA): ON when bwrap is available on the host
// (BwrapAvailable), OFF with a loud warning (warn-and-run) when
// it does not, and an explicit sandbox.enabled in the config
// file — on or off — always wins over that default. This
// package's bare DefaultConfig stays OFF (see below): the
// bwrap-dependent choice belongs to config load, not to every
// caller that builds a sandbox config. A bare Config{} literal
// has Enabled=false (Go zero value).
//
// Three distinct degradations, three distinct opt-ins — neither
// implies another:
//
//   - enabled=false (explicit off, or the KA warn-and-run
//     default when bwrap is unavailable): no sandbox at all;
//     the command runs unsandboxed, protected by the denylist
//     and the permission gate. shell_exec logs every such run
//     so the unconfined state is visible.
//   - allow_without_seccomp=true: sandboxed, but WITHOUT syscall
//     filtering when no usable orion-seccomp launcher can be
//     found. The command is still confined by the namespaces and
//     pivot_root; only the filter is missing.
//   - allow_unsandboxed_fallback=true: unsandboxed, but ONLY when
//     the sandbox is enabled and cannot be established at all
//     (mechanism unavailable, Prepare failure). It never covers
//     filter absence: a missing filter is refused even with this
//     opt-in (see ErrSeccompUnavailable).
type Config struct {
	// Enabled turns sandbox mode on for shell_exec. The bare
	// DefaultConfig leaves it false; config load resolves the
	// KA default (on when bwrap is available) and an explicit
	// sandbox.enabled in the file always wins.
	Enabled bool `json:"enabled"`
	// OmitEnabledOnMarshal drops the "enabled" key when this
	// config is marshaled to JSON. config.Save sets it when
	// Enabled came from the KA default or the environment, so
	// an unrelated config write never cements a host-dependent
	// default (or an env override) into the file as an explicit
	// choice. It is never read from JSON.
	OmitEnabledOnMarshal bool `json:"-"`
	// Root is the sandbox root on the host. <root>/work is the
	// command's working directory inside the sandbox (visible as
	// /work); <root>/.orion-root holds the chroot tree. Empty means
	// the default (see Resolve).
	Root string `json:"root"`
	// OmitRootOnMarshal drops the "root" key when this config
	// is marshaled to JSON. config.Save sets it when Root came
	// from the HOME-derived default or ORION_SANDBOX_ROOT, so
	// an unrelated config write never cements a host-dependent
	// root into the file — a cemented /root/.orion/sandbox
	// (saved during a root-HOME downgrade) would keep the KA
	// default downgraded OFF forever, even after HOME is
	// fixed. It is never read from JSON.
	OmitRootOnMarshal bool `json:"-"`
	// AllowNetwork, when true, keeps the host network namespace
	// instead of creating an empty one. Default false: no network.
	AllowNetwork bool `json:"allow_network"`
	// SeccompLauncher is an explicit path to the orion-seccomp
	// helper binary (internal/sandbox/cmd/launcher). Empty means
	// auto-discovery: $ORION_SECCOMP_LAUNCHER, then orion-seccomp
	// next to the running binary, then PATH.
	SeccompLauncher string `json:"seccomp_launcher"`
	// DisableSeccomp turns the seccomp filter off even when the
	// helper is available. Default false: the filter is applied
	// whenever a usable launcher is found. Disabling is a
	// deliberate operator choice, so a disabled filter is never a
	// refusal: the command runs without it and no error is
	// returned.
	DisableSeccomp bool `json:"disable_seccomp"`
	// AllowWithoutSeccomp is the explicit opt-in to run sandboxed
	// commands WITHOUT syscall filtering when the filter is
	// enabled (DisableSeccomp false) but no usable launcher can
	// be found, the launcher probe fails, or staging it fails.
	// Default false: fail-closed — Prepare refuses the command
	// instead of silently dropping the filter (Audit 3, F-A3-1).
	// With the opt-in set, the command runs with namespace/chroot
	// containment only, and every such degraded run is logged
	// (see setupSeccomp), so the loss of filtering is visible
	// per command, not once per process.
	//
	// This opt-in governs ONLY filter absence. It is distinct
	// from AllowUnsandboxedFallback, which governs sandbox
	// ESTABLISHMENT failure (mechanism unavailable or Prepare
	// failure) and lets the command run fully unsandboxed. The
	// two degradations are different levels — sandboxed without
	// a filter is strictly safer than not sandboxed at all — so
	// neither opt-in implies the other: a missing filter is
	// refused even when AllowUnsandboxedFallback is true, and a
	// sandbox that cannot be established at all is refused even
	// when AllowWithoutSeccomp is true. Each opt-in buys exactly
	// the degradation it names, and nothing else.
	AllowWithoutSeccomp bool `json:"allow_without_seccomp"`
	// AllowUnsandboxedFallback, when true, lets shell_exec run a
	// command unsandboxed (with a warning) when the sandbox is
	// enabled but cannot be established — unavailable mechanism or
	// a Prepare failure. Default false: fail-closed. With the
	// default, a command is REFUSED outright rather than run
	// without the isolation the operator opted into; opt into the
	// fallback only when that degradation is acceptable.
	AllowUnsandboxedFallback bool `json:"allow_unsandboxed_fallback"`
	// SpawnTaskBudget / SpawnTaskCeiling / DisableSpawnTaskLimit
	// configure the F-21 resource leg (RLIMIT_NPROC via prlimit,
	// internal/tools/spawnlimit*.go). They live on this struct
	// because it is the config already threaded to shell_exec and
	// code_exec, but the limit applies on EVERY spawn path —
	// sandboxed, unsandboxed fallback, sandbox disabled, and
	// code_exec — not only when Enabled is true. Zero means the
	// default (budget 512 tasks over the measured per-UID
	// baseline, absolute ceiling 2048). DisableSpawnTaskLimit is
	// the explicit operator off switch; the denylist and timeout
	// remain, but no task bound is applied. Linux-only: on other
	// platforms the leg is degraded (warn+continue) permanently.
	SpawnTaskBudget       int  `json:"spawn_task_budget,omitempty"`
	SpawnTaskCeiling      int  `json:"spawn_task_ceiling,omitempty"`
	DisableSpawnTaskLimit bool `json:"disable_spawn_task_limit,omitempty"`
}

// DefaultRoot returns the default sandbox root under dataDir.
func DefaultRoot(dataDir string) string {
	return filepath.Join(dataDir, "sandbox")
}

// DefaultConfig returns the bare sandbox configuration: OFF,
// rooted at <dataDir>/sandbox (empty when dataDir is empty;
// Resolve fills it in from the home directory later) so enabling
// needs no root setup. This is deliberately NOT the production
// default: internal/config resolves the KA default over it at
// load (on when bwrap is available, warn-and-run off when missing,
// explicit sandbox.enabled always wins). Keeping the bare
// default off means callers that confine by their own policy
// (MCP servers, code_exec) set Enabled=true explicitly, and no
// other caller silently inherits a host-dependent state.
func DefaultConfig(dataDir string) Config {
	cfg := Config{Enabled: false}
	if strings.TrimSpace(dataDir) != "" {
		cfg.Root = DefaultRoot(dataDir)
	}
	return cfg
}

// MarshalJSON marshals the config, omitting the "enabled" and/or
// "root" keys when OmitEnabledOnMarshal / OmitRootOnMarshal are
// set (config.Save sets them for KA-default- or env-derived
// state, so the file keeps no explicit choice and the next load
// re-resolves the default against the host as it is then). Every
// other field marshals exactly as the struct tags say.
func (c Config) MarshalJSON() ([]byte, error) {
	type alias Config
	if !c.OmitEnabledOnMarshal && !c.OmitRootOnMarshal {
		return json.Marshal((*alias)(&c))
	}
	shadow := struct {
		*alias
		Enabled *bool   `json:"enabled,omitempty"`
		Root    *string `json:"root,omitempty"`
	}{alias: (*alias)(&c)}
	if !c.OmitEnabledOnMarshal {
		shadow.Enabled = &c.Enabled
	}
	if !c.OmitRootOnMarshal {
		shadow.Root = &c.Root
	}
	return json.Marshal(shadow)
}

// Resolve returns c with defaults filled in: an empty Root becomes
// <dataDir>/sandbox when dataDir is set, else ~/.orion/sandbox.
func (c Config) Resolve(dataDir string) Config {
	if strings.TrimSpace(c.Root) != "" {
		return c
	}
	if strings.TrimSpace(dataDir) != "" {
		c.Root = DefaultRoot(dataDir)
		return c
	}
	home, err := os.UserHomeDir()
	if err != nil {
		// No home and no data dir: leave Root empty; Prepare will
		// fail with a clear error instead of guessing a relative path.
		return c
	}
	c.Root = filepath.Join(home, ".orion", "sandbox")
	return c
}

// systemRoots are host trees the sandbox root must never be: a root
// of / would make Prepare create /work and /.orion-root on the host
// root, and a root inside a system tree would put sandbox state
// where the system owns the directory.
var systemRoots = []string{
	"/etc", "/usr", "/bin", "/sbin", "/var", "/opt", "/root",
	"/boot", "/dev", "/proc", "/sys", "/lib", "/lib64", "/run", "/srv",
}

// Validate rejects a sandbox root that is unsafe or unusable. An
// empty Root is allowed (it means "use the default" via Resolve).
func (c Config) Validate() error {
	// Upper bound mirrors maxSpawnTaskConfig in
	// internal/tools/spawnlimit.go (P3-1 r207): absurd values
	// refuse cleanly here instead of overflowing cap math.
	if c.SpawnTaskBudget < 0 || c.SpawnTaskBudget > 1<<20 {
		return fmt.Errorf("sandbox: spawn_task_budget %d must be between 0 and %d (0 means the default)", c.SpawnTaskBudget, 1<<20)
	}
	if c.SpawnTaskCeiling < 0 || c.SpawnTaskCeiling > 1<<20 {
		return fmt.Errorf("sandbox: spawn_task_ceiling %d must be between 0 and %d (0 means the default)", c.SpawnTaskCeiling, 1<<20)
	}
	root := strings.TrimSpace(c.Root)
	if root == "" {
		return nil
	}
	if !filepath.IsAbs(root) {
		return fmt.Errorf("sandbox: root %q must be an absolute path", c.Root)
	}
	clean := filepath.Clean(root)
	if clean == "/" {
		return errors.New("sandbox: root must not be \"/\"")
	}
	for _, sys := range systemRoots {
		if clean == sys || strings.HasPrefix(clean, sys+"/") {
			return fmt.Errorf("sandbox: root %q must not be inside system tree %q", c.Root, sys)
		}
	}
	return nil
}

// etcAllowlist is the set of host /etc files copied into the sandbox.
// /etc itself is never bind-mounted: it contains runtime submounts
// (including a credentials tmpfs) and the bind is refused inside a
// nested user namespace. The copies are made once, when missing.
var etcAllowlist = []string{
	"passwd", "group", "hosts", "resolv.conf", "nsswitch.conf",
}

// maxEtcCopyBytes caps one copied /etc file (statecap30 r279);
// allowlisted files are small host config, passwd included.
const maxEtcCopyBytes = 4 << 20

// copyEtcFile copies src to dst once (statecap30 r279): src is
// read O_NONBLOCK regular-only under a byte cap (FIFO/device
// refused, symlink-to-regular preserved — /etc/resolv.conf is
// commonly a symlink), dst is O_CREATE|O_EXCL|O_NOFOLLOW so a
// symlink planted after the caller's Lstat is never followed;
// an existing dst is the already-copied leg and returns nil.
func copyEtcFile(dst, src string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if info, err := in.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file; refusing to copy", src)
	}
	data, err := io.ReadAll(io.LimitReader(in, maxEtcCopyBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxEtcCopyBytes {
		return fmt.Errorf("%s is over %d bytes; refusing to copy", src, maxEtcCopyBytes)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil // planted/copied in between: never follow
	}
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

// devAllowlist is the set of device nodes bind-mounted individually
// into the sandbox's /dev. /dev itself is never bind-mounted: it is
// a tmpfs with submounts (pts, shm) that refuse the same way.
// /dev/tty is deliberately absent: it is the process's controlling
// terminal, and a sandboxed command with access to it could inject
// input into it (TIOCSTI) when the agent runs attached to a tty.
var devAllowlist = []string{
	"null", "zero", "full", "random", "urandom",
}

// wrapperScript runs inside the new namespaces, before any user
// code. It is passed to /bin/sh -c with $1 = sandbox root and
// $2 = the user command (as argv, never interpolated, so quoting in
// the command cannot break out of the setup). It exits 126 if any
// setup step fails, so a half-built sandbox never runs user code.
const wrapperScript = `
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ROOT=$1
CMD=$2
mount --make-rprivate / || exit 126
NEWROOT="$ROOT/.orion-root"
mkdir -p "$NEWROOT/usr" "$NEWROOT/etc" "$NEWROOT/dev" "$NEWROOT/tmp" "$NEWROOT/proc" "$NEWROOT/work" "$NEWROOT/.old-root" || exit 126
mount --bind /usr "$NEWROOT/usr" || exit 126
mount -o remount,bind,ro,nosuid,nodev "$NEWROOT/usr" || exit 126
for d in null zero full random urandom; do
  if [ -e "/dev/$d" ]; then
    touch "$NEWROOT/dev/$d" || exit 126
    mount --bind "/dev/$d" "$NEWROOT/dev/$d" || exit 126
  fi
done
mount -t tmpfs -o nosuid,nodev,noexec,size=256M tmpfs "$NEWROOT/tmp" || exit 126
mount --bind "$ROOT/work" "$NEWROOT/work" || exit 126
mount -o remount,bind,rw,nodev,nosuid "$NEWROOT/work" || exit 126
mount --rbind "$NEWROOT" "$NEWROOT" || exit 126
mount -o remount,bind,ro,nosuid,nodev "$NEWROOT" || exit 126
# /proc for the new PID namespace. The wrapper is PID 1 in the new
# namespace (the clone created it), so a procfs mounted here is tied
# to that namespace and shows only its processes — never host PIDs.
# It MUST be mounted now, before the user-namespace switch below:
# this host's kernel refuses procfs mounts from inside a nested user
# namespace (EPERM, proven every way it can be tried), so once the
# wrapper has dropped into the fresh user namespace the mount is
# impossible. subset=pid (kernel 5.8+) hides everything but
# per-process entries — no /proc/sys, /proc/kcore, /proc/kallsyms or
# /proc/sysrq-trigger. Fall back to a plain proc mount with /proc/sys
# bound read-only on older kernels. If neither mount works, refuse:
# a half-built sandbox never runs user code (exit 126).
if ! mount -t proc -o nosuid,nodev,noexec,subset=pid proc "$NEWROOT/proc" 2>/dev/null; then
  mount -t proc -o nosuid,nodev,noexec proc "$NEWROOT/proc" || exit 126
  mount --bind "$NEWROOT/proc/sys" "$NEWROOT/proc/sys" || exit 126
  mount -o remount,bind,ro "$NEWROOT/proc/sys" || exit 126
fi
# Pivot into the new root and detach the old (host) root. A plain
# chroot is escapable: a process with CAP_SYS_CHROOT (uid 0 in its
# user namespace) can chroot to a subdirectory while its cwd is
# outside it, walk up past the old root, and chroot again onto the
# host filesystem. After pivot_root the process root IS the new
# root, and the lazy unmount removes the old root mount from this
# mount namespace entirely, so there is nothing outside left to
# walk to. The pivot must come after the mounts above (the new
# root has to be a mount point) and the unmount after cd / (the
# shell's cwd must not be inside the old root, or it stays busy).
cd "$NEWROOT" || exit 126
pivot_root . .old-root || exit 126
cd / || exit 126
# Detach the old (host) root. Call umount2(2) directly via python3
# (present in the chroot through the /usr bind mount; the number is
# arch-dependent) instead of the umount(8) CLI: the direct syscall is
# proven and never depends on /proc or libmount — the CLI was
# strace-proven (2026-11-13) to fail opening /proc/mounts when /proc
# was not mounted, and there is no reason to re-prove it now that
# the namespace's own /proc exists. If python3 or the arch is
# unavailable, refuse to run: leaving the host root mounted at
# /.old-root would defeat the pivot.
case "$(uname -m)" in
  x86_64) UMOUNT2=166 ;;
  aarch64) UMOUNT2=39 ;;
  *) exit 126 ;;
esac
python3 -c "import ctypes,sys; libc=ctypes.CDLL('libc.so.6', use_errno=True); sys.exit(0 if libc.syscall($UMOUNT2, b'/.old-root', 2)==0 else 1)" || exit 126
# Drop into a fresh user namespace before any user code runs. The
# wrapper has been running as the agent's uid in the host user
# namespace until now (that is what allowed the mounts and the /proc
# mount above); from here on the command runs as root inside its own
# user namespace, with capabilities only over its own namespaces and
# none over any host namespace — the same end state as creating the
# user namespace at clone time, reached one step later so the /proc
# mount stays possible. unshare --map-root-user maps the agent's
# uid/gid to root inside (it writes the uid/gid maps for itself;
# exec keeps this shell as PID 1 of the namespace, so the user shell
# is PID 1 and reaps orphaned children). If the switch fails,
# unshare exits non-zero and no user code runs.
#
# The mount namespace was created by the clone, so it is owned by
# the host user namespace — after the switch the process would hold
# no capabilities over it and could not mount anything at all, not
# even a tmpfs on /tmp inside its own namespace. That would also
# void the seccomp control test (mounts would be blocked with or
# without the filter, so the filter's blocking would be unprovable).
# So the switch is immediately followed by a fresh mount namespace,
# a copy of the prepared one, owned by the new user namespace: the
# process owns its mount namespace again, exactly as when the user
# namespace was created at clone time, and seccomp — not the lack of
# a capability — is what restricts mounts.
# Seccomp: when Prepare staged the helper into the root, run the
# command through it (it installs the filter, then execs /bin/sh).
# Otherwise run the command directly; the missing filter was
# already warned about on the host side. (The root is already the
# new root after the pivot, so no chroot is needed here.)
if [ -x /orion-seccomp ]; then
  exec unshare --user --map-root-user unshare --mount /orion-seccomp /bin/sh -c 'cd /work || exit 126; exec /bin/sh -c "$1"' _ "$CMD"
fi
exec unshare --user --map-root-user unshare --mount /bin/sh -c 'cd /work || exit 126; exec /bin/sh -c "$1"' _ "$CMD"
`

// sandboxOrdering is which namespace ordering a sandboxed command
// uses — WHEN the user namespace is created relative to the clone.
//
//   - orderingAfterClone (the default, tried first): the clone
//     requests the mount/PID/IPC/UTS (and network) namespaces but NO
//     user namespace; the wrapper mounts /proc first and only then
//     drops into a fresh user namespace with `unshare --user
//     --map-root-user`. This is the only ordering that works on this
//     VM's kernel, which refuses procfs mounts from inside a nested
//     user namespace — and it is the ordering
//     TestPrepareRequestsPIDNamespace pins (CLONE_NEWUSER NOT set).
//   - orderingAtClone (the fallback): the user namespace is created
//     BY the clone (CLONE_NEWUSER with uid/gid mappings), so the
//     child starts as root inside its own user namespace. This is
//     the only ordering that works for an unprivileged user on a
//     plain host, who has no CAP_SYS_ADMIN for the other namespaces.
//   - orderingBwrap (the third backend, F-A24-1): no namespaces are
//     created by the clone at all — bwrap creates them (see
//     prepareBwrap). This is the only backend that works on a host
//     where AppArmor blocks unprivileged user namespaces entirely
//     (the laptop): the unshare binary itself cannot create one,
//     but bwrap can.
type sandboxOrdering int

const (
	orderingAfterClone sandboxOrdering = iota
	orderingAtClone
	orderingBwrap
)

// String names the ordering for logs and `orion config show`.
func (o sandboxOrdering) String() string {
	switch o {
	case orderingAtClone:
		return "userns-at-clone"
	case orderingBwrap:
		return "bwrap"
	default:
		return "userns-after-clone"
	}
}

var (
	probeOnce     sync.Once
	probeErr      error
	probeOrdering sandboxOrdering
	// probeDone is set (after probeErr/probeOrdering) once the
	// probe has run. Prepare reads it to pick the probed ordering
	// WITHOUT running the probe itself — runProbe calls Prepare,
	// so probing from Prepare would recurse. A Load that observes
	// true synchronizes with the Store, so the two values above
	// are safe to read afterwards.
	probeDone atomic.Bool
)

// Available reports whether the sandbox mechanism works on this host.
// It probes the real thing once (a trivial command through the full
// wrapper) and caches the result for the process lifetime.
func Available() bool {
	probeOnce.Do(runProbe)
	return probeErr == nil
}

// AvailabilityError returns nil when the sandbox is available, else
// the reason the probe failed. It is only meaningful after Available
// has been called (or it runs the probe itself).
func AvailabilityError() error {
	probeOnce.Do(runProbe)
	return probeErr
}

var (
	bwrapProbeOnce sync.Once
	bwrapProbeErr  error
	// bwrapProbeFn is the bwrap-presence probe BwrapAvailable
	// caches. It is a variable so tests can drive the available /
	// unavailable branches without a live host; production code
	// never reassigns it.
	bwrapProbeFn = func() error {
		_, err := findBwrap()
		return err
	}
)

// BwrapAvailable reports whether the bwrap binary is installed on
// this host (PATH, then /usr/bin/bwrap and /bin/bwrap — the same
// resolution prepareBwrap uses). It is a presence probe, not a
// functional one: config load consults it to resolve the sandbox
// default (owner option KA: default ON when bwrap is available,
// warn-and-run with a loud warning when bwrap is missing), and
// whether a backend actually works on the host stays Available's
// functional probe — on a host where bwrap is present but no
// backend can be established, an enabled sandbox refuses
// shell_exec fail-closed (the long-standing enabled behaviour),
// it never silently runs unsandboxed. Note the known host split:
// on this VM the bwrap backend's proc mount is refused and the
// unshare orderings carry the sandbox, while on the laptop
// AppArmor blocks unshare and bwrap carries it — presence is the
// KA gate, Available picks the working backend. The result is
// probed once and cached for the process lifetime; an operator
// who installs bubblewrap needs a daemon restart to re-probe.
func BwrapAvailable() bool {
	bwrapProbeOnce.Do(func() { bwrapProbeErr = bwrapProbeFn() })
	return bwrapProbeErr == nil
}

// BwrapAvailabilityError returns nil when bwrap is available, else
// the reason the probe failed (bwrap not found). It runs the probe
// itself when needed, sharing BwrapAvailable's process-lifetime
// cache.
func BwrapAvailabilityError() error {
	bwrapProbeOnce.Do(func() { bwrapProbeErr = bwrapProbeFn() })
	return bwrapProbeErr
}

// Ordering reports which namespace ordering the probe selected:
// "userns-after-clone", "userns-at-clone" or "bwrap". It is "" when the
// sandbox is unavailable. It runs the probe itself when needed, so
// it shares Available's process-lifetime cache: an operator fix to
// the host (e.g. enabling unprivileged user namespaces) needs a
// daemon restart to re-probe (F-A21-13).
func Ordering() string {
	probeOnce.Do(runProbe)
	if probeErr != nil {
		return ""
	}
	return probeOrdering.String()
}

// currentOrdering returns the ordering Prepare should use: the one
// the probe selected, or the default ordering when the probe has not
// run yet (direct Prepare callers, e.g. tests, and the probe itself
// — which passes its ordering explicitly — never trigger a probe
// from here).
func currentOrdering() sandboxOrdering {
	if probeDone.Load() && probeErr == nil {
		return probeOrdering
	}
	return orderingAfterClone
}

// isOrderingDependent reports whether a probe failure could differ
// between namespace orderings, so the other ordering is worth
// trying: EPERM (the clone/unshare was refused — the laptop case,
// where the after-clone clone itself fails EPERM) or the wrapper
// exiting 126 (a wrapper-stage failure such as a mount). Any other
// failure — temp-dir creation, a missing binary, a probe timeout —
// is ordering-independent: the second probe would fail the same
// way, so selectOrdering does not run it (F-A22-13). The outcome
// stays fail-closed either way; skipping the retry saves up to a
// second 15s probe and keeps the error naming the real cause
// instead of "neither namespace ordering works".
func isOrderingDependent(err error) bool {
	if errors.Is(err, syscall.EPERM) {
		return true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 126 {
		return true
	}
	return false
}

// selectOrdering tries the current (after-clone) ordering first and
// falls back to the userns-at-clone ordering when it fails with an
// ordering-dependent error (EPERM or wrapper exit 126), returning
// the first ordering that works. A first failure that is
// ordering-independent (temp-dir creation, missing binary, probe
// timeout) is NOT retried: the other ordering would fail the same
// way, so the error names the first failure and says no fallback
// was attempted. When both unshare orderings fail with
// ordering-dependent errors, the bwrap backend is tried next
// (F-A24-1): it is a different mechanism, not another ordering of
// the same one, so an AppArmor refusal of the unshare path says
// nothing about it. When bwrap also fails the error names all
// three backends. The function takes the probe so tests can drive
// the decision without a live host.
func selectOrdering(probe func(sandboxOrdering) error) (sandboxOrdering, error) {
	firstErr := probe(orderingAfterClone)
	if firstErr == nil {
		return orderingAfterClone, nil
	}
	// Narrow fallback (F-A22-13): only an ordering-dependent
	// failure is worth a second probe. Anything else failed for a
	// reason the other ordering shares, so retrying would only
	// burn a second 15s probe and bury the real cause under
	// "neither ordering works". Fail-closed either way: the
	// sandbox stays unavailable.
	if !isOrderingDependent(firstErr) {
		return orderingAfterClone, fmt.Errorf("sandbox unavailable: userns-after-clone probe failed with an ordering-independent error, no fallback attempted: %v", firstErr)
	}
	secondErr := probe(orderingAtClone)
	if secondErr == nil {
		return orderingAtClone, nil
	}
	// Same narrowing for the bwrap step: an ordering-independent
	// second failure (a missing /bin/sh, a temp-dir failure) would
	// break bwrap the same way, so it is not tried and the error
	// says so. An ordering-dependent second failure (EPERM, exit
	// 126) is worth the bwrap attempt: bwrap creates its user
	// namespace by another route.
	if !isOrderingDependent(secondErr) {
		return orderingAfterClone, fmt.Errorf("sandbox unavailable: userns-at-clone probe failed with an ordering-independent error, no bwrap fallback attempted — userns-after-clone: %v; userns-at-clone: %v", firstErr, secondErr)
	}
	thirdErr := probe(orderingBwrap)
	if thirdErr == nil {
		return orderingBwrap, nil
	}
	return orderingAfterClone, fmt.Errorf("sandbox unavailable: no sandbox backend works — userns-after-clone: %v; userns-at-clone: %v; bwrap: %v", firstErr, secondErr, thirdErr)
}

func runProbe() {
	o, err := selectOrdering(probeWithOrdering)
	if err != nil {
		probeErr = err
	} else {
		probeOrdering = o
		probeErr = nil
	}
	probeDone.Store(true)
}

// probeWithOrdering runs one probe — a trivial command through the
// full wrapper — with the given ordering, and returns nil when the
// mechanism works that way.
func probeWithOrdering(o sandboxOrdering) error {
	dir, err := os.MkdirTemp("", "orion-sandbox-probe-*")
	if err != nil {
		return fmt.Errorf("sandbox: probe temp dir: %w", err)
	}
	defer os.RemoveAll(dir)
	// The probe checks namespace/chroot availability only. The
	// seccomp filter is a separate layer (validated by
	// probeSeccompLauncher at setup time), so disable it here:
	// otherwise every process that calls Available() logs a
	// misleading "seccomp filter unavailable" warning even when
	// the launcher is present and working for real commands.
	cfg := Config{Enabled: true, Root: filepath.Join(dir, "root"), DisableSeccomp: true}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "true")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	if err := cfg.prepareWithOrdering(cmd, "true", o); err != nil {
		return fmt.Errorf("sandbox: probe setup (%s): %w", o, err)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sandbox: probe command failed (%s): %w", o, err)
	}
	return nil
}

// wrapperScriptFor returns the wrapper for the ordering. For
// userns-at-clone the child is ALREADY root inside its own user
// namespace (the clone created it and mapped the agent's uid/gid to
// root), so the late `unshare --user --map-root-user` switch is
// skipped — a second nested user namespace is not needed and its
// switch would only re-nest the mounts. The fresh mount namespace
// after the switch is kept (as a plain `unshare --mount`): the
// process owns its mount namespace either way, and seccomp — not
// the lack of a capability — stays what restricts mounts. The
// comment above the switch is replaced with the at-clone truth so
// the derived script never describes a switch that does not happen.
func wrapperScriptFor(o sandboxOrdering) string {
	if o != orderingAtClone {
		return wrapperScript
	}
	out := strings.ReplaceAll(wrapperScript, "unshare --user --map-root-user unshare --mount", "unshare --mount")
	out = strings.Replace(out, `# Drop into a fresh user namespace before any user code runs. The
# wrapper has been running as the agent's uid in the host user
# namespace until now (that is what allowed the mounts and the /proc
# mount above); from here on the command runs as root inside its own
# user namespace, with capabilities only over its own namespaces and
# none over any host namespace — the same end state as creating the
# user namespace at clone time, reached one step later so the /proc
# mount stays possible. unshare --map-root-user maps the agent's
# uid/gid to root inside (it writes the uid/gid maps for itself;
# exec keeps this shell as PID 1 of the namespace, so the user shell
# is PID 1 and reaps orphaned children). If the switch fails,
# unshare exits non-zero and no user code runs.
#
# The mount namespace was created by the clone, so it is owned by
# the host user namespace — after the switch the process would hold
# no capabilities over it and could not mount anything at all, not
# even a tmpfs on /tmp inside its own namespace. That would also
# void the seccomp control test (mounts would be blocked with or
# without the filter, so the filter's blocking would be unprovable).
# So the switch is immediately followed by a fresh mount namespace,
# a copy of the prepared one, owned by the new user namespace: the
# process owns its mount namespace again, exactly as when the user
# namespace was created at clone time, and seccomp — not the lack of
# a capability — is what restricts mounts.`, `# The user namespace was created by the clone (userns-at-clone
# ordering), so the wrapper already runs as root inside its own
# user namespace, with capabilities only over its own namespaces
# and none over any host namespace — the clone mapped the agent's
# uid/gid to root inside. This shell is PID 1 of the namespace, so
# the user shell is PID 1 and reaps orphaned children.
#
# The mount namespace was created by the same clone, so it is owned
# by the new user namespace already; the fresh mount namespace
# below keeps the shape identical to the after-clone ordering (a
# copy of the prepared one), and seccomp — not the lack of a
# capability — is what restricts mounts.`, 1)
	return out
}

// resolveRootCanonical returns the canonical (symlink-free) form of
// root without creating anything. The root itself may not exist yet
// (first run), so it resolves the longest existing ancestor with
// EvalSymlinks and re-joins the not-yet-existing remainder. The
// result is absolute and Clean.
func resolveRootCanonical(root string) (string, error) {
	rest := []string{}
	cur := filepath.Clean(root)
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("sandbox: stat %s: %w", cur, err)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			// The filesystem root always exists, so reaching here
			// means something stranger than a missing path.
			return "", fmt.Errorf("sandbox: no existing ancestor of %s", root)
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", fmt.Errorf("sandbox: resolve %s: %w", cur, err)
	}
	for _, comp := range rest {
		resolved = filepath.Join(resolved, comp)
	}
	return resolved, nil
}

// Prepare rewrites cmd (a /bin/sh -c <command> invocation) to run
// inside the sandbox: new mount, PID and (unless AllowNetwork)
// network namespaces, then the wrapper builds the root and
// pivot_roots into it (see wrapperScript). It creates the sandbox
// root, its work dir, the root tree, the minimal /etc copies and the
// merged-/usr symlinks on the host first; those are plain directories
// and idempotent, so concurrent sandboxed commands can share one root
// safely.
//
// With the default ordering (userns-after-clone) the user
// namespace is NOT created here. The wrapper mounts /proc first —
// the kernel on this host refuses procfs mounts from inside a
// nested user namespace — and only then drops into a fresh user
// namespace with `unshare --user --map-root-user` (agent uid/gid
// mapped to root inside). The clone therefore requests the PID
// namespace but no user namespace, and sets no uid/gid mappings:
// the child starts as the agent's uid in the host user namespace
// and the wrapper switches it before any user code runs.
//
// With the fallback ordering (userns-at-clone, F-A21-3) the user
// namespace IS created here: CLONE_NEWUSER plus uid/gid mappings
// (agent uid/gid mapped to root inside), so the child starts as
// root inside its own user namespace and the wrapper skips its
// late switch (see wrapperScriptFor). Prepare uses the ordering the
// probe selected (currentOrdering); the probe itself passes its
// ordering explicitly via prepareWithOrdering. The PID namespace is
// requested atomically with the other namespaces in the single
// clone: if its creation fails the clone fails, the child never
// starts, and the command never runs unconfined — there is no path
// where the PID namespace is silently missing. See SECURITY.md
// ("PID namespace") for the fail-closed rules.
//
// With the bwrap backend (F-A24-1) no namespaces are created here
// at all: bwrap creates them (see prepareBwrap), and Prepare only
// builds the root tree and stages the seccomp launcher, exactly as
// for the other orderings. The command then runs directly under
// bwrap — no wrapper script, no clone flags.
//
// cmd.Env should already hold the caller's scrubbed environment when
// Prepare is called; Prepare overrides HOME, TMPDIR and PATH to the
// in-sandbox values. The caller's SysProcAttr (e.g. Setpgid) is
// preserved and extended with the namespace clone flags.
func (c Config) Prepare(cmd *exec.Cmd, command string) error {
	return c.prepareWithOrdering(cmd, command, currentOrdering())
}

// prepareWithOrdering is Prepare with an explicit namespace
// ordering (see Prepare for the full contract). The probe uses it
// to try each ordering in turn; production callers use Prepare,
// which supplies the probed ordering.
func (c Config) prepareWithOrdering(cmd *exec.Cmd, command string, ord sandboxOrdering) error {
	if !c.Enabled {
		return errors.New("sandbox: Prepare called on a disabled config")
	}
	cfg := c.Resolve("")
	if err := cfg.Validate(); err != nil {
		return err
	}
	root := cfg.Root
	if root == "" {
		return errors.New("sandbox: no root configured and no home directory to default from")
	}
	// Canonicalize + validate BEFORE creating anything. The root
	// may be a symlink into a system tree (e.g. /tmp/link -> /etc)
	// that passes the lexical Validate above; if MkdirAll ran
	// first it would create sandbox directories under the target
	// before validation could stop it. The root itself may not
	// exist yet on first run, so resolve the longest existing
	// ancestor and re-join the not-yet-existing remainder.
	resolved, err := resolveRootCanonical(root)
	if err != nil {
		return err
	}
	if err := (Config{Root: resolved}).Validate(); err != nil {
		return err
	}
	root = resolved
	newRoot := filepath.Join(root, ".orion-root")
	dirs := []string{
		filepath.Join(root, "work"),
		filepath.Join(newRoot, "usr"),
		filepath.Join(newRoot, "etc"),
		filepath.Join(newRoot, "dev"),
		filepath.Join(newRoot, "tmp"),
		filepath.Join(newRoot, "proc"),
		filepath.Join(newRoot, "work"),
		filepath.Join(newRoot, ".old-root"),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("sandbox: create %s: %w", d, err)
		}
	}
	// Re-resolve after creation and re-validate as a second check:
	// the root could have been swapped for a symlink between the
	// canonicalization above and the MkdirAll (a concurrent
	// replacement). The wrapper is handed the resolved root so
	// $ROOT/work and $ROOT/.orion-root name the same directories
	// it just created.
	if resolved, err := filepath.EvalSymlinks(root); err != nil {
		return fmt.Errorf("sandbox: resolve root %s: %w", root, err)
	} else if resolved != root {
		if err := (Config{Root: resolved}).Validate(); err != nil {
			return err
		}
		root = resolved
		newRoot = filepath.Join(root, ".orion-root")
	}
	// Minimal /etc, copied once when missing (see etcAllowlist).
	for _, name := range etcAllowlist {
		dst := filepath.Join(newRoot, "etc", name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if err := copyEtcFile(dst, filepath.Join("/etc", name)); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // file absent on this host; not fatal
			}
			return fmt.Errorf("sandbox: copy /etc/%s: %w", name, err)
		}
	}
	// Symlinks for the merged-/usr layout, so /bin, /sbin, /lib and
	// /lib64 resolve inside the chroot. Created here (not in the
	// wrapper) so concurrent runs cannot race on them.
	for _, link := range []struct{ name, target string }{
		{"bin", "usr/bin"},
		{"sbin", "usr/sbin"},
		{"lib", "usr/lib"},
		{"lib64", "usr/lib64"},
	} {
		if err := ensureSymlink(filepath.Join(newRoot, link.name), link.target); err != nil {
			return fmt.Errorf("sandbox: symlink %s: %w", link.name, err)
		}
	}
	for _, lib := range []string{"lib32", "libx32"} {
		if _, err := os.Stat(filepath.Join("/usr", lib)); err != nil {
			continue
		}
		if err := ensureSymlink(filepath.Join(newRoot, lib), "usr/"+lib); err != nil {
			return fmt.Errorf("sandbox: symlink %s: %w", lib, err)
		}
	}

	// Seccomp filter: stage the helper binary into the chroot when
	// one is usable. The wrapper execs through it when present.
	// When the filter is enabled but no usable launcher exists,
	// setupSeccomp returns an error (fail-closed, Audit 3 F-A3-1)
	// unless the operator opted into unfiltered runs with
	// AllowWithoutSeccomp, in which case it logs the degraded run
	// and returns nil; a disabled filter (DisableSeccomp) is a
	// deliberate choice and never an error. Prepare propagates
	// the error, so the command is refused rather than run
	// without the filter the operator opted into.
	if err := cfg.setupSeccomp(newRoot); err != nil {
		return err
	}

	if ord == orderingBwrap {
		// bwrap creates the namespaces and the filesystem view
		// itself (see prepareBwrap); there are no clone flags to
		// set and no wrapper script to run. The root tree above
		// (dirs, /etc copies, symlinks, staged launcher) is the
		// same setup the other orderings use.
		return cfg.prepareBwrap(cmd, command, root, newRoot)
	}

	cloneFlags := uintptr(syscall.CLONE_NEWNS | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWPID)
	if !cfg.AllowNetwork {
		cloneFlags |= uintptr(syscall.CLONE_NEWNET)
	}
	attr := cmd.SysProcAttr
	if attr == nil {
		attr = &syscall.SysProcAttr{}
	}
	attr.Cloneflags |= cloneFlags
	if ord == orderingAtClone {
		// The user namespace is created by the clone itself: the
		// child starts as root inside its own user namespace, so
		// it holds CAP_SYS_ADMIN over the namespaces this same
		// clone creates — the only way an unprivileged user on a
		// plain host can create them at all. The mappings are set
		// only when the caller set none: a caller-provided mapping
		// is never silently replaced. (Go writes "deny" to
		// /proc/self/setgroups before the gid_map write, so the
		// unprivileged gid mapping is accepted by the kernel.)
		attr.Cloneflags |= syscall.CLONE_NEWUSER
		if len(attr.UidMappings) == 0 {
			attr.UidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}}
		}
		if len(attr.GidMappings) == 0 {
			attr.GidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}
		}
	} else {
		// No UidMappings/GidMappings: the user namespace is created
		// by the wrapper (after the /proc mount), not by the clone
		// — see the wrapperScript comment and SECURITY.md
		// ("PID namespace").
	}
	cmd.SysProcAttr = attr

	// The user command travels as argv, never inside the script
	// string, so no quoting in it can alter the setup.
	cmd.Path = "/bin/sh"
	cmd.Args = []string{"/bin/sh", "-c", wrapperScriptFor(ord), "orion-sandbox", root, command}
	// No Dir: the host cwd is meaningless after chroot; the wrapper
	// cds to /work inside.
	cmd.Dir = ""
	cmd.Env = setEnv(cmd.Env, "HOME", "/work")
	cmd.Env = setEnv(cmd.Env, "TMPDIR", "/tmp")
	cmd.Env = setEnv(cmd.Env, "PATH", "/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin")
	return nil
}

// bwrapTmpSizeBytes is the size bound for the bwrap /tmp tmpfs,
// matching the unshare backend's 256M.
const bwrapTmpSizeBytes = 256 * 1024 * 1024

// bwrapBaseArgs returns the bwrap arguments that create the
// namespaces and the filesystem view, up to (but excluding) the
// command to run. pidNS selects --unshare-pid; the refusal test's
// bwrap construction passes false, so the /proc mount is refused
// and the wrapper exits 126.
//
// The view is explicit binds only — bwrap's root starts empty, so
// the host root is never visible: system trees read-only, the
// copied /etc (never the host /etc, which contains runtime
// submounts), a fresh /proc for the PID namespace, a tmpfs on /tmp,
// and the work dir read-write. Device nodes are the allowlist
// only, bound individually with --dev-bind (mirrors the wrapper's
// devAllowlist); --ro-bind/--bind leave device nodes unopenable
// (bwrap remounts those binds nodev, so open fails with
// EACCES) — --dev-bind is the device-node bind that allows
// access. /dev/tty is deliberately absent. Only paths that exist
// on the host are bound: a missing source makes bwrap fail the
// whole invocation, so the required trees are checked by
// prepareBwrap and the optional ones are skipped here when absent.
func bwrapBaseArgs(cfg Config, root, newRoot string, pidNS bool) ([]string, error) {
	args := []string{"--unshare-user", "--uid", "0", "--gid", "0"}
	if pidNS {
		args = append(args, "--unshare-pid")
	}
	args = append(args, "--unshare-ipc", "--unshare-uts")
	if !cfg.AllowNetwork {
		args = append(args, "--unshare-net")
	}
	for _, sys := range []string{"/usr", "/lib", "/lib64", "/bin"} {
		if _, err := os.Stat(sys); err != nil {
			return nil, fmt.Errorf("sandbox: bwrap backend: required system tree %s missing: %w", sys, err)
		}
		args = append(args, "--ro-bind", sys, sys)
	}
	for _, sys := range []string{"/sbin"} {
		if _, err := os.Stat(sys); err == nil {
			args = append(args, "--ro-bind", sys, sys)
		}
	}
	for _, lib := range []string{"lib32", "libx32"} {
		if _, err := os.Stat(filepath.Join("/usr", lib)); err == nil {
			args = append(args, "--ro-bind", "/usr/"+lib, "/usr/"+lib)
		}
	}
	for _, d := range devAllowlist {
		args = append(args, "--dev-bind", "/dev/"+d, "/dev/"+d)
	}
	// The copied /etc (allowlist), never the host /etc.
	args = append(args, "--ro-bind", filepath.Join(newRoot, "etc"), "/etc")
	args = append(args, "--proc", "/proc")
	// /tmp is a tmpfs bounded to 256M, like the unshare backend's
	// size=256M mount: --size sets the size of the next --tmpfs
	// argument (bytes). The tmpfs still vanishes with the namespace.
	args = append(args, "--size", fmt.Sprintf("%d", bwrapTmpSizeBytes), "--tmpfs", "/tmp")
	args = append(args, "--bind", filepath.Join(root, "work"), "/work")
	return args, nil
}

// bwrapSystemPaths1255 are the standard system locations
// probed when the daemon PATH cannot resolve bwrap
// (pspath1255). Var = test seam; the daemon never reassigns.
var bwrapSystemPaths1255 = []string{"/usr/bin/bwrap", "/bin/bwrap"}

// findBwrap resolves the bwrap binary: PATH first, then the
// standard system locations. The fallback matters because callers
// may run with a restricted PATH (the seccomp tests set PATH to an
// empty temp dir to hide the launcher — that must hide the
// launcher, not bwrap). Fallback candidates must be executable
// regular files (pspath1255, ctlpath1253 shape): a non-executable
// or directory at a system location is not an available bwrap,
// and BwrapAvailable must not claim it is.
func findBwrap() (string, error) {
	if p, err := exec.LookPath("bwrap"); err == nil && filepath.IsAbs(p) {
		return p, nil
	}
	for _, p := range bwrapSystemPaths1255 {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("sandbox: bwrap backend: bwrap not found (PATH or /usr/bin/bwrap)")
}

// prepareBwrap rewrites cmd to run under bwrap: bwrap creates the
// user, PID, IPC, UTS (and, unless AllowNetwork, network)
// namespaces and the filesystem view itself (see bwrapBaseArgs),
// then runs the command directly — through /orion-seccomp when
// Prepare staged a launcher, else plain /bin/sh. No wrapper script
// runs inside: the sandboxed process has no capabilities at all
// under bwrap on AppArmor hosts, so no in-namespace mount, pivot,
// or unshare would work there. The root tree (dirs, /etc copies,
// staged launcher) was already built by prepareWithOrdering; this
// only builds the bwrap invocation. cmd.SysProcAttr is left
// untouched: bwrap does the namespacing, so there are no clone
// flags to set, and a caller-provided attr is never disturbed.
func (c Config) prepareBwrap(cmd *exec.Cmd, command string, root, newRoot string) error {
	bwrapPath, err := findBwrap()
	if err != nil {
		return err
	}
	args, err := bwrapBaseArgs(c, root, newRoot, true)
	if err != nil {
		return err
	}
	// Seccomp launcher, when Prepare staged one into the root.
	// (The staged file is only created by setupSeccomp in this
	// same Prepare call; a stale one from an older run behaves
	// exactly as the wrapper's [ -x /orion-seccomp ] check.)
	staged := filepath.Join(newRoot, launcherName)
	hasLauncher := fileExists(staged)
	if hasLauncher {
		args = append(args, "--ro-bind", staged, "/"+launcherName)
	}
	args = append(args, "--chdir", "/work")
	if hasLauncher {
		args = append(args, "/"+launcherName, "/bin/sh", "-c", command)
	} else {
		args = append(args, "/bin/sh", "-c", command)
	}
	cmd.Path = bwrapPath
	cmd.Args = append([]string{bwrapPath}, args...)
	// No Dir: the host cwd is meaningless inside bwrap; --chdir
	// puts the command in /work.
	cmd.Dir = ""
	cmd.Env = setEnv(cmd.Env, "HOME", "/work")
	cmd.Env = setEnv(cmd.Env, "TMPDIR", "/tmp")
	cmd.Env = setEnv(cmd.Env, "PATH", "/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin")
	return nil
}

// ensureSymlink creates a symlink at path pointing at target, leaving
// a correct one alone and replacing a stale one. Concurrent Prepares
// sharing one root can race here (both see the link missing, one
// Symlink gets EEXIST), so an EEXIST retries the check instead of
// failing.
func ensureSymlink(path, target string) error {
	for attempt := 0; attempt < 3; attempt++ {
		if fi, err := os.Lstat(path); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				if got, err := os.Readlink(path); err == nil && got == target {
					return nil
				}
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Symlink(target, path); err == nil {
			return nil
		} else if !os.IsExist(err) {
			return err
		}
		// Lost a race with another Prepare creating the same link:
		// loop and re-check what is there now.
	}
	return fmt.Errorf("symlink %s: could not settle after retries", path)
}

// setEnv returns env with key set to value, replacing any existing
// entry (there must be exactly one: a duplicated HOME would leave
// the value to exec's whim).
func setEnv(env []string, key, value string) []string {
	kv := key + "=" + value
	for i, e := range env {
		if k, _, ok := strings.Cut(e, "="); ok && k == key {
			env[i] = kv
			return env
		}
	}
	return append(env, kv)
}
