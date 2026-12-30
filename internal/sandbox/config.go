package sandbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
