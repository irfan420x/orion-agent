//go:build !windows

package main

// M-G3 self-healing daemon wiring: proxy-env discovery, supervisor
// detection, crash-loop backoff, the in-daemon health supervisor,
// and /restart re-exec with flock handover. The decisions live in
// internal/selfheal (unit tested); this file is the process glue.
//
// Exactly-one-poller across re-exec: Go opens files with FD_CLOEXEC,
// so a plain syscall.Exec would close the instance-lock fd during
// execve and the new image would re-acquire it — leaving a window
// where another oriond could take the flock and double-poll (409).
// Instead, just before exec we clear CLOEXEC on the lock fd and pass
// its number in ORION_REEXEC_LOCK_FD. The flock is held by the open
// file description, which survives execve, so the lock is held
// continuously: same PID, same fd, no window. The new image
// validates the inherited fd (inode must match <dataDir>/oriond.lock)
// and re-sets CLOEXEC so shell children never inherit the lock.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/selfheal"
)

const (
	// reexecLockFDEnv carries the inherited instance-lock fd number
	// across a self re-exec.
	reexecLockFDEnv = "ORION_REEXEC_LOCK_FD"
	// proxyDiscoveredEnv lists proxy variables this process filled
	// from proxy.env, so a re-exec can drop them and let the new
	// image re-read the file (a rotated egress credential is picked
	// up instead of the stale inherited value).
	proxyDiscoveredEnv = "ORION_PROXY_DISCOVERED"
	// crashStateFileName is the crash-loop state in the data dir.
	crashStateFileName = "selfheal-state.json"
)

// discoverProxyEnv fills missing proxy variables from
// $ORION_PROXY_ENV or ~/.orion/proxy.env. Runs before app.Build so
// no HTTP transport has cached the environment yet. Logs key names
// only — values may carry credentials and are never printed.
func discoverProxyEnv() {
	path := os.Getenv("ORION_PROXY_ENV")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return
		}
		path = filepath.Join(home, ".orion", "proxy.env")
	}
	applied, err := selfheal.DiscoverProxyEnv(path, os.Getenv, func(k, v string) {
		_ = os.Setenv(k, v)
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: warning: proxy env discovery failed (%v); continuing with inherited environment\n", err)
		return
	}
	if len(applied) > 0 {
		_ = os.Setenv(proxyDiscoveredEnv, strings.Join(applied, ","))
		fmt.Fprintf(os.Stderr, "oriond: proxy env: applied %s from %s (values not logged)\n", strings.Join(applied, ", "), path)
	}
}

// secureInheritedLockFD restores FD_CLOEXEC on the env-named
// inherited lock fd. It MUST run at the very top of run(), before
// app.Build: Build starts MCP server children via exec.Command,
// and the fd arrives non-CLOEXEC (that is how it survived our own
// execve) — a child spawned in that window would inherit the
// flock and hold it after the daemon dies, refusing every
// restart forever. Setting CLOEXEC on a spoofed fd number is
// harmless (Go files are CLOEXEC already); validation happens
// later in adoptInheritedLock, once the data dir is known. The
// env marker is left in place for adoptInheritedLock.
func secureInheritedLockFD() {
	raw := os.Getenv(reexecLockFDEnv)
	if raw == "" {
		return
	}
	fd, err := strconv.Atoi(raw)
	if err != nil || fd <= 2 {
		return
	}
	setCloexec(fd, true)
}

// adoptInheritedLock takes over the instance lock inherited across a
// self re-exec, if ORION_REEXEC_LOCK_FD names a valid fd for
// <dataDir>/oriond.lock. Returns (nil, false) when there is nothing
// valid to adopt — the caller then acquires the lock normally. The
// env marker is always cleared so children never see it.
//
// A fd that fails validation is NEVER closed: the env value could
// be spoofed/stale and name an unrelated open file (a store fd),
// and closing it would let the fd number be reused under its real
// owner, corrupting writes. Validation uses raw fstat (no
// os.NewFile wrapper, whose finalizer could close the fd later)
// and compares device AND inode — inode alone collides across
// filesystems, which would adopt a foreign file and leave the
// real lock untaken.
func adoptInheritedLock(dataDir string) (*os.File, bool) {
	raw := os.Getenv(reexecLockFDEnv)
	_ = os.Unsetenv(reexecLockFDEnv)
	if raw == "" {
		return nil, false
	}
	fd, err := strconv.Atoi(raw)
	if err != nil || fd <= 2 {
		fmt.Fprintf(os.Stderr, "oriond: warning: ignoring invalid %s=%q\n", reexecLockFDEnv, raw)
		return nil, false
	}
	lockPath := filepath.Join(dataDir, "oriond.lock")
	var fdStat syscall.Stat_t
	if err := syscall.Fstat(fd, &fdStat); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: warning: inherited lock fd %d is not open (%v); acquiring normally\n", fd, err)
		return nil, false
	}
	pathInfo, err := os.Stat(lockPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: warning: cannot stat instance lock %q (%v); acquiring normally\n", lockPath, err)
		return nil, false
	}
	pathStat, ok := pathInfo.Sys().(*syscall.Stat_t)
	if !ok || fdStat.Dev != pathStat.Dev || fdStat.Ino != pathStat.Ino {
		fmt.Fprintln(os.Stderr, "oriond: warning: inherited lock fd does not match the instance lock file (device/inode); leaving it open and acquiring normally")
		return nil, false
	}
	// Validated: this fd IS the lock file. Re-assert the flock on
	// the inherited description (already held by it across exec,
	// so this cannot block) and restore CLOEXEC (secureInherited-
	// LockFD already did; belt and braces) so children never
	// inherit the lock.
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: warning: inherited lock fd flock failed (%v); acquiring normally\n", err)
		return nil, false
	}
	setCloexec(fd, true)
	f := os.NewFile(uintptr(fd), lockPath)
	if f == nil {
		return nil, false
	}
	fmt.Fprintf(os.Stderr, "oriond: instance lock inherited across re-exec (fd %d, pid %d); exactly one poller held throughout\n", fd, os.Getpid())
	return f, true
}

// preflightExecutable verifies the binary can be re-exec'd BEFORE
// any teardown (cancelling polling, closing the app): if the
// binary was deleted/replaced-without-exec-permission since
// start, exec would fail after teardown and strand an
// unsupervised daemon. On preflight failure the caller keeps
// running and notifies the owner instead.
func preflightExecutable(exe string) error {
	if exe == "" {
		return errors.New("executable path unknown")
	}
	if strings.HasSuffix(exe, " (deleted)") {
		return fmt.Errorf("executable %q was deleted since start", exe)
	}
	info, err := os.Stat(exe)
	if err != nil {
		return fmt.Errorf("stat executable %q: %w", exe, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("executable %q is not a regular file", exe)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("executable %q has no execute permission", exe)
	}
	return nil
}

// discoveredDropKeys filters an ORION_PROXY_DISCOVERED value to
// allowlisted proxy keys only: the variable is environment input,
// and a spoofed value naming PATH/HOME/credentials must not strip
// them from the re-exec environment.
func discoveredDropKeys(raw string) []string {
	var out []string
	for _, k := range strings.Split(raw, ",") {
		k = strings.TrimSpace(k)
		if k != "" && selfheal.IsProxyKey(k) {
			out = append(out, k)
		}
	}
	return out
}

// gatherSupervisorEvidence collects /proc evidence for
// DetectSupervisorEvidence: parent comm, whether an ancestor is
// another copy of this binary (INVOCATION_ID inherited through
// the daemon into a descendant shell), and the cgroup path.
// Best-effort: unreadable /proc yields empty evidence, which the
// decision treats as uncorroborated (unsupervised, the safe
// direction).
func gatherSupervisorEvidence() selfheal.SupervisorEvidence {
	var ev selfheal.SupervisorEvidence
	if raw, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		ev.Cgroup = string(raw)
	}
	selfExe, _ := os.Executable()
	selfBase := filepath.Base(selfExe)
	pid := os.Getppid()
	for depth := 0; pid > 1 && depth < 16; depth++ {
		if depth == 0 {
			if raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
				ev.ParentComm = strings.TrimSpace(string(raw))
			}
		}
		if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
			exe = strings.TrimSuffix(exe, " (deleted)")
			if selfBase != "" && filepath.Base(exe) == selfBase && exe != selfExe {
				ev.AncestorIsSelf = true
			} else if selfExe != "" && exe == selfExe {
				ev.AncestorIsSelf = true
			}
		}
		raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			break
		}
		// comm is parenthesised and may contain spaces/parens;
		// fields after the last ')' are state, ppid, ...
		rest := string(raw)
		if i := strings.LastIndex(rest, ")"); i >= 0 {
			rest = rest[i+1:]
		}
		fields := strings.Fields(rest)
		if len(fields) < 2 {
			break
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil || ppid == pid {
			break
		}
		pid = ppid
	}
	return ev
}

// setCloexec toggles FD_CLOEXEC on fd via fcntl.
func setCloexec(fd int, on bool) {
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), uintptr(syscall.F_GETFD), 0)
	if errno != 0 {
		return
	}
	if on {
		flags |= syscall.FD_CLOEXEC
	} else {
		flags &^= syscall.FD_CLOEXEC
	}
	_, _, _ = syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), uintptr(syscall.F_SETFD), flags)
}

// reexecSelf replaces the process image with the same binary and
// arguments, handing the instance lock across (see file header).
// It only returns on failure. Discovered proxy variables are dropped
// from the environment first so the new image re-reads proxy.env —
// a rotated egress credential is picked up on a stall-restart
// instead of the stale value that may have caused the stall.
func reexecSelf(lockFile *os.File) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	env := os.Environ()
	drop := map[string]bool{proxyDiscoveredEnv: true, reexecLockFDEnv: true}
	for _, k := range discoveredDropKeys(os.Getenv(proxyDiscoveredEnv)) {
		drop[k] = true
	}
	filtered := env[:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			filtered = append(filtered, kv)
		}
	}
	fd := int(lockFile.Fd())
	filtered = append(filtered, fmt.Sprintf("%s=%d", reexecLockFDEnv, fd))
	// Clear CLOEXEC last: from here to execve the lock fd is the one
	// fd that survives; every other Go fd keeps CLOEXEC.
	setCloexec(fd, false)
	fmt.Fprintf(os.Stderr, "oriond: re-execing %s (pid %d, lock fd %d inherited; flock held continuously)\n", exe, os.Getpid(), fd)
	return syscall.Exec(exe, os.Args, filtered)
}

// markCleanShutdown records a deliberate SIGTERM/SIGINT stop as
// a clean restart (r243): deploy/operator stops must not build
// a crash-loop streak. Before this, only operator /restart
// marked CleanRestart, so deploy restarts every 4-5m — each
// boot inside the 5m rapid-start window, none alive long
// enough for MarkHealthy's 5m sustained polling — reached the
// notify streak and warned the owner though nothing crashed.
// Stall re-exec, boot-failure and panic paths never call this,
// so real crash loops keep counting. Failure only warns: a
// state-file error must not block shutdown.
func markCleanShutdown(dataDir string) {
	if err := selfheal.MarkCleanRestart(filepath.Join(dataDir, crashStateFileName), time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: warning: mark clean shutdown: %v\n", err)
	}
}

// startupSelfCheck runs the M-G3 startup checks after the instance
// lock is held: supervisor detection, offset integrity, and the
// crash-loop record (with backoff sleep). It returns the crash-loop
// decision so the caller can notify the owner once the gateway is
// up. Backoff sleep is interruptible by ctx (SIGTERM during backoff
// still stops promptly); a cancelled sleep reports ctx.Err via the
// returned bool.
func startupSelfCheck(ctx context.Context, dataDir string) (selfheal.StartDecision, bool, string) {
	supervised, supReason := selfheal.DetectSupervisorEvidence(os.Getenv, gatherSupervisorEvidence())
	if !supervised && os.Getenv("INVOCATION_ID") != "" && os.Getenv("ORION_SUPERVISED") == "" {
		// Prominent: an operator who expected systemd to restart
		// this instance must see why /restart will re-exec, and
		// how to override either way.
		fmt.Fprintf(os.Stderr, "oriond: WARNING: INVOCATION_ID is set but supervisor detection is UNSUPERVISED (%s). /restart and stall-restart will re-exec in place. If a supervisor/wrapper really restarts this instance set ORION_SUPERVISED=1; to confirm unsupervised set ORION_SUPERVISED=0.\n", supReason)
	}
	offsetErr := selfheal.CheckOffsetState(filepath.Join(dataDir, messaging.OffsetStateFileName))
	offsetState := "ok"
	if offsetErr != nil {
		// The gateway loader falls back to offset 0 (replay-safe)
		// and logs the detail; the self-check just reports it.
		offsetState = "corrupt (" + offsetErr.Error() + "; gateway will start at offset 0, decided updates may replay once)"
	}
	fmt.Fprintf(os.Stderr, "oriond: self-check: supervisor=%v (%s); telegram offset %s\n", supervised, supReason, offsetState)

	decision, err := selfheal.RecordStart(filepath.Join(dataDir, crashStateFileName), time.Now())
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: warning: crash-loop state unavailable (%v); continuing without backoff\n", err)
		return decision, supervised, supReason
	}
	if decision.Streak > 1 {
		fmt.Fprintf(os.Stderr, "oriond: crash-loop: rapid start streak %d, backing off %s before polling\n", decision.Streak, decision.Delay)
	}
	if decision.Delay > 0 {
		timer := time.NewTimer(decision.Delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			fmt.Fprintln(os.Stderr, "oriond: shutdown during crash-loop backoff")
		}
	}
	return decision, supervised, supReason
}

// healthSupervisor is the in-daemon poll-stall supervisor: a ticker
// that escalates rebuild -> owner notify -> restart per
// selfheal.DecideStall. The gateway's own watchdog rebuilds first in
// the common case; this loop is the backstop for a wedged poll loop
// and the escalation path when rebuilds do not recover polling.
// After sustained healthy polling it also clears the crash-loop
// streak. Runs until ctx is cancelled.
func healthSupervisor(ctx context.Context, gw *messaging.TelegramGateway, dataDir string, ownerID int64, daemonStart time.Time, restart func()) {
	tick := 30 * time.Second
	if raw := os.Getenv("ORION_HEALTH_TICK_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms >= 100 {
			tick = time.Duration(ms) * time.Millisecond
		}
	}
	thresholds := selfheal.DefaultStallThresholds()
	// Test/proof tuning only: scale the ladder down when explicitly
	// asked (ORION_STALL_RESTART_MS). Production leaves it unset.
	if raw := os.Getenv("ORION_STALL_RESTART_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
			thresholds.RestartAfter = time.Duration(ms) * time.Millisecond
			thresholds.NotifyAfter = thresholds.RestartAfter / 2
			thresholds.RebuildAfter = thresholds.RestartAfter / 4
			thresholds.RebuildCooldown = thresholds.RestartAfter / 4
		}
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	restartFired := false
	// At most one supervisor rebuild in flight: a rebuild waits on
	// the gateway's fetchMu behind a hung getUpdates (up to the
	// 45s poll deadline), and LastRebuildAt only moves when it
	// lands — without this guard every tick would queue another
	// rebuild goroutine and they would all fire at once when the
	// fetch finally returns (proven live in the M-G3 stall proof).
	var rebuildMu sync.Mutex
	rebuildInFlight := false
	healthySince := time.Time{}
	streakCleared := false
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			h := gw.PollHealth()
			if h.Healthy {
				if healthySince.IsZero() {
					healthySince = now
				}
				if !streakCleared && now.Sub(healthySince) >= 5*time.Minute {
					if err := selfheal.MarkHealthy(filepath.Join(dataDir, crashStateFileName), now); err != nil {
						fmt.Fprintf(os.Stderr, "oriond: warning: clear crash-loop streak: %v\n", err)
					} else {
						fmt.Fprintln(os.Stderr, "oriond: health supervisor: sustained healthy polling; crash-loop streak cleared")
					}
					streakCleared = true
				}
				continue
			}
			healthySince = time.Time{}
			action := selfheal.DecideStall(selfheal.PollSnapshot{
				Healthy:         h.Healthy,
				LastCompletedAt: h.LastCompletedAt,
				LastRebuildAt:   h.LastRebuildAt,
			}, daemonStart, now, thresholds)
			if action.Rebuild {
				rebuildMu.Lock()
				if !rebuildInFlight {
					rebuildInFlight = true
					fmt.Fprintf(os.Stderr, "oriond: health supervisor: poll stalled %s; rebuilding poll transport\n", action.StallAge.Round(time.Second))
					go func() {
						gw.RebuildPollTransport("health supervisor: poll stall")
						rebuildMu.Lock()
						rebuildInFlight = false
						rebuildMu.Unlock()
					}()
				}
				rebuildMu.Unlock()
			}
			if action.Notify && ownerID != 0 {
				// Persisted hourly cap: a stall-restart loop
				// must not notify once per boot.
				if claim, err := selfheal.ClaimStallNotify(filepath.Join(dataDir, crashStateFileName), now); err != nil {
					// A state-file failure must not silence the
					// first stall notification.
					fmt.Fprintf(os.Stderr, "oriond: warning: stall notify claim: %v (notifying anyway)\n", err)
					notifyOwner(ctx, gw, ownerID, fmt.Sprintf("⚠️ Orion poll stalled: no completed Telegram poll for %s (rebuilds: %d). Self-healing is rebuilding the transport; if it does not recover I will restart myself.", action.StallAge.Round(time.Second), h.Rebuilds))
				} else if claim {
					notifyOwner(ctx, gw, ownerID, fmt.Sprintf("⚠️ Orion poll stalled: no completed Telegram poll for %s (rebuilds: %d). Self-healing is rebuilding the transport; if it does not recover I will restart myself.", action.StallAge.Round(time.Second), h.Rebuilds))
				}
			}
			if action.Restart && !restartFired {
				restartFired = true
				fmt.Fprintf(os.Stderr, "oriond: health supervisor: poll stalled %s despite rebuilds; restarting daemon (last resort)\n", action.StallAge.Round(time.Second))
				if ownerID != 0 {
					if claim, err := selfheal.ClaimStallNotify(filepath.Join(dataDir, crashStateFileName), now); err != nil || claim {
						notifyOwner(ctx, gw, ownerID, fmt.Sprintf("⚠️ Orion poll stalled for %s despite transport rebuilds — restarting myself now.", action.StallAge.Round(time.Second)))
					}
				}
				restart()
			}
		}
	}
}

// notifyOwner sends a best-effort owner notification with a bounded
// context; failures are logged, never fatal.
func notifyOwner(ctx context.Context, gw *messaging.TelegramGateway, ownerID int64, text string) {
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := gw.SendMessage(sendCtx, ownerID, text); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: owner notification failed: %v\n", err)
	}
}

// getMeWithRetry retries the startup getMe with backoff for up to
// two minutes (ORION_GETME_RETRY_MS overrides the budget). At boot
// after a VM replacement the egress proxy / network may not be
// ready yet; a single-attempt getMe made that a fatal exit needing
// a supervisor restart cycle. A genuinely bad token still fails —
// just after the budget, with every attempt logged.
// getMeBudget is the startup getMe retry budget (2m default,
// ORION_GETME_RETRY_MS override for proofs/tuning).
func getMeBudget() time.Duration {
	budget := 120 * time.Second
	if raw := os.Getenv("ORION_GETME_RETRY_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms >= 0 {
			budget = time.Duration(ms) * time.Millisecond
		}
	}
	return budget
}

func getMeWithRetry(ctx context.Context, gw *messaging.TelegramGateway) (string, error) {
	budget := getMeBudget()
	deadline := time.Now().Add(budget)
	delay := 2 * time.Second
	for attempt := 1; ; attempt++ {
		username, err := gw.GetMe(ctx)
		if err == nil {
			if attempt > 1 {
				fmt.Fprintf(os.Stderr, "oriond: telegram getMe succeeded on attempt %d\n", attempt)
			}
			return username, nil
		}
		if ctx.Err() != nil || !time.Now().Add(delay).Before(deadline) {
			return "", err
		}
		fmt.Fprintf(os.Stderr, "oriond: telegram getMe attempt %d failed (%v); retrying in %s\n", attempt, err, delay)
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return "", err
		}
		if delay < 30*time.Second {
			delay *= 2
			if delay > 30*time.Second {
				delay = 30 * time.Second
			}
		}
	}
}
