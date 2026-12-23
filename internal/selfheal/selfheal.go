// Package selfheal holds Orion's in-daemon self-healing decisions
// (M-G3): supervisor detection, the /restart re-exec decision, proxy
// environment discovery, crash-loop backoff state, poll-stall
// escalation, and the telegram-offset startup integrity check.
//
// Everything here is a pure decision or a small state file, so the
// daemon wiring in cmd/oriond stays thin and every rule is unit
// tested without a process. The package never logs and never returns
// secret values: proxy discovery reports only the NAMES of the
// variables it applied.
package selfheal

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SupervisorEvidence is process evidence corroborating (or
// refuting) an INVOCATION_ID claim, gathered by the caller from
// /proc. INVOCATION_ID alone proves only that some ancestor was
// started by systemd: it leaks into descendant shells (a shell
// spawned by the daemon, then oriond run by hand from it) and
// systemd-run transient units, neither of which restarts the
// daemon on exit — trusting it there strands /restart at exit 42.
type SupervisorEvidence struct {
	// ParentComm is the parent process name ("systemd", "init",
	// "bash", ...), "" when unknown.
	ParentComm string
	// AncestorIsSelf is true when an ancestor process is another
	// copy of this binary: INVOCATION_ID was inherited through
	// the daemon itself, so this start is a descendant, not the
	// supervised instance.
	AncestorIsSelf bool
	// Cgroup is the raw /proc/self/cgroup content.
	Cgroup string
}

// DetectSupervisorEvidence reports whether something outside this
// process will restart the daemon after it exits, and why.
//
// Precedence: an explicit ORION_SUPERVISED marker wins in both
// directions (a wrapper loop sets =1; an operator who knows the
// unit does NOT restart this instance sets =0). Otherwise
// INVOCATION_ID must be corroborated: a .service cgroup (the
// deployed unit, including through a wrapper loop) or a
// systemd/init parent. A systemd-run transient (run-*.service /
// run-*.scope) has no Restart= policy and does not count, nor
// does a descendant of the daemon. Anything uncorroborated is
// treated as unsupervised: that failure direction is safe —
// re-exec under a real supervisor is harmless (same PID), while
// exit 42 with nobody listening strands the daemon (2026-12-12).
// Operators with a restarting wrapper the evidence cannot see
// set ORION_SUPERVISED=1.
func DetectSupervisorEvidence(getenv func(string) string, ev SupervisorEvidence) (bool, string) {
	switch strings.ToLower(strings.TrimSpace(getenv("ORION_SUPERVISED"))) {
	case "1", "true", "yes":
		return true, "ORION_SUPERVISED marker set"
	case "0", "false", "no":
		return false, "ORION_SUPERVISED=0 (explicitly unsupervised)"
	}
	if strings.TrimSpace(getenv("INVOCATION_ID")) == "" {
		return false, "no supervisor marker (bare start)"
	}
	if ev.AncestorIsSelf {
		return false, "INVOCATION_ID inherited through a parent oriond (descendant shell); not supervised — set ORION_SUPERVISED=1 if a wrapper really restarts this instance"
	}
	transient, service := false, false
	for _, seg := range strings.FieldsFunc(ev.Cgroup, func(r rune) bool { return r == '/' || r == '\n' || r == ':' }) {
		if strings.HasPrefix(seg, "run-") && (strings.HasSuffix(seg, ".service") || strings.HasSuffix(seg, ".scope")) {
			transient = true
		}
		if strings.HasSuffix(seg, ".service") && !strings.HasPrefix(seg, "run-") {
			service = true
		}
	}
	if transient {
		return false, "INVOCATION_ID from a systemd-run transient unit (no Restart= policy); not supervised — set ORION_SUPERVISED=1 if something restarts this instance"
	}
	if service {
		return true, "systemd INVOCATION_ID corroborated by service cgroup"
	}
	if ev.ParentComm == "systemd" || ev.ParentComm == "init" {
		return true, "systemd INVOCATION_ID corroborated by " + ev.ParentComm + " parent"
	}
	return false, "INVOCATION_ID present but uncorroborated (no service cgroup, parent is not systemd/init); treating as unsupervised so /restart re-execs instead of stranding — set ORION_SUPERVISED=1 if a supervisor restarts this instance, ORION_SUPERVISED=0 to silence"
}

// DetectSupervisor is DetectSupervisorEvidence without process
// evidence: an INVOCATION_ID claim alone is uncorroborated and
// therefore unsupervised. Callers that can gather evidence (the
// daemon) must use DetectSupervisorEvidence.
func DetectSupervisor(getenv func(string) string) (bool, string) {
	return DetectSupervisorEvidence(getenv, SupervisorEvidence{})
}

// RestartAction is what /restart (or the health supervisor's last
// resort) does with the process.
type RestartAction int

const (
	// ActionExit42 exits with the restart-requested code and lets
	// the supervisor bring the daemon back.
	ActionExit42 RestartAction = iota
	// ActionReexec replaces the process image in place
	// (syscall.Exec, same PID, instance flock inherited across the
	// exec so there is never a second poller).
	ActionReexec
)

func (a RestartAction) String() string {
	if a == ActionReexec {
		return "re-exec"
	}
	return "exit-42"
}

// DecideRestart picks the restart mechanism. Re-exec only when
// nobody else will restart us, the operator has not opted out
// (ORION_NO_SELF_REEXEC=1), and the executable is known — and never
// from a test binary, where exec would replace the test runner
// (in-process daemon tests exercise run() directly).
func DecideRestart(supervised bool, getenv func(string) string, exe string) (RestartAction, string) {
	if supervised {
		return ActionExit42, "supervisor will restart the daemon"
	}
	switch strings.ToLower(strings.TrimSpace(getenv("ORION_NO_SELF_REEXEC"))) {
	case "1", "true", "yes":
		return ActionExit42, "ORION_NO_SELF_REEXEC opt-out set"
	}
	if exe == "" {
		return ActionExit42, "executable path unknown; cannot re-exec"
	}
	if strings.HasSuffix(exe, ".test") {
		return ActionExit42, "test binary; re-exec refused"
	}
	return ActionReexec, "no supervisor detected; re-exec in place"
}

// BootFailureAction is what a failed startup getMe does. The
// stall-restart path re-execs into a fresh boot; if getMe then
// fails for longer than its retry budget (long network/proxy
// outage) and the process simply exits, an unsupervised daemon
// is stranded exactly as if /restart had exited 42. So a boot
// failure must keep the daemon alive unless a supervisor owns
// restarting it.
type BootFailureAction int

const (
	// BootExit exits and lets the supervisor restart the daemon
	// (also the test-binary action, so in-process tests end).
	BootExit BootFailureAction = iota
	// BootReexec re-execs in place: fresh proxy discovery and
	// transport setup, crash-loop backoff applied by the new
	// image's RecordStart.
	BootReexec
	// BootRetryInPlace keeps retrying getMe in this process
	// (re-exec opted out or executable unknown): alive and
	// recovering when the API returns beats exiting stranded.
	BootRetryInPlace
)

func (a BootFailureAction) String() string {
	switch a {
	case BootReexec:
		return "re-exec"
	case BootRetryInPlace:
		return "retry-in-place"
	default:
		return "exit"
	}
}

// DecideBootFailure picks the boot-getMe-failure mechanism.
func DecideBootFailure(supervised bool, getenv func(string) string, exe string) (BootFailureAction, string) {
	if supervised {
		return BootExit, "supervisor will restart the daemon"
	}
	if strings.HasSuffix(exe, ".test") {
		return BootExit, "test binary; boot retry refused"
	}
	switch strings.ToLower(strings.TrimSpace(getenv("ORION_NO_SELF_REEXEC"))) {
	case "1", "true", "yes":
		return BootRetryInPlace, "ORION_NO_SELF_REEXEC opt-out set; retrying getMe in place instead of exiting stranded"
	}
	if exe == "" {
		return BootRetryInPlace, "executable path unknown; retrying getMe in place instead of exiting stranded"
	}
	return BootReexec, "no supervisor detected; re-exec to retry boot instead of exiting stranded"
}

// proxyKeys is the allowlist DiscoverProxyEnv may apply. Nothing
// else in the file is read into the environment.
var proxyKeys = map[string]bool{
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "all_proxy": true, "no_proxy": true,
}

// IsProxyKey reports whether key is an allowlisted proxy variable
// name. The re-exec environment filter uses it so a spoofed
// ORION_PROXY_DISCOVERED can only ever drop proxy keys, never
// PATH/HOME or credentials.
func IsProxyKey(key string) bool { return proxyKeys[key] }

// proxyCaseVariants maps each proxy key to both spellings.
// Go's ProxyFromEnvironment prefers the uppercase spelling, so
// an explicit environment value in EITHER case must beat the
// file's other-case spelling.
var proxyCaseVariants = map[string][]string{
	"HTTP_PROXY": {"HTTP_PROXY", "http_proxy"}, "http_proxy": {"HTTP_PROXY", "http_proxy"},
	"HTTPS_PROXY": {"HTTPS_PROXY", "https_proxy"}, "https_proxy": {"HTTPS_PROXY", "https_proxy"},
	"ALL_PROXY": {"ALL_PROXY", "all_proxy"}, "all_proxy": {"ALL_PROXY", "all_proxy"},
	"NO_PROXY": {"NO_PROXY", "no_proxy"}, "no_proxy": {"NO_PROXY", "no_proxy"},
}

// maxProxyEnvBytes caps proxy.env (statecap15 r263): only the
// 8 allowlisted proxy keys are applied, so 64KiB is generous.
// The read reuses the package bounded helper (statecap7):
// plain os.ReadFile blocked forever on a FIFO at this path at
// daemon boot and loaded an arbitrarily large file; over-cap/
// non-regular maps onto the existing read-error leg, missing
// stays a no-op.
const maxProxyEnvBytes = 64 << 10

// DiscoverProxyEnv fills missing proxy variables from a shell-style
// env file (the watchdog-maintained ~/.orion/proxy.env, 0600) so a
// daemon started without the wrapper — bare shell, fresh VM, rotated
// egress credential — still reaches the internet through the egress
// proxy. It must run before any HTTP transport is built:
// http.ProxyFromEnvironment caches the environment on first use.
//
// Only allowlisted proxy keys are applied, only when the variable is
// currently unset/empty (an explicit environment always wins), and
// values are never returned or logged — the result is the list of
// applied key NAMES. A missing file is a no-op, not an error.
func DiscoverProxyEnv(path string, getenv func(string) string, setenv func(string, string)) ([]string, error) {
	raw, err := readStateFileBounded(path, maxProxyEnvBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("selfheal: read proxy env file: %w", err)
	}
	var applied []string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if !proxyKeys[key] {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '\'' || value[0] == '"') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if value == "" || strings.ContainsAny(value, " \t\r\n") {
			continue
		}
		// An explicit environment value in either case wins
		// over the file (see proxyCaseVariants); the same check
		// makes the first spelling in the file win over its
		// other-case duplicate later in the file.
		envWins := false
		for _, variant := range proxyCaseVariants[key] {
			if getenv(variant) != "" {
				envWins = true
				break
			}
		}
		if envWins {
			continue
		}
		setenv(key, value)
		applied = append(applied, key)
	}
	return applied, nil
}

// Crash-loop backoff tuning. A start within rapidStartWindow of the
// previous start extends the streak; anything later resets it.
// The window must exceed the slowest boot-loop period: a getMe
// boot failure takes the 2m retry budget plus up to 60s backoff
// plus supervisor RestartSec, so starts ~3m apart are still a
// crash loop (the original 120s window never engaged for it).
// 5m covers that with margin; a clean operator /restart is
// excluded explicitly via MarkCleanRestart instead of relying
// on operator pacing. Delay grows with the streak and caps at a
// minute. Notification fires once per hour at most, from the
// fourth rapid start.
const (
	rapidStartWindow = 5 * time.Minute
	notifyStreak     = 4
	notifyInterval   = time.Hour
	maxBackoffDelay  = 60 * time.Second
)

// StartDecision is RecordStart's verdict for this boot.
type StartDecision struct {
	Streak int           // consecutive rapid starts including this one
	Delay  time.Duration // sleep this long before polling
	Notify bool          // tell the owner (rate-limited)
}

type crashState struct {
	Streak     int   `json:"streak"`
	LastStart  int64 `json:"last_start_unix"`
	LastNotify int64 `json:"last_notify_unix,omitempty"`
	// CleanRestart marks that the previous exit was an operator
	// /restart: the next boot must not count toward the streak,
	// however rapid. Consumed by RecordStart.
	CleanRestart bool `json:"clean_restart,omitempty"`
	// LastStallNotify is the persisted stall-notification
	// timestamp, so the hourly cap survives restarts.
	LastStallNotify int64 `json:"last_stall_notify_unix,omitempty"`
}

// Bounded state-file reads (statecap7 r255). loadCrashState and
// CheckOffsetState run on daemon startup paths; the plain
// os.ReadFile they used blocked forever on a FIFO at the state
// path and loaded an arbitrarily large file into memory. The open
// is O_NONBLOCK, the opened file must be regular, and the read is
// capped at cap+1 (refuse, never truncate). Symlinks to regular
// files keep working (follow variant, statecap3/6 policy; local
// helper until internal/statefile promotes to main).
const (
	maxCrashStateBytes  = 64 << 10
	maxOffsetStateBytes = 256 << 10 // = gateway loader cap (messaging)
)

var errStateOverCap = errors.New("state file over cap")

func readStateFileBounded(path string, cap int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state file %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, cap+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > cap {
		return nil, errStateOverCap
	}
	return data, nil
}

func loadCrashState(path string) crashState {
	raw, err := readStateFileBounded(path, maxCrashStateBytes)
	if err != nil {
		return crashState{}
	}
	var st crashState
	if err := json.Unmarshal(raw, &st); err != nil {
		// Corrupt state must never block startup: treat as fresh.
		return crashState{}
	}
	return st
}

func saveCrashState(path string, st crashState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	// healsave1274: a planted symlink at the data dir made
	// CreateTemp+rename land the crash-state file in the resolved
	// target, outside the intended dir (same class as
	// sidesave1268/allowallsave1271/pollsave1272/budgetsave1273).
	// Refuse a symlinked or non-directory dir with an error — the
	// callers return it and the daemon logs and continues, so
	// startup is never blocked (a legitimately symlinked data dir
	// stops persisting crash-loop state; the load side is
	// unchanged). This saver never created the dir; an absent dir
	// keeps erroring. Then write through os.OpenRoot so a
	// post-check swap cannot escape either. Rename replaces a
	// symlinked target file itself, never follows it.
	if info, err := os.Lstat(dir); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("selfheal: state dir %q is not a directory; refusing to persist", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return err
		}
		tmpName = ".selfheal-state-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return err
		}
	}
	if tmp == nil {
		return errors.New("selfheal: create temp file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return root.Rename(tmpName, filepath.Base(path))
}

func backoffDelay(streak int) time.Duration {
	switch {
	case streak <= 2:
		return 0
	case streak == 3:
		return 5 * time.Second
	case streak == 4:
		return 15 * time.Second
	case streak == 5:
		return 30 * time.Second
	default:
		return maxBackoffDelay
	}
}

// RecordStart persists this boot in the crash-loop state file and
// returns the backoff/notification decision. The state survives
// kill -9 and VM replacement (it lives in the data dir), which is
// the point: a daemon that dies instantly every boot must slow down
// and tell the owner instead of flapping silently. A state-file
// failure is returned but must not block startup — the caller logs
// and continues with a zero decision.
func RecordStart(path string, now time.Time) (StartDecision, error) {
	st := loadCrashState(path)
	if st.CleanRestart {
		// Operator /restart: not a crash, whatever the gap.
		st.CleanRestart = false
		st.Streak = 1
	} else if st.LastStart > 0 && now.Sub(time.Unix(st.LastStart, 0)) <= rapidStartWindow {
		st.Streak++
	} else {
		st.Streak = 1
	}
	st.LastStart = now.Unix()
	d := StartDecision{Streak: st.Streak, Delay: backoffDelay(st.Streak)}
	// Notify is a candidate, not yet consumed: LastNotify is only
	// stamped by MarkNotified after the caller actually attempts
	// delivery, so a boot that dies before the gateway is up does
	// not burn the hourly notification slot.
	if st.Streak >= notifyStreak && (st.LastNotify == 0 || now.Sub(time.Unix(st.LastNotify, 0)) >= notifyInterval) {
		d.Notify = true
	}
	if err := saveCrashState(path, st); err != nil {
		return d, fmt.Errorf("selfheal: save crash-loop state: %w", err)
	}
	return d, nil
}

// MarkNotified stamps the owner-notification time after a delivery
// attempt, starting the hourly rate-limit window.
func MarkNotified(path string, now time.Time) error {
	st := loadCrashState(path)
	st.LastNotify = now.Unix()
	if err := saveCrashState(path, st); err != nil {
		return fmt.Errorf("selfheal: save crash-loop state: %w", err)
	}
	return nil
}

// MarkHealthy clears the rapid-start streak once the daemon has
// proven itself (sustained healthy polling). The notify timestamp
// is kept so the hourly rate limit survives. LastStart is left
// alone: the next boot's gap is measured from the last BOOT, and a
// healthy daemon that then crash-loops re-enters the streak from
// its first rapid restart.
func MarkHealthy(path string, now time.Time) error {
	st := loadCrashState(path)
	if st.Streak <= 1 {
		return nil
	}
	st.Streak = 1
	if err := saveCrashState(path, st); err != nil {
		return fmt.Errorf("selfheal: save crash-loop state: %w", err)
	}
	return nil
}

// MarkCleanRestart records that this exit is deliberate — an
// operator /restart or a clean SIGTERM/SIGINT shutdown (deploy
// stop, r243) — so the next boot's RecordStart resets the
// streak instead of counting it as a crash. Only deliberate
// exits mark this — stall restarts and boot-failure re-execs
// must keep counting.
func MarkCleanRestart(path string, now time.Time) error {
	st := loadCrashState(path)
	st.CleanRestart = true
	if err := saveCrashState(path, st); err != nil {
		return fmt.Errorf("selfheal: save crash-loop state: %w", err)
	}
	return nil
}

// ClaimStallNotify atomically (single daemon, instance lock held)
// checks and stamps the persisted stall-notification slot: true
// means the caller may notify now and the hourly cap restarts.
// Persisted so a stall-restart loop cannot notify once per boot.
func ClaimStallNotify(path string, now time.Time) (bool, error) {
	st := loadCrashState(path)
	if st.LastStallNotify > 0 && now.Sub(time.Unix(st.LastStallNotify, 0)) < notifyInterval {
		return false, nil
	}
	st.LastStallNotify = now.Unix()
	if err := saveCrashState(path, st); err != nil {
		return false, fmt.Errorf("selfheal: save crash-loop state: %w", err)
	}
	return true, nil
}

// PollSnapshot is the slice of poll health the stall decision needs
// (mirrors messaging.PollHealth without importing it).
type PollSnapshot struct {
	Healthy         bool
	LastCompletedAt time.Time
	LastRebuildAt   time.Time
}

// StallThresholds bounds the escalation ladder. Defaults: rebuild
// when no poll has completed for 2m (the gateway's own watchdog
// interval — the supervisor is the backstop if the poll loop itself
// is wedged and never reaches its watchdog check), notify the owner
// at 6m, restart the daemon at 15m (rebuilds have had ~7 chances by
// then; a fresh process re-runs proxy discovery and transport setup
// from scratch).
type StallThresholds struct {
	RebuildAfter time.Duration
	NotifyAfter  time.Duration
	RestartAfter time.Duration
	// RebuildCooldown is the minimum gap between supervisor-driven
	// rebuilds, so a rebuild gets time to prove itself.
	RebuildCooldown time.Duration
}

func DefaultStallThresholds() StallThresholds {
	return StallThresholds{
		RebuildAfter:    2 * time.Minute,
		NotifyAfter:     6 * time.Minute,
		RestartAfter:    15 * time.Minute,
		RebuildCooldown: 2 * time.Minute,
	}
}

// StallAction is one health-supervisor tick's verdict.
type StallAction struct {
	Rebuild bool
	Notify  bool
	Restart bool
	// StallAge is how long since the last completed poll (or since
	// daemon start if none ever completed).
	StallAge time.Duration
}

// DecideStall is the pure escalation decision. daemonStart is the
// stall baseline before the first completed poll.
func DecideStall(snap PollSnapshot, daemonStart, now time.Time, th StallThresholds) StallAction {
	if snap.Healthy {
		return StallAction{}
	}
	baseline := snap.LastCompletedAt
	if baseline.IsZero() {
		baseline = daemonStart
	}
	if baseline.IsZero() {
		return StallAction{}
	}
	age := now.Sub(baseline)
	a := StallAction{StallAge: age}
	if age >= th.RestartAfter {
		a.Restart = true
	}
	if age >= th.NotifyAfter {
		a.Notify = true
	}
	if age >= th.RebuildAfter && (snap.LastRebuildAt.IsZero() || now.Sub(snap.LastRebuildAt) >= th.RebuildCooldown) {
		a.Rebuild = true
	}
	return a
}

// CheckOffsetState validates the persisted telegram-offset file at
// startup (first line: watermark >= 0; following lines: decided-
// ahead ids >= watermark). A missing file is fine (first start).
// The gateway loader remains the authority — it falls back to
// offset 0 replay-safe on corruption — this check exists so the
// startup self-check can report offset integrity in one line
// before polling starts. The error never echoes file content.
func CheckOffsetState(path string) error {
	raw, err := readStateFileBounded(path, maxOffsetStateBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if errors.Is(err, errStateOverCap) {
		return errors.New("offset state is corrupt (over cap)")
	}
	if err != nil {
		return fmt.Errorf("offset state unreadable: %w", err)
	}
	fields := strings.Fields(string(raw))
	if len(fields) == 0 {
		return errors.New("offset state is empty (corrupt)")
	}
	watermark, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || watermark < 0 {
		return errors.New("offset state watermark is corrupt")
	}
	for _, f := range fields[1:] {
		id, err := strconv.ParseInt(f, 10, 64)
		if err != nil || id < watermark {
			return errors.New("offset state decided-ahead set is corrupt")
		}
	}
	return nil
}
