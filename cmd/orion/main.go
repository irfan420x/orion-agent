//go:build !windows

// Command orion is Orion's CLI: run, chat, config, status, tools,
// memory, skills, subagent, telegram, version.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/app"
	"github.com/irfan/orion/internal/budget"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/debug"
	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/skills"
	"github.com/irfan/orion/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	// F-A16-5: the signal is captured explicitly (not
	// signal.NotifyContext) so a long-running command interrupted
	// by SIGINT/SIGTERM can log WHICH signal stopped it (below,
	// before exit). Before this, an interrupted `orion daemon` /
	// `orion telegram poll` exited 0 silently — the log could not
	// tell a stop from a crash. SIGHUP is NOT captured here: the
	// long-running Telegram loops ignore it in pollTelegram, and
	// short-lived commands keep the default SIGHUP behaviour.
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
			// time the command returns, the name is here.
			shutdownSig <- sig
			cancel()
		case <-ctx.Done():
		}
	}()

	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(ctx, os.Args[2:])
	case "chat":
		err = cmdChat(ctx, os.Args[2:])
	case "config":
		err = cmdConfig(os.Args[2:])
	case "sandbox":
		err = cmdSandbox(os.Args[2:])
	case "access-mode":
		err = cmdAccessMode(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "tools":
		err = cmdTools(ctx, os.Args[2:])
	case "memory":
		err = cmdMemory(os.Args[2:])
	case "skills":
		err = cmdSkills(os.Args[2:])
	case "subagent":
		err = cmdSubagent(ctx, os.Args[2:])
	case "agents":
		err = cmdAgents(ctx, os.Args[2:])
	case "room":
		err = cmdRoom(ctx, os.Args[2:])
	case "telegram":
		err = cmdTelegram(ctx, os.Args[2:])
	case "daemon":
		err = cmdDaemon(ctx, os.Args[2:])
	case "sessions":
		err = cmdSessions(os.Args[2:])
	case "review":
		err = cmdReview(ctx, os.Args[2:])
	case "backup":
		err = cmdBackup(os.Args[2:])
	case "errors":
		err = cmdErrors(os.Args[2:])
	case "stats":
		err = cmdStats(os.Args[2:])
	case "audit":
		err = cmdAudit(os.Args[2:])
	case "version", "--version", "-v":
		if len(os.Args) > 2 {
			fmt.Fprintf(os.Stderr, "version: takes no arguments\n")
			os.Exit(2)
		}
		fmt.Printf("orion %s (go, model-agnostic, telegram + opt-in discord)\n", version.String())
	case "help", "--help", "-h":
		if len(os.Args) > 2 {
			fmt.Fprintf(os.Stderr, "help: takes no arguments (try: orion <command> --help)\n")
			os.Exit(2)
		}
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		usageTo(os.Stderr)
		os.Exit(2)
	}
	// F-A16-5: log which signal stopped the command, when a signal
	// did. (Non-blocking: a command that ran to completion logs
	// nothing here.)
	select {
	case sig := <-shutdownSig:
		fmt.Fprintf(os.Stderr, "orion: shutting down on %s...\n", signalName(sig))
	default:
	}
	if err != nil {
		// A command interrupted by SIGINT/SIGTERM is a clean exit:
		// the user asked to stop, so there is nothing to report and
		// the exit code matches the daemon, which already returns 0
		// on cancel. Anything else is printed and exits 1.
		if exitCodeFor(err) != 0 {
			fmt.Fprintf(os.Stderr, "orion: %v\n", err)
		}
		os.Exit(exitCodeFor(err))
	}
}

// exitCodeFor maps a command error to a process exit code. A nil error
// is 0; an interruption (context.Canceled, e.g. Ctrl-C during chat, a
// run, or a subagent wait) is also 0 and silent; a refused second
// poller (errAlreadyRunning) is 2, like oriond's exitAlreadyRunning,
// so a supervisor — and the journal — can tell it apart from a
// crash; any other error is 1.
func exitCodeFor(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		return 0
	}
	if errors.Is(err, errAlreadyRunning) {
		return 2
	}
	return 1
}

// errAlreadyRunning marks an instance-lock failure caused by another
// live poller (oriond, `orion daemon`, or `orion telegram poll`
// already holding <dataDir>/oriond.lock) — not a permissions or
// missing-dir failure. exitCodeFor maps it to exit 2.
var errAlreadyRunning = errors.New("another orion instance is already running")

// acquireInstanceLock takes an exclusive, non-blocking flock on
// <dataDir>/oriond.lock (F-A17-3 / F-A18-5) — the SAME lock file
// oriond holds, so `orion daemon`, `orion telegram poll` and oriond
// mutually exclude: a second poller would draw a Telegram 409 and
// flap the good daemon too. This is a copy of the helper in
// cmd/oriond/main.go (package main cannot be imported); keep the two
// in sync — same file, same flock, same "already running" wording —
// or a future change to one side silently reopens the 409 flap. The
// returned file must stay open for the life of the polling loop:
// closing it releases the lock. A lock failure that is not "already
// locked" (permissions, missing dir) is a different error, so it is
// never misreported as a second instance.
func acquireInstanceLock(dataDir string) (*os.File, error) {
	if dataDir == "" {
		return nil, errors.New("orion: cannot take the instance lock: data dir is empty")
	}
	path := filepath.Join(dataDir, "oriond.lock")
	// statecap23 r272: O_NOFOLLOW + regular-only, sync with
	// cmd/oriond (statecap22). A plant is refused here, never
	// as errAlreadyRunning.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("orion: open instance lock %q: %w", path, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("orion: instance lock %q is not a regular file; refusing", path)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w (instance lock %q is held); stop the other daemon or poller first", errAlreadyRunning, path)
		}
		return nil, fmt.Errorf("orion: lock instance lock %q: %w", path, err)
	}
	return f, nil
}

// lockPollerInstance takes the instance lock BEFORE buildApp
// (locks S5(ii)): a refused second poller must run no Build side
// effects (provider probe, stores, MCP children, skills seeding,
// role presets, memory migration) against the live daemon's data
// dir. LoadDataDir resolves the same dir Build will use (default
// -> config data_dir -> ORION_DATA_DIR); malformed config still
// fails here, before the lock, while a semantically invalid config
// on a second instance now refuses already-running (exit 2) —
// refusal is the truthful first fact. MkdirAll(0700) covers first
// run: acquire opens <dataDir>/oriond.lock O_CREATE, which fails
// if the dir is missing (creation used to happen inside Build).
// The caller defers lockFile.Close(), Builds, and asserts
// a.Config.DataDir == dataDir before polling: LoadDataDir and
// Build's Load are two reads, and a data_dir edit between them
// would leave the lock on the old dir and the poller on the new
// one. Keep in sync with cmd/oriond's inline copy.
func lockPollerInstance() (*os.File, string, error) {
	dataDir, err := config.LoadDataDir("")
	if err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, "", fmt.Errorf("orion: create data dir %q: %w", dataDir, err)
	}
	lockFile, err := acquireInstanceLock(dataDir)
	if err != nil {
		return nil, "", err
	}
	return lockFile, dataDir, nil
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

func usage() { usageTo(os.Stdout) }

// usageTo writes the top-level usage text to w: stdout for --help,
// stderr when it follows an error (unknown command).
func usageTo(w io.Writer) {
	fmt.Fprintf(w, `orion — model-agnostic OS agent (v%s)

Usage:
  orion run [--config <path>] [--yes] "prompt"   run one prompt through the agent
  orion chat [--yes]          interactive CLI chat (same agent, same memory)
                              (destructive/network tools prompt for approval;
                               --yes auto-approves, non-TTY stdin denies;
                               the egress absolute-refusal set still applies)
  orion config show           show config (secrets masked)
  orion sandbox on|off|status shell_exec sandbox toggle (default on when bwrap is available)
  orion access-mode default|full|status shared access mode (default: strong security; full: main user, critical still asks)
  orion config set-provider <openai|anthropic|ollama|deepseek|openrouter|or-free|custom>
  orion config set-model <model>
  orion config set-api-key <openai|anthropic|ollama|deepseek|openrouter|or-free|custom> <key>
  orion config set-api-key <provider> -   read the key from stdin (avoids shell history / process list)
  orion status                provider, memory, tools, telegram status
  orion tools                 list tools
  orion tools exec [--yes] <name> '<json args>'
                              run one tool (destructive/network tools prompt;
                               --yes auto-approves, non-TTY stdin denies;
                               the egress absolute-refusal set still applies)
  orion memory list           list remembered facts
  orion memory add <key> <value>
  orion memory get <key>
  orion memory search <query>
  orion skills                list loaded skills
  orion skills search <query>
  orion skills stats          per-skill lifecycle stats (hit rate, stale flags)
  orion subagent run "brief"  run a brief as a managed child agent
  orion agents                list subagent tasks (same view as /agents)
  orion room create|list|say|transcript   multi-agent rooms (opt-in, CLI-only)
  orion telegram test         verify the Telegram bot token (getMe)
  orion telegram poll         start the Telegram gateway (polling)
  orion daemon                run Telegram polling until interrupted
  orion sessions              list CLI sessions (transcripts)
  orion sessions resume <id>  resume a CLI session
  orion sessions new          start a fresh CLI session
  orion review run [session]  background-review a session into pending proposals (opt-in)
  orion review list [--all]   list review proposals (pending, or all)
  orion review apply <id>     approve a pending proposal
  orion review reject <id>    reject a pending proposal
  orion review propose-skills propose pruning stale skills from usage stats
  orion backup                snapshot ~/.orion (newest 7 kept)
  orion errors [--tail N] [--level error|warn] [--component NAME] [--grep TEXT]
                              tail the dedicated error log (~/.orion/errors.log)
  orion stats failures [--log PATH]
                              failure baseline: per-turn pass/fail + first-error rates
  orion stats cost [--log PATH] [--json]
                              cost baseline: tokens/steps distribution, cache-hit, side-call share
  orion audit verify [--log PATH]
                              verify the hash-chained audit log (read-only)
  orion audit approvals [--log PATH] [--limit N]
                              recent approval decisions from the verified log
  orion version               print version
`, version.Version)
}

// isHelpArg reports whether s asks for per-command help.
func isHelpArg(s string) bool { return s == "--help" || s == "-h" }

func buildApp() (*app.App, error) { return app.Build("") }

// applyTelegramBaseURL honours ORION_TELEGRAM_BASE_URL for the CLI's
// Telegram paths (test, poll and daemon), exactly as oriond does:
// it points the Bot API client at a self-hosted Bot API server (or a
// local fake for testing) instead of api.telegram.org. It never
// carries a secret — only the endpoint.
func applyTelegramBaseURL() {
	if baseURL := os.Getenv("ORION_TELEGRAM_BASE_URL"); baseURL != "" {
		messaging.SetDefaultBaseURL(baseURL)
	}
}

// localState is the provider-free slice of the app (see app.Local).
// Local commands build it through the single shared wiring in
// app.BuildLocal, not a second copy here.
type localState = app.Local

func buildLocal() (*localState, error) { return app.BuildLocal("") }

// maskSecret reveals nothing about a secret's value — not even its
// first or last characters (for a 5-6 character secret, those are most
// of the value) and never a byte slice that could split a non-ASCII
// rune. Callers only learn whether a secret is set.
func maskSecret(s string) string {
	if s == "" {
		return "(not set)"
	}
	return "****"
}

// maskProviderKeys is maskSecret for a provider entry: set when
// the entry has any credential in its pool (api_key or api_keys),
// revealing nothing about the values or their lengths.
func maskProviderKeys(p config.ProviderConfig) string {
	if !p.HasAPIKey() {
		return "(not set)"
	}
	return "****"
}

// providerKey returns the canonical map key for a provider name,
// matched case-insensitively, so "OpenAI" finds the "openai" entry.
// A known provider with no entry yet (custom, P2-1: it has no
// shipped defaults, so it exists only once written by hand) still
// resolves to its canonical name, so set-provider/set-api-key fail
// in Save's validation with the real problem ("not in providers" /
// the missing base_url) instead of calling a supported provider
// "unknown".
func providerKey(cfg *config.Config, name string) (string, bool) {
	for key := range cfg.Providers {
		if strings.EqualFold(key, name) {
			return key, true
		}
	}
	if config.KnownProvider(name) {
		return strings.ToLower(strings.TrimSpace(name)), true
	}
	return "", false
}

func cmdRun(ctx context.Context, args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Print(`Usage: orion run [--config <path>] [--yes] [--origin <place|lat,lon>] "prompt"

Run one prompt through the agent and print the reply. All arguments
after the flags are joined with spaces into a single prompt.
  --config <path>   load config from <path> instead of ~/.orion/config.json
  --origin <place>  your location for nearby/route searches (place name
                    or lat,lon; kept in memory 30 minutes, this run only)
  --yes             auto-approve destructive/network tool calls (for
                    scripts; each approval is logged to stderr). Without
                    --yes, gated calls prompt on the terminal, and are
                    denied when stdin is not a terminal. Safe tools
                    never prompt. The shell denylist always applies,
                    and the egress absolute-refusal set still applies
                    under --yes.
`)
		return nil
	}
	// Leading flags only (--config, Audit 10 W4 observation i;
	// --yes, audit F-03): the prompt is everything after them.
	configPath, yes, originText, prompt, err := parseRunArgs(args)
	if err != nil {
		return err
	}
	// An explicitly named config file must exist: config.Load
	// treats a missing file as "use the defaults", which is the
	// right first-run behaviour for the default path — but for an
	// explicit --config it would silently run the LIVE config
	// (defaults resolve to ~/.orion/config.json) when the user
	// meant a scratch one, defeating the flag's whole purpose.
	if configPath != "" {
		if _, err := os.Stat(configPath); err != nil {
			return fmt.Errorf("run: --config %s: %w", configPath, err)
		}
	}
	a, err := app.Build(configPath)
	if err != nil {
		return err
	}
	defer a.Close()
	// F-A23W2-16: LOUD warning when the sandbox is off (explicit
	// off, or the KA warn-and-run default when bwrap is missing) —
	// with the sandbox off, the denylist's documented bypass
	// classes are uncontained.
	if w := a.Config.SandboxDisabledWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "orion: %s\n", w)
	}
	// F-03: install the CLI approval gate before the turn runs.
	gateOpts := cliGateOptions{yes: yes, terminal: cliGateIsTerminal(), stdin: cliGateStdin, stderr: os.Stderr}
	if _, err := wireCLIGate(a, gateOpts, nil); err != nil {
		return err
	}
	if notice := cliGateNotice(gateOpts); notice != "" {
		fmt.Fprint(os.Stderr, notice)
	}
	if originText != "" {
		if err := setCLIOrigin(a.Origins, originText); err != nil {
			return fmt.Errorf("run: --origin: %w", err)
		}
	}
	ctx, promptText := injectCLIOrigin(ctx, a.Origins, strings.Join(prompt, " "))
	out, stats, err := a.HandleWithStats(ctx, promptText)
	if rendered := renderCLITurn(out, stats, err); rendered != "" {
		fmt.Println(rendered)
	}
	return err
}

func cmdChat(ctx context.Context, args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Print(`Usage: orion chat [--yes] [--origin <place|lat,lon>]

Interactive CLI chat (same agent, same memory as Telegram).
Type /quit to exit. /location <place> sets your location for
nearby searches (30 minutes, memory only); /location clear
forgets it. Destructive/network tool calls prompt for
approval on the terminal ([y/N]); --yes auto-approves them
(logged to stderr), and without --yes they are denied when
stdin is not a terminal. Safe tools never prompt. The egress
absolute-refusal set still applies under --yes.
`)
		return nil
	}
	yes, originText, err := parseChatArgs(args)
	if err != nil {
		return err
	}
	a, err := buildApp()
	if err != nil {
		return err
	}
	defer a.Close()
	// F-A23W2-16: LOUD warning when the sandbox is off (explicit
	// off, or the KA warn-and-run default when bwrap is missing) —
	// with the sandbox off, the denylist's documented bypass
	// classes are uncontained.
	if w := a.Config.SandboxDisabledWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "orion: %s\n", w)
	}
	// F-03: one shared stdin scanner for the REPL and the
	// approval prompt, so an answer line can never be eaten as
	// chat (or a chat line as an answer).
	lines := messaging.NewCLILines(cliGateStdin)
	gateOpts := cliGateOptions{yes: yes, terminal: cliGateIsTerminal(), stdin: cliGateStdin, stderr: os.Stderr}
	if _, err := wireCLIGate(a, gateOpts, lines); err != nil {
		return err
	}
	if notice := cliGateNotice(gateOpts); notice != "" {
		fmt.Fprint(os.Stderr, notice)
	}
	if originText != "" {
		if err := setCLIOrigin(a.Origins, originText); err != nil {
			return fmt.Errorf("chat: --origin: %w", err)
		}
	}
	fmt.Println("Orion chat — type /quit to exit.")
	return messaging.RunCLIWithLines(ctx, lines, os.Stdout, func(c context.Context, input string) (string, error) {
		if reply, handled := handleCLILocation(a.Origins, input); handled {
			return reply, nil
		}
		c, input = injectCLIOrigin(c, a.Origins, input)
		out, stats, err := a.HandleWithStats(c, input)
		if rendered := renderCLITurn(out, stats, err); rendered != "" {
			return rendered, err
		}
		return out, err
	})
}

func configUsage() {
	fmt.Print(`Usage:
  orion config show                          show config (secrets masked)
  orion config set-provider <openai|anthropic|ollama|deepseek|openrouter|or-free|custom>
  orion config set-model <model>
  orion config set-api-key <openai|anthropic|ollama|deepseek|openrouter|or-free|custom> <key>
  orion config set-api-key <provider> -      read the key from stdin (avoids shell history / process list)
`)
}

func cmdConfig(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		configUsage()
		return nil
	}
	if len(args) == 0 || args[0] == "show" {
		if len(args) > 1 {
			return fmt.Errorf("config show: takes no arguments")
		}
		// Show is a local read: it must work even when the configured
		// provider has no API key, so it never builds the full app.
		l, err := buildLocal()
		if err != nil {
			return err
		}
		defer l.Close()
		cfg := l.Config
		// An ActiveProvider failure is reported, not papered over
		// with an empty model/key: show must never present a broken
		// provider as if it were configured but empty.
		active, err := cfg.ActiveProvider()
		if err != nil {
			return fmt.Errorf("config show: %w", err)
		}
		fmt.Printf("data_dir:        %s\n", cfg.DataDir)
		fmt.Printf("default_provider: %s\n", cfg.DefaultProvider)
		// M-B1b: the configured fallback chain, as configured
		// (not FallbackChain(): the default is the chain head by
		// construction and must not be re-listed here). Empty
		// means no fallback — say so honestly, like the
		// "(not set)" style used for unset secrets.
		if len(cfg.FallbackProviders) == 0 {
			fmt.Printf("fallback_providers: (none)\n")
		} else {
			fmt.Printf("fallback_providers: [%s]\n", strings.Join(cfg.FallbackProviders, ", "))
		}
		fmt.Printf("model:           %s\n", active.Model)
		// M-C3 (P2-4): report the credential pool size, count
		// only — never a value. A pool-only entry (api_keys
		// without api_key) is set, not "(not set)".
		if n := len(active.Keys()); n > 1 {
			fmt.Printf("provider api_key: **** (%d keys configured)\n", n)
		} else if n == 1 {
			fmt.Printf("provider api_key: ****\n")
		} else {
			fmt.Printf("provider api_key: (not set)\n")
		}
		fmt.Printf("provider base_url: %s\n", active.BaseURL)
		fmt.Printf("telegram_token:  %s\n", maskSecret(cfg.TelegramToken))
		// P0 #9: who the owner is and where that came from —
		// explicit telegram_owner_id, the first-allowlist-entry
		// fallback, or nobody (owner-only ops refused for all).
		if cfg.TelegramOwnerID > 0 {
			fmt.Printf("telegram_owner_id: %d (explicit)\n", cfg.TelegramOwnerID)
		} else if ownerID := messaging.ResolveOwnerID(0, cfg.TelegramAllowedChats); ownerID != 0 {
			fmt.Printf("telegram_owner_id: (unset; owner %d via first telegram_allowed_chats entry)\n", ownerID)
		} else {
			fmt.Printf("telegram_owner_id: (unset; no owner)\n")
		}
		fmt.Printf("max_steps:       %d\n", cfg.MaxSteps)
		fmt.Printf("timeout_seconds: %d\n", cfg.TimeoutSeconds)
		// M-B3b: the budget fields, as configured. 0 is a real
		// setting for both (unlimited / alert disabled) — say
		// so honestly, like the "(none)" style above, instead
		// of printing a bare 0 an operator could misread.
		if cfg.PerChatDailyTokenBudget == 0 {
			fmt.Printf("per_chat_daily_token_budget: (unlimited)\n")
		} else {
			fmt.Printf("per_chat_daily_token_budget: %d\n", cfg.PerChatDailyTokenBudget)
		}
		if cfg.DailyBudgetAlertThresholdTokens == 0 {
			fmt.Printf("daily_budget_alert_threshold_tokens: (disabled)\n")
		} else {
			fmt.Printf("daily_budget_alert_threshold_tokens: %d\n", cfg.DailyBudgetAlertThresholdTokens)
		}
		// M-B4b: the debug pprof state, as configured. The
		// port is the EFFECTIVE port (DebugPprofPort: config
		// 0 means the 6060 default) — printing the raw 0
		// would hide where the endpoint actually listens.
		// Disabled says so honestly, like the "(disabled)"
		// style above.
		if cfg.Debug.PprofEnabled {
			fmt.Printf("debug_pprof: enabled (port %d)\n", cfg.DebugPprofPort())
		} else {
			fmt.Printf("debug_pprof: (disabled)\n")
		}
		// M-E6: the localhost control UI state, same style.
		if cfg.ControlUI.Enabled {
			fmt.Printf("control_ui: enabled (port %d, 127.0.0.1 only)\n", cfg.ControlUIPort())
		} else {
			fmt.Printf("control_ui: (disabled)\n")
		}
		// M-C9a (P2-8a): image generation state, as configured.
		// Absent means the image_generate tool is gated off — say
		// so honestly, like the "(disabled)" style above. Only the
		// provider/model names print, never a key.
		if cfg.ImageGeneration == nil {
			fmt.Printf("image_generation: (disabled)\n")
		} else {
			fmt.Printf("image_generation: provider=%s model=%s\n", cfg.ImageGeneration.Provider, cfg.ImageGeneration.Model)
		}
		// Text-to-speech state (P2-8b; explicit toggle + Indic
		// backend, owner order 2026-12-11): the enabled state
		// plus the configured backend and model/voice print
		// even while disabled, so the owner can see what
		// flipping "enabled": true would turn on. A custom
		// command is reported as such, never echoed.
		if s := cfg.TextToSpeechSettings(); !s.Configured {
			fmt.Printf("text_to_speech: disabled (not configured)\n")
		} else {
			state := "disabled"
			if s.Enabled {
				state = "enabled"
			}
			switch {
			case len(s.Command) > 0:
				fmt.Printf("text_to_speech: %s backend=%s voice=%s synthesizer=custom command\n", state, s.Backend, s.Voice)
			case s.Backend == "indic":
				fmt.Printf("text_to_speech: %s backend=indic model=%s voice=%s\n", state, s.ModelDir, s.Voice)
			default:
				fmt.Printf("text_to_speech: %s backend=%s voice=%s synthesizer=ffmpeg-flite\n", state, s.Backend, s.Voice)
			}
		}
		// Speech-to-text state (owner order 2026-12-11): the
		// toggle plus model/language print even while disabled,
		// so the owner can see what flipping "enabled": true
		// would turn on. The API key is masked, never printed.
		if s := cfg.SpeechToTextSettings(); !s.Configured {
			fmt.Printf("speech_to_text: disabled (not configured)\n")
		} else {
			state := "disabled"
			if s.Enabled {
				state = "enabled"
			}
			fmt.Printf("speech_to_text: %s model=%s language=%s api_key=%s\n", state, s.Model, s.Language, maskSecret(s.APIKey))
		}
		// M-E1 (P2-13): discord channel state. Allowlist sizes
		// print; the token is masked, never printed.
		if s := cfg.DiscordSettings(); !s.Configured {
			fmt.Printf("discord: disabled (not configured)\n")
		} else {
			state := "disabled"
			if s.Enabled {
				state = "enabled"
			}
			fmt.Printf("discord: %s allowed_users=%d allowed_channels=%d token=%s\n", state, len(s.AllowedUserIDs), len(s.AllowedChannelIDs), maskSecret(s.Token))
		}
		// P2-10: background-review state. The budget/min-turns
		// print even while disabled, so the owner can see what
		// flipping "enabled": true would turn on.
		if s := cfg.BackgroundReviewSettings(); !s.Configured {
			fmt.Printf("background_review: disabled (not configured)\n")
		} else {
			state := "disabled"
			if s.Enabled {
				state = "enabled"
			}
			fmt.Printf("background_review: %s token_budget=%d min_turns=%d\n", state, s.TokenBudget, s.MinTurns)
		}
		// M-H5: side-call routing tier state. Unconfigured
		// means mechanical sub-tasks run on the main model.
		if s := cfg.SideCallSettings(); !s.Configured {
			fmt.Printf("side_calls: main model (not configured)\n")
		} else {
			modelName := s.Model
			if modelName == "" {
				modelName = "(provider's configured model)"
			}
			fmt.Printf("side_calls: %s/%s tasks=%s escalate=%v\n", s.Provider, modelName, strings.Join(s.Tasks, ","), s.Escalate)
		}
		// Aux vision route for screenshot/ground on a text-only
		// main model: the RESOLVED route (explicit or
		// auto-discovered), or none with the reason — printing
		// only "auto-discovery (not configured)" read as no route
		// even when discovery had resolved one. Never a secret.
		if p, m, source, reason, ok := app.AuxVisionRoute(cfg); ok {
			fmt.Printf("aux_vision: %s/%s (%s)\n", p, m, source)
		} else {
			fmt.Printf("aux_vision: none (%s)\n", reason)
		}
		// M-E7: multi-agent rooms state (opt-in, CLI-only).
		if cfg.RoomsEnabled() {
			fmt.Printf("rooms: enabled (CLI-only, no Telegram surface)\n")
		} else {
			fmt.Printf("rooms: disabled (opt in with \"rooms\": {\"enabled\": true})\n")
		}
		// M-C9c (P2-8c): browser tool state, as configured.
		// Absent means the browser tool is gated off. Only the
		// binary choice and sandbox opt-in print.
		if cfg.Browser == nil {
			fmt.Printf("browser: (disabled)\n")
		} else {
			binary, noSandbox, headlessEnabled := cfg.BrowserSettings()
			if binary == "" {
				binary = "auto"
			}
			sessionEnabled, bidiPort := cfg.BrowserSessionSettings()
			if bidiPort == 0 {
				bidiPort = 9222
			}
			fmt.Printf("browser: headless_enabled=%v binary=%s no_sandbox=%v session_enabled=%v firefox_bidi_port=%d\n", headlessEnabled, binary, noSandbox, sessionEnabled, bidiPort)
		}
		// M-F8: dedicated error log state (on by default).
		if s := cfg.ErrorLogSettings(); s.Enabled {
			fmt.Printf("error_log: enabled path=%s max_bytes=%d max_files=%d\n", filepath.Join(cfg.DataDir, "errors.log"), s.MaxBytes, s.MaxFiles)
		} else {
			fmt.Printf("error_log: disabled (errors go to stderr/journal only)\n")
		}
		fmt.Printf("access_mode: %s\n", cfg.AccessMode.Normalize())
		fmt.Printf("sandbox_enabled: %v\n", cfg.Sandbox.Enabled)
		// KA: where the enabled state came from — explicit file
		// choice, env override, or the bwrap-dependent default —
		// so sandbox_enabled: false is never read without its
		// reason (and the warning line below, F-02).
		fmt.Printf("sandbox_source:  %s\n", cfg.SandboxSource())
		fmt.Printf("sandbox_root:    %s\n", cfg.Sandbox.Root)
		// F-A21-11: the probe RESULT, not just the config flag — a
		// host can show sandbox_enabled: true while every
		// shell_exec is refused. The probe is cached for the
		// process lifetime (F-A21-13): an operator fix to the
		// host needs a daemon restart to re-probe.
		if sandbox.Available() {
			fmt.Printf("sandbox_probe:   available (ordering %s)\n", sandbox.Ordering())
		} else {
			// F-A22-14: say the probe is cached — the operator
			// reading this line gets no hint otherwise, and
			// re-running config show after fixing the host
			// shows the same unavailable (the daemon's probe
			// result is cached for its lifetime) with no
			// pointer to the restart that re-probes.
			fmt.Printf("sandbox_probe:   unavailable: %v (cached for the process lifetime — restart oriond to re-probe)\n", sandbox.AvailabilityError())
		}
		// F-02 residue: while the sandbox is off, config show
		// must carry the warning, not just the flag — one line,
		// naming why it is off and that shell_exec is unconfined.
		if w := cfg.SandboxWarningLine(); w != "" {
			fmt.Printf("sandbox_warning: %s\n", w)
		}
		fmt.Println("providers:")
		names := make([]string, 0, len(cfg.Providers))
		for n := range cfg.Providers {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			p := cfg.Providers[n]
			fmt.Printf("  %s: model=%s base_url=%s api_key=%s api_keys=%d\n", n, p.Model, p.BaseURL, maskProviderKeys(p), len(p.Keys()))
		}
		return nil
	}
	// Mutating subcommands load the config file directly (no provider
	// construction), so they work even when the current provider has
	// no API key configured yet. The home directory must be known:
	// with HOME unset, DefaultPath fails instead of the config being
	// written into the working directory.
	defaultPath, err := config.DefaultPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(defaultPath)
	if err != nil {
		return err
	}
	switch args[0] {
	case "set-provider":
		if len(args) < 2 {
			return fmt.Errorf("config set-provider: provide a provider name (openai|anthropic|ollama|deepseek|openrouter|or-free|custom)")
		}
		if len(args) > 2 {
			return fmt.Errorf("config set-provider: takes exactly one provider name (got %q)", strings.Join(args[1:], " "))
		}
		// Provider names are case-insensitive everywhere else
		// (providerEntry/Validate), so "OpenAI" must work here too.
		// The canonical (lowercase) map key is stored.
		key, ok := providerKey(cfg, args[1])
		if !ok {
			return fmt.Errorf("config set-provider: unknown provider %q", args[1])
		}
		cfg.DefaultProvider = key
		if err := cfg.Save(defaultPath); err != nil {
			return err
		}
		fmt.Printf("default provider set to %s\n", key)
		return nil
	case "set-model":
		if len(args) < 2 {
			return fmt.Errorf("config set-model: provide a model name")
		}
		if len(args) > 2 {
			return fmt.Errorf("config set-model: takes exactly one model name (got %q)", strings.Join(args[1:], " "))
		}
		if strings.TrimSpace(args[1]) == "" {
			return fmt.Errorf("config set-model: model name must not be empty")
		}
		cfg.Model = args[1]
		if err := cfg.Save(defaultPath); err != nil {
			return err
		}
		fmt.Printf("model override set to %s\n", args[1])
		return nil
	case "set-api-key":
		// Key-requiring providers cannot become the default until a key
		// is stored, and ORION_API_KEY only applies to the current
		// default provider, so the CLI needs a way to store a key for
		// a provider before switching to it.
		if len(args) < 3 {
			return fmt.Errorf("config set-api-key: usage: orion config set-api-key <openai|anthropic|ollama|deepseek|openrouter|or-free|custom> <key>")
		}
		if len(args) > 3 {
			return fmt.Errorf("config set-api-key: takes exactly a provider name and a key")
		}
		key, ok := providerKey(cfg, args[1])
		if !ok {
			return fmt.Errorf("config set-api-key: unknown provider %q", args[1])
		}
		// F9: a key passed on the command line lands in shell
		// history and the process list. "-" reads the key from
		// stdin instead (e.g. `orion config set-api-key deepseek -
		// < deepseek-key.txt`); the value is trimmed and never
		// echoed.
		keyValue := args[2]
		if keyValue == "-" {
			raw, err := readAPIKeyStdin(os.Stdin)
			if err != nil {
				return fmt.Errorf("config set-api-key: read key from stdin: %w", err)
			}
			keyValue = raw
		}
		p := cfg.Providers[key]
		if strings.TrimSpace(keyValue) == "" {
			return fmt.Errorf("config set-api-key: key must not be empty")
		}
		p.APIKey = keyValue
		cfg.Providers[key] = p
		if err := cfg.Save(defaultPath); err != nil {
			return err
		}
		if len(p.APIKeys) > 0 {
			// The new key becomes the pool head; the api_keys
			// spares stay configured behind it. Say so (count
			// only) so the operator is not surprised later.
			fmt.Printf("api key set for %s (%d additional key(s) in api_keys remain configured)\n", key, len(p.APIKeys))
		} else {
			fmt.Printf("api key set for %s\n", key)
		}
		return nil
	default:
		return fmt.Errorf("config: unknown subcommand %q (try: show, set-provider, set-model, set-api-key)", args[0])
	}
}

// maxAPIKeyStdinBytes caps the stdin api-key read (statecap21
// r270): the value is a single provider key, so 64 KiB is generous
// while a piped infinite/huge stdin can no longer OOM the CLI
// before validation. Over-cap input is refused, never truncated
// (a truncated key would silently store a wrong credential).
const maxAPIKeyStdinBytes = 64 << 10

func readAPIKeyStdin(r io.Reader) (string, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxAPIKeyStdinBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > maxAPIKeyStdinBytes {
		return "", fmt.Errorf("stdin key exceeds %d bytes; refusing", maxAPIKeyStdinBytes)
	}
	return strings.TrimSpace(string(raw)), nil
}

func cmdStatus(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Print(`Usage: orion status

Show provider, memory, tools and telegram status. Takes no arguments.
`)
		return nil
	}
	if len(args) > 0 {
		return fmt.Errorf("status: takes no arguments (got %q)", strings.Join(args, " "))
	}
	// Status is a local read: it must work even when the configured
	// provider has no API key, so it never builds the full app.
	l, err := buildLocal()
	if err != nil {
		return err
	}
	defer l.Close()
	// Memory and provider errors are reported, not papered over as
	// "0 facts, 0 recent messages" on a broken store.
	active, err := l.Config.ActiveProvider()
	if err != nil {
		return fmt.Errorf("status: %w", err)
	}
	facts, err := l.Memory.ListFacts()
	if err != nil {
		return fmt.Errorf("status: memory: %w", err)
	}
	msgs, err := l.Memory.RecentMessages(1000)
	if err != nil {
		return fmt.Errorf("status: memory: %w", err)
	}
	fmt.Printf("orion %s\n", version.Version)
	fmt.Printf("provider: %s (model %s, base %s)\n", active.Name, active.Model, active.BaseURL)
	fmt.Printf("data_dir: %s\n", l.Config.DataDir)
	fmt.Printf("tools: %d registered\n", len(l.Tools.List()))
	fmt.Printf("memory: %d facts, %d recent messages\n", len(facts), len(msgs))
	fmt.Printf("skills: %d loaded\n", len(l.Skills.List()))
	if l.Config.TelegramToken != "" {
		fmt.Println("telegram: configured")
	} else {
		fmt.Println("telegram: not configured (set ORION_TELEGRAM_TOKEN or config telegram_token)")
	}
	return nil
}

func toolsUsage() {
	fmt.Print(`Usage:
  orion tools                          list tools
  orion tools exec [--yes] <name> '<json args>'
                                       run one tool with JSON arguments.
                                       Destructive/network tools prompt for
                                       approval on the terminal; --yes
                                       auto-approves them (logged to stderr),
                                       and without --yes they are denied when
                                       stdin is not a terminal. Safe tools
                                       never prompt. The shell denylist
                                       always applies, and the egress
                                       absolute-refusal set still applies
                                       under --yes. Every exec that reaches
                                       the gate is audit-logged (tool +
                                       outcome).
`)
}

// auditToolsExec records one tools-exec invocation (F-26).
// Fail-open like the gate's decision recorder: a broken audit
// log is reported on stderr, never silently swallowed and never
// wedges the command.
func auditToolsExec(l *localState, name, outcome string) {
	if err := l.AuditToolsExec(name, outcome); err != nil {
		fmt.Fprintf(os.Stderr, "orion: audit: record tools exec %q (%s) failed: %v\n", name, outcome, err)
	}
}

func cmdTools(ctx context.Context, args []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(args) > 0 && isHelpArg(args[0]) {
		toolsUsage()
		return nil
	}
	// Validate the subcommand before building anything, so bad input
	// fails fast with a usage error instead of silently listing tools.
	isExec := len(args) >= 1 && args[0] == "exec"
	if len(args) > 0 && !isExec {
		return fmt.Errorf("tools: unknown subcommand %q (try: exec)", args[0])
	}
	// F-26: `tools exec [--yes] <name> ['<json>']` — --yes is the
	// same script auto-approve run/chat take; without it gated
	// tools prompt on a terminal and are denied on non-TTY stdin.
	yes := false
	execArgs := args
	if isExec {
		execArgs = args[1:]
		if len(execArgs) > 0 && execArgs[0] == "--yes" {
			yes = true
			execArgs = execArgs[1:]
		}
		if len(execArgs) < 1 {
			return fmt.Errorf("tools exec: usage: orion tools exec [--yes] <name> '<json args>'")
		}
		if len(execArgs) > 2 {
			return fmt.Errorf("tools exec: takes at most one JSON argument (got %q)", strings.Join(execArgs[2:], " "))
		}
	}
	l, err := buildLocal()
	if err != nil {
		return err
	}
	defer l.Close()
	if isExec {
		name := execArgs[0]
		raw := json.RawMessage("{}")
		if len(execArgs) >= 2 {
			raw = json.RawMessage(execArgs[1])
		}
		// Unknown tool / malformed JSON fail with today's
		// messages BEFORE any prompt: nobody should be asked to
		// approve a call that cannot run. Schema validation
		// still happens in the registry, after approval.
		if _, ok := l.Tools.Get(name); !ok {
			return fmt.Errorf("tools exec: unknown tool %q", name)
		}
		if !json.Valid(raw) || !strings.HasPrefix(strings.TrimSpace(string(raw)), "{") {
			return fmt.Errorf("tools exec: invalid JSON arguments (want a JSON object, e.g. '{\"expression\":\"2+2\"}')")
		}
		// F-26 gate parity: the same CLI gate as run/chat (no
		// standing rules, denylist absolute even under --yes,
		// safe tools ungated, MCP tools gated as network).
		// Hooks are deliberately NOT wired here — gate parity
		// only, per the security-seams plan.
		gateOpts := cliGateOptions{yes: yes, terminal: cliGateIsTerminal(), stdin: cliGateStdin, stderr: os.Stderr}
		gate, err := wireCLIGateWith(l.NewCLIPermissionGate, gateOpts, nil)
		if err != nil {
			return err
		}
		if permissions.Classify(name) != permissions.ClassSafe {
			if notice := cliGateNotice(gateOpts); notice != "" {
				fmt.Fprint(os.Stderr, notice)
			}
		}
		switch permissions.NormalizeToolName(name) {
		case "shell_exec", "code_exec", "launch":
			if w := l.Config.SandboxDisabledWarning(); w != "" {
				fmt.Fprintf(os.Stderr, "orion: %s\n", w)
			}
		}
		approved, reason, approvedCtx := gate.Check(ctx, name, string(raw))
		if !approved {
			auditToolsExec(l, name, "denied")
			return fmt.Errorf("tools exec: %s", reason)
		}
		// approvedCtx carries the bound egress identity for an
		// approved detected form; Execute must run with it.
		out, err := l.Tools.Execute(approvedCtx, name, raw)
		if err != nil {
			auditToolsExec(l, name, "error")
			return err
		}
		auditToolsExec(l, name, "executed")
		fmt.Println(out)
		return nil
	}
	for _, t := range l.Tools.List() {
		fmt.Printf("%s — %s\n", t.Name(), t.Description())
	}
	return nil
}

func memoryUsage() {
	fmt.Print(`Usage:
  orion memory list           list remembered facts
  orion memory add <key> <value>
  orion memory get <key>
  orion memory search <query>
  orion memory backfill [--dry-run] [--include-chat-sessions]
                              promote v1 facts + session extraction
                              into typed memories (idempotent)
`)
}

func cmdMemory(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		memoryUsage()
		return nil
	}
	if len(args) == 0 {
		args = []string{"list"}
	}
	// Validate the subcommand and its arguments before building
	// anything, so bad input fails fast with a usage error.
	switch args[0] {
	case "list":
		if len(args) > 1 {
			return fmt.Errorf("memory list: takes no arguments")
		}
	case "add":
		if len(args) < 3 {
			return fmt.Errorf("memory add: usage: orion memory add <key> <value>")
		}
	case "get":
		if len(args) < 2 {
			return fmt.Errorf("memory get: usage: orion memory get <key>")
		}
		if len(args) > 2 {
			return fmt.Errorf("memory get: takes exactly one key (got %q)", strings.Join(args[1:], " "))
		}
	case "search":
		if len(args) < 2 {
			return fmt.Errorf("memory search: usage: orion memory search <query>")
		}
	case "backfill":
		dryRun, includeChats := false, false
		for _, a := range args[1:] {
			switch a {
			case "--dry-run":
				dryRun = true
			case "--include-chat-sessions":
				includeChats = true
			default:
				return fmt.Errorf("memory backfill: unknown flag %q (try: --dry-run, --include-chat-sessions)", a)
			}
		}
		rep, err := app.BackfillMemory(dryRun, includeChats)
		if err != nil {
			return err
		}
		mode := ""
		if rep.DryRun {
			mode = " (dry run, no memories written; empty store directories may be created)"
		}
		fmt.Printf("backfill%s: created=%d skipped=%d duplicate=%d redacted=%d malformed=%d\n",
			mode, rep.Created, rep.Skipped, rep.Duplicate, rep.Redacted, rep.Malformed)
		for _, name := range rep.Names {
			fmt.Printf("  + %s\n", name)
		}
		return nil
	default:
		return fmt.Errorf("memory: unknown subcommand %q (try: list, add, get, search, backfill)", args[0])
	}
	l, err := buildLocal()
	if err != nil {
		return err
	}
	defer l.Close()
	switch args[0] {
	case "list":
		facts, err := l.Memory.ListFacts()
		if err != nil {
			return err
		}
		if len(facts) == 0 {
			fmt.Println("(no facts stored)")
			return nil
		}
		for _, f := range facts {
			fmt.Printf("%s = %s\n", f.Key, f.Value)
		}
	case "add":
		return l.Memory.AddFact(args[1], strings.Join(args[2:], " "))
	case "get":
		f, ok, err := l.Memory.GetFact(args[1])
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("memory get: no fact %q", args[1])
		}
		fmt.Printf("%s = %s\n", f.Key, f.Value)
	case "search":
		facts, err := l.Memory.SearchFacts(strings.Join(args[1:], " "))
		if err != nil {
			return err
		}
		for _, f := range facts {
			fmt.Printf("%s = %s\n", f.Key, f.Value)
		}
	}
	return nil
}

func skillsUsage() {
	fmt.Print(`Usage:
  orion skills                list loaded skills
  orion skills search <query>
  orion skills stats          per-skill lifecycle stats: hit rate
                              (invoked/listed turns), tool errors
                              while active, stale/improve flags.
                              Prune proposals: orion review propose-skills
`)
}

func cmdSkills(args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		skillsUsage()
		return nil
	}
	// Validate before building, so unknown input fails instead of
	// silently listing skills.
	if len(args) > 0 && args[0] != "search" && args[0] != "stats" {
		return fmt.Errorf("skills: unknown subcommand %q (try: search, stats)", args[0])
	}
	if len(args) > 0 && args[0] == "search" && len(args) < 2 {
		return fmt.Errorf("skills search: usage: orion skills search <query>")
	}
	if len(args) > 1 && args[0] == "stats" {
		return fmt.Errorf("skills stats: takes no arguments")
	}
	l, err := buildLocal()
	if err != nil {
		return err
	}
	defer l.Close()
	if len(args) > 0 && args[0] == "stats" {
		store, err := skills.OpenStatsStore(filepath.Join(l.Config.DataDir, "skill-stats.json"))
		if err != nil {
			return err
		}
		fmt.Println(skills.FormatStatsReport(l.Skills.List(), store.Snapshot(), time.Now(), skills.DefaultStaleOptions()))
		return nil
	}
	list := l.Skills.List()
	if len(args) >= 2 && args[0] == "search" {
		list = l.Skills.Search(strings.Join(args[1:], " "))
	}
	if len(list) == 0 {
		fmt.Println("(no skills loaded — put .md skill files in ~/.orion/skills/)")
		return nil
	}
	for _, s := range list {
		fmt.Println(formatSkillLine(s))
	}
	return nil
}

// formatSkillLine renders one `orion skills` row, including the
// skill's source (M-D2): [builtin] for an untouched seeded
// default, [user] for the user's own file or an edited default.
func formatSkillLine(s skills.Skill) string {
	if s.Source == "" {
		return fmt.Sprintf("%s — %s", s.Name, s.Description)
	}
	return fmt.Sprintf("%s [%s] — %s", s.Name, s.Source, s.Description)
}

func subagentUsage() {
	fmt.Print(`Usage: orion subagent run "brief"

Run a brief as a managed child agent and print its output.
`)
}

func cmdSubagent(ctx context.Context, args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		subagentUsage()
		return nil
	}
	if len(args) < 2 || args[0] != "run" {
		return fmt.Errorf("subagent: usage: orion subagent run \"brief\"")
	}
	a, err := buildApp()
	if err != nil {
		return err
	}
	defer a.Close()
	id, err := a.Subagents.Spawn(strings.Join(args[1:], " "), 0)
	if err != nil {
		return err
	}
	res, err := a.Subagents.Wait(ctx, id)
	if err != nil {
		return err
	}
	if res.Err != nil {
		return res.Err
	}
	fmt.Println(res.Output)
	return nil
}

func cmdAgents(ctx context.Context, args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Print(`Usage: orion agents

List subagent tasks with status, duration, tokens and result
summary — the same view as Telegram /agents.
`)
		return nil
	}
	if len(args) > 0 {
		return fmt.Errorf("agents: takes no arguments")
	}
	a, err := buildApp()
	if err != nil {
		return err
	}
	defer a.Close()
	fmt.Println(a.AgentsSummary())
	return nil
}

func telegramUsage() {
	fmt.Print(`Usage:
  orion telegram test         verify the Telegram bot token (getMe)
  orion telegram poll         start the Telegram gateway (polling)
`)
}

func cmdTelegram(ctx context.Context, args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		telegramUsage()
		return nil
	}
	// Validate the subcommand before building the app or checking the
	// token, so bad input reports the real problem (a bad subcommand),
	// not a missing token.
	if len(args) == 0 {
		return fmt.Errorf("telegram: usage: orion telegram <test|poll>")
	}
	switch args[0] {
	case "test", "poll":
		if len(args) > 1 {
			return fmt.Errorf("telegram %s: takes no arguments", args[0])
		}
	default:
		return fmt.Errorf("telegram: unknown subcommand %q (try: test, poll)", args[0])
	}
	if args[0] == "test" {
		// Token verification needs config + token only: it must not
		// build the full app (provider, tools, memory, agent), or an
		// unrelated failure — a corrupt memory store, an agent that
		// cannot be constructed — would make a token check fail with
		// the wrong error. (Config load still validates the config
		// file, including the default provider; fully decoupling the
		// token check from provider validation is a config-layer
		// follow-up.)
		cfg, err := config.Load("")
		if err != nil {
			return err
		}
		if cfg.TelegramToken == "" {
			return fmt.Errorf("telegram: no token configured (set ORION_TELEGRAM_TOKEN or config telegram_token)")
		}
		applyTelegramBaseURL()
		gw, err := messaging.NewTelegramGateway(cfg.TelegramToken, messaging.WithAllowedChats(cfg.TelegramAllowedChats...), messaging.WithOwnerID(messaging.ResolveOwnerID(cfg.TelegramOwnerID, cfg.TelegramAllowedChats)))
		if err != nil {
			return err
		}
		username, err := gw.GetMe(ctx)
		if err != nil {
			return fmt.Errorf("telegram test: %w", err)
		}
		fmt.Printf("telegram: token valid, bot @%s\n", username)
		return nil
	}
	// F-A18-5 + locks S5(ii): single-instance guard — the same
	// flock on <dataDir>/oriond.lock oriond holds, taken BEFORE
	// buildApp (see lockPollerInstance): a second `orion telegram
	// poll` would draw a Telegram 409 and flap the good poller,
	// and a refused instance must run no Build side effects
	// against the live data dir. `telegram test` returned above
	// and never polls, so it takes no lock. Held (defer Close)
	// until this command returns.
	lockFile, dataDir, err := lockPollerInstance()
	if err != nil {
		return err
	}
	defer lockFile.Close()
	a, err := buildApp()
	if err != nil {
		return err
	}
	if a.Config.DataDir != dataDir {
		a.Close()
		return fmt.Errorf("telegram: data dir changed during startup (locked %q, config now %q); refusing to poll without the instance lock", dataDir, a.Config.DataDir)
	}
	defer a.Close()
	if a.Config.TelegramToken == "" {
		return fmt.Errorf("telegram: no token configured (set ORION_TELEGRAM_TOKEN or config telegram_token)")
	}
	applyTelegramBaseURL()
	// P2-O5: LOUD warning when the allow-all opt-in is set.
	if w := a.Config.AllowAllTelegramWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "orion: %s\n", w)
	}
	// F-A23W2-16: LOUD warning when the sandbox is off (explicit
	// off, or the KA warn-and-run default when bwrap is missing) —
	// with the sandbox off, the denylist's documented bypass
	// classes are uncontained.
	if w := a.Config.SandboxDisabledWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "orion: %s\n", w)
	}
	gw, err := newTelegramGateway(a)
	if err != nil {
		return err
	}
	switch args[0] {
	case "poll":
		// An empty allowlist refuses startup (see
		// messaging.CheckTelegramAllowlist): polling with no
		// allowlist would let any Telegram chat drive the agent.
		if err := messaging.CheckTelegramAllowlist(a.Config.TelegramAllowedChats, messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats), a.Config.AllowAllTelegramChats); err != nil {
			return err
		}
		// F-A6-3: the gate is wired before polling starts, and
		// the turn runs on the per-chat handler (the same one
		// `orion daemon` uses) — not the global a.Handle,
		// which bypassed per-chat isolation (P1-O3) and the
		// per-chat budget. `orion telegram poll` is now the
		// same gated, isolated loop as `orion daemon`.
		//
		// F-A7-P2-8: this entrypoint is TURN-ONLY — it has no
		// slash-command framework. /restart, /new, /model and
		// the rest go to the agent as plain text here; only
		// oriond dispatches slash commands in full (its registry
		// and CommandEnv live in cmd/oriond, and wiring them here
		// would duplicate ~300 lines of per-turn env, pause,
		// footer, retry and restart plumbing with no shared
		// home for it). The ONE exception is /rules (F-A18-10),
		// dispatched by daemonTurnHandler because the rule store
		// it operates on is already built by wireGate here.
		// /restart owner-only therefore holds vacuously on this
		// path: there is no /restart command to refuse, only a
		// text turn about restarting.
		if _, _, err := wireGate(ctx, a, gw); err != nil {
			return err
		}
		// F-A16-7: the same localhost-only pprof endpoint as
		// `orion daemon` and oriond (see startDebugEndpoint):
		// off by default, opt-in via config debug.pprof_enabled.
		// Before rc22 this path polled with no endpoint at all
		// even when enabled, while the other two Telegram
		// polling entrypoints served one.
		dbg := startDebugEndpoint(a)
		if dbg != nil {
			defer dbg.Close()
		}
		fmt.Println("telegram: polling for messages (Ctrl+C to stop)...")
		return pollTelegram(a, gw, ctx)
	}
	return nil
}

func cmdDaemon(ctx context.Context, args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		fmt.Print(`Usage: orion daemon

Run Telegram polling until interrupted. Takes no arguments.
`)
		return nil
	}
	if len(args) > 0 {
		return fmt.Errorf("daemon: takes no arguments (got %q)", strings.Join(args, " "))
	}
	// F-A18-5 + locks S5(ii): single-instance guard — the same
	// flock on <dataDir>/oriond.lock oriond holds, taken BEFORE
	// buildApp (see lockPollerInstance): a second `orion daemon`
	// would draw a Telegram 409 and flap the good daemon, and a
	// refused instance must run no Build side effects against the
	// live data dir. Held (defer Close) until this command
	// returns.
	lockFile, dataDir, err := lockPollerInstance()
	if err != nil {
		return err
	}
	defer lockFile.Close()
	a, err := buildApp()
	if err != nil {
		return err
	}
	if a.Config.DataDir != dataDir {
		a.Close()
		return fmt.Errorf("daemon: data dir changed during startup (locked %q, config now %q); refusing to poll without the instance lock", dataDir, a.Config.DataDir)
	}
	defer a.Close()
	if a.Config.TelegramToken == "" {
		return fmt.Errorf("daemon: no telegram token configured; run `orion chat` for CLI mode instead")
	}
	applyTelegramBaseURL()
	// P2-O5: LOUD warning when the allow-all opt-in is set.
	if w := a.Config.AllowAllTelegramWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "orion: %s\n", w)
	}
	// F-A23W2-16: LOUD warning when the sandbox is off (explicit
	// off, or the KA warn-and-run default when bwrap is missing) —
	// with the sandbox off, the denylist's documented bypass
	// classes are uncontained.
	if w := a.Config.SandboxDisabledWarning(); w != "" {
		fmt.Fprintf(os.Stderr, "orion: %s\n", w)
	}
	gw, err := newTelegramGateway(a)
	if err != nil {
		return err
	}
	// An empty allowlist refuses startup (see
	// messaging.CheckTelegramAllowlist): polling with no allowlist
	// would let any Telegram chat drive the agent.
	if err := messaging.CheckTelegramAllowlist(a.Config.TelegramAllowedChats, messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats), a.Config.AllowAllTelegramChats); err != nil {
		return err
	}
	// F-A6-3: the permission gate is wired before polling
	// starts — before rc11 this path never called
	// SetPermissionGate, so destructive/network tools ran
	// without approval here while oriond gated them.
	if _, _, err := wireGate(ctx, a, gw); err != nil {
		return err
	}
	username, err := gw.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("daemon: telegram getMe: %w", err)
	}
	active, err := a.Config.ActiveProvider()
	if err != nil {
		return fmt.Errorf("daemon: %w", err)
	}
	fmt.Printf("orion daemon running as @%s (provider %s, model %s). Ctrl+C to stop.\n",
		username, a.Provider.Name(), active.Model)
	// F-A3-2 / F-A16-7: the localhost-only pprof endpoint — the
	// same one oriond and `orion telegram poll` serve (see
	// startDebugEndpoint): off by default, opt-in via config
	// debug.pprof_enabled, binds 127.0.0.1 only. A bind failure
	// is a warning, not a startup failure.
	dbg := startDebugEndpoint(a)
	if dbg != nil {
		defer dbg.Close()
	}
	return pollTelegram(a, gw, ctx)
}

// startDebugEndpoint starts the optional localhost-only pprof/debug
// endpoint (F-A3-2) for the CLI's Telegram loops: `orion daemon`
// and `orion telegram poll` (oriond has the identical wiring in
// cmd/oriond). It returns nil — and listens on nothing — when the
// endpoint is disabled in config (debug.Start returns (nil, nil)
// then), and also on a bind failure, which is a warning, not a
// startup failure: the endpoint is observability, and a port
// conflict must not kill the bot. The caller closes the returned
// server (defer dbg.Close()) so it stops on every exit path.
func startDebugEndpoint(a *app.App) *debug.Server {
	if a == nil || a.Config == nil || !a.Config.Debug.PprofEnabled {
		return nil
	}
	srv, err := debug.Start(debug.Config{Enabled: true, Port: a.Config.DebugPprofPort()})
	if err != nil {
		fmt.Fprintf(os.Stderr, "orion: warning: debug pprof endpoint unavailable: %v (continuing without it)\n", err)
		return nil
	}
	fmt.Fprintf(os.Stderr, "orion: debug pprof listening on %s\n", srv.Addr)
	return srv
}

// newRulesCommandEnv builds the CommandEnv for the /rules command
// this binary serves (F-A18-10): the permission gate's rule store
// is already built by wireGate on both Telegram entrypoints, so
// /rules needs no per-turn env, pause, footer, retry or restart
// plumbing — only the gate's rule store and the owner id. The
// closures read the gate lazily (a.PermissionGate) exactly like
// cmd/oriond's buildCommandEnv, so the env stays valid even before
// wireGate installs the gate; a dispatch before the gate exists
// replies that rules are unavailable instead of guessing. The
// owner is ResolveOwnerID (explicit telegram_owner_id, else
// first positive allowlisted chat), as in wireGate.
func newRulesCommandEnv(a *app.App) *messaging.CommandEnv {
	return newRulesCommandEnvWithGateway(a, nil)
}

// newRulesCommandEnvWithGateway is newRulesCommandEnv plus the
// Telegram gateway when the entrypoint has one (pollTelegram):
// /location with no args then sends the native request-location
// keyboard, exactly like oriond, instead of falling back to
// manual-entry guidance (consent fix round 1, P3 parity).
func newRulesCommandEnvWithGateway(a *app.App, gw *messaging.TelegramGateway) *messaging.CommandEnv {
	ownerID := messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats)
	env := &messaging.CommandEnv{
		OwnerID: ownerID,
		// /location manual/status/clear ride the same env: they
		// need only the origin store.
		Origins: a.Origins,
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
		// Busy input (/busy) has no store in this entrypoint (the
		// CLI loops are turn-only — see daemonTurnHandler): the
		// mode reads as the default, and setting it reports
		// unavailability instead of pretending to persist.
		BusyMode: func(chatID int64) messaging.BusyMode { return messaging.BusyModeQueue },
		SetBusyMode: func(chatID int64, mode messaging.BusyMode) error {
			return errors.New("busy mode is unavailable in this entrypoint (use oriond)")
		},
	}
	if gw != nil {
		env.RequestLocation = gw.SendLocationRequest
	}
	return env
}

// daemonTurnHandler is the turn function for `orion daemon` AND
// `orion telegram poll` (F-A6-3): each chat runs on its own
// per-chat agent through App.HandleStreamForChatWithImages, so a
// chat's history, provider and usage are isolated from every other
// chat (P1-O3) — and the per-chat daily token budget is enforced
// (rc9 follow-up 2): the budget gate lives in
// app.runChatTurnWithImages, shared with oriond's Telegram turns,
// so this path refuses an over-budget chat exactly the way oriond
// does. Before rc9 this handler called the GLOBAL App.Handle,
// which had no chat context and no budget check at all: any
// allowlisted chat could spend without limit on this path while
// oriond enforced the budget.
//
// Images ride the turn (F-V1): the handler is a messaging.TurnFunc,
// so a photo turn reaches the agent with its image attached —
// never a caption-only turn. Text turns pass images == nil, so
// their provider input is byte-identical to before.
//
// The handler returns turn stats, so CLI turns gain oriond parity
// on the terminal card + footer: PollStream feeds emit into the
// live card and appends FormatFooter(stats) to the reply. That is
// a deliberate, accepted user-visible change to every CLI-path
// turn (coordinator decision for the F-V1 fix), not an accident
// of the signature change: the CLI has no session store, so unlike
// oriond there is no per-chat footer preference to consult — the
// footer is always on when stats are returned. Handled commands
// (/rules) and budget refusals still return stats == nil, so they
// carry no footer, matching oriond's buildTurnHandler.
//
// TURN-ONLY (F-A7-P2-8) with one exception, /rules (F-A18-10):
// every slash command except /rules goes to the agent as plain
// text on these entrypoints; only oriond runs the full
// slash-command framework (messaging.Registry + cmd/oriond's
// CommandEnv wiring). /rules is dispatched here because the
// permission-gate rule store it operates on is already built by
// wireGate in this binary, the handler is the shared one from
// messaging.DefaultRegistry (so it cannot drift from oriond's),
// and it needs none of the per-turn env, pause, footer, retry or
// restart plumbing a full registry would. Do not extend this to
// a second command: a partial registry would silently differ
// from oriond's, and the full wiring has no shared home outside
// cmd/oriond.
//
// The turn context carries the approval context (P1-O2/P1-O4):
// the chat the prompt goes to and the sender who may answer it.
// Without it the permission gate would address its approval card
// to chat 0 and accept any approver, and spawned subagents would
// be unattributed (chatID 0, never swept). The sender comes from
// the polling layer (PollStream sets it via WithSenderID).
//
// A budget refusal is returned as a plain reply, not an error:
// the turn was refused on purpose, and the message names the usage,
// the limit and the budget-midnight reset. Other errors stay errors
// (the gateway reports them as "Sorry, I hit an error: ...").
//
// The turn is registered with the App (F-A10-5, mirroring oriond's
// runTurn): pollTelegram drains registered turns after PollStream
// returns, so the command does not exit while a turn is still
// writing its transcript/memory into the data dir.
func daemonTurnHandler(a *app.App) messaging.TurnFunc {
	return daemonTurnHandlerWithGateway(a, nil)
}

func daemonTurnHandlerWithGateway(a *app.App, gw *messaging.TelegramGateway) messaging.TurnFunc {
	// /rules (F-A18-10): the one slash command this binary
	// dispatches — see newRulesCommandEnv. The registry is the
	// shared DefaultRegistry, so the handler is oriond's handler;
	// only /rules and /location are ever dispatched here, and only when the text
	// actually parses as /rules (Parse also strips an @botname
	// suffix, so /rules@bot in a group works).
	rulesEnv := newRulesCommandEnvWithGateway(a, gw)
	rulesRegistry := messaging.DefaultRegistry(rulesEnv)
	return func(c context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		runCtx, cancel := context.WithCancel(c)
		registered := a.RegisterRun(chatID, runCtx, cancel)
		if registered {
			defer a.UnregisterRun(chatID, runCtx)
		}
		defer cancel()
		senderID, _ := messaging.SenderIDFromContext(c)
		if name, _, ok := messaging.Parse(text); ok && name == "watch" {
			// /watch honesty (M-J3 fix1 P3): watchers need the
			// daemon scheduler; answer unavailable instead of an
			// agent turn claiming one was enabled — oriond owns it.
			return "👀 Watchers are unavailable in this entrypoint (not wired — use oriond). Nothing is enabled.", nil, nil
		}
		if name, _, ok := messaging.Parse(text); ok && name == "voice" {
			// /voice honesty (M-J2 fix round 1, P3): this
			// entrypoint has no session store or synthesizer
			// wiring, so the toggle cannot work here. Answer
			// unavailable instead of letting an agent turn
			// claim it changed. This is a refusal, not a
			// second dispatched command — oriond owns /voice.
			return "🎙️ Voice replies are unavailable in this entrypoint (not wired — use oriond).", nil, nil
		}
		if name, _, ok := messaging.Parse(text); ok && (name == "rules" || name == "location") {
			// Per-turn copy of the env with this chat's ID:
			// the shared env must never carry mutable
			// per-chat state (PollStream handles chats
			// concurrently). The sender stays in ctx, so
			// the handler's isOwner check recognises the
			// owner sending from a group chat (F-A18-10).
			turnEnv := *rulesEnv
			turnEnv.ChatID = chatID
			if reply, handled, err := rulesRegistry.Dispatch(runCtx, &turnEnv, text); handled {
				return reply, nil, err
			}
		}
		c = permissions.WithApprovalContext(runCtx, chatID, senderID)
		reply, stats, err := a.HandleStreamForChatWithImages(c, chatID, text, images, emit)
		if err != nil && errors.Is(err, budget.ErrBudgetExceeded) {
			return fmt.Sprintf("⏸ Daily token budget reached for this chat: %v", err), nil, nil
		}
		return reply, stats, err
	}
}

// drainTimeout bounds the wait for cancelled in-flight turns to wind
// down after polling stops (F-A17-17). It MUST be the same value
// cmd/oriond/main.go uses: the two entrypoints previously disagreed
// (10s vs 30s) for no reason. 30s keeps the F-A10-5 margin — the
// only reasoned bound in the codebase — that keeps a turn from racing
// transcript/memory writes during teardown. If it changes here,
// change it in cmd/oriond/main.go too. (A shared constant would be
// cleaner, but Drain lives in internal/app and both call sites are
// package main in different binaries; the cross-reference comment is
// the guard until a shared home exists.)
const drainTimeout = 30 * time.Second

// pollTelegram runs the Telegram gateway until ctx is cancelled,
// then waits for the cancelled in-flight turns to wind down before
// returning (F-A10-5): PollStream returns on ctx cancellation without
// waiting for the turn handlers it spawned, so without the wait the
// command returns while a turn is still writing its transcript/memory
// into the data dir — and a caller that tears the data dir down (a
// test's TempDir cleanup, a supervisor restarting the daemon) races
// the write. The wait is bounded: a turn that ignores its
// (cancelled) context cannot hold shutdown forever, and the command
// then exits anyway, as it did before the wait. Honest language
// (F-A17-17): the turns are already cancelled, so this is wind-down,
// not "draining" live work — their replies are lost either way.
func pollTelegram(a *app.App, gw *messaging.TelegramGateway, ctx context.Context) error {
	// F-A16-5: SIGHUP is ignored on the long-running Telegram loops
	// (`orion daemon` and `orion telegram poll` share this
	// function), mirroring oriond: a closed terminal must not
	// silently kill polling. Short-lived commands never reach here,
	// so their SIGHUP behaviour is unchanged. The ignore is
	// process-wide and logged once so the log shows the choice was
	// deliberate.
	signal.Ignore(syscall.SIGHUP)
	fmt.Fprintln(os.Stderr, "orion: ignoring SIGHUP (terminal close will not stop polling; use SIGTERM/Ctrl+C to stop)")
	err := gw.PollStream(ctx, daemonTurnHandlerWithGateway(a, gw))
	// Drain joins the registered turn handlers; WaitTurns then joins
	// the handle tails Drain cannot see (reply send, inbox finish,
	// markDecided offset persistence, detached turn-job update) —
	// without it those writers race data-dir teardown after this
	// command returns (pollerlock855, TempDir "directory not
	// empty"). One shared deadline bounds both waits.
	deadline := time.Now().Add(drainTimeout)
	remaining := func() time.Duration {
		if d := time.Until(deadline); d > 0 {
			return d
		}
		return 0
	}
	if !a.Drain(remaining()) || !gw.WaitTurns(remaining()) {
		fmt.Fprintf(os.Stderr, "orion: poll stopped; cancelled turns had not wound down after %s; exiting anyway (their replies are lost)\n", drainTimeout)
	}
	return err
}

// newTelegramGateway builds the Telegram gateway for the CLI's
// Telegram paths (`orion daemon`, `orion telegram poll`) from the
// app's config: allowlist, polling-health logger on stderr, and
// the time-boxed allow-all opt-in (P2-O5). It is the single
// construction site for both paths, so they cannot drift apart
// again (before rc11 each built its own identical gwOpts block).
func newTelegramGateway(a *app.App) (*messaging.TelegramGateway, error) {
	gwOpts := []messaging.GatewayOption{
		messaging.WithAllowedChats(a.Config.TelegramAllowedChats...),
		// Owner (P0 #9): explicit telegram_owner_id wins, else
		// first positive allowlist entry. The owner passes the
		// gateway checks even with an empty allowlist; everyone
		// else fails closed.
		messaging.WithOwnerID(messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats)),
		// Polling-health notes and dropped-chat IDs go through
		// the app logger: stderr as before, plus the error-log
		// tee (M-F8 review P2-2).
		messaging.WithLogger(a.Logf),
		// Decided-watermark persistence, same as oriond: decided
		// updates must not replay after a restart.
		messaging.WithOffsetPersistence(a.Config.DataDir),
		// S2 inbox: owner messages that arrive while a turn runs are
		// queued in <data_dir>/chats/<chat>/inbox.json (durable,
		// deduped by update_id) instead of lost or interrupting.
		messaging.WithInboxPersistence(a.Config.DataDir),
		// S9-1 (Orion Core): main-turn detach — same as oriond.
		messaging.WithDetachAfter(messaging.DefaultDetachAfter),
		// Media delivery: the agent's MEDIA: tags send files from
		// anywhere on the machine (denylist-only by default, or
		// media_allow_dirs when set) to the chat.
		messaging.WithMediaDelivery(a.Config.Media, a.Config.AccessMode),
		// Vision (F-V1): the gateway needs the chat's current
		// provider and model to decide whether a photo can be
		// seen (SupportsVision) or must get the honest Bengali
		// cannot-see reply. Per-chat, so a /model switch (or a
		// persisted per-chat override) in one chat never
		// decides vision for another. Same closure as oriond
		// (cmd/oriond/main.go). Without this, visionSupported
		// is always false and every photo gets the cannot-see
		// reply even for a vision-capable model.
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
		// Consented location: shares land in the App's origin
		// store, same as oriond.
		messaging.WithOriginStore(a.Origins),
	}
	if a.Config.AllowAllTelegramChats {
		// P2-O5 / F-A17-4: the opt-in is time-boxed — IsChatAllowed
		// refuses every chat once the window (from when the window
		// first opened) elapses. The deadline is persisted in the
		// data dir, so a restart resumes the recorded window
		// instead of opening a fresh one.
		gwOpts = append(gwOpts, messaging.WithAllowAllPersisted(a.Config.AllowAllWindow(), a.Config.DataDir))
	}
	return messaging.NewTelegramGateway(a.Config.TelegramToken, gwOpts...)
}

// wireGate is the shared permission-gate wiring for every
// Telegram loop in this binary (F-A6-3): `orion daemon` and
// `orion telegram poll` both call it before polling starts, and
// oriond calls the same shared constructor (app.NewPermissionGate)
// through its own buildApprovalGate — the gate is built exactly
// once per entrypoint, never copied per command, and the prompter,
// expiry hook, card tracker and tap resolver are the shared
// implementations in internal/messaging (F-A7-P2-2), so the two
// binaries cannot drift apart again. It builds the gate (rules
// under the data dir), installs it on the app, wires the prompter
// (Telegram inline-keyboard approval card, tracked so expiry can
// edit it in place) and the expiry hook, and installs the callback
// handler that resolves taps. It returns the gate and the card
// tracker; a nil gate is never returned on success, so callers can
// assert the loop is gated. The owner is ResolveOwnerID (explicit
// telegram_owner_id, else first positive allowlisted chat):
// daemon-wide decisions
// are owner-only in oriond, and here the owner is the only
// approver besides the requester.
func wireGate(ctx context.Context, a *app.App, gw *messaging.TelegramGateway) (*permissions.Gate, *messaging.ApprovalCards, error) {
	cards := messaging.NewApprovalCards()
	ownerID := messaging.ResolveOwnerID(a.Config.TelegramOwnerID, a.Config.TelegramAllowedChats)
	gate, err := a.NewPermissionGate(messaging.ApprovalPrompter(gw, cards, "orion"))
	if err != nil {
		return nil, nil, err
	}
	messaging.InstallApprovalExpiry(gate, gw, cards, "orion")
	// Tools framework wiring (one call, same as oriond): the
	// question registry, the ask: callback handler, the reply
	// interceptor and the gate's tool classes are all installed
	// from the registry.
	if err := messaging.WireTelegram(a.Tools, gw, gate, cards, ownerID, "orion"); err != nil {
		return nil, nil, err
	}
	// M-F9: as in oriond — pending approval/question cards
	// persist across a restart and are restored until expiry;
	// a tap records the decision but does not run the tool.
	fmt.Fprintf(os.Stderr, "orion: note: pending approval/question cards from before this restart are restored until they expire; tapping one records the decision but does not run the tool or deliver the answer — re-send the request to run it\n")
	if ownerID != 0 {
		if a.Config.TelegramOwnerID > 0 {
			fmt.Fprintf(os.Stderr, "orion: owner chat %d (telegram_owner_id)\n", ownerID)
		} else {
			fmt.Fprintf(os.Stderr, "orion: owner chat %d (first telegram_allowed_chats entry)\n", ownerID)
		}
	}
	// Daily budget threshold alert (F-A18-11, rc24): same
	// delivery as oriond — when a chat's usage today reaches
	// the configured threshold, the owner is notified once for
	// the day. The App decides when an alert fires and formats
	// it; this closure only delivers it through the gateway.
	// With no owner configured the delivery fails with
	// ErrBudgetAlertNoOwner (F-A19-6): the App logs it once
	// per chat and does not retry it, instead of silently
	// dropping the alert.
	a.SetBudgetAlertNotifier(func(ctx context.Context, chatID int64, text string) error {
		if ownerID == 0 {
			return fmt.Errorf("orion: %w", app.ErrBudgetAlertNoOwner)
		}
		return gw.SendMessage(ctx, ownerID, text)
	})
	// M-I3 review loop: same wiring as oriond — proposal cards +
	// nightly trigger only when background_review is enabled.
	if _, err := app.WireReviewCards(ctx, a, gw, ownerID); err != nil {
		return nil, nil, err
	}
	return gate, cards, nil
}
