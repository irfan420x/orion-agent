//go:build !windows

// Command oriond is Orion's daemon: it wires the app and serves the
// Telegram gateway until interrupted. CLI mode lives in cmd/orion.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/app"
	"github.com/irfan/orion/internal/backup"
	"github.com/irfan/orion/internal/budget"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/controlui"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/cost"
	"github.com/irfan/orion/internal/debug"
	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/selfheal"
	"github.com/irfan/orion/internal/tools"
	"github.com/irfan/orion/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// Daemon exit codes (F-A17-2, F-A17-3). Exit 1 stays the generic
// startup/poll failure; the codes below let a supervisor — and the
// journal — tell an intentional restart and a refused second instance
// apart from a crash.
const (
	// exitRestartRequested (42) is returned only by the /restart
	// path: the owner asked for a restart, so the process must come
	// back. 42 is not a sysexits.h code, so it can never be confused
	// with a standard failure, and it is deliberately NOT 0: with
	// Restart=always a clean exit 0 and a crash counted identically
	// toward the start-limit burst, so an operator's /restart could
	// consume the last restart the burst allowed and strand the
	// unit. See the /restart case in run for the unit lines.
	exitRestartRequested = 42
	// exitAlreadyRunning (2) is returned when another oriond already
	// holds the instance lock (F-A17-3): a second poller would draw
	// a Telegram 409 and flap the good daemon too, so the second
	// instance refuses to start. 2 matches the existing usage-error
	// exit code — a refusal to start, not a crash.
	exitAlreadyRunning = 2
)

// drainTimeout bounds Drain in both shutdown paths of this binary
// (F-A17-17): /restart and SIGTERM/SIGINT both wait this long for the
// cancelled in-flight turns to wind down (finish writing state, not
// finish replying — their contexts are already cancelled, so the
// replies are lost either way). 30s is the same bound
// cmd/orion/main.go pollTelegram uses: it is the F-A10-5 margin that
// keeps a turn from racing transcript/memory writes during teardown,
// the only reasoned bound in the codebase — the 10s oriond used
// before was never justified. The two entrypoints MUST use the same
// value; if it changes here, change it in cmd/orion/main.go too.
const drainTimeout = 30 * time.Second

// pollJoinBound bounds joining the poll loop during shutdown (F16).
// PollStream's contract is a prompt return on ctx cancel; 10s is the
// bound the re-exec path already used, now shared by every shutdown
// path so a stuck poll loop cannot hang exit.
const pollJoinBound = 10 * time.Second

// daemonShutdown is the ONE shutdown sequence for poll exit, signal
// and restart (F16). Before it, each branch tore down differently:
// poll exit returned without draining, restart drained while the poll
// loop could still dispatch new turns (and the supervised exit-42
// branch never joined it), and `!Drain(...) || !WaitTurns(...)`
// short-circuited WaitTurns whenever Drain timed out.
//
// Order: cancel first (stops new work — poll, turn contexts, cron and
// discord all derive from ctx), join the poll loop under a bound
// (unless it already exited), then Drain and WaitTurns under one
// shared drainTimeout deadline, WaitTurns always running so handle
// tails (offset/inbox/turn-job persistence) join even when Drain
// times out. Persistence of the remainder happens after run returns:
// the deferred store.Save/app Close on exit paths, or the explicit
// flush before re-exec (defers do not run across exec).
type daemonShutdown struct {
	cancel          context.CancelFunc
	pollErr         <-chan error
	drain           func(time.Duration) bool
	waitTurns       func(time.Duration) bool
	timeout         time.Duration
	pollJoinTimeout time.Duration
}

// run executes the shutdown sequence and reports whether every
// in-flight turn wound down within the bound. pollExited says the
// poll loop already returned (its result was consumed by the caller),
// so joining it again would block on an empty channel.
func (s daemonShutdown) run(pollExited bool) bool {
	s.cancel()
	if !pollExited {
		select {
		case <-s.pollErr:
		case <-time.After(s.pollJoinTimeout):
			fmt.Fprintf(os.Stderr, "oriond: warning: poll loop did not stop within %s; shutting down anyway\n", s.pollJoinTimeout)
		}
	}
	deadline := time.Now().Add(s.timeout)
	remaining := func() time.Duration {
		if d := time.Until(deadline); d > 0 {
			return d
		}
		return 0
	}
	drained := s.drain(remaining())
	waited := s.waitTurns(remaining())
	return drained && waited
}

// prepareRestart decides the restart mechanism and, for re-exec,
// preflights the binary — all BEFORE any teardown (F16). A non-nil
// error means preparation failed and the caller must keep the daemon
// running untouched: no cancel, no drain, polling continues. The
// supervised exit-42 action needs no preflight, so a deleted binary
// cannot block a restart the supervisor would complete.
func prepareRestart(supervised bool, getenv func(string) string, exe string, preflight func(string) error) (selfheal.RestartAction, string, error) {
	action, reason := selfheal.DecideRestart(supervised, getenv, exe)
	if action == selfheal.ActionReexec {
		if err := preflight(exe); err != nil {
			return action, reason, err
		}
	}
	return action, reason, nil
}

func usage() {
	fmt.Printf(`oriond — Orion daemon (v%s)

Usage:
  oriond                  run Telegram polling until interrupted
  oriond --help           show this help
  oriond --version        print version
  oriond --restore <snapshot>
                          restore ~/.orion from a backup snapshot and exit
                          (F-A17-13; stop the daemon first — a running
                          daemon would undo the restore — verify the
                          snapshot first, then start normally to run)

Environment:
  ORION_TELEGRAM_BASE_URL override the Telegram Bot API endpoint
                          (default https://api.telegram.org); for
                          self-hosted Bot API servers and local tests
  ORION_DISCORD_API_BASE_URL / ORION_DISCORD_GATEWAY_URL
                          override the Discord REST/gateway endpoints
                          (only read when discord.enabled is true);
                          for local fake-Discord tests
  ORION_SUPERVISED        1 = a supervisor (systemd/wrapper loop)
                          restarts oriond on exit, so /restart
                          exits 42; 0 = nobody restarts it, so
                          /restart re-execs in place. Unset:
                          auto-detect (systemd INVOCATION_ID
                          corroborated by service cgroup or
                          systemd/init parent; uncorroborated
                          counts as unsupervised)
  ORION_NO_SELF_REEXEC    1 disables /restart re-exec (exit 42)
  ORION_PROXY_ENV         proxy env file to fill missing proxy
                          variables from (default ~/.orion/proxy.env)
  ORION_GETME_RETRY_MS    startup getMe retry budget in ms
                          (default 120000); unsupervised, a
                          failed boot then re-execs/retries
                          instead of exiting stranded
  ORION_POLL_WATCHDOG_MS  poll watchdog interval override (ms)
  ORION_MESSAGE_DEBOUNCE_MS  rapid-message coalescing window
                          (ms; default 2000, 0 disables)
  ORION_HEALTH_TICK_MS    health-supervisor tick override (ms,
                          minimum 100; default 30000)
  ORION_STALL_RESTART_MS  scale the stall ladder (rebuild/notify/
                          restart) to this restart bound (ms);
                          for proofs/tuning, unset in production
  ORION_REEXEC_LOCK_FD    internal: inherited instance-lock fd
                          across a self re-exec (set by oriond
                          itself; never set by hand)
  ORION_PROXY_DISCOVERED  internal: proxy keys filled from
                          proxy.env, dropped before re-exec so
                          the new image re-reads the file
  ORION_PRICE_REFRESH     off disables the startup live price
                          refresh (same as "price_refresh": false;
                          the refresh only runs when openrouter
                          or or-free is in play anyway)
`, version.Version)
}

// run executes the daemon and returns the process exit code, so the
// argument handling is testable without spawning a process.
func run(args []string) int {
	// M-G3 fix round 1 (P1-1): restore CLOEXEC on the inherited
	// lock fd before ANY child can be spawned (app.Build starts
	// MCP servers) — see secureInheritedLockFD.
	secureInheritedLockFD()
	if len(args) > 0 {
		switch args[0] {
		case "--help", "-h":
			if len(args) > 1 {
				fmt.Fprintln(os.Stderr, "oriond: --help takes no arguments")
				return 2
			}
			usage()
			return 0
		case "--version", "-v", "version":
			if len(args) > 1 {
				fmt.Fprintln(os.Stderr, "oriond: --version takes no arguments")
				return 2
			}
			fmt.Printf("oriond %s (go, model-agnostic, telegram + opt-in discord)\n", version.String())
			return 0
		case "--restore":
			// F-A17-13: restore runs BEFORE the app starts, so no
			// daemon state is loaded from the (possibly damaged)
			// data dir first. The snapshot is verified (every
			// hash) before anything is written; a corrupt
			// snapshot is refused with nothing restored.
			if len(args) != 2 {
				fmt.Fprintln(os.Stderr, "oriond: --restore takes exactly one argument (a backup snapshot path)")
				return 2
			}
			// F-A18-7 (restore half): a corrupt config must not
			// block a restore — the operator restores precisely
			// because the data dir is damaged, and the config
			// file inside it may be damaged too. Load already
			// falls back to the defaults when the file is
			// missing; only a corrupt (or otherwise unloadable)
			// file errors out, so fall back the same way here
			// with a loud warning. The fallback honours
			// ORION_DATA_DIR, the same env override Load
			// applies, so a restore never silently targets
			// ~/.orion while the daemon runs on another dir.
			cfg, err := config.Load("")
			if err != nil {
				cfg = config.Default()
				// F-A19-2 (rc25): the file's data_dir is
				// unknown (the config could not be loaded),
				// so say so plainly — "default data dir" was
				// misleading when ORION_DATA_DIR pointed
				// elsewhere, and the operator restores
				// precisely because the data dir is damaged.
				// The dir named here is the one actually used.
				src := "default data dir"
				if dir := os.Getenv("ORION_DATA_DIR"); dir != "" {
					cfg.DataDir = dir
					src = "data dir from ORION_DATA_DIR"
				}
				fmt.Fprintf(os.Stderr, "oriond: warning: cannot load config (%v); the config file's data_dir is unknown, restoring with %s %s\n", err, src, cfg.DataDir)
			}
			// F-A18-2: take the instance lock BEFORE restoring.
			// A running daemon re-saves sessions + memory on
			// exit, silently undoing the restore; the lock is
			// the only thing that can see it. If the daemon is
			// running the lock fails and restore is refused —
			// the operator stops the daemon first and retries.
			lockFile, err := acquireInstanceLock(cfg.DataDir)
			if err != nil {
				fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
				if errors.Is(err, errAlreadyRunning) {
					fmt.Fprintln(os.Stderr, "oriond: stop the daemon first (systemctl stop oriond, or SIGTERM), then retry --restore")
					return exitAlreadyRunning
				}
				return 1
			}
			// Closure, not `defer lockFile.Close()`: the lock
			// file may be replaced by the restore below (see
			// refreshInstanceLock), and the deferred close must
			// release whichever file is held at return time.
			defer func() {
				if lockFile != nil {
					_ = lockFile.Close()
				}
			}()
			if err := backup.Restore(args[1], cfg.DataDir); err != nil {
				fmt.Fprintf(os.Stderr, "oriond: restore failed: %v\n", err)
				return 1
			}
			// F-A18-2 (corrected F-A19-5): Restore never replaces
			// oriond.lock (it skips it in the verify and copy
			// loops), so the path we locked is the same file —
			// but re-check it anyway, in case anything else
			// replaced it mid-restore: flock follows the inode,
			// not the path, so a replaced file would leave us
			// holding a lock nobody else opens, and a daemon
			// could start alongside the rest of the restore.
			// Re-take the lock on the current file if it
			// changed. A failure here means another process
			// took the new file's lock mid-restore; the restore
			// itself already succeeded, so warn loudly instead
			// of failing it.
			if refreshed, rerr := refreshInstanceLock(lockFile, cfg.DataDir); rerr != nil {
				fmt.Fprintf(os.Stderr, "oriond: warning: restore succeeded but the instance lock was taken by another process during the restore (%v); check no daemon started mid-restore before starting one\n", rerr)
				lockFile = nil
			} else {
				lockFile = refreshed
			}
			// F-A18-2 bonus: a snapshot taken while the
			// allow-all opt-in window was open contains a future
			// <dataDir>/allow-all-until, and restoring it would
			// reopen the bot to every chat on the next start —
			// even if the operator has since closed the window.
			// A future deadline is closed (see
			// neutralizeRestoredAllowAll); a write failure is a
			// warning, never a failed restore.
			if neutralized, nerr := neutralizeRestoredAllowAll(cfg.DataDir); nerr != nil {
				fmt.Fprintf(os.Stderr, "oriond: warning: could not close a restored allow-all window (%v); check %s before starting the daemon\n", nerr, filepath.Join(cfg.DataDir, messaging.AllowAllStateFileName))
			} else if neutralized {
				fmt.Fprintf(os.Stderr, "oriond: warning: restored snapshot contained a future allow-all window; it is now closed (delete %s to open a fresh one)\n", filepath.Join(cfg.DataDir, messaging.AllowAllStateFileName))
			}
			fmt.Fprintf(os.Stderr, "oriond: restored data dir %s from snapshot %s; start normally to run\n", cfg.DataDir, args[1])
			return 0
		default:
			fmt.Fprintf(os.Stderr, "oriond: unknown argument %q\n", args[0])
			usage()
			return 2
		}
	}

	// F-A16-5: SIGHUP is ignored — a daemon outlives its terminal,
	// and a closed SSH session / terminal must not kill the bot
	// (previously SIGHUP killed it silently: default action,
	// terminate, with no log line). Stopping the daemon is
	// SIGINT/SIGTERM (or /restart, or systemctl stop). The ignore
	// is process-wide and logged once at startup so the log shows
	// the choice was deliberate.
	signal.Ignore(syscall.SIGHUP)
	fmt.Fprintln(os.Stderr, "oriond: ignoring SIGHUP (terminal close will not stop the daemon)")

	// F-A16-5: the signal is captured explicitly (not
	// signal.NotifyContext) so the shutdown path can log WHICH
	// signal stopped the daemon. Before this, SIGTERM/SIGINT
	// exited 0 with no log line at all — a dead daemon's log
	// could not tell a stop from a crash.
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	shutdownSig := make(chan os.Signal, 1)
	go func() {
		select {
		case sig := <-sigCh:
			// Buffered, so this send cannot block: by the
			// time ctx.Done fires, the name is already here.
			shutdownSig <- sig
			cancel()
		case <-ctx.Done():
		}
	}()

	// M-G3: proxy env discovery before anything builds an HTTP
	// transport (ProxyFromEnvironment caches the environment): a
	// daemon started without the wrapper still gets the egress
	// proxy from ~/.orion/proxy.env. Key names only are logged.
	discoverProxyEnv()
	daemonStart := time.Now()

	// F-A17-3 + locks S5(ii): single-instance guard — an exclusive
	// flock on <dataDir>/oriond.lock, held for the life of the
	// process, taken BEFORE app.Build. A second oriond polling with
	// the same token draws Telegram 409 Conflict, which is fatal:
	// both instances flap, and the good daemon dies with the bad
	// one. Refusal must also precede Build: a doomed second
	// instance that Builds first runs every Build side effect
	// (provider probe, stores, MCP children, skills seeding, role
	// presets, memory migration) against the live daemon's data
	// dir before exiting. LoadDataDir resolves the same dir Build
	// will use (default -> config data_dir -> ORION_DATA_DIR);
	// malformed config still fails here, before the lock (exit 1),
	// while a semantically invalid config on a second instance now
	// exits 2 already-running — refusal is the truthful first fact.
	// flock is released when the process dies (fd close), so a
	// crash can never leave a stale lock behind; the lock file
	// itself stays on disk, empty, which is fine — the lock is the
	// flock, not the file's existence.
	dataDir, err := config.LoadDataDir("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// First run: acquire opens <dataDir>/oriond.lock O_CREATE,
	// which fails if the dir is missing; creation used to happen
	// inside Build (memory.NewFileStore, 0700). MkdirAll(0700)
	// cannot widen via umask. A refused instance creating the dir
	// is impossible in practice: if a poller holds the lock, the
	// dir exists.
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: create data dir %q: %v\n", dataDir, err)
		return 1
	}
	// M-G3: after a self re-exec the lock fd is inherited (flock
	// held continuously across execve); adopt it instead of
	// re-acquiring. Otherwise acquire normally. The lock is now
	// also held across Build, so a second poller or --restore
	// during a slow first startup refuses instead of racing Build.
	lockFile, adopted := adoptInheritedLock(dataDir)
	if !adopted {
		var err error
		lockFile, err = acquireInstanceLock(dataDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
			return exitAlreadyRunning
		}
	}
	defer lockFile.Close()

	a, err := app.Build("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// LoadDataDir and Build's Load are two reads: an operator
	// editing data_dir between them would leave the lock on the
	// old dir and the poller on the new one — two pollers, 409
	// flap. Refuse to poll on a dir we do not hold the lock for.
	if a.Config.DataDir != dataDir {
		a.Close()
		fmt.Fprintf(os.Stderr, "oriond: data dir changed during startup (locked %q, config now %q); refusing to poll without the instance lock\n", dataDir, a.Config.DataDir)
		return 1
	}
	defer a.Close()

	// M-G3 startup self-check: supervisor detection, offset
	// integrity, crash-loop record + backoff (after the lock, so a
	// refused second instance never pollutes the streak).
	crashDecision, supervised, _ := startupSelfCheck(ctx, a.Config.DataDir)
	if ctx.Err() != nil {
		return 0
	}

	// M-F2 (P2-4): refresh prices from the live catalog in the
	// background (free keyless GET, bounded) — only when
	// openrouter/or-free is actually in play and the operator
	// has not opted out ("price_refresh": false /
	// ORION_PRICE_REFRESH=off), so a local-only config never
	// egresses to openrouter.ai at startup. It runs AFTER the
	// single-instance flock, so a doomed second instance makes
	// no request either. A failure keeps the dated table, and
	// /usage warns per bucket when prices are stale — startup
	// never waits on it.
	if a.Config.ShouldRefreshPrices() {
		go func() {
			fetchCtx, fetchCancel := context.WithTimeout(ctx, 15*time.Second)
			defer fetchCancel()
			if err := a.RefreshPrices(fetchCtx, nil, ""); err != nil {
				fmt.Fprintf(os.Stderr, "oriond: live price refresh failed, dated price table stays in force: %v\n", err)
			} else {
				fmt.Fprintln(os.Stderr, "oriond: live price table refreshed from the OpenRouter catalog")
			}
		}()
	}

	if a.Config.TelegramToken == "" {
		fmt.Fprintln(os.Stderr, "oriond: no telegram token configured (set ORION_TELEGRAM_TOKEN or config telegram_token)")
		return 1
	}
	// ORION_TELEGRAM_BASE_URL overrides the Bot API endpoint (default
	// https://api.telegram.org). It exists for self-hosted Bot API
	// servers, and it is what lets the daemon be exercised end to end
	// against a local fake Bot API without a real token or network
	// (see TestDaemonStartStopRestart in main_audit3_test.go). It
	// never carries a secret — only the endpoint — so it is safe to
	// set in a test or staging environment.
	if baseURL := os.Getenv("ORION_TELEGRAM_BASE_URL"); baseURL != "" {
		messaging.SetDefaultBaseURL(baseURL)
	}
	// P2-O5: LOUD warning when the allow-all opt-in is set.
	if w := a.Config.AllowAllTelegramWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "oriond: %s\n", w)
	}
	// F-A23W2-16: LOUD warning when the sandbox is off (explicit
	// off, or the KA warn-and-run default when bwrap is missing) —
	// with the sandbox off, the denylist's documented bypass
	// classes are uncontained.
	if w := a.Config.SandboxDisabledWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "oriond: %s\n", w)
	}
	ownerID := messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats)
	gwOpts := []messaging.GatewayOption{
		messaging.WithAllowedChats(a.Config.TelegramAllowedChats...),
		// Owner (P0 #9): explicit telegram_owner_id wins, else
		// first positive allowlist entry. The owner passes the
		// gateway checks even with an empty allowlist; everyone
		// else fails closed.
		messaging.WithOwnerID(messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats)),
		// Polling-health notes (transient getUpdates failures and
		// the recovery after them) go through the app logger:
		// stderr/journald as before, plus the error-log tee
		// (M-F8) — a polling outage is the canonical error storm
		// errors.log exists for. Without a logger a network
		// outage is invisible: the process looks alive while
		// polling is down.
		messaging.WithLogger(a.Logf),
		// Decided-watermark persistence: a restart resumes past
		// decided updates instead of replaying them (the
		// /restart double-restart, live 2026-12-12).
		messaging.WithOffsetPersistence(a.Config.DataDir),
		// S2 inbox: owner messages that arrive while a turn runs are
		// queued in <data_dir>/chats/<chat>/inbox.json (durable,
		// deduped by update_id) instead of lost or interrupting.
		messaging.WithInboxPersistence(a.Config.DataDir),
		// S9-1 (Orion Core): main-turn detach — a main turn still
		// running after the window is acknowledged as background work
		// and the chat stays free; the result lands in the same chat.
		messaging.WithDetachAfter(messaging.DefaultDetachAfter),
		// Media delivery: the agent's MEDIA: tags send files from
		// anywhere on the machine (denylist-only by default, or
		// media_allow_dirs when set) to the chat.
		messaging.WithMediaDelivery(a.Config.Media, a.Config.AccessMode),
		// Vision: the gateway needs the chat's current provider
		// and model to decide whether a photo can be seen
		// (SupportsVision) or must get the honest Bengali
		// cannot-see reply. Per-chat, so a /model switch in one
		// chat never decides vision for another.
		messaging.WithModelInfo(func(chatID int64) (string, string) {
			provider, modelName, _ := a.ModelInfoForChat(chatID)
			return provider, modelName
		}),
		// Speech-to-text (owner order 2026-12-11): voice notes
		// transcribe via Groq Whisper only when the explicit
		// speech_to_text toggle is enabled; disabled means zero
		// requests and the honest cannot-process reply.
		messaging.WithSpeechToText(a.Config.SpeechToTextSettings()),
		// Message debounce (owner order 2026-12-14): rapid
		// plain-text parts coalesce over a 2s quiet window into
		// one turn; ORION_MESSAGE_DEBOUNCE_MS overrides (0
		// disables). Commands/callbacks/media never wait.
		messaging.WithMessageDebounce(messaging.MessageDebounceFromEnv()),
		// Consented location (owner order 2026-12-15): shared
		// locations land in the App's origin store, shared with
		// /location and the control UI under surface-scoped keys.
		messaging.WithOriginStore(a.Origins),
	}
	// M-G3: operator/proof tuning for the poll watchdog interval.
	if raw := os.Getenv("ORION_POLL_WATCHDOG_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
			gwOpts = append(gwOpts, messaging.WithPollWatchdogInterval(time.Duration(ms)*time.Millisecond))
		}
	}
	if a.Config.AllowAllTelegramChats {
		// P2-O5 / F-A17-4: the opt-in is time-boxed — IsChatAllowed
		// refuses every chat once the window elapses. The deadline
		// is persisted in the data dir, so a restart resumes the
		// recorded window instead of opening a fresh one.
		gwOpts = append(gwOpts, messaging.WithAllowAllPersisted(a.Config.AllowAllWindow(), a.Config.DataDir))
	}
	gw, err := messaging.NewTelegramGateway(a.Config.TelegramToken, gwOpts...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	if err := messaging.CheckTelegramAllowlist(a.Config.TelegramAllowedChats, messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats), a.Config.AllowAllTelegramChats); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// M-G3 fix round 1 (P1-2): a boot getMe failure must not
	// strand an unsupervised daemon (stall-restart re-execs into
	// this boot; a long outage outlasting the retry budget used
	// to exit 1 with nobody to restart it). Supervised exits for
	// the supervisor; unsupervised re-execs (fresh proxy
	// discovery, crash-loop backoff in the new image) or retries
	// in place when re-exec is opted out / preflight fails.
	var username string
	for {
		var err error
		username, err = getMeWithRetry(ctx, gw)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			fmt.Fprintf(os.Stderr, "oriond: shutdown during telegram getMe: %v\n", err)
			return 0
		}
		action, reason := selfheal.DecideBootFailure(supervised, os.Getenv, mustExecutable())
		fmt.Fprintf(os.Stderr, "oriond: telegram getMe failed after %s budget: %v; boot-failure action %s (%s)\n", getMeBudget(), err, action, reason)
		if action == selfheal.BootExit {
			return 1
		}
		if action == selfheal.BootReexec {
			if perr := preflightExecutable(mustExecutable()); perr != nil {
				fmt.Fprintf(os.Stderr, "oriond: WARNING: cannot re-exec to retry boot (%v); retrying getMe in place instead of exiting stranded\n", perr)
			} else {
				_ = a.Close()
				if rerr := reexecSelf(lockFile); rerr != nil {
					fmt.Fprintf(os.Stderr, "oriond: re-exec to retry boot failed: %v; exiting %d for any supervisor/watchdog\n", rerr, exitRestartRequested)
					return exitRestartRequested
				}
				return exitRestartRequested // unreachable
			}
		}
		// Retry in place after a bounded pause (the getMe budget
		// already paced attempts; this paces boot cycles).
		pause := getMeBudget()
		if pause < time.Second {
			pause = time.Second
		}
		if pause > 30*time.Second {
			pause = 30 * time.Second
		}
		fmt.Fprintf(os.Stderr, "oriond: retrying telegram getMe in %s (daemon stays up; fix network/proxy/token and it recovers)\n", pause)
		timer := time.NewTimer(pause)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return 0
		}
	}
	active, err := a.Config.ActiveProvider()
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// F-A17-16: one startup line carrying everything the next
	// incident needs — version, PID, data dir, config path — so a
	// journal line can tell which build a dead daemon was. The
	// "oriond running as @..." prefix is kept verbatim: the
	// Audit 3 start/stop test waits for it.
	configPath, _ := config.DefaultPath()
	if configPath == "" {
		configPath = "unknown"
	}
	fmt.Printf("oriond running as @%s (provider %s, model %s); version %s; pid %d; data dir %s; config %s\n",
		username, a.Provider.Name(), active.Model, version.String(), os.Getpid(), a.Config.DataDir, configPath)

	// M-G3: crash-loop owner notification (rate-limited in the
	// state file). Sent once the gateway is proven up (getMe
	// succeeded), so a boot that dies before polling never spams.
	if crashDecision.Notify && ownerID != 0 {
		_ = selfheal.MarkNotified(filepath.Join(a.Config.DataDir, crashStateFileName), time.Now())
		notifyOwner(ctx, gw, ownerID, fmt.Sprintf("⚠️ Orion is crash-looping: %d rapid starts in a row. I am backing off %s before polling; check the daemon log.", crashDecision.Streak, crashDecision.Delay))
	}

	// F-A21-11: log sandbox availability + probe error at startup —
	// before this, a daemon on a host without a working sandbox
	// looked healthy while every shell_exec was refused. The probe
	// is cached for the process lifetime (F-A21-13): an operator
	// fix to the host needs a daemon restart to re-probe.
	if sandbox.Available() {
		fmt.Fprintf(os.Stderr, "oriond: sandbox available (ordering %s)\n", sandbox.Ordering())
	} else if a.Config.Sandbox.Enabled {
		fmt.Fprintf(os.Stderr, "oriond: sandbox unavailable: %v; shell_exec will refuse commands (see README.md \"Sandbox (shell_exec)\"); fix the host's user-namespace support or run as root, then restart oriond to re-probe\n", sandbox.AvailabilityError())
	} else {
		fmt.Fprintf(os.Stderr, "oriond: sandbox unavailable: %v; shell_exec sandbox is off (%s) so shell commands still run, but code_exec and sandboxed MCP servers will refuse (see README.md \"Sandbox (shell_exec)\")\n", sandbox.AvailabilityError(), a.Config.SandboxSource())
	}

	// F-A3-2: optional localhost-only pprof/debug endpoint. Off by
	// default (config debug.pprof_enabled); when enabled it binds
	// 127.0.0.1 only and serves only the standard pprof handlers —
	// goroutine count, heap and GC become observable on a running
	// daemon without exposing config or secrets. A bind failure is
	// a loud warning, not a startup failure: the endpoint is
	// observability, and a port conflict must not kill the bot. An
	// invalid port never reaches here — Config.Validate rejects it
	// at load. The deferred Close runs on every exit path (poll
	// error, /restart, SIGTERM).
	var dbg *debug.Server
	if a.Config.Debug.PprofEnabled {
		srv, err := debug.Start(debug.Config{Enabled: true, Port: a.Config.DebugPprofPort(), PollHealth: func() string { return gw.PollHealth().String() }})
		if err != nil {
			fmt.Fprintf(os.Stderr, "oriond: warning: debug pprof endpoint unavailable: %v (continuing without it)\n", err)
		} else {
			dbg = srv
			fmt.Fprintf(os.Stderr, "oriond: debug pprof listening on %s\n", srv.Addr)
		}
	}
	if dbg != nil {
		defer dbg.Close()
	}

	// --- Phase C: slash-command framework -------------------------
	// Sessions persist under the data dir; the footer default comes
	// from config (telegram_footer nil = on).
	footerDefault := true
	if a.Config.TelegramFooter != nil {
		footerDefault = *a.Config.TelegramFooter
	}
	store := messaging.NewSessionStore(filepath.Join(a.Config.DataDir, "sessions.json"), footerDefault)
	if err := store.LoadError(); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: sessions file unusable, starting with defaults: %v\n", err)
	}
	// Persist sessions on every exit path (SIGTERM, /restart, fatal
	// poll error): mutations already save immediately, but a daemon
	// that ran with zero turns would otherwise leave no sessions
	// file at all, and the next start could not tell "no sessions
	// yet" from "sessions lost". Best-effort: a failed save is
	// logged, never a reason to change the exit code.
	defer func() {
		if err := store.Save(); err != nil {
			fmt.Fprintf(os.Stderr, "oriond: save sessions on shutdown: %v\n", err)
		}
	}()

	// /restart signals here (buffered, so the signal is never lost
	// when nothing is selecting yet). The signal is delayed 500ms so
	// PollStream can send the "Restarting…" reply before the run
	// loop exits and cancels the polling context.
	restartCh := make(chan struct{}, 1)
	// cleanRestart marks an operator-initiated restart (owner
	// /restart, control UI): the next boot must not count toward
	// the crash-loop streak. The health supervisor's stall
	// restart deliberately does NOT set it.
	var cleanRestart atomic.Bool
	signalRestart := func(clean bool) {
		if clean {
			cleanRestart.Store(true)
		}
		go func() {
			time.Sleep(500 * time.Millisecond)
			select {
			case restartCh <- struct{}{}:
			default:
			}
		}()
	}
	restart := func() { signalRestart(true) }
	stallRestart := func() { signalRestart(false) }

	// --- P1-O2 permission gate + P1-O4 owner tier -------------------
	// The owner is ResolveOwnerID: explicit telegram_owner_id when
	// set (P0 #9, so reordering the allowlist cannot silently
	// transfer ownership), else the FIRST positive allowlisted
	// chat (backward compatibility). Daemon-wide operations
	// (/restart) are owner-only; per-chat operations are safe for
	// any allowlisted chat once isolated (P1-O3).
	if ownerID != 0 {
		if a.Config.TelegramOwnerID > 0 {
			fmt.Fprintf(os.Stderr, "oriond: owner chat %d (telegram_owner_id); /restart is owner-only\n", ownerID)
		} else {
			fmt.Fprintf(os.Stderr, "oriond: owner chat %d (first telegram_allowed_chats entry); /restart is owner-only\n", ownerID)
		}
	} else {
		fmt.Fprintln(os.Stderr, "oriond: no owner (empty allowlist with allow-all opt-in); /restart is refused for everyone")
	}
	// M-E6 (P2-18): minimal localhost control UI. Off by default
	// (config control_ui.enabled); when enabled it binds
	// 127.0.0.1 only, serves read-only redacted status + log tail,
	// and its restart action requires the per-boot owner token
	// printed below + CSRF, then takes the SAME exit-42 path as
	// the owner's /restart. A bind failure is a loud warning, not
	// a startup failure (observability must not kill the bot).
	// The app logger is teed into a bounded ring ONLY when the UI
	// is enabled, so nothing extra is retained otherwise. Only
	// oriond serves it: the CLI loops have no exit-42 restart.
	var controlUI *controlui.Server
	if a.Config.ControlUI.Enabled {
		ring := controlui.NewLogRing(0)
		// Compose, never replace: AttachLogWriter keeps stderr +
		// the error-log tee alongside the ring (M-F8 review P2-1).
		a.AttachLogWriter(ring)
		ui, err := controlui.Start(controlui.Config{
			Enabled: true,
			Port:    a.Config.ControlUIPort(),
			Status: func() controlui.Status {
				provider, modelName, _ := a.ModelInfoForChat(ownerID)
				limit, used := a.BudgetInfoForChat(ownerID)
				budget := fmt.Sprintf("%d / unlimited (owner chat)", used)
				if limit > 0 {
					budget = fmt.Sprintf("%d / %d (owner chat)", used, limit)
				}
				skills := 0
				if a.Skills != nil {
					skills = len(a.Skills.List())
				}
				return controlui.Status{
					Bot: "@" + username, Provider: provider, Model: modelName,
					Version: version.String(), StartedAt: a.StartedAt,
					PollHealth: gw.PollHealth().String(), BudgetToday: budget,
					SkillsCount: skills, RecentUsage: ring.RecentUsage(20),
				}
			},
			Logs:    ring.Lines,
			Restart: restart,
			Origins: a.Origins,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "oriond: warning: control UI unavailable: %v (continuing without it)\n", err)
		} else {
			controlUI = ui
			defer ui.Close()
			fmt.Fprintf(os.Stderr, "oriond: control UI listening on http://%s/ (127.0.0.1 only); restart owner token (this boot only): %s\n", ui.Addr, ui.BootToken)
		}
	}
	// Permission gate (P1-O2) + approval cards: built through the
	// shared constructor (app.NewPermissionGate, F-A7-P2-2) with
	// the shared Telegram prompter/expiry hook from
	// internal/messaging — the same wiring `orion daemon` and
	// `orion telegram poll` get from wireGate, so the three
	// Telegram loops cannot drift apart again. Rules persist
	// under the data dir (permissions.json, 0600); a load error
	// is logged by NewPermissionGate and the gate starts with no
	// rules rather than refusing startup. See buildApprovalGate.
	gate, cards, err := buildApprovalGate(a, gw, ownerID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// Tools framework wiring (one call, same as orion): the
	// question registry, the ask: callback handler, the reply
	// interceptor and the gate's tool classes are all installed
	// from the registry. The gateway consults the registry
	// before the per-chat lock (a typed reply answers a pending
	// question); the installed callback handler routes ask:
	// taps through it; and the asker is installed on the app's
	// tool registry so per-chat agents can ask mid-turn.
	if err := messaging.WireTelegram(a.Tools, gw, gate, cards, ownerID, "oriond"); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// Cron scheduler (tool 3 of 14): fires due scheduled jobs as
	// normal agent turns in the owning chat. The runner is
	// runScheduledTurn below; the scheduler itself lives in
	// internal/tools and only knows the store + the runner, so
	// the tools package never imports the app layer. It runs
	// until ctx is cancelled (shutdown); in-flight scheduled
	// turns are registered runs, so Drain waits for them like
	// user turns. `orion daemon` / `orion telegram poll` do NOT
	// start a scheduler — oriond is the daemon; the CLI loops
	// are turn-only entry points.
	cronSched := tools.NewCronScheduler(a.PlanningStore())
	// Scheduler diagnostics through the app logger so the
	// error-log tee captures them (M-F8 review P2-2).
	cronSched.SetLogger(a.Logger)
	// F-08: a budget-exceeded job waits for midnight in the
	// budget zone, not UTC midnight.
	cronSched.SetBudgetLocation(a.BudgetLocation())
	// M-G6 fire-time allowlist re-check: a job authorised at
	// schedule time must not fire after its chat/requester is
	// removed from the allowlist (or its stored requester was
	// hand-edited). Both halves of the gateway decision are
	// re-checked, exactly as for an incoming message.
	cronSched.SetAllowlistCheck(func(chatID, requesterID int64) bool {
		return gw.IsChatAllowed(chatID) && gw.IsSenderAllowed(&messaging.TGUser{ID: requesterID})
	})
	cronSched.SetRunner(func(ctx context.Context, job tools.CronJob) (string, error) {
		return runScheduledTurn(a, store, gw, ctx, job)
	})
	// M-J3: watcher quiet-hours skips are decided by the
	// scheduler; audit them into the same HMAC log as every
	// other watcher event (watcher.go).
	cronSched.SetWatcherAuditHook(func(action, detail string) {
		if a.Audit != nil {
			if _, err := a.Audit.Append("system", action, security.RedactSecrets(detail)); err != nil {
				fmt.Fprintf(os.Stderr, "oriond: audit: record %s failed: %v\n", action, err)
			}
		}
	})
	// F-C5: cron_cancel stops a running turn as well as future
	// runs — the scheduler's StopJob cancels exactly the running
	// job's turn context, never a user turn in the same chat.
	tools.SetCronCancelStopJob(a.Tools, cronSched.StopJob)
	// M-J3 fix1: /watch off (and a subject change) stops the
	// in-flight watcher run too, via the same StopJob.
	if ps := a.PlanningStore(); ps != nil {
		ps.SetWatcherStopJob(cronSched.StopJob)
	}
	go cronSched.Run(ctx)
	fmt.Fprintln(os.Stderr, "oriond: cron scheduler started (jobs in <dataDir>/chats/<id>/cron.json, times UTC)")
	// M-F9: pending approval/question cards persist across a
	// restart (pending-cards.json) and are restored until their
	// original expiry — note it at startup, so a tap on a
	// pre-restart card resolving as recorded-not-delivered (the
	// waiting turn died with the old process; approving does not
	// run the tool) is expected, not mysterious. (The F-A20-9
	// line this replaces claimed cards were void on restart.)
	fmt.Fprintf(os.Stderr, "oriond: note: pending approval/question cards from before this restart are restored until they expire; tapping one records the decision but does not run the tool or deliver the answer — re-send the request to run it\n")

	// Daily budget threshold alert (F-A18-11, rc24): when a
	// chat's usage today reaches the configured threshold, the
	// owner (ResolveOwnerID) is notified once for
	// the day. The App decides when an alert fires and formats
	// it; this closure only delivers it through the gateway.
	// With no owner configured there is nobody to notify, so
	// the delivery fails with ErrBudgetAlertNoOwner (F-A19-6):
	// the App logs it once per chat and does not retry it,
	// instead of silently dropping the alert.
	a.SetBudgetAlertNotifier(func(ctx context.Context, chatID int64, text string) error {
		if ownerID == 0 {
			return fmt.Errorf("oriond: %w", app.ErrBudgetAlertNoOwner)
		}
		return gw.SendMessage(ctx, ownerID, text)
	})

	allowed := make(map[int64]bool, len(a.Config.TelegramAllowedChats)+1)
	for _, id := range a.Config.TelegramAllowedChats {
		allowed[id] = true
	}
	if ownerID != 0 {
		// Explicit owner may not be listed; Whoami must still
		// report them allowlisted (the gateway lets them in).
		allowed[ownerID] = true
	}
	retry := func(ctx context.Context, chatID int64) (string, *core.TurnStats, error) {
		last := store.Get(chatID).LastUserInput
		if last == "" {
			return "", nil, errors.New("nothing to retry yet — send a message first")
		}
		return runTurn(a, store, ctx, chatID, last, nil, nil)
	}
	env := buildCommandEnv(a, store, username, allowed, ownerID, restart, retry)
	// /restart confirms its own update (decided + persisted)
	// through the gateway before triggering the restart, so it
	// cannot replay into a second restart.
	env.ConfirmCurrentUpdate = gw.ConfirmCurrentUpdate
	// Model picker (button switching): tap provider -> tap model
	// -> cost-confirm. The picker is stateless (the route and the
	// requester travel in callback_data), so a duplicate prefix
	// fails the daemon loudly at startup, like WireTelegram above.
	// /model with no arguments sends it via env.ShowModelPicker;
	// the text command keeps working typed.
	costTable := cost.DefaultTable()
	picker := messaging.NewModelPicker(messaging.ModelPickerDeps{
		ModelInfo: a.ModelInfoForChat,
		ModelsFor: func(provider string) []string { return costTable.Models(provider) },
		// ConfiguredModel resolves the entry case-insensitively:
		// the picker asks for the lowercase name
		// ConfiguredProviderNames listed, but the config file may
		// spell the key "Custom"/"OpenAI".
		ConfiguredModel: func(provider string) (string, bool) {
			if a.Config == nil {
				return "", false
			}
			return a.Config.ConfiguredModel(provider)
		},
		Detail: a.ModelDetail,
		CostWarning: func(chatID int64, route string) (string, error) {
			return modelCostWarningForChat(a, chatID, route)
		},
		Switch: a.SwitchProviderForChat,
		Reset:  a.ClearProviderOverrideForChat,
	}, ownerID, "oriond")
	if err := gw.RegisterCallbackHandler(picker.CallbackPrefix(), picker); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// M-I3 review loop: proposal approve/deny cards + nightly
	// trigger, only when background_review is enabled (default
	// OFF, owner enable decision) and an owner chat is known.
	if _, err := app.WireReviewCards(ctx, a, gw, ownerID); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	// /location: the shared origin store + the native
	// request-location keyboard (telegram_location.go).
	env.Origins = a.Origins
	env.RequestLocation = gw.SendLocationRequest
	// /access card (owner order 2026-12-16): Default/Full buttons.
	// Tap persists access_mode then uses the existing restart path.
	accessCard := messaging.NewAccessCard(messaging.AccessCardDeps{
		Current: func() accessmode.Mode { return a.Config.AccessMode.Normalize() },
		Set: func(mode accessmode.Mode) error {
			path, err := config.DefaultPath()
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			cfg.AccessMode = mode
			if err := cfg.Save(path); err != nil {
				return err
			}
			// P0-9 (r216): do NOT write a.Config.AccessMode
			// here. The running registry/gate keep enforcing
			// the loaded mode until the restart below
			// reloads config; mutating live config made
			// /access status show the new mode early, raced
			// concurrent readers, and could half-apply via
			// a gate rebuild. The card tracks pending
			// separately; Current stays effective.
			return nil
		},
		Restart: restart,
	}, ownerID)
	if err := gw.RegisterCallbackHandler(accessCard.CallbackPrefix(), accessCard); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
		return 1
	}
	gw.SetAccessCardFor(func(ctx context.Context, chatID, senderID int64) error {
		return accessCard.Show(ctx, gw, chatID, senderID)
	})
	env.ShowAccessCard = func(ctx context.Context, chatID int64) error {
		senderID, _ := messaging.SenderIDFromContext(ctx)
		return accessCard.Show(ctx, gw, chatID, senderID)
	}
	env.ShowModelPicker = func(ctx context.Context, chatID int64) error {
		senderID, _ := messaging.SenderIDFromContext(ctx)
		return picker.Show(ctx, gw, chatID, senderID)
	}
	registry := messaging.DefaultRegistry(env)
	// Group addressing (M-J5): /cmd@OtherBot is not ours to run.
	registry.SetBotUsername(username)
	// A menu failure must not kill the daemon: log and keep polling.
	if err := gw.SetMyCommands(ctx, registry.BotCommands()); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: warning: setMyCommands failed (the / menu will be stale): %v\n", err)
	}
	turnFn := buildTurnHandler(a, store, registry, env, ownerID, username)
	// Busy-input hooks (see internal/messaging/busy.go): the
	// gateway reads the chat's mode from the session store,
	// degrades an interrupt to queue while a plan decision is
	// pending, and steers through the app. The plan probe calls
	// PlanModeBlocks on a destructive tool name ("shell_exec"):
	// resolveBucket reads the chat from the approval context,
	// so the probe ctx carries this chat and no sender. All
	// four hooks are installed before PollStream starts.
	gw.SetBusyModeFor(func(chatID int64) messaging.BusyMode { return store.BusyMode(chatID) })
	// Voice replies (M-J2): the gateway speaks a voice-origin
	// turn's reply only when the chat's /voice toggle is on;
	// the synthesizer itself stays gated by config
	// text_to_speech.enabled (default OFF).
	gw.SetVoiceReplyFor(store.VoiceReply)
	speechSynth := a.SpeechSynthesizer()
	gw.SetVoiceSynthesizer(speechSynth.Synthesize, speechSynth.Enabled)
	gw.SetPlanPendingFor(func(chatID int64) bool {
		ctx := permissions.WithApprovalContext(context.Background(), chatID, 0)
		blocked, _ := a.Tools.PlanModeBlocks(ctx, "shell_exec")
		return blocked
	})
	gw.SetSteerFor(func(chatID int64, text string, updateID int64) bool {
		return a.SteerTurn(chatID, text, updateID)
	})
	gw.SetSteerLeftoversFor(a.DrainSteeredLeftovers)
	// S3c: idle handoff auto-turn — a subagent that finishes for an idle
	// chat triggers ONE automatic turn (silent reply) that reads the S3b
	// handoff digest; a busy chat / queued owner message is skipped.
	if runner := daemonAutoHandoff(a, gw); runner != nil && a.Subagents != nil {
		a.Subagents.SetOnFinish(runner.onFinish)
	}

	// Discord channel (M-E1, P2-13): opt-in, OFF unless
	// discord.enabled. It serves the SAME turnFn as Telegram, so
	// slash commands, per-session isolation, the daily budget
	// and the approval gate are one path, not a parallel one.
	// A Discord failure (bad token, disallowed intent) is logged
	// loudly but never kills the daemon: Telegram is primary and
	// must keep serving while the owner fixes Discord config.
	// Config validation has already refused enabled-without-token
	// and enabled-with-empty-allowlist at load.
	if ds := a.Config.DiscordSettings(); ds.Enabled {
		discordOpts := []messaging.DiscordOption{
			// Through the app logger: stderr/journald plus the
			// error-log tee (M-F8 review P2-2).
			messaging.WithDiscordLogger(a.Logf),
			messaging.WithDiscordOriginStore(a.Origins),
		}
		if base := os.Getenv("ORION_DISCORD_API_BASE_URL"); base != "" {
			discordOpts = append(discordOpts, messaging.WithDiscordRESTBaseURL(base))
		}
		if gwURL := os.Getenv("ORION_DISCORD_GATEWAY_URL"); gwURL != "" {
			discordOpts = append(discordOpts, messaging.WithDiscordGatewayURL(gwURL))
		}
		discordGW, derr := messaging.NewDiscordGateway(messaging.DiscordConfig{
			Token:             ds.Token,
			AllowedUserIDs:    ds.AllowedUserIDs,
			AllowedChannelIDs: ds.AllowedChannelIDs,
		}, discordOpts...)
		if derr != nil {
			fmt.Fprintf(os.Stderr, "oriond: discord disabled by wiring error: %v\n", derr)
		} else {
			fmt.Fprintf(os.Stderr, "oriond: discord channel enabled (%d allowlisted user(s), %d allowlisted channel(s); guild messages need an @mention)\n",
				len(ds.AllowedUserIDs), len(ds.AllowedChannelIDs))
			go func() {
				if err := discordGW.Run(ctx, turnFn); err != nil {
					fmt.Fprintf(os.Stderr, "oriond: discord channel stopped: %v (Telegram polling continues)\n", err)
				}
			}()
		}
	}

	// M-G3: in-daemon health supervisor (poll-stall escalation:
	// rebuild -> notify -> restart) + crash-loop streak clearing.
	go healthSupervisor(ctx, gw, a.Config.DataDir, ownerID, daemonStart, stallRestart)

	pollErr := make(chan error, 1)
	go func() { pollErr <- gw.PollStream(ctx, turnFn) }()
	// F16: one shutdown sequence for poll exit, signal and restart.
	shutdown := daemonShutdown{
		cancel:          cancel,
		pollErr:         pollErr,
		drain:           a.Drain,
		waitTurns:       gw.WaitTurns,
		timeout:         drainTimeout,
		pollJoinTimeout: pollJoinBound,
	}
	// Loop, not a single select: a restart whose preparation
	// fails keeps the daemon running (below) and returns here
	// to keep polling.
	for {
		select {
		case err := <-pollErr:
			// Capture before shutdown cancels ctx itself:
			// PollStream also returns nil when ctx is cancelled,
			// and that can win this select over ctx.Done — a
			// signal shutdown that lands here is still a clean
			// stop and must mark clean restart (r243). A
			// spontaneous clean poll exit (ctx live) does NOT
			// mark — rapid restarts after it keep counting.
			signalled := ctx.Err() != nil
			if err != nil {
				fmt.Fprintf(os.Stderr, "oriond: %v\n", err)
				fmt.Fprintf(os.Stderr, "oriond: telegram poll health: %s\n", gw.PollHealth())
			}
			// F16: poll exiting first must not skip Drain and
			// WaitTurns — in-flight turns still have to wind
			// down and persist their tails before the deferred
			// store save / app Close run.
			if !shutdown.run(true) {
				fmt.Fprintf(os.Stderr, "oriond: poll exit: some turns had not wound down after %s; exiting anyway (their replies are lost)\n", drainTimeout)
			}
			if err != nil {
				return 1
			}
			if signalled {
				markCleanShutdown(a.Config.DataDir)
			}
			return 0
		case <-restartCh:
			// M-G3 fix round 1 (P2-4) + F16: restart preparation
			// (decide + preflight) runs BEFORE any teardown. If
			// the binary was deleted since start, exec would fail
			// after cancel/close and strand an unsupervised
			// daemon; instead keep running, tell the owner, and
			// keep polling — nothing is cancelled or drained.
			action, reason, perr := prepareRestart(supervised, os.Getenv, mustExecutable(), preflightExecutable)
			if perr != nil {
				fmt.Fprintf(os.Stderr, "oriond: WARNING: restart preflight failed (%v); NOT restarting — daemon keeps running. Restore the binary at %s, then /restart again.\n", perr, mustExecutable())
				cleanRestart.Store(false)
				if ownerID != 0 {
					notifyOwner(ctx, gw, ownerID, fmt.Sprintf("⚠️ Orion restart aborted: the daemon binary cannot be re-exec'd (%v). I am still running on the old image; restore the binary and send /restart again.", perr))
				}
				continue
			}
			// Operator /restart does not count toward the crash-loop
			// streak (stall restart does not set cleanRestart).
			if cleanRestart.Load() {
				if err := selfheal.MarkCleanRestart(filepath.Join(a.Config.DataDir, crashStateFileName), time.Now()); err != nil {
					fmt.Fprintf(os.Stderr, "oriond: warning: mark clean restart: %v\n", err)
				}
			}
			// F16: preparation succeeded, so stop new work first —
			// shutdown cancels ctx and joins the poll loop before
			// draining, instead of draining while new turns could
			// still be dispatched. F-A17-17 honest language: Drain
			// only waits for the cancelled turns to wind down and
			// finish writing state; it does not let them finish
			// replying. WaitTurns then joins the handle tails
			// (offset/inbox/turn-job persistence) under the same
			// deadline, so no writer races exit/re-exec
			// (pollerlock855).
			fmt.Fprintf(os.Stderr, "oriond: restart requested; waiting up to %s for cancelled in-flight turns to wind down...\n", drainTimeout)
			if !shutdown.run(false) {
				fmt.Fprintf(os.Stderr, "oriond: restart: some turns had not wound down after %s; exiting anyway (their replies are lost)\n", drainTimeout)
			}
			// F-A17-2 (conformed by M-B2b): /restart exits 42
			// (exitRestartRequested), NOT 0. The shipped unit
			// (deploy/systemd/orion.service) restarts it with
			// Restart=always + SuccessExitStatus=42 + RestartSec=5s.
			// The winning policy was decided on the M-B2 reviewer's
			// §3c evidence: the retired legacy policy also restarted
			// on exit 42, but it did NOT restart on a clean signal —
			// a SIGTERM kill left the bot down — while Restart=always
			// restarts on any exit, and the kill test observed
			// NRestarts=1 live. For an always-up daemon, restarting
			// on a spontaneous clean exit is the safer failure mode.
			// The burst is 12-in-60s either way
			// (StartLimitIntervalSec=60s / StartLimitBurst=12), and
			// /restart cycles are operator-paced, so /restart cannot
			// "burn the burst" — the old rc23 reasoning that
			// Restart=always let /restart burn the last restart the
			// burst allowed was wrong and is corrected here. No claim
			// is made about SuccessExitStatus and burst counting:
			// whether listing 42 as a success exit keeps /restart
			// cycles out of the failure rate limit is UNVERIFIED
			// (M-B2 review), so it is not asserted as fact.
			// Rejected: (b) StartLimitIntervalSec 600s — a rapid loop
			// trips 12-in-600s exactly as it trips 12-in-60s (12
			// starts in ~60s either way), so it adds no self-recovery
			// and only makes slow loops strand sooner; (c) a startup
			// pre-flight check — the daemon already fails fast at
			// startup (config validate, getMe) and a check cannot
			// distinguish a transient from a deterministic fault
			// without error classification, so it duplicates the
			// existing failures without fixing the classification.
			// M-G3: with no supervisor, exit 42 strands the daemon
			// (2026-12-12 12:06). Re-exec in place instead. Polling
			// is already cancelled and joined by shutdown above
			// (no getUpdates in flight overlaps the new image);
			// flush sessions/app state (defers do not run across
			// exec), then exec with the instance flock inherited —
			// held continuously, so exactly one poller throughout.
			// The /restart update was already confirmed+persisted
			// before the restart signal, so it cannot replay.
			if action == selfheal.ActionReexec {
				fmt.Fprintf(os.Stderr, "oriond: restart via re-exec (%s)\n", reason)
				if err := store.Save(); err != nil {
					fmt.Fprintf(os.Stderr, "oriond: save sessions before re-exec: %v\n", err)
				}
				if dbg != nil {
					dbg.Close()
				}
				if controlUI != nil {
					controlUI.Close()
				}
				_ = a.Close()
				if err := reexecSelf(lockFile); err != nil {
					fmt.Fprintf(os.Stderr, "oriond: re-exec failed: %v; exiting %d for any supervisor/watchdog\n", err, exitRestartRequested)
					return exitRestartRequested
				}
				return exitRestartRequested // unreachable: exec replaces the image
			} else {
				fmt.Fprintf(os.Stderr, "oriond: restart via exit %d (%s)\n", exitRestartRequested, reason)
			}
			// Unit lines (deploy/systemd/orion.service):
			//   [Service]
			//   Restart=always
			//   RestartSec=5s
			//   SuccessExitStatus=42
			// ([Unit] StartLimitIntervalSec=60s / StartLimitBurst=12
			// unchanged.) Without a supervisor the daemon simply exits
			// 42 and must be started manually — see /restart's reply
			// and ARCHITECTURE.md.
			return exitRestartRequested
		case <-ctx.Done():
			// SIGINT/SIGTERM: let in-flight turns unwind and persist
			// before Close saves and closes the memory store — the
			// /restart path drains the same way. Exiting immediately
			// could close the store under a turn that is still
			// recording its last step. Turns are already cancelled
			// (their contexts derive from ctx), so this is prompt
			// unless a run is stuck in a non-cancellable operation;
			// the drainTimeout bound keeps shutdown from hanging either way.
			// F-A16-5: log which signal stopped the daemon, so the
			// log can tell a stop from a crash after the fact.
			// signalName spells it "SIGTERM", not the os.Signal
			// String() "terminated" — the log must be readable.
			sigName := "signal"
			select {
			case sig := <-shutdownSig:
				sigName = signalName(sig)
			default:
			}
			fmt.Fprintf(os.Stderr, "oriond: shutting down on %s...\n", sigName)
			// F16: same shutdown sequence as poll exit and
			// restart — ctx is already cancelled by the signal,
			// shutdown joins the poll loop, then Drain+WaitTurns
			// under the drainTimeout bound (F-A17-17: Drain only
			// waits for cancelled turns to wind down; their
			// replies are already lost).
			if !shutdown.run(false) {
				fmt.Fprintf(os.Stderr, "oriond: shutdown: some turns had not wound down after %s; exiting anyway (their replies are lost)\n", drainTimeout)
			}
			// r243: a clean signal shutdown (deploy/operator
			// stop) is a deliberate exit — mark it so the next
			// boot does not count toward the crash-loop streak.
			// Marked after Drain so the marker means shutdown
			// actually completed, not merely that a signal
			// arrived.
			markCleanShutdown(a.Config.DataDir)
			fmt.Fprintln(os.Stderr, "oriond: shutdown complete")
			return 0
		}
	}
}

// mustExecutable returns the running binary's path, or "" when it
// cannot be resolved (DecideRestart then refuses re-exec).
func mustExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}

// signalName spells a shutdown signal the way an operator reads
// it ("SIGTERM", "SIGINT"): os.Signal's String() says "terminated"
// / "interrupt", which in a log reads like a crash description,
// not a signal name. Unknown signals fall back to String().
func signalName(sig os.Signal) string {
	switch sig {
	case os.Interrupt:
		return "SIGINT"
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGHUP:
		return "SIGHUP"
	default:
		return sig.String()
	}
}

// errAlreadyRunning marks an instance-lock failure caused by
// another live instance (not a permissions or missing-dir failure):
// the --restore path uses errors.Is on it to tell the operator to
// stop the daemon first instead of reporting a generic lock error.
// The wrapped message keeps the exact "already running" wording
// the F-A17-3 tests assert on.
var errAlreadyRunning = errors.New("another oriond instance is already running")

// acquireInstanceLock takes an exclusive, non-blocking flock on
// <dataDir>/oriond.lock (F-A17-3). The returned file must stay open
// for the life of the process: closing it releases the lock. A second
// instance gets an error naming the lock, so the caller can refuse to
// start with exit 2. A lock failure that is not "already locked"
// (permissions, missing dir) is a different error, so it is never
// misreported as a second instance.
func acquireInstanceLock(dataDir string) (*os.File, error) {
	if dataDir == "" {
		return nil, errors.New("oriond: cannot take the instance lock: data dir is empty")
	}
	path := filepath.Join(dataDir, "oriond.lock")
	// statecap22 r271: O_NOFOLLOW + regular-only (see filelock).
	// A plant is refused here, never as errAlreadyRunning.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("oriond: open instance lock %q: %w", path, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("oriond: instance lock %q is not a regular file; refusing", path)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("oriond: %w (instance lock %q is held); refusing to start a second poller", errAlreadyRunning, path)
		}
		return nil, fmt.Errorf("oriond: lock instance lock %q: %w", path, err)
	}
	return f, nil
}

// refreshInstanceLock re-establishes the instance lock on the current
// lock file after a restore (F-A18-2, corrected F-A19-5): Restore
// never replaces oriond.lock — backup.Restore skips it in both the
// verify and the copy loops, so a snapshot's lock file (if one is
// present at all) is never copied over the live one. The premise
// this comment used to state — that a snapshot carries its own
// lock and Restore copies it via temp file + rename — was false.
// The refresh stays as a defensive guard: if the lock file was
// replaced by anything else between the lock and the restore (an
// operator, or another process), flock follows the inode, not the
// path, so the caller would hold a lock on a file nobody else
// opens, and a daemon starting then could poll alongside the
// restore. When the path still points at the locked file this
// returns f unchanged; when it was replaced it closes f and takes
// the lock on the current file. An error means another process took
// the new file's lock mid-restore: f is already closed then, and
// the caller must not pretend the lock is still held.
func refreshInstanceLock(f *os.File, dataDir string) (*os.File, error) {
	if !instanceLockReplaced(f, dataDir) {
		return f, nil
	}
	_ = f.Close()
	return acquireInstanceLock(dataDir)
}

// instanceLockReplaced reports whether <dataDir>/oriond.lock is no
// longer the file f locks (replaced, deleted, or unreadable —
// conservative: any doubt counts as replaced, so the caller re-takes
// the lock on the current path instead of holding a stale one).
func instanceLockReplaced(f *os.File, dataDir string) bool {
	oldStat, err := f.Stat()
	if err != nil {
		return true
	}
	newStat, err := os.Stat(filepath.Join(dataDir, "oriond.lock"))
	if err != nil {
		return true
	}
	oldSys, ok := oldStat.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	newSys, ok := newStat.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	// Device AND inode: inode numbers collide across
	// filesystems, and adopting/keeping a foreign file would
	// leave the real lock untaken.
	return oldSys.Dev != newSys.Dev || oldSys.Ino != newSys.Ino
}

// maxAllowAllStateBytes caps the allow-all deadline read
// (statecap10 r258), matching the gateway reader twin capped in
// statecap-240: the legitimate file is one RFC3339Nano line.
const maxAllowAllStateBytes = 4 << 10

// readAllowAllState reads the deadline file capped, refusing a
// symlinked or non-regular file: plain os.ReadFile blocked
// forever on a FIFO allow-all-until in a restored snapshot,
// hanging the restore instead of the fail-closed leave-alone
// below (the gateway leg refuses the same file, so the window
// stays shut). O_NONBLOCK makes the FIFO open return so the
// fstat refusal can fire.
func readAllowAllState(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("allow-all state %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAllowAllStateBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxAllowAllStateBytes {
		return nil, fmt.Errorf("allow-all state %q is over the %d byte cap; refusing to load", path, maxAllowAllStateBytes)
	}
	return data, nil
}

// neutralizeRestoredAllowAll closes a resurrected allow-all window
// after a restore (F-A18-2 bonus): a snapshot taken while the
// allow-all opt-in window was open contains <dataDir>/allow-all-until
// with a future deadline, and restoring it would reopen the bot to
// every chat on the next start — even if the operator has since
// closed the window or set an allowlist. A future deadline is
// overwritten with a past one, so the next start fails closed
// (the gateway refuses all chats until telegram_allowed_chats is
// set; deleting the file starts a fresh window — the same semantics
// as a corrupt state file). A missing, past, or unreadable deadline
// is left alone: missing means no window was open, past is already
// shut, and unreadable already fails closed at the gateway. It
// reports whether it closed a window; a write failure is returned
// so the caller can warn (the restore itself already succeeded).
func neutralizeRestoredAllowAll(dataDir string) (bool, error) {
	path := filepath.Join(dataDir, messaging.AllowAllStateFileName)
	raw, err := readAllowAllState(path)
	if err != nil {
		return false, nil
	}
	deadline, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw)))
	if err != nil {
		return false, nil
	}
	if !deadline.After(time.Now()) {
		return false, nil
	}
	expired := time.Now().Add(-time.Minute).Format(time.RFC3339Nano)
	if err := writeAllowAllState(path, []byte(expired+"\n")); err != nil {
		return false, err
	}
	return true, nil
}

// writeAllowAllState writes data to path (0600), refusing a planted entry:
// statecap27 — plain os.WriteFile follows a symlink (truncating
// its target, creating a dangling link's target) and blocks
// forever on a FIFO. O_NOFOLLOW refuses links at open,
// O_NONBLOCK makes a FIFO open return so the regular-only
// fstat refusal can fire; the plant is never unlinked. A
// regular file is truncated and overwritten exactly as
// os.WriteFile did.
//
// allowdir1281: that guarded only the final file — a planted
// symlink at the parent dir (cfg.DataDir, the only caller's
// dir) resolved the truncate into the link target, outside the
// intended dir. Refuse a symlinked or non-directory parent
// (Lstat: IsDir is false for a link) and open through
// os.OpenRoot so a post-check swap cannot escape either; the
// in-place truncate, flags and 0600 are unchanged (deliberately
// not temp+rename: a planted target link is refused, never
// replaced). No MkdirAll: an absent dir keeps today's error.
// The refusal surfaces through neutralizeRestoredAllowAll as a
// restore warning, never a failed restore; a legitimately
// symlinked data dir now warns instead of closing the window
// in its target, while a symlinked ancestor still works.
func writeAllowAllState(path string, data []byte) error {
	dir := filepath.Dir(path)
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("allow-all state dir %q is not a directory; refusing to write", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Base(path), os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	info, err = f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return fmt.Errorf("allow-all state %q is not a regular file; refusing to write", path)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// buildApprovalGate wires the permission gate for the daemon
// through the shared constructor (app.NewPermissionGate, F-A7-P2-2)
// with the shared Telegram prompter and expiry hook from
// internal/messaging — the same wiring `orion daemon` and `orion
// telegram poll` get from wireGate. It returns the gate and the
// card tracker; the callback handler is installed by the caller
// (run installs it right after; tests may install their own
// logging wrapper instead). A nil gate is never returned on
// success. Extracted from run() so the live-shape tests exercise
// exactly the daemon's wiring, not a copy of it.
func buildApprovalGate(a *app.App, gw *messaging.TelegramGateway, ownerID int64) (*permissions.Gate, *messaging.ApprovalCards, error) {
	cards := messaging.NewApprovalCards()
	// Routed prompter/expiry (M-E1): Discord-origin approval
	// cards go to the owner's Telegram chat; Telegram-origin
	// cards are unchanged. See messaging.ApprovalPrompterRouted.
	gate, err := a.NewPermissionGate(messaging.ApprovalPrompterRouted(gw, cards, ownerID, "oriond"))
	if err != nil {
		return nil, nil, err
	}
	messaging.InstallApprovalExpiryRouted(gate, gw, cards, ownerID, "oriond")
	return gate, cards, nil
}

// runAgentTurn runs one agent turn for a chat and returns the raw
// reply, stats and error (F-C24): the shared core of runTurn and
// runScheduledTurn, so the two paths cannot drift apart. It builds
// the run context — the turn runs on the CHAT's agent (P1-O3) with
// the approval context the permission gate reads (P1-O2): the chat
// the prompt goes to, and the sender who may answer it (P1-O4) —
// registers the turn's cancel function so /stop can cancel it
// (the wrapped ctx is also the registered one, so /stop cancels
// exactly this turn), and runs HandleStreamForChatWithImages.
// images carries any photo attached to the triggering message
// (nil for a text-only turn — scheduled turns never carry photos).
// A scheduled turn passes unattended=true: the gate then IGNORES
// persisted "always allow" rules and denies gated tools promptly
// (F-C3) — interactive turns never carry that marker. Callers
// classify the error themselves (budget refusal, cancellation,
// other) and record token usage in the session as their path
// requires: this helper records nothing, so a budget refusal keeps
// each caller's treatment (runTurn drops the usage,
// runScheduledTurn records it — see F-C7).
func runAgentTurn(a *app.App, ctx context.Context, chatID, senderID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent), unattended bool) (string, *core.TurnStats, error) {
	return runAgentTurnPinned(a, ctx, chatID, senderID, text, images, emit, unattended, "", "")
}

// runAgentTurnPinned is runAgentTurn with an optional per-turn
// provider/model pin (M-E5 cron override): a non-empty provider
// runs the turn pinned to provider/model through
// HandleStreamForChatWithProviderOverride (no fallback chain, chat
// route restored after); empty is the chat's effective route.
func runAgentTurnPinned(a *app.App, ctx context.Context, chatID, senderID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent), unattended bool, provider, modelName string) (string, *core.TurnStats, error) {
	if a == nil {
		return "", nil, errors.New("oriond: app is nil")
	}
	runCtx, cancel := context.WithCancel(ctx)
	runCtx = permissions.WithApprovalContext(runCtx, chatID, senderID)
	if unattended {
		runCtx = permissions.WithUnattendedContext(runCtx)
	}
	registered := a.RegisterRun(chatID, runCtx, cancel)
	if registered {
		defer a.UnregisterRun(chatID, runCtx)
	}
	defer cancel()
	if provider != "" {
		return a.HandleStreamForChatWithProviderOverride(runCtx, chatID, text, emit, provider, modelName)
	}
	return a.HandleStreamForChatWithImages(runCtx, chatID, text, images, emit)
}

// runTurn runs one real agent turn for a chat: it records the input
// for /retry, runs the turn through runAgentTurn (the emit is the
// terminal-card feed), and records the turn's token usage in the
// session — including on error, since a failed turn still consumed
// tokens. images carries any photo attached to the triggering
// message (nil for a text-only turn); a /retry replays text only,
// so it passes nil.
func runTurn(a *app.App, store *messaging.SessionStore, ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
	if a == nil {
		return "", nil, errors.New("oriond: app is nil")
	}
	senderID, _ := messaging.SenderIDFromContext(ctx)
	if store != nil {
		store.SetLastInput(chatID, text)
	}
	// P2-O9 per-chat daily token budget: enforced inside
	// HandleStreamForChat (app.runChatTurn) — the single enforcement
	// point every channel shares, so the check and the post-turn
	// record cannot drift apart or double-count. A budget refusal
	// arrives here as an error wrapping budget.ErrBudgetExceeded
	// and is returned as a plain reply (not a "Sorry, I hit an
	// error" handler error): the turn was refused on purpose, and
	// the message names the usage, the limit and the budget-midnight
	// reset.
	reply, stats, err := runAgentTurn(a, ctx, chatID, senderID, text, images, emit, false)
	if err != nil && errors.Is(err, budget.ErrBudgetExceeded) {
		return fmt.Sprintf("⏸ Daily token budget reached for this chat: %v", err), nil, nil
	}
	if stats != nil && store != nil {
		// Best effort: a failed usage write must never fail the
		// turn that just completed. (The budget record itself
		// already happened inside HandleStreamForChat.)
		_ = store.AddUsage(chatID, stats.Tokens)
	}
	if err != nil {
		return "", nil, err
	}
	return reply, stats, nil
}

// runScheduledTurn runs one scheduled cron job as a real agent
// turn for its chat, and delivers the reply to that chat. It
// shares runAgentTurn with runTurn (F-C24); the scheduled path's
// outcome handling differs deliberately:
//
//   - It does NOT record the prompt as the chat's last input:
//     /retry is for the user's last message, and a scheduled
//     prompt must never hijack it.
//   - The turn is UNATTENDED (F-C3): the approval context carries
//     the JOB's requester (the user who scheduled it), but the
//     turn is marked unattended, so the gate IGNORES persisted
//     "always allow" rules and denies every gated tool promptly
//     instead of prompting — nobody is present to approve, and
//     an unanswered approval must not burn the 90s gate window
//     per call. A scheduled turn in which EVERY tool call was
//     gate-denied returns an error (after delivering the reply,
//     so the chat still sees what was denied) so the scheduler
//     counts it toward the job's consecutive failures and backs
//     off / disables the job (F-C8) instead of recording "ok"
//     for a turn that accomplished nothing.
//   - A turn refused for the chat's daily token budget (F-C7)
//     is a third outcome: the chat gets the budget notice at
//     most ONCE per job per day (whether one already went out
//     today is read back from the job's stored last_result, so
//     the throttle survives a restart), and the turn returns an
//     error wrapping tools.ErrBudgetExceeded so the scheduler
//     records last_result "budget-exceeded", leaves
//     ConsecutiveFailures alone, and advances NextRun past the
//     budget-midnight reset instead of the next cron slot — never
//     "ok", never a failure, never a minutely re-fire until
//     midnight. The budget branch returns before the all-denied
//     check below: a budget refusal is not a gate-denial
//     outcome, even when the aborted turn happened to deny every
//     tool call it attempted (a mid-turn abort can carry such
//     stats; a pre-flight refusal carries nil stats and zero
//     tool calls, which is not all-denied either).
//
// The turn's token usage is recorded in the session like a user
// turn's. A failed turn notifies the chat (best effort) and
// returns the error so the scheduler can back off / disable the
// job. A send failure after a successful turn is logged, not
// returned as a job failure: the turn ran, and a transport
// problem must not disable a healthy job.
func runScheduledTurn(a *app.App, store *messaging.SessionStore, gw *messaging.TelegramGateway, ctx context.Context, job tools.CronJob) (string, error) {
	if a == nil {
		return "", errors.New("oriond: app is nil")
	}
	// M-J3: an owner-opt-in watcher preset runs through
	// runWatcherTurn (daemon-side fetch, change-only send,
	// per-watcher budget, audit) under the same outcome
	// contract as an ordinary scheduled job.
	if job.Watcher != nil {
		return runWatcherTurn(a, store, gw, ctx, job)
	}
	// runAgentTurn builds the run context (approval context,
	// unattended marker F-C3, RegisterRun for /stop), then runs
	// HandleStreamForChatWithImages — the same pipeline as a user
	// message, so the two paths cannot drift apart. The context
	// is also wrapped with tools.WithUnattendedTurn so Gate.Check
	// denies any prompt-required action instead of asking
	// (screenshot §5.3): a scheduled turn runs with nobody
	// present to approve or to click a portal dialog, so
	// computer-use stays off in unattended turns (plan §11.3).
	// WithCancel inside runAgentTurn preserves the marker.
	// M-E5: a job with a provider/model override runs pinned to it
	// (validated at schedule time; no fallback chain; the chat's
	// interactive route is restored after the turn). A job without
	// one runs on the chat's effective route, as before.
	reply, stats, err := runAgentTurnPinned(a, tools.WithUnattendedTurn(ctx), job.ChatID, job.Requester, job.Prompt, nil, nil, true, job.Provider, job.Model)
	if err != nil && errors.Is(err, budget.ErrBudgetExceeded) {
		// F-C7: the chat is over its daily token budget. This
		// is NOT an "ok" run: the usage is still recorded (a
		// mid-turn abort spent tokens before it was refused),
		// the budget notice goes out at most once per job per
		// day (see budgetNoticeAlreadySentToday), and the turn
		// returns the typed budget signal — not a reply, not a
		// generic failure — so the scheduler records
		// last_result "budget-exceeded", leaves
		// ConsecutiveFailures alone, and advances NextRun past
		// the budget-midnight reset. This returns before the
		// all-denied check below, so a budget refusal is never
		// counted as all-denied (F-C8 stays a separate path).
		if stats != nil && store != nil {
			_ = store.AddUsage(job.ChatID, stats.Tokens)
		}
		if !budgetNoticeAlreadySentToday(job, time.Now(), a.BudgetLocation()) {
			notice := fmt.Sprintf("⏸ Daily token budget reached for this chat: %v", err)
			if sendErr := gw.SendMessage(ctx, job.ChatID, security.RedactSecrets(notice)); sendErr != nil {
				fmt.Fprintf(os.Stderr, "oriond: cron: job %s hit the daily budget but the notice could not be sent to chat %d: %v\n", job.ID, job.ChatID, sendErr)
			}
		}
		return "", fmt.Errorf("%w: %v", tools.ErrBudgetExceeded, err)
	}
	if stats != nil && store != nil {
		_ = store.AddUsage(job.ChatID, stats.Tokens)
	}
	if err != nil {
		// F-C5: a turn cancelled by the owner is a deliberate
		// stop, not a job failure — /stop during the turn, or
		// cron_cancel on the running job, cancels this turn's
		// context, and the agent reports that as a
		// context.Canceled error. No "failed" notice: the stop
		// already told the chat, and a failure notice would be
		// wrong as well as noisy. The scheduler's stopped
		// sentinel records the run as stopped (slot consumed,
		// failure count untouched) instead of counting it
		// toward the 5-strike disable. Any error wrapping
		// context.Canceled becomes the stopped sentinel: the
		// agent only reports Canceled when a turn context was
		// cancelled, and the contexts are cancelled by a stop
		// or by daemon shutdown — a timeout reports
		// DeadlineExceeded, never Canceled. The two are NOT
		// the same outcome: the scheduler tells them apart
		// from the daemon context (F-C19) and records a
		// shutdown as "shutdown", not "stopped by the owner"
		// — same accounting (no failure strike), honest
		// wording, and the outcome is applied best-effort
		// on shutdown, not dropped.
		if errors.Is(err, context.Canceled) {
			return "", tools.ErrCronTurnStopped
		}
		notice := fmt.Sprintf("⏰ Scheduled job %s failed: %v", job.ID, err)
		if sendErr := gw.SendMessage(ctx, job.ChatID, security.RedactSecrets(notice)); sendErr != nil {
			fmt.Fprintf(os.Stderr, "oriond: cron: job %s failed and the failure notice could not be sent to chat %d: %v\n", job.ID, job.ChatID, sendErr)
		}
		return "", err
	}
	text := fmt.Sprintf("⏰ Scheduled job %s:\n\n%s", job.ID, reply)
	if err := gw.SendMessage(ctx, job.ChatID, security.RedactSecrets(text)); err != nil {
		fmt.Fprintf(os.Stderr, "oriond: cron: job %s ran but its reply could not be sent to chat %d: %v\n", job.ID, job.ChatID, err)
	}
	if scheduledTurnAllDenied(stats) {
		// F-C8: the turn ran and its reply was delivered, but
		// every tool call it attempted was denied by the gate
		// — it accomplished nothing. Return an error (without
		// a second "failed" notice: the reply above already
		// explains the denials) so the scheduler counts this
		// run toward the job's consecutive failures instead
		// of recording "ok" and firing the same doomed turn
		// again next cycle.
		return reply, fmt.Errorf("scheduled turn: all %d tool call(s) were denied by the permission gate (unattended turn: persisted allow rules do not apply and nobody is present to approve)", stats.ToolCalls)
	}
	return reply, nil
}

// scheduledTurnAllDenied reports whether a finished scheduled turn
// attempted tool calls and had every one of them denied by the
// permission gate. A turn with no tool calls (a plain-text answer)
// is not all-denied, and a turn where any call ran is not either —
// only a turn that accomplished nothing through tools counts, so
// the scheduler can back off / disable the job (F-C8).
func scheduledTurnAllDenied(stats *core.TurnStats) bool {
	return stats != nil && stats.ToolCalls > 0 && stats.GateDeniedCalls == stats.ToolCalls
}

// budgetNoticeAlreadySentToday reports whether the chat was
// already told about this job's budget exhaustion on the budget
// day `now` falls on in loc (F-C7; F-08: nil loc means UTC). The
// scheduler records a budget-exceeded run in the job's
// LastResult, so a stored "budget-exceeded" outcome from a run
// earlier today means the notice already went out — a second
// firing today stays silent instead of spamming the chat every
// minute until the budget-midnight reset. The signal
// is the persisted LastResult/LastRun pair, so it survives a
// daemon restart: no in-memory flag to lose. A missing or
// unparsable LastRun, or an outcome from another day, means no
// notice today, so the notice goes out. A failed send is not
// distinguishable from a delivered one in the stored state, so a
// send failure may cost the chat that day's notice; the
// LastResult still shows the budget outcome in /cron list.
func budgetNoticeAlreadySentToday(job tools.CronJob, now time.Time, loc *time.Location) bool {
	if !strings.HasPrefix(job.LastResult, tools.CronBudgetExceededResult) {
		return false
	}
	if job.LastRun == "" {
		return false
	}
	last, err := time.Parse(time.RFC3339, job.LastRun)
	if err != nil {
		return false
	}
	if loc == nil {
		loc = time.UTC
	}
	return last.In(loc).Format("2006-01-02") == now.In(loc).Format("2006-01-02")
}

// modelCostWarningForChat resolves route first (an unresolvable
// route is an error, not a warning — the switch would fail with
// the same error) and returns the expensive-switch warning for
// the chat's current route ("" = no warning). Shared by the /model
// text command (via the per-turn env) and the button picker, so
// the cost gate can never drift between them.
func modelCostWarningForChat(a *app.App, chatID int64, route string) (string, error) {
	if a == nil {
		return "", fmt.Errorf("oriond: no app")
	}
	if a.Config != nil {
		if _, _, err := a.Config.ResolveRoute(route); err != nil {
			return "", err
		}
	}
	curProvider, curModel, _ := a.ModelInfoForChat(chatID)
	if warn, msg := a.ExpensiveSwitchWarning(curProvider, curModel, route); warn {
		return msg, nil
	}
	return "", nil
}

// buildTurnHandler builds the PollStream TurnFunc: slash commands are
// dispatched (no agent run, no footer, no usage recorded); paused
// chats answer non-command messages with the paused reply; anything
// else runs the chat's agent with the footer gated on the chat's preference
// (read once at turn start). A turn cancelled by /stop returns no
// reply at all — the /stop command already told the chat — instead
// of a second "Sorry, I hit an error" message.
//
// Per-chat overrides (P1-O3/P1-O4): the shared env holds
// daemon-default fallbacks, but every chat-scoped capability is
// rebound per turn here, so a command can only ever act on the
// caller's chat: /model switches only the caller's provider, /status
// and /memory report the caller's state, /pause pauses only the
// caller's chat. /restart is owner-only and is intercepted here
// before Dispatch — the shared env's Restart cannot refuse (it
// returns nothing), so the check lives at this layer.
func buildTurnHandler(a *app.App, store *messaging.SessionStore, registry *messaging.Registry, env *messaging.CommandEnv, ownerID int64, botUsername string) messaging.TurnFunc {
	return func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		senderID, _ := messaging.SenderIDFromContext(ctx)
		if registry != nil && env != nil {
			// Per-turn copy of the env with this chat's ID: the
			// shared env must never carry mutable per-chat state
			// (PollStream handles chats concurrently).
			turnEnv := *env
			turnEnv.ChatID = chatID
			turnEnv.SwitchProvider = func(name string) error {
				return a.SwitchProviderForChat(chatID, name)
			}
			turnEnv.SwitchProviderOnce = func(route string) error {
				return a.SwitchOnceForChat(chatID, route)
			}
			turnEnv.SwitchProviderGlobal = func(route string) error {
				return a.SwitchProvider(route)
			}
			turnEnv.ResetProvider = func() error {
				return a.ClearProviderOverrideForChat(chatID)
			}
			turnEnv.SwitchCostWarning = func(route string) (string, error) {
				return modelCostWarningForChat(a, chatID, route)
			}
			turnEnv.ModelDetail = a.ModelDetail
			turnEnv.ModelInfo = func() (string, string, []string) {
				return a.ModelInfoForChat(chatID)
			}
			turnEnv.Status = func() string { return a.StatusLineForChat(chatID) }
			turnEnv.MemoryInfo = func() (string, error) { return a.MemorySummaryForChat(chatID) }
			turnEnv.SessionMemory = func(ctx context.Context) (string, error) {
				return a.SessionMemoryTextForChat(ctx, chatID)
			}
			turnEnv.Pause = func(on bool) { _ = store.SetPaused(chatID, on) }
			turnEnv.IsPaused = func() bool { return store.IsPaused(chatID) }
			// /restart is daemon-wide (it restarts the daemon for
			// everyone), so it stays owner-only even though
			// /new and /model are per-chat-safe once isolated:
			// the audit's literal "/new owner-only" suggestion
			// is superseded by isolation (a per-chat /new cannot
			// touch another chat), but nothing isolates a
			// restart. A non-owner is refused with a reply, not
			// a handler error.
			if name, _, ok := messaging.ParseForBot(text, botUsername); ok && name == "restart" {
				if senderID != ownerID {
					return "⛔ /restart is owner-only. Your chat can use every other command, but only the owner can restart the daemon for everyone.", nil, nil
				}
			}
			// Whoami shows the SENDER's role: in a group chat the
			// sender may be the owner even though the chat ID is
			// the group's. (In a private chat the shared env's
			// Whoami already reports owner when chat == owner.)
			if senderID != 0 && senderID == ownerID && senderID != chatID {
				turnEnv.Whoami = func(id int64) string {
					name := botUsername
					if name == "" {
						name = "unknown"
					}
					return fmt.Sprintf("Chat ID: %d\nSender ID: %d\nBot: @%s\nAllowlisted: yes\nRole: owner", id, senderID, name)
				}
			}
			if reply, handled, err := registry.Dispatch(ctx, &turnEnv, text); handled {
				return reply, nil, err
			}
		}
		if store != nil && store.IsPaused(chatID) {
			return "⏸ Orion is paused for this chat. Send /pause off to resume.", nil, nil
		}
		footerOn := true
		if store != nil {
			footerOn = store.Get(chatID).FooterEnabled
		}
		reply, stats, err := runTurn(a, store, ctx, chatID, text, images, emit)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return "", nil, nil
			}
			return "", nil, err
		}
		if !footerOn {
			stats = nil
		}
		return reply, stats, nil
	}
}

// buildCommandEnv wires every CommandEnv field to its real
// implementation. No field is left nil: a command that calls a nil
// field would panic (recovered by PollStream as a handler error),
// and a silently missing capability would be a stub.
//
// Chat-scoped fields (NewSession, Undo, Compress, SaveConversation)
// take the chat ID and call the per-chat App methods directly
// (P1-O3). Fields whose signatures carry no chat ID
// (SwitchProvider, ModelInfo, Status, MemoryInfo, SessionMemory,
// Pause, IsPaused) are wired here to daemon-default fallbacks and
// rebound per turn by buildTurnHandler — a command dispatched
// outside a turn (never in production) sees the daemon default,
// never another chat's state. Pause/IsPaused have no daemon
// default (pause is per chat since P1-O3), so their shared-env
// fallback addresses chat 0 — no real chat — and exists only so
// the field is never nil; buildTurnHandler always rebinds them.
// ownerID is the resolved owner; Whoami reports "owner"
// for it, "admin" for other allowlisted chats.
func buildCommandEnv(a *app.App, store *messaging.SessionStore, botUsername string, allowed map[int64]bool, ownerID int64, restart func(), retry func(context.Context, int64) (string, *core.TurnStats, error)) *messaging.CommandEnv {
	return &messaging.CommandEnv{
		Status: a.StatusLine,
		ModelInfo: func() (string, string, []string) {
			// Configured providers only, like the per-chat
			// ModelInfoForChat: keyless shipped-default
			// spares are not switchable targets.
			if a.Config == nil {
				return a.ProviderName(), a.ActiveModel(), nil
			}
			return a.ProviderName(), a.ActiveModel(), a.Config.ConfiguredProviderNames()
		},
		Limits: func() (int, int) {
			if a.Config == nil {
				return 0, 0
			}
			return a.Config.MaxSteps, a.Config.TimeoutSeconds
		},
		SwitchProvider:       a.SwitchProvider,
		SwitchProviderGlobal: a.SwitchProvider,
		ModelDetail:          a.ModelDetail,
		SwitchCostWarning: func(route string) (string, error) {
			// Global env (chat 0 fallback): the current route
			// is the daemon default; a reset has no chat to
			// act on, so ResetProvider stays nil here.
			if a.Config != nil {
				if _, _, err := a.Config.ResolveRoute(route); err != nil {
					return "", err
				}
			}
			if warn, msg := a.ExpensiveSwitchWarning(a.ProviderName(), a.ActiveModel(), route); warn {
				return msg, nil
			}
			return "", nil
		},
		Usage: func() (int, int) {
			return store.Totals()
		},
		UsageForChat: a.UsageLineForChat,
		// Dead-letter ledger (F-A10-2): the subagent Manager's
		// evicted-never-charged tokens, surfaced in /usage as
		// a daemon-wide line. Nil-safe: a hand-built App with
		// no Manager reports an empty ledger.
		DeadLetter: func() (int, int) {
			if a.Subagents == nil {
				return 0, 0
			}
			return a.Subagents.DeadLetterTokens(), a.Subagents.DeadLetterTasks()
		},
		Session: store.Get,
		NewSession: func(chatID int64) error {
			if err := a.NewSessionForChat(chatID); err != nil {
				return err
			}
			store.Reset(chatID)
			return nil
		},
		StopRun: a.StopRun,
		Undo: func(chatID int64, n int) ([]string, error) {
			undone, err := a.UndoLastTurnsForChat(chatID, n)
			if err != nil {
				return nil, err
			}
			store.PushUndo(chatID, undone...)
			return undone, nil
		},
		Retry:    retry,
		Pause:    func(on bool) { _ = store.SetPaused(0, on) },
		IsPaused: func() bool { return store.IsPaused(0) },
		Agents:   a.AgentsSummary,
		SetTitle: store.SetTitle,
		Compress: func(ctx context.Context, chatID int64, keepRecent int) (int, int, int, error) {
			return a.CompressForChat(ctx, chatID, keepRecent)
		},
		SaveConversation: func(chatID int64) (string, int, error) {
			sess := store.Get(chatID)
			return a.ExportConversation(chatID, sess.Title, sess.TotalTokens, sess.Turns)
		},
		Restart: restart,
		Whoami: func(chatID int64) string {
			role, allowlisted := "user", "no"
			if allowed[chatID] {
				role, allowlisted = "admin", "yes"
			}
			if ownerID != 0 && chatID == ownerID {
				role = "owner"
			}
			name := botUsername
			if name == "" {
				name = "unknown"
			}
			return fmt.Sprintf("Chat ID: %d\nBot: @%s\nAllowlisted: %s\nRole: %s", chatID, name, allowlisted, role)
		},
		SetFooter: store.SetFooter,
		// Busy input (/busy): the mode is per chat and persisted
		// in the session store, like the footer preference.
		BusyMode:    store.BusyMode,
		SetBusyMode: store.SetBusyMode,
		// Voice replies (/voice, M-J2): per-chat toggle in the
		// session store; config TTS state read live so the
		// status never claims synthesis the config disables.
		VoiceReply:    store.VoiceReply,
		SetVoiceReply: store.SetVoiceReply,
		// Proactive watchers (/watch, M-J3): owner-only presets
		// on the planning store, enable/disable audit-logged.
		// Nothing is enabled by wiring this — a watcher exists
		// only after the owner's /watch <preset> on.
		WatcherList: func(chatID int64) ([]tools.CronJob, error) {
			ps := a.PlanningStore()
			if ps == nil {
				return nil, errors.New("watchers unavailable (no planning store)")
			}
			return ps.ListWatchers(context.Background(), chatID)
		},
		WatcherEnable: func(ctx context.Context, chatID, senderID int64, spec tools.WatcherSpec) (tools.CronJob, error) {
			ps := a.PlanningStore()
			if ps == nil {
				return tools.CronJob{}, errors.New("watchers unavailable (no planning store)")
			}
			job, err := ps.EnableWatcher(ctx, chatID, senderID, spec)
			if err == nil {
				auditWatcher(a, "watcher_enabled", job,
					fmt.Sprintf("topic=%q schedule=%q timezone=%q quiet=%s-%s daily_budget=%d",
						job.Watcher.Topic, job.Expression, job.Timezone,
						job.Watcher.QuietStart, job.Watcher.QuietEnd, job.Watcher.MaxTokensPerDay))
			}
			return job, err
		},
		WatcherDisable: func(ctx context.Context, chatID int64, preset string) (bool, error) {
			ps := a.PlanningStore()
			if ps == nil {
				return false, errors.New("watchers unavailable (no planning store)")
			}
			removed, err := ps.DisableWatcher(ctx, chatID, preset)
			if err == nil && removed {
				auditWatcher(a, "watcher_disabled",
					tools.CronJob{ChatID: chatID, Watcher: &tools.WatcherState{Preset: preset}}, "")
			}
			return removed, err
		},
		VoiceTTSStatus: func() (bool, string, string) {
			if a.Config == nil {
				return false, "indic", "female"
			}
			st := a.Config.TextToSpeechSettings()
			return st.Enabled, st.Backend, st.Voice
		},
		MemoryInfo: a.MemorySummary,
		ForgetFact: a.ForgetFact,
		// Memory v2: typed memories, session memory, and the
		// /compress variant that draws on session memory. The App
		// methods degrade gracefully when the typed layer is
		// unavailable (hand-built Apps), so no field is left nil.
		TypedMemories:      a.TypedMemories,
		ForgetTypedMemory:  a.ForgetTypedMemory,
		SaveFeedbackMemory: a.SaveFeedbackMemory,
		SessionMemory:      a.SessionMemoryText,
		CompressWithSessionMemory: func(ctx context.Context, chatID int64, keepRecent int, sessionMemory string) (int, int, int, error) {
			return a.CompressWithSessionMemoryForChat(ctx, chatID, keepRecent, sessionMemory)
		},
		// Per-session transcripts (audit P0 #4): /sessions lists
		// this chat's transcripts, /resume restores one. The
		// messaging-local SessionInfo is a field-for-field copy
		// of session.Info, so no conversion can silently drop a
		// field. Resume also resets the chat's turn bookkeeping
		// (undo stack, last input), which belonged to the
		// previous session's history — exactly as /new does.
		ListSessions: func(chatID int64) ([]messaging.SessionInfo, string, error) {
			infos, current, err := a.ListSessionsForChat(chatID)
			if err != nil {
				return nil, "", err
			}
			out := make([]messaging.SessionInfo, 0, len(infos))
			for _, info := range infos {
				out = append(out, messaging.SessionInfo{
					ID: info.ID, CreatedAt: info.CreatedAt, UpdatedAt: info.UpdatedAt,
					Messages: info.Messages, Summaries: info.Summaries,
					Bytes: info.Bytes, Title: info.Title,
				})
			}
			return out, current, nil
		},
		ResumeSession: func(chatID int64, idOrPrefix string) (string, int, error) {
			id, n, err := a.ResumeSessionForChat(chatID, idOrPrefix)
			if err != nil {
				return "", 0, err
			}
			store.Reset(chatID)
			return id, n, nil
		},
		LastResumeReport: func(chatID int64) (messaging.ResumeReport, bool) {
			rep, ok := a.LastResumeReportForChat(chatID)
			if !ok {
				return messaging.ResumeReport{}, false
			}
			return messaging.ResumeReport{
				SessionID:          rep.SessionID,
				TranscriptMessages: rep.TranscriptMessages,
				LoadedMessages:     rep.LoadedMessages,
				CorruptLines:       rep.CorruptLines,
				SummariesLoaded:    rep.SummariesLoaded,
				Capped:             rep.Capped,
			}, true
		},
		// OwnerID + budget + skills reload + rules (rc23):
		// /budget and /skills reload (F-A17-15) and the /rules
		// command (F-A17-6) are wired here. The /budget owner
		// check lives in the handler (CommandEnv.isOwner, using
		// OwnerID); /rules takes IsOwner as a function so the
		// handler never guesses when the gate is unavailable.
		OwnerID:              ownerID,
		BudgetInfo:           a.BudgetInfoForChat,
		BudgetLocation:       a.BudgetLocation,
		BudgetAlertThreshold: a.BudgetAlertThreshold,
		SetBudget:            a.SetDailyBudget,
		ReloadSkills:         a.ReloadSkills,
		IsOwner: func(chatID int64) bool {
			return ownerID != 0 && chatID == ownerID
		},
		ListRules: func() []permissions.Rule {
			g := a.PermissionGate()
			if g == nil || g.Rules() == nil {
				return nil
			}
			return g.Rules().List()
		},
		DeleteRule: func(chatID int64, tool string) error {
			g := a.PermissionGate()
			if g == nil || g.Rules() == nil {
				return errors.New("rules store unavailable")
			}
			return g.Rules().DeleteForChat(chatID, tool)
		},
		SetRule: func(chatID int64, tool string, action permissions.Action) error {
			g := a.PermissionGate()
			if g == nil || g.Rules() == nil {
				return errors.New("rules store unavailable")
			}
			return g.Rules().SetForChat(chatID, tool, action)
		},
	}
}
