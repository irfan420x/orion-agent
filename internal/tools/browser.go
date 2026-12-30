// Package tools — browser (P2-8c): one-shot headless Chromium via
// the DevTools protocol (CDP), config-gated OFF by default.
//
// Shape: navigate + extract, one call = one browser process.
// Launch headless with a throwaway profile, navigate, wait for
// load (bounded), run ONE fixed extraction script (title, final
// URL, visible text, links — all capped in-page and again here),
// kill the process group, delete the profile. No persistent
// session (state across calls would be a cookie/profile liability
// for no proven need) and no model-supplied JavaScript: arbitrary
// eval is a much larger surface than extraction, so the script is
// a constant in this file.
//
// Headless only, by construction: --headless is always in argv,
// DISPLAY/WAYLAND_DISPLAY are stripped from the child environment,
// and the profile is a fresh 0700 dir under the user cache —
// never the operator's browser profile or cookies. A visible
// window on the owner's screen is impossible through this tool.
//
// SSRF: the browser does its own DNS and follows its own
// redirects, so web_fetch's pinned dialer cannot be reused
// directly. The same rigour is applied at the two points CDP
// allows:
//   - before launch, the target URL is validated exactly like a
//     web_fetch target (http/https only, no credentials, host
//     resolved and EVERY address required public via isPublicIP
//     plus the deployment's trusted egress CIDRs — loopback,
//     private, link-local and metadata addresses refused, so the
//     daemon's own pprof/aggregator are unreachable);
//   - during the page load, Fetch-domain interception pauses
//     EVERY request (main frame, redirects, subresources) and
//     each is validated the same way before it is allowed to
//     proceed; a request to a non-public address is failed
//     inside the browser. Verdicts are cached per host for the
//     call. data:/blob:/about: subresources are allowed (inline
//     content, no network); every other scheme is blocked.
//
// Residual risk, stated plainly: the browser re-resolves DNS
// after our check, so a rebinding host could in principle answer
// public to us and private to the browser (web_fetch closes this
// by pinning the dial; an external browser cannot be pinned).
// The approval gate (ClassDestructive), config opt-in, throwaway
// profile and per-request interception bound that residual; it
// is the reason this tool is destructive-class, not network.
//
// data:text/html URLs are accepted as the main target: the markup
// is model-supplied, renders in an opaque origin, and touches no
// network or file — the offline rendering/proof path. file://
// and every other scheme are refused.
//
// Existing-session control (browser_session.go) is the second
// mode: DOM-first navigate/snapshot/click against the
// operator's Firefox (WebDriver BiDi on loopback 9222,
// first tab only), separately opt-in via browser.session.enabled.
// No type, session screenshot, CDP session or engine/tab
// selection. In full access only, a refused BiDi dial
// auto-launches the real Firefox with --remote-debugging-port
// on the same profile and retries once (browser_autolaunch.go);
// default access never launches, and Firefox is never closed
// or killed. No synthetic desktop input (Wayland-safe).
//
// Approval class: ClassDestructive, not ClassNetwork. The tool
// execs a local binary, writes a profile, and runs page JS with
// network egress — the shell_exec/file_write class. That also
// means plan mode refuses it and the child registry excludes it
// entirely (three controls, like image_generate/text_to_speech).
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func init() {
	RegisterFactory("browser", func(deps ToolDeps) (Tool, error) {
		trusted, err := parseTrustedEgressCIDRs(deps.TrustedEgressCIDRs)
		if err != nil {
			return nil, fmt.Errorf("tools: browser: %w", err)
		}
		browser := deps.Browser
		if deps.AccessMode != "" {
			// One shared owner mode: ToolDeps is the source the
			// gate and file/shell tools read; the browser's
			// auto-launch gate must agree with it.
			browser.AccessMode = deps.AccessMode
		}
		return newBrowserTool(browser, trusted)
	})
}

// BrowserDeps is the resolved browser configuration the app hands
// the tool through ToolDeps. Enabled false — the zero value —
// means the tool is OFF. Binary empty means auto-discover a
// Chromium-family binary in PATH at call time. NoSandbox adds
// --no-sandbox (for hosts where Chromium's sandbox cannot start,
// e.g. unprivileged user namespaces disabled and no setuid
// helper); it weakens renderer isolation, so it is an explicit
// operator opt-in, never a default or a silent retry.
type BrowserDeps struct {
	Enabled   bool
	Binary    string
	NoSandbox bool
	// SessionEnabled separately opts in to existing-session
	// control (the operator's logged-in browser). Enabling the
	// headless tool alone never grants it.
	SessionEnabled bool
	// BiDiPort is the loopback port of the running Firefox
	// (WebDriver BiDi). 0 = 9222.
	BiDiPort int
	// AccessMode is the shared owner security mode. Explicit
	// full access may auto-launch Firefox when the BiDi port
	// refuses and may drive the session to the main user's own
	// http/private/loopback pages (slice 213); zero/default
	// never launches and stays public-https only. The headless
	// extract guard is strict in both modes.
	AccessMode accessmode.Mode
}

const (
	// maxBrowserURLBytes caps the target URL (data: URLs carry
	// their markup inline, so this also caps inline page size).
	maxBrowserURLBytes = browserargs.MaxURLBytes
	// defaultBrowserMaxChars / maxBrowserMaxChars bound extracted
	// text returned to the model (web_fetch's ~8K default shape).
	defaultBrowserMaxChars = browserargs.DefaultMaxChars
	maxBrowserMaxChars     = browserargs.MaxMaxChars
	// maxBrowserLinks bounds the link list in the result.
	maxBrowserLinks = 50
	// defaultBrowserWaitMs is the post-load settle time for
	// JS-rendered content; maxBrowserWaitMs caps the model's ask.
	defaultBrowserWaitMs = browserargs.DefaultWaitMs
	maxBrowserWaitMs     = browserargs.MaxWaitMs
)

// Timeouts, as vars so tests can shrink them. The tool timeout is
// the outer bound for the whole call (launch + navigate +
// extract); the step context remains above it.
var (
	browserLaunchTimeout = 15 * time.Second
	browserNavTimeout    = 20 * time.Second
	browserToolTimeout   = 60 * time.Second
)

// browserBinaryCandidates are auto-discovered in PATH order when
// config names no binary. Chromium-family only: the tool speaks
// CDP, Firefox does not. r565: real Chrome first (CDP-humanize
// direction); chromium/brave/edge are honest fallbacks, named
// by browserChannel565, never claimed as Chrome.
var browserBinaryCandidates = []string{
	"google-chrome", "google-chrome-stable",
	"chromium", "chromium-browser",
	"brave", "brave-browser",
	"microsoft-edge", "microsoft-edge-stable",
}

// browserProcess is one launched browser: its loopback CDP port
// and an idempotent close that kills the process group and reaps
// it. stderrTail (when set) returns recent browser stderr for
// error messages.
type browserProcess struct {
	port       int
	stderrTail func() string
	close      func() error
}

type browserTool struct {
	deps    BrowserDeps
	trusted []*net.IPNet
	// start launches the browser and waits for its CDP port.
	// A field so tests can substitute the fake CDP server; the
	// production value is launchBrowser.
	start func(ctx context.Context, binary, profileDir string, noSandbox bool) (*browserProcess, error)
	// launchURL opens a URL in a real browser window (the auto
	// ladder's last step). A field so tests never spawn a browser.
	launchURL func(ctx context.Context, rawURL string) (string, error)
	// firefoxRunning / launchFirefox are the auto-launch seams
	// (browser_autolaunch.go). Fields so tests never spawn or
	// probe a real Firefox; production is the /proc scan and
	// the detached real launch.
	firefoxRunning func() bool
	launchFirefox  func(ctx context.Context, port int) error
	// Session lease (F-03): the existing Firefox session is bound
	// to one chat at a time. Per-chat agents share one registry
	// (app rebuildChatAgentLocked builds on a.Tools), so this one
	// tool instance is the cross-chat binding point. leaseHeld is
	// separate from leaseOwner because bucket 0 (no approval
	// context) is a real owner, not "unbound".
	leaseMu    sync.Mutex
	leaseHeld  bool
	leaseOwner int64
	leaseLast  time.Time // last admitted owner session action
	// Snapshot-bound element identity (r297, browser_stale297.go):
	// latest snapshot per chat on this shared tool instance.
	snap297Mu     sync.Mutex
	snap297ByChat map[int64]*browserSnapshotBinding297
	snap297Order  []int64
	// now is the lease clock. A field so tests inject time and
	// never sleep; production is time.Now.
	now func() time.Time
	// dialogAccept648 is the pending owner-armed one-shot
	// confirm accept (r648, browser_dialogaccept648.go) on
	// this shared tool instance, bound to chat+origin+text.
	dialogAccept648Mu sync.Mutex
	dialogAccept648   *dialogAcceptArm648
	// secretAsk649 is the secret-question transport for
	// enter_code (r649, browser_codehandoff649.go), installed
	// by wire; nil fails enter_code closed.
	secretAsk649 SecretQuestionAskFunc
}

func newBrowserTool(deps BrowserDeps, trusted []*net.IPNet) (*browserTool, error) {
	return &browserTool{deps: deps, trusted: trusted, start: launchBrowser,
		// r305: the fallback launch carries the owner access
		// mode — full access launches with the intact desktop
		// session env (the old no-mode tool forced the Default
		// scrub on the groq login path).
		launchURL: func(ctx context.Context, rawURL string) (string, error) {
			return browserLaunchURLMode(ctx, deps.AccessMode, rawURL)
		},
		firefoxRunning: firefoxRunningReal, launchFirefox: launchFirefoxReal, now: time.Now}, nil
}

// browserLaunchURL is the real-browser-window fallback used by the
// auto ladder: the launch tool's URL chain.
func browserLaunchURL(ctx context.Context, rawURL string) (string, error) {
	return browserLaunchURLMode(ctx, accessmode.Default, rawURL)
}

func browserLaunchURLMode(ctx context.Context, mode accessmode.Mode, rawURL string) (string, error) {
	lt := newLaunchTool()
	lt.mode = mode
	return lt.launchTarget(ctx, "url", rawURL, nil, 1500)
}

func (t *browserTool) Name() string { return "browser" }

// RiskClass declares the tool destructive: it execs a local
// browser binary, runs page JavaScript, and makes network
// requests — see the package comment for why this is not merely
// ClassNetwork.
func (t *browserTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *browserTool) Description() string {
	return "Browser, DOM-first. extract: public page, headless Chrome/Chromium (no login state) -> title/text/links. Session: operator Firefox bound tab (browser.session.enabled; full auto-launches 9222, default never; no port -> real browser window). snapshot: read-only Origin + text + elements w/ selectors. First-video only as proposed: navigate youtube.com/results?search_query=... with selector=ytd-video-renderer a#video-title. click/type/scroll/chain/enter_code/accept_dialog/verify REQUIRE expect_origin; refused if tab moved. chain steps=[{click_text}|{click_selector}|{navigate_url}|{assert_text last}] 2-6 legs, one origin re-checked/leg, final snapshot (assert_text: VERIFY verdict): account nav+verify in one call. type fills one editable, never submits. scroll into view + snapshot. cookies/storage never returned; credential/password/OTP/payment refused by type; enter_code owner code typed once, hidden; loopback/private failed in-browser default (full: router/localhost OK). Session actions approval-gated; always-allow never covers it. ONE-CALL ACT (prefer): navigate+selector+value+text = navigate->type->click->snapshot, e.g. url=https://duckduckgo.com/ selector=input[name=q] text=Search; +selector+value types only, +value alone default search box, +text/+selector clicks only. dialogs dismiss; accept_dialog text=exact message arms one confirm. verify text=expected state -> VERIFY PASS/FAIL; end mutating tasks with it. Session navigate public https only; full http/private OK."
}

func (t *browserTool) Definition() model.ToolDefinition {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":        str("extract (default)|auto|navigate|snapshot|click|type|scroll|chain|accept_dialog|enter_code|verify (session)."),
				"url":           str("navigate https; extract http/https/data:text/html."),
				"selector":      str("click (exactly one of selector/text)/type/scroll target; navigate type-if-value else click."),
				"text":          str("click label; navigate clicked after typing."),
				"value":         str("type/navigate fill, max 512 bytes, empty clears (type only); never password/OTP/payment."),
				"direction":     str("scroll up|down."),
				"expect_origin": str("click/type/scroll/chain/enter_code/accept_dialog/verify: snapshot Origin exactly."),
				"steps":         map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "description": "chain 2-6 legs [{click_text}|{click_selector}|{navigate_url}|{assert_text last only}], same origin."},
				"max_chars": map[string]any{
					"type":        "integer",
					"description": "page chars (lean 2000 default snapshot, max 32000; set for full).",
				},
				"wait_ms": map[string]any{
					"type":        "integer",
					"description": "wait ms (500, max 5000).",
				},
			},
		},
	}
}

// Execute is the text view of ExecuteResult.
func (t *browserTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	res, err := t.ExecuteResult(ctx, args)
	return res.Text, err
}

// ExecuteResult dispatches on the canonical call from
// browserargs.Parse — the same strict decode+validate the
// permission gate used to render the approval card, so what was
// approved is exactly what executes (no case-variant/duplicate
// key, unknown-field or type-coercion reading can differ).
func (t *browserTool) ExecuteResult(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	a, err := browserargs.Parse(args)
	if err != nil {
		return ToolResult{}, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	if a.Action == "extract" {
		text, err := t.executeExtract(ctx, a)
		return ToolResult{Text: text}, err
	}
	if a.Action == "auto" {
		return t.executeAuto(ctx, a)
	}
	return t.executeSession(ctx, a)
}

// executeExtract validates config and the target URL (SSRF
// guard) before anything is launched, then runs the one-shot
// headless browser and shapes the extraction. Args are already
// validated by browserargs.Parse.
func (t *browserTool) executeExtract(ctx context.Context, a browserargs.Args) (string, error) {
	text, _, err := t.executeExtractPage302(ctx, a)
	return text, err
}

// executeExtractPage302 is executeExtract plus the structured
// page, so auto can decide on content evidence (r302,
// browser_empty302.go) instead of transport success alone.
func (t *browserTool) executeExtractPage302(ctx context.Context, a browserargs.Args) (string, *browserPage, error) {
	if !t.deps.Enabled {
		return "", nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
			"browser is not configured: add a browser section to ~/.orion/config.json (\"browser\": {} enables the local headless Chromium) to enable it")}
	}
	rawURL, maxChars, waitMs := a.URL, a.MaxChars, a.WaitMs

	runCtx, cancel := context.WithTimeout(ctx, browserToolTimeout)
	defer cancel()

	// SSRF guard BEFORE launch: a refused target never starts a
	// browser process.
	guard := newBrowserGuard(t.trusted)
	if err := guard.checkMainURL(runCtx, rawURL); err != nil {
		return "", nil, &ToolError{Tool: t.Name(), Kind: "denied", Err: err}
	}

	binary, err := resolveBrowserBinary(t.deps.Binary)
	if err != nil {
		return "", nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	// r565: persistent Orion-owned profile (browser_profile565.go).
	// One shared user-data-dir serializes extracts — Chrome's
	// singleton lock would hand a concurrent launch off and its
	// DevTools port would never open.
	release, err := lockBrowserExtract565(runCtx)
	if err != nil {
		return "", nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("wait for browser profile: %w", err)}
	}
	defer release()
	profileDir, err := persistentBrowserProfileDir565()
	if err != nil {
		return "", nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}

	if err := runCtx.Err(); err != nil {
		return "", nil, &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	proc, err := t.start(runCtx, binary, profileDir, t.deps.NoSandbox)
	if err != nil {
		// r565: name the actual channel honestly — a chromium
		// fallback is never reported as Chrome.
		return "", nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("browser channel %s (%s): %w", browserChannel565(binary), binary, err)}
	}
	// Always reaped, whatever happens below.
	defer proc.close()

	page, loadTimedOut, err := t.drivePage(runCtx, proc, guard, rawURL, time.Duration(waitMs)*time.Millisecond)
	if err != nil {
		return "", nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	return shapeBrowserResult(page, maxChars, loadTimedOut), page, nil
}

// resolveBrowserBinary resolves the configured binary (a PATH name
// or an absolute/~/ path) or auto-discovers a Chromium-family
// binary. Missing binary is a clear operator-facing error, never
// a silent fallback to something else.
func resolveBrowserBinary(configured string) (string, error) {
	// browserpath1230: resolve against the scrubbed +
	// ~/.local/bin-augmented PATH (path1216 shape), not the
	// daemon PATH — a user-installed browser/wrapper only in
	// ~/.local/bin was "not found" under a daemon PATH without
	// it, although shell_exec finds the same bare name.
	env := shellEnv1216(scrubEnv())
	configured = strings.TrimSpace(configured)
	if configured != "" {
		path := configured
		if strings.HasPrefix(path, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("browser binary %q: %w", configured, err)
			}
			path = filepath.Join(home, path[2:])
		}
		resolved, err := lookPathInEnv1227(path, env)
		if err != nil {
			return "", fmt.Errorf("browser binary %q not found: install a Chromium-family browser or set browser.binary to an installed one", configured)
		}
		return resolved, nil
	}
	for _, name := range browserBinaryCandidates {
		if resolved, err := lookPathInEnv1227(name, env); err == nil {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("no Chromium-family browser binary found in PATH (looked for %s): install one or set browser.binary", strings.Join(browserBinaryCandidates, ", "))
}

// launchBrowser starts the headless browser and waits for its CDP
// endpoint (DevToolsActivePort in the profile dir). The process
// runs in its own group; close() SIGTERMs the group, escalates
// to SIGKILL, and Waits — no orphan Chromium survives a call,
// including on timeout or panic paths in the caller (deferred).
func launchBrowser(ctx context.Context, binary, profileDir string, noSandbox bool) (*browserProcess, error) {
	argv := []string{
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-sync",
		"--disable-dev-shm-usage",
		"--mute-audio",
		"--remote-debugging-address=127.0.0.1",
		"--remote-debugging-port=0",
		"--user-data-dir=" + profileDir,
	}
	if noSandbox {
		argv = append(argv, "--no-sandbox")
	}
	argv = append(argv, "about:blank")

	cmd := exec.Command(binary, argv...)
	// Headless by flag AND by environment: no display variables
	// reach the child, so there is no screen it could appear on.
	cmd.Env = browserChildEnv()
	stderr := &cappedBuffer{cap: 8192}
	cmd.Stderr = stderr
	cmd.Stdout = nil
	launchargs.Group(cmd)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("launch browser %q: %w", binary, err)
	}
	// r322: one shared Wait from Start. The port poll below
	// selects on it so a Chromium that exits instantly (missing
	// libs, sandbox/profile failure) fails fast with its exit
	// error + stderr tail instead of burning the full
	// browserLaunchTimeout poll; reapBrowser consumes the same
	// channel, so Wait still runs exactly once.
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	proc := &browserProcess{stderrTail: stderr.String}
	var once sync.Once
	proc.close = func() error {
		var err error
		once.Do(func() { err = reapBrowser(cmd, waitDone) })
		return err
	}

	portFile := filepath.Join(profileDir, "DevToolsActivePort")
	deadline := time.Now().Add(browserLaunchTimeout)
	for {
		// Bounded read (statecap19 r267): plain os.ReadFile
		// blocked forever on a FIFO at the port file, so the
		// deadline/ctx check below was never reached. The
		// file holds a port + websocket path (~100B); 64KiB
		// is generous. Refusal takes the existing
		// not-ready-yet leg and polls to the deadline.
		if raw, err := readRegularFileBounded(portFile, 64<<10); err == nil {
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) > 0 {
				if port, perr := strconv.Atoi(strings.TrimSpace(lines[0])); perr == nil && port > 0 {
					proc.port = port
					return proc, nil
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			proc.close()
			tail := browserLaunchStderr354(stderr.String()) // r354: shaped, never raw (restored r356)
			if tail != "" {
				return nil, fmt.Errorf("browser %q did not open its DevTools port within %s: %s", binary, browserLaunchTimeout, tail)
			}
			return nil, fmt.Errorf("browser %q did not open its DevTools port within %s", binary, browserLaunchTimeout)
		}
		select {
		case werr := <-waitDone:
			// Leader exited before the port opened; kill any
			// group stragglers and report the real cause now.
			_ = launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
			tail := browserLaunchStderr354(stderr.String()) // r354: shaped, never raw (restored r356)
			if tail != "" {
				return nil, fmt.Errorf("browser %q exited before opening its DevTools port (%v): %s", binary, werr, tail)
			}
			return nil, fmt.Errorf("browser %q exited before opening its DevTools port (%v)", binary, werr)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// reapBrowser terminates the browser's whole process group and
// waits for the leader: SIGTERM, short grace, SIGKILL. Chromium
// spawns renderer/zygote children; killing only the leader would
// orphan them.
func reapBrowser(cmd *exec.Cmd, done chan error) error {
	if cmd.Process == nil {
		return nil
	}
	pid := cmd.Process.Pid
	_ = launchargs.Signal(-pid, syscall.SIGTERM)
	select {
	case err := <-done:
		// Group may still hold stragglers after the leader exits.
		_ = launchargs.Signal(-pid, syscall.SIGKILL)
		return err
	case <-time.After(3 * time.Second):
		_ = launchargs.Signal(-pid, syscall.SIGKILL)
		return <-done
	}
}

// browserChildEnv is the browser's environment (audit
// P1-3/P2-5). It used to be the daemon's whole environment minus
// display variables, so every credential the daemon held reached
// a process rendering untrusted web content. Now the base is
// scrubEnv() — the one choke-point shell_exec, code_exec, TTS,
// hooks and MCP children already go through (secret-named vars,
// secret-shaped values, credential-bearing proxy/URL userinfo
// all dropped there) — with two browser-only tightenings:
//
//   - DISPLAY / WAYLAND_DISPLAY are stripped (headless
//     guarantee: no screen the child could appear on). The
//     desktop helpers keep them; the browser must not.
//   - High-entropy single-token values are dropped
//     (valueIsHighEntropyToken). scrubEnv deliberately has no
//     generic entropy leg — a shell child may legitimately need
//     a long base64 config blob — but Chromium never needs an
//     opaque token from the daemon's env, and it is the one
//     child running attacker-controlled code, so the trade
//     flips here.
//
// What Chromium legitimately needs, and why it survives: HOME
// (profile/cache fallback), PATH (helper binaries), TMPDIR,
// LANG/LANGUAGE/LC_* and TZ (locale), USER/LOGNAME, XDG_*
// (cache/config/runtime dirs), FONTCONFIG_* and SSL_CERT_*
// (fonts / custom CA on some distros), and credential-less
// proxy variables (egress). DBUS_SESSION_BUS_ADDRESS and
// XDG_RUNTIME_DIR are kept deliberately, not by oversight: the
// bus address is a socket path plus a guid (the guid identifies
// the bus, it does not authenticate — the bus checks peer
// credentials / a same-user cookie), Chromium needs the bus
// for portals, notifications and the file picker, and the
// runtime dir holds its single-instance and IPC sockets.
// Stripping either breaks those subtly, while keeping them
// grants a same-user child nothing it could not already reach
// through the runtime directory itself. None of those is
// secret-named,
// secret-shaped, a password URL, or a high-entropy token, so
// the scrub keeps them. This is a denylist-via-choke-point, not
// a strict allowlist, on purpose: the full set Chromium and
// its distro wrappers (snap/flatpak shims, fontconfig, NSS)
// consult varies by install, and an allowlist that misses one
// breaks rendering/egress subtly on the owner's machine, while
// the choke-point already removes every credential class we
// know how to name.
func browserChildEnv() []string {
	// r254: the FONTCONFIG_*/SSL_CERT_*/DBUS legs above are
	// exact-name drops for shell children; Chromium's documented
	// need keeps them here (value legs still apply).
	env := scrubEnvKeeping("DBUS_SESSION_BUS_ADDRESS", "SSL_CERT_FILE",
		"SSL_CERT_DIR", "FONTCONFIG_FILE", "FONTCONFIG_PATH")
	out := env[:0]
	for _, kv := range env {
		if strings.HasPrefix(kv, "DISPLAY=") || strings.HasPrefix(kv, "WAYLAND_DISPLAY=") {
			continue
		}
		if _, value, ok := strings.Cut(kv, "="); ok && valueIsHighEntropyToken(value) {
			continue
		}
		out = append(out, kv)
	}
	// browserpath1230: ~/.local/bin on the child PATH too, so
	// browser helper binaries resolve as they do for shell_exec.
	// Applied after the scrub + tightenings above.
	return shellEnv1216(out)
}

// valueIsHighEntropyToken reports whether value is a single
// opaque token that looks like a credential: at least 32 chars,
// token charset only (letters, digits, '+', '=', '_', '-': hex,
// base64 and urlsafe-base64 shapes), at least one letter and one
// digit, and Shannon entropy at least 3.5 bits/char. The charset
// excludes '/', ':' and '.', so paths (HOME, SSL_CERT_FILE),
// PATH lists, URLs, DBUS addresses and LS_COLORS-style values
// can never match; the entropy floor excludes repeated or
// word-like long values. What matches is exactly the shape of
// an API token/session id under an innocuous name.
func valueIsHighEntropyToken(value string) bool {
	if len(value) < 32 {
		return false
	}
	var counts [256]int
	hasLetter, hasDigit := false, false
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			hasLetter = true
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '+' || c == '=' || c == '_' || c == '-':
		default:
			return false
		}
		counts[c]++
	}
	if !hasLetter || !hasDigit {
		return false
	}
	entropy := 0.0
	n := float64(len(value))
	for _, count := range counts {
		if count == 0 {
			continue
		}
		p := float64(count) / n
		entropy -= p * math.Log2(p)
	}
	return entropy >= 3.5
}

// cappedBuffer keeps only the last cap bytes (browser stderr for
// diagnostics; Chromium is chatty and none of it is model-facing).
type cappedBuffer struct {
	mu  sync.Mutex
	buf []byte
	cap int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.cap {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.cap:]...)
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// drivePage connects CDP to the launched browser's page target,
// enables Fetch interception, navigates, waits for load, and
// runs the fixed extraction script.
func (t *browserTool) drivePage(ctx context.Context, proc *browserProcess, guard *browserGuard, rawURL string, settle time.Duration) (*browserPage, bool, error) {
	wsURL, err := pageTargetWSURL(ctx, proc.port)
	if err != nil {
		return nil, false, err
	}
	ws, err := dialCDPWebSocket(ctx, wsURL)
	if err != nil {
		return nil, false, err
	}
	loadCh := make(chan struct{}, 1)
	docStatus := &mainDocStatus300{}
	var dialogs325 cdpDialogRecorder325
	var auth327b cdpAuthRecorder327b
	var crash329b cdpCrash329b
	crash329b.init()
	var loadFail358b cdpLoadFail358b
	var cdpLog360 cdpLog360
	var interstitial359 cdpInterstitial359
	var windowOpen364b cdpWindowOpen364b
	var frameNav368 cdpFrameNav368
	var withinDoc370 cdpWithinDoc370
	var wsHandshakeResp375 cdpWSHandshakeResp375
	var wsClosed376b cdpWSClosed376b
	var frameAttach372 cdpFrameAttach372
	var frameLoad374b cdpFrameLoad374b
	var dialogClosed375b cdpDialogClosed375b
	var client *cdpClient
	client = newCDPClient(ws, func(method string, params json.RawMessage, sessionID string) {
		switch method {
		case "Network.responseReceived":
			// r300/r352b, restored r355: passive main-document
			// HTTP status; main session only — a child popup
			// Document must not overwrite the main frame's.
			if sessionID == "" {
				docStatus.record(params)
			}
		case "Network.loadingFailed":
			// r358b: main-document network failure evidence
			// (browser_loadfail358b.go); passive like the
			// status leg, nothing blocked, no verdict owed.
			loadFail358b.record(sessionID, params)
		case "Log.entryAdded":
			// r360: main-session page log error evidence
			// (browser_cdplog360.go); passive like the
			// status leg, nothing blocked, no verdict owed.
			cdpLog360.record(sessionID, params)
		case "Page.loadEventFired":
			// r346b: main session only — a child popup/OOPIF
			// load (Page enabled on children since r325) must
			// not signal the main load early
			// (browser_loadsession346b.go).
			signalMainLoad346b(loadCh, sessionID)
		case "Fetch.requestPaused":
			guard.handlePaused(ctx, client, params, sessionID)
		case "Fetch.authRequired":
			// r327b: cancel HTTP auth challenges (never supply
			// credentials); unanswerable event poisons teardown.
			ev, ok := handleCDPAuth327b(ctx, sessionID, params,
				func(callCtx context.Context, sess, method string, prm map[string]any) error {
					_, err := client.callWithSession(callCtx, sess, method, prm)
					return err
				})
			if !ok {
				client.poison()
			} else {
				auth327b.record(ev)
			}
		case "Target.attachedToTarget":
			handleAttachedTarget(ctx, client, params)
		case "Inspector.targetCrashed":
			// r329b: main-renderer crash fails the load/settle
			// wait fast with evidence (browser_crash329b.go).
			crash329b.signal(sessionID, params)
		case "Page.interstitialShown":
			// r359, restored r362: TLS/Safe-Browsing interstitial
			// evidence, main session only, reported never
			// bypassed (browser_interstitial359.go).
			interstitial359.shown(sessionID)
		case "Page.interstitialHidden":
			interstitial359.hidden(sessionID)
		case "Page.windowOpen":
			// r364b, restored r367 (dropped by the r365
			// redirectorder stale-base promotion): main-session
			// popup-attempt evidence, reported never followed;
			// url/name never echoed (browser_windowopen364b.go).
			windowOpen364b.record(sessionID, params)
		case "Page.frameNavigated":
			// r368, restored r371 (dropped by the r369
			// redirectorder whole-file promotion): main-frame
			// re-navigation evidence, counted inline via
			// onEventSync below; this async case is the
			// fallback shape if sync wiring is dropped
			// (browser_framenavigated368.go).
			frameNav368.record(sessionID, params)
		case "Page.navigatedWithinDocument":
			// r370, restored r373 (dropped by the r371
			// framenavwire stale-base whole-file promotion
			// b6a783b9): main-frame same-document (SPA route)
			// navigation evidence, counted inline via
			// onEventSync below; this async case is the
			// fallback shape if sync wiring is dropped
			// (browser_withindoc370.go).
			withinDoc370.record(sessionID, params)
		case "Page.frameAttached":
			// r372, restored r374, restored again r376
			// (dropped by the ae03fb81 wshandshakeresp
			// stale-base whole-file promotion):
			// embedded-frame attach evidence, counted
			// inline via onEventSync below; this async
			// case is the fallback shape if sync wiring
			// is dropped (browser_frameattach372.go).
			frameAttach372.record(sessionID, params)
		case "Network.webSocketHandshakeResponseReceived":
			// r375: main-session refused WebSocket upgrade
			// evidence (browser_wshandshakeresp375.go);
			// passive, status int only, headers never
			// decoded, nothing blocked, no verdict owed.
			wsHandshakeResp375.record(sessionID, params)
		case "Network.webSocketClosed":
			// r376b: main-session abnormal WebSocket close
			// evidence (browser_wsclosed376b.go); passive,
			// code int only, reason never decoded, nothing
			// blocked, no verdict owed.
			wsClosed376b.record(sessionID, params)
		case "Page.frameStartedLoading":
			// r374b: still-loading frame evidence, paired
			// inline via onEventSync below; this async case
			// is the fallback shape if sync wiring is
			// dropped (browser_frameload374b.go).
			frameLoad374b.started(sessionID, params)
		case "Page.frameStoppedLoading":
			frameLoad374b.stopped(sessionID, params)
		case "Page.javascriptDialogClosed":
			// r375b: dialog close-outcome evidence, counted
			// inline via onEventSync below; this async case
			// is the fallback shape if sync wiring is
			// dropped (browser_dialogclosed375b.go).
			dialogClosed375b.record(sessionID, params)
		case "Page.javascriptDialogOpening":
			// r325: dismiss JS dialogs (never auto-accept) so
			// they cannot block load/evaluate to timeout.
			dialogs325.record(handleCDPDialog325(ctx, sessionID, params,
				func(callCtx context.Context, sess, method string, p map[string]any) error {
					_, err := client.callWithSession(callCtx, sess, method, p)
					return err
				}))
		}
	})
	// r365: record main-document status inline on the reader
	// goroutine (wire order). Async dispatch lost ordering, so
	// a redirect hop (301) could overwrite the final status
	// (200/403) by goroutine schedule; awaitStatus300 polling
	// cannot recover an overwritten final. record() is cheap
	// and non-blocking (mutex + int status, no URL echo). The
	// async Network.responseReceived case above stays as the
	// fallback shape if this wiring is ever dropped.
	// r366/r369 UNION: interstitial shown/hidden record in
	// THIS same closure (wire order; async could record
	// hidden before shown). Exactly one onEventSync
	// assignment may exist — promotions dropped each leg in
	// turn (r366 dropped Network, windowopenwire dropped
	// interstitial); r369 scoped pin guards both legs.
	// r371: framenavigated368's frameNavigated case composed
	// here too (restored after the r369 whole-file drop),
	// never whole-file.
	// r376: frameattach372's frameAttached case restored
	// here too (dropped again by ae03fb81 wshandshakeresp
	// stale-base promotion); scoped pin guards all six legs
	// plus the wsHandshakeResp375 async leg.
	// r373: withindoc370's navigatedWithinDocument case
	// restored here too (dropped by b6a783b9 framenavwire
	// stale-base promotion); r370 scoped union pin guards
	// all four legs inside this closure.
	client.onEventSync = func(method string, params json.RawMessage, sessionID string) bool {
		if method == "Network.responseReceived" && sessionID == "" {
			docStatus.record(params)
			return true
		}
		switch method {
		case "Page.interstitialShown":
			interstitial359.shown(sessionID)
			return true
		case "Page.interstitialHidden":
			interstitial359.hidden(sessionID)
			return true
		case "Page.frameNavigated":
			// r368/r371: cheap count inline (wire order,
			// never overflow-dropped); frame url/id
			// never decoded. Return true: sync-consumed
			// (cdp.go dispatch), async case not re-run.
			frameNav368.record(sessionID, params)
			return true
		case "Page.javascriptDialogClosed":
			// r375b: cheap count inline (wire order, never
			// overflow-dropped); result bool only,
			// userInput never decoded.
			dialogClosed375b.record(sessionID, params)
			return true
		case "Page.navigatedWithinDocument":
			// r370/r373: cheap count inline (wire order,
			// never overflow-dropped); frame url/type
			// never decoded, frameId attribution
			// internal only.
			withinDoc370.record(sessionID, params)
			return true
		case "Page.frameAttached":
			// r372/r374/r376: cheap count inline (wire
			// order, never overflow-dropped); frameId
			// never decoded, parentFrameId presence
			// only, never echoed.
			frameAttach372.record(sessionID, params)
			return true
		case "Page.frameStartedLoading":
			// r374b: cheap pairing inline (wire order, never
			// overflow-dropped); frameId internal only,
			// never echoed.
			frameLoad374b.started(sessionID, params)
			return true
		case "Page.frameStoppedLoading":
			frameLoad374b.stopped(sessionID, params)
			return true
		}
		return false
	}
	client.onOverflow = overflowVerdict
	// Deterministic teardown: barrier (drain undispatched
	// events) + quiesce verdicts before disconnect; the process
	// group is reaped by the caller right after, so no paused
	// request can be released into a live browser.
	defer func() {
		if client.quiesceEvents(interceptQuiesceTimeout) {
			bctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = client.call(bctx, "Page.getNavigationHistory", map[string]any{})
			cancel()
			client.quiesceEvents(2 * time.Second)
		}
		client.close()
	}()

	if _, err := client.call(ctx, "Page.enable", map[string]any{}); err != nil {
		return nil, false, fmt.Errorf("CDP Page.enable: %w", err)
	}
	// r329b: crash events only fire with Inspector enabled.
	if _, err := client.call(ctx, "Inspector.enable", map[string]any{}); err != nil {
		return nil, false, fmt.Errorf("CDP Inspector.enable: %w", err)
	}
	// Passive main-document HTTP status observation (r300/
	// r352b, restored r355): a 403 bot wall must not shape
	// like a 200. Failure to enable degrades to
	// status-unknown, never a failed extract; the Fetch
	// guard below is the fail-closed leg, unaffected.
	_, _ = client.call(ctx, "Network.enable", map[string]any{})
	// r360: page-log observation (browser_cdplog360.go),
	// passive like Network above: a refused Log.enable
	// degrades to no page-log evidence, never a failed
	// extract; the Fetch guard below is unaffected.
	_, _ = client.call(ctx, "Log.enable", map[string]any{})
	// Intercept every request stage so redirects and subresources
	// pass the SSRF guard before the browser fetches them.
	if _, err := client.call(ctx, "Fetch.enable", map[string]any{
		"patterns":           []map[string]any{{"urlPattern": "*"}},
		"handleAuthRequests": true,
	}); err != nil {
		return nil, false, fmt.Errorf("CDP Fetch.enable (SSRF interception): %w", err)
	}
	// Child targets (popups/workers) pause on start until
	// interception is installed on them: window.open cannot
	// escape the guard. Fail closed if auto-attach is refused.
	if _, err := client.call(ctx, "Target.setAutoAttach", map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true,
	}); err != nil {
		return nil, false, fmt.Errorf("CDP Target.setAutoAttach (SSRF interception): %w", err)
	}
	// Downloads are never wanted from an extraction tool.
	// r334: fail closed like every sibling enable — the result
	// was discarded, so a page-session refusal of the
	// browser-scoped method silently allowed downloads
	// (browser_download334.go).
	if err := denyCDPDownloads334(ctx, func(callCtx context.Context, method string, params map[string]any) error {
		_, err := client.call(callCtx, method, params)
		return err
	}); err != nil {
		return nil, false, err
	}

	navRaw, err := client.call(ctx, "Page.navigate", map[string]any{"url": rawURL})
	if err != nil {
		return nil, false, fmt.Errorf("CDP Page.navigate: %w", err)
	}
	var nav struct {
		FrameID   string `json:"frameId"`
		ErrorText string `json:"errorText"`
	}
	_ = json.Unmarshal(navRaw, &nav)
	// r370/r373: attribute buffered same-document
	// navigations to the main frame (id internal only,
	// never echoed).
	withinDoc370.setMainFrame(nav.FrameID)
	if nav.ErrorText != "" {
		// r342b, restored r355: errorText is browser-supplied;
		// shape it like every sibling browser string.
		return nil, false, fmt.Errorf("navigation to %s failed: %s", redactBrowserURL(rawURL), browserNavErrorText342b(nav.ErrorText))
	}

	loadTimedOut := false
	navCtx, cancel := context.WithTimeout(ctx, browserNavTimeout)
	// r348: client.done in both waits — browser/tab death fires
	// no targetCrashed on the dead socket and must not burn the
	// full nav timeout (browser_conndead348.go).
	switch outcome, ev := waitBrowserLoad348(loadCh, crash329b.ch, client.done, navCtx.Done()); outcome {
	case waitCrash348:
		cancel()
		return nil, false, fmt.Errorf("navigation to %s failed: %s; the page crashed the renderer — retrying the same URL will likely crash again%s%s%s", redactBrowserURL(rawURL), ev, dialogs325.drain(), auth327b.drain(), guard.drainContinueFailed328b())
	case waitConnDead348:
		cancel()
		return nil, false, fmt.Errorf("navigation to %s failed: the DevTools connection was lost during load (browser or tab died); retrying may work%s%s%s", redactBrowserURL(rawURL), dialogs325.drain(), auth327b.drain(), guard.drainContinueFailed328b())
	case waitTimeout348:
		if ctx.Err() != nil {
			cancel()
			return nil, false, ctx.Err()
		}
		// Slow page: extract what rendered rather than failing
		// the whole call; the result header says load timed out.
		loadTimedOut = true
	}
	cancel()
	if settle > 0 {
		switch outcome, ev := waitBrowserSettle348(settle, crash329b.ch, client.done, ctx.Done()); outcome {
		case waitCrash348:
			return nil, false, fmt.Errorf("navigation to %s failed: %s during settle; the page crashed the renderer — retrying the same URL will likely crash again%s%s%s", redactBrowserURL(rawURL), ev, dialogs325.drain(), auth327b.drain(), guard.drainContinueFailed328b())
		case waitConnDead348:
			return nil, false, fmt.Errorf("navigation to %s failed: the DevTools connection was lost during settle (browser or tab died); retrying may work%s%s%s", redactBrowserURL(rawURL), dialogs325.drain(), auth327b.drain(), guard.drainContinueFailed328b())
		case waitCtx348:
			return nil, false, ctx.Err()
		}
	}

	evalValue, err := cdpEvaluateIsolated(ctx, client, browserExtractScript)
	if err != nil {
		crashEv := ""
		if ev, ok := crash329b.evidence(); ok {
			crashEv = "; " + ev
		}
		interEv := ""
		if ev := interstitial359.drain(); ev != "" {
			interEv = "; " + ev
		}
		return nil, false, fmt.Errorf("CDP extraction evaluate: %w%s%s%s%s%s%s", err, crashEv, interEv, dialogs325.drain(), auth327b.drain(), guard.drainContinueFailed328b(), loadFail358b.drain()+cdpLog360.drain()+windowOpen364b.drain()+frameNav368.drain()+withinDoc370.drain()+wsHandshakeResp375.drain()+frameAttach372.drain()+frameLoad374b.drain()+dialogClosed375b.drain()+wsClosed376b.drain())
	}
	var page browserPage
	if err := json.Unmarshal([]byte(evalValue), &page); err != nil {
		return nil, false, fmt.Errorf("decode extracted page: %w", err)
	}
	// Set after decode: the page script cannot forge the
	// status (its JSON has no such field honoured here).
	// awaitStatus300 polls past a 3xx redirect hop so the
	// recorded status is the chain's final hop (r355).
	page.HTTPStatus = docStatus.awaitStatus300(ctx, nav.FrameID, rawURL)
	// Final-URL sanity (r346, browser_finalurl346.go): fail
	// closed on unparseable/private/credentialed final URLs,
	// not scheme-only.
	if err := checkBrowserFinalURL346(ctx, guard, page.URL); err != nil {
		return nil, false, err
	}
	page.Dialogs325 = dialogs325.drain() + guard.drainContinueFailed328b() + loadFail358b.drain() + cdpLog360.drain() + windowOpen364b.drain() + frameNav368.drain() + withinDoc370.drain() + wsHandshakeResp375.drain() + frameAttach372.drain() + frameLoad374b.drain() + dialogClosed375b.drain() + wsClosed376b.drain()
	page.Auth327b = auth327b.drain()
	page.Interstitial359 = interstitial359.drain()
	return &page, loadTimedOut, nil
}

// browserExtractScript is the ONLY JavaScript this tool runs: a
// fixed extraction (title, final URL, visible text, links), with
// in-page caps so a huge page cannot produce a huge CDP reply.
// innerText is the rendered visible text (what a reader sees);
// textContent is the fallback for non-HTML documents.
// browserCollectSecretsScript is shared by extract and session
// snapshot: every editable value (input/textarea/select,
// contenteditable variants, open shadow roots, same-origin
// iframes) is collected in-page solely to redact it out of
// returned text. Anything that cannot be proven collected —
// walk/byte/line caps, designMode, a short (<4 char) value
// that cannot be redacted safely, a hyphenated custom element
// that may hide a closed-shadow editable whose composed text
// innerText would carry — withholds the text fail-closed
// instead. A closed shadow on a non-custom host (div/span) is
// undetectable here and is a documented residual
// (browser_session.go header), not covered by this withhold.
const browserCollectSecretsScript = `
  const collectSecrets = () => {
    let overflow = document.designMode === "on";
    const secrets = []; let secretBytes = 0, visited = 0;
    const withheld = "[withheld: page has too many editable fields to redact safely]";
    // r498 (lean385 item3): values that cannot be collected for
    // body redaction — short (<4), lines past 200, variants past
    // the byte cap — are still known values, so keep them as
    // title-only secrets. Search titles echo typed queries, so
    // dropping them leaked a short secret raw in the title while
    // the body was withheld. Bounded; past the bound the title
    // itself is withheld fail-closed.
    const titleSecrets498 = []; let titleUnsafe498 = false;
    const addTitleSecret498 = raw => {
      const t = String(raw || "").trim();
      if (!t) return;
      if (titleSecrets498.length >= 10000) { titleUnsafe498 = true; return; }
      if (!titleSecrets498.includes(t)) titleSecrets498.push(t);
    };
    const addSecret = raw => {
      const v = String(raw || "").trim();
      if (!v) return;
      if (v.length < 4) { overflow = true; addTitleSecret498(v); return; }
      const lines = v.split(/\n/);
      if (lines.length > 200) {
        overflow = true;
        for (const line of lines.slice(200)) addTitleSecret498(line);
      }
      const variants = [v, v.replace(/\s+/g, " "), v.replace(/\u00a0/g, " ")];
      for (const line of lines.slice(0, 200)) variants.push(line.trim());
      for (let i = 0; i < variants.length; i++) {
        const t = variants[i];
        if (t.length < 4) { addTitleSecret498(t); continue; }
        secretBytes += t.length;
        if (secretBytes > 262144) {
          overflow = true;
          for (let j = i; j < variants.length; j++) addTitleSecret498(variants[j]);
          return;
        }
        secrets.push(t);
      }
    };
    const scan = (root, depth) => {
      if (depth > 8) { overflow = true; return; }
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT);
      let node; const roots = [];
      while ((node = walker.nextNode())) {
        if (++visited > 20000) { overflow = true; return; }
        const tag = node.tagName;
        const editable = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" ||
          node.isContentEditable || (node.hasAttribute && node.hasAttribute("contenteditable"));
        if (editable) addSecret(node.value !== undefined ? node.value : (node.innerText || node.textContent || ""));
        if (node.shadowRoot) roots.push(node.shadowRoot);
        else if (tag && tag.includes("-")) overflow = true;
        if (tag === "IFRAME") { try { if (node.contentDocument) roots.push(node.contentDocument); } catch (e) {} }
      }
      for (const r of roots) scan(r, depth + 1);
    };
    scan(document.documentElement, 0);
    secrets.sort((x, y) => y.length - x.length);
    const redact = s => {
      if (overflow) return withheld;
      let out = String(s || "");
      for (const v of secrets) out = out.split(v).join("[field value redacted]");
      return out;
    };
    // r384: the page title is never withheld for editable-field
    // count (Atlas fail2) — it is not field content. Known
    // collected secrets are still redacted out of it; page
    // text/elements keep the fail-closed withheld path above.
    const redactTitle384 = s => {
      let out = String(s || "");
      // r389: titleExempt389 is the value Orion itself typed in
      // this chain (approval-shown, e.g. a search query) — it is
      // not a secret from the model, so it stays in the title.
      // Every other collected value is still redacted here, and
      // body/element redaction above is untouched.
      const exempt389 = (typeof titleExempt389 === "string") ? titleExempt389.trim() : "";
      // r512 (Vega union390 residual 3): mirror addSecret's
      // variant construction — per-line variants of a multiline
      // typed value are collected as secrets, so they must be
      // exempt here too or a title echoing one typed line
      // redacts. Other fields' lines still redact.
      const exemptVariants389 = exempt389
        ? [exempt389, exempt389.replace(/\s+/g, " "),
           exempt389.replace(/\u00a0/g, " "),
           ...exempt389.split(/\n/).map(l => l.trim()).filter(Boolean)]
        : [];
      for (const v of secrets) {
        if (exemptVariants389.includes(v)) continue;
        out = out.split(v).join("[field value redacted]");
      }
      // r498: title-only (short/partially-dropped) values redact
      // token-boundary-wise only, so an innocent word containing
      // the short value as a substring is not mangled. Unknown
      // overflow (walk/depth/custom-element/designMode) keeps
      // the r384 title tradeoff — documented residual.
      if (titleUnsafe498) return withheld;
      titleSecrets498.sort((x, y) => y.length - x.length);
      for (const v of titleSecrets498) {
        if (exemptVariants389.includes(v)) continue;
        const esc498 = v.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
        out = out.replace(new RegExp("(^|[^A-Za-z0-9])" + esc498 + "(?![A-Za-z0-9])", "g"),
          "$1[field value redacted]");
      }
      return out;
    };
    return {overflow, redact, redactTitle384, withheld};
  };
`

const browserExtractScript = `(() => {` + browserCollectSecretsScript + `
  const {overflow, redact, redactTitle384, withheld} = collectSecrets();
  const text = overflow ? withheld
    : redact((document.body && (document.body.innerText || document.body.textContent)) || "");
  const links = [];
  const walker = document.createTreeWalker(document.documentElement, NodeFilter.SHOW_ELEMENT);
  let node, visited = 0;
  while ((node = walker.nextNode()) && links.length < 50) {
    if (++visited > 20000) break;
    if (node.tagName === "A" && node.hasAttribute("href"))
      links.push({text: redact((node.innerText || node.textContent || "").trim()).slice(0, 200),
        href: overflow ? "" : redact(String(node.href)).slice(0, 2048)});
  }
  return JSON.stringify({
    title: redactTitle384(String(document.title || "")).slice(0, 500),
    url: String(location.href).slice(0, 4096),
    text: text.slice(0, 100000),
    links: links
  });
})()`

type browserPage struct {
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
	// HTTPStatus is the main document's final HTTP status
	// (r300/r352b, restored r355), set by drivePage from
	// Network events after decode — never from page JSON.
	// 0 = unknown.
	HTTPStatus int `json:"-"`
	Links      []struct {
		Text string `json:"text"`
		Href string `json:"href"`
	} `json:"links"`
	// Dialogs325 is r325 dialog evidence recorded by drivePage,
	// never decoded from the page.
	Dialogs325 string `json:"-"`
	// Auth327b is r327b auth-challenge evidence recorded by
	// drivePage, never decoded from the page.
	Auth327b string `json:"-"`
	// Interstitial359 is r359 interstitial evidence recorded
	// by drivePage, never decoded from the page.
	Interstitial359 string `json:"-"`
}

// shapeBrowserResult renders the extraction for the model: header
// (final URL, title), capped text with an explicit truncation
// note, then the capped link list. Downstream M-C7 truncation is
// a second net, not the primary cap.
func shapeBrowserResult(page *browserPage, maxChars int, loadTimedOut bool) string {
	var b strings.Builder
	pageURL := stripURLSecrets(page.URL)
	if strings.HasPrefix(strings.ToLower(page.URL), "data:") {
		pageURL = "data:text/html (inline)"
	}
	fmt.Fprintf(&b, "Browser page: %s\n", pageURL)
	if page.HTTPStatus != 0 {
		fmt.Fprintf(&b, "HTTP status: %d\n", page.HTTPStatus)
		if page.HTTPStatus >= 400 {
			b.WriteString("(error response — the text below is the error page, not the requested content)\n")
		}
	}
	if title := sanitizeSessionField(page.Title, 200); title != "" {
		fmt.Fprintf(&b, "Title: %s\n", title)
	}
	if loadTimedOut {
		b.WriteString("(page load timed out; showing what had rendered)\n")
	}
	if page.Dialogs325 != "" {
		b.WriteString(strings.TrimSpace(page.Dialogs325) + "\n")
	}
	if page.Auth327b != "" {
		b.WriteString(strings.TrimSpace(page.Auth327b) + "\n")
	}
	if page.Interstitial359 != "" {
		b.WriteString(strings.TrimSpace(page.Interstitial359) + "\n")
	}
	text := strings.TrimSpace(page.Text)
	if text == "" {
		b.WriteString("\n[no visible text extracted from the rendered page]\n")
	} else {
		b.WriteString("\n")
		if utf8.RuneCountInString(text) > maxChars {
			runes := []rune(text)
			b.WriteString(string(runes[:maxChars]))
			fmt.Fprintf(&b, "\n[truncated: showing %d of %d chars of page text; raise max_chars for more]\n", maxChars, len(runes))
		} else {
			b.WriteString(text)
			b.WriteString("\n")
		}
	}
	if len(page.Links) > 0 {
		b.WriteString("\nLinks:\n")
		for i, l := range page.Links {
			if i >= maxBrowserLinks {
				break
			}
			href := stripURLSecrets(l.Href)
			if href == "(non-http page)" {
				continue // javascript:/data:/file: hrefs never returned
			}
			label := sanitizeSessionField(l.Text, 200)
			if label == "" {
				label = href
			}
			fmt.Fprintf(&b, "- %s <%s>\n", label, href)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// pageTargetWSURL reads /json/list from the browser's loopback
// CDP HTTP endpoint and returns the page target's websocket URL.
// The HTTP client never uses a proxy: the endpoint is loopback
// and an environment proxy must not see (or break) it.
func pageTargetWSURL(ctx context.Context, port int) (string, error) {
	client := &http.Client{
		Transport: &http.Transport{Proxy: nil},
		Timeout:   5 * time.Second,
		// Never follow a redirect from the DevTools endpoint:
		// that would be a daemon-issued GET to an attacker-chosen
		// (possibly loopback/private) URL.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	deadline := time.Now().Add(browserLaunchTimeout)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("http://127.0.0.1:%d/json/list", port), nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				body = nil
			}
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			if json.Unmarshal(body, &targets) == nil {
				for _, target := range targets {
					if target.Type == "page" && target.WebSocketDebuggerURL != "" &&
						validateDebuggerWSURL(target.WebSocketDebuggerURL, port) == nil {
						return target.WebSocketDebuggerURL, nil
					}
				}
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return "", fmt.Errorf("browser DevTools endpoint on 127.0.0.1:%d never listed a page target", port)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ---- SSRF guard ---------------------------------------------------

// browserGuard validates URLs the browser may fetch: the main
// target before launch and every intercepted request during the
// load. Host verdicts are cached per call so a page with many
// subresources on one host resolves once.
type browserGuard struct {
	trusted []*net.IPNet
	// allowPrivate is the full-access session leg (slice 213):
	// loopback/private/link-local targets allowed. Zero (the
	// extract guard, and every default-mode guard) is
	// public-only.
	allowPrivate bool
	mu           sync.Mutex
	verdict      map[string]error // host -> nil (public) or refusal
	// sem bounds concurrent paused-request verdicts: a page
	// firing thousands of subresource requests must not spawn
	// thousands of DNS-resolving goroutines in the daemon.
	sem chan struct{}
	// contFail328b records continue-verdict delivery failures
	// for this action (r328b); drained into the result beside
	// dialog evidence. Guard is created per action, so lines
	// never leak across actions.
	contFail328b contFailRecorder328b
}

func newBrowserGuard(trusted []*net.IPNet) *browserGuard {
	return &browserGuard{trusted: trusted, verdict: map[string]error{}, sem: make(chan struct{}, 32)}
}

// sessionGuard is the guard for the operator's existing Firefox
// session: mode-aware (slice 213). Full access relaxes the
// private/loopback refusal (the main user opening its own
// router/localhost); default is the strict public-only guard.
// The headless extract path never uses this — it keeps
// newBrowserGuard in both modes.
func (t *browserTool) sessionGuard() *browserGuard {
	g := newBrowserGuard(t.trusted)
	g.allowPrivate = t.deps.AccessMode.Full()
	return g
}

// errNonPublicBrowserTarget marks a guard refusal whose only
// cause is a non-public target address. The auto ladder uses it
// to fall through to the session leg in full mode (where the
// session guard allows private targets) while keeping scheme/
// credential refusals terminal in both modes.
var errNonPublicBrowserTarget = errors.New("non-public browser target")

// acquire takes a verdict slot or reports false (caller fails
// the request closed rather than queueing unboundedly).
func (g *browserGuard) acquire() bool {
	select {
	case g.sem <- struct{}{}:
		return true
	default:
		return false
	}
}

func (g *browserGuard) release() { <-g.sem }

// checkMainURL validates the model-supplied target before launch.
func (g *browserGuard) checkMainURL(ctx context.Context, raw string) error {
	if raw == "" {
		return fmt.Errorf("url must not be empty: give the page to open")
	}
	if len(raw) > maxBrowserURLBytes {
		return fmt.Errorf("url is %d bytes, over the %d limit", len(raw), maxBrowserURLBytes)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("url %q does not parse: %v", raw, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "data":
		// Inline markup only: data:text/html renders in an opaque
		// origin with no network/file access.
		rest := strings.ToLower(raw[len("data:"):])
		if rest == "text/html" || strings.HasPrefix(rest, "text/html;") ||
			strings.HasPrefix(rest, "text/html,") {
			return nil
		}
		return fmt.Errorf("refusing data: URL that is not text/html")
	case "http", "https":
		return g.checkHTTPURL(ctx, u)
	default:
		return fmt.Errorf("refusing URL scheme %q: only public http/https (and inline data:text/html) pages may be opened", u.Scheme)
	}
}

// checkRequestURL validates one intercepted request. Inline
// schemes (data/blob/about) carry no network fetch and are
// allowed as subresources; http/https goes through the same
// public-address check as the main target; everything else
// (file, chrome, ws to private, ...) is blocked.
func (g *browserGuard) checkRequestURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("unparseable request URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "data", "blob", "about":
		return nil
	case "http", "https", "ws", "wss":
		return g.checkHTTPURL(ctx, u)
	default:
		return fmt.Errorf("blocked request scheme %q", u.Scheme)
	}
}

func (g *browserGuard) checkHTTPURL(ctx context.Context, u *url.URL) error {
	if u.Host == "" {
		return fmt.Errorf("URL %q has no host", u.Redacted())
	}
	if u.User != nil {
		return fmt.Errorf("refusing URL with embedded credentials")
	}
	host := stripFetchHost(u.Host)
	g.mu.Lock()
	if verdict, ok := g.verdict[host]; ok {
		g.mu.Unlock()
		return verdict
	}
	g.mu.Unlock()
	err := g.resolvePublic(ctx, host)
	g.mu.Lock()
	g.verdict[host] = err
	g.mu.Unlock()
	return err
}

// parseBrowserHostIP parses an IP-literal host the way a browser
// URL parser does, including inet_aton forms net.ParseIP rejects
// (0x7f000001, 2130706433, 127.1, 0177.0.0.1, 0): browsers
// canonicalise those to dotted quads, so a guard that treats
// them as DNS names can be walked straight to loopback. ok=false
// means "not an IP literal, resolve as a hostname".
func parseBrowserHostIP(host string) (net.IP, bool) {
	if ip := net.ParseIP(host); ip != nil {
		return ip, true
	}
	parts := strings.Split(strings.TrimSuffix(host, "."), ".")
	if len(parts) > 4 {
		return nil, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		if part == "" {
			return nil, false
		}
		v, err := strconv.ParseUint(part, 0, 64)
		if err != nil {
			// Decimal with leading zeros is octal in inet_aton;
			// ParseUint base 0 already handles 0x/0o/leading-0.
			return nil, false
		}
		vals[i] = v
	}
	// inet_aton packing: last part fills the remaining bytes.
	n := len(vals)
	for i := 0; i < n-1; i++ {
		if vals[i] > 255 {
			return nil, false
		}
	}
	lastBits := uint(8 * (5 - n))
	if vals[n-1] >= (uint64(1) << lastBits) {
		return nil, false
	}
	var addr uint32
	for i := 0; i < n-1; i++ {
		addr |= uint32(vals[i]) << (24 - 8*uint(i))
	}
	addr |= uint32(vals[n-1])
	return net.IPv4(byte(addr>>24), byte(addr>>16), byte(addr>>8), byte(addr)), true
}

// resolvePublic requires EVERY address the host resolves to be
// public (isPublicIP + trusted egress CIDRs) — the web_fetch
// rule, so a host answering public+private is refused whole.
// The allowPrivate (full-access session) leg instead accepts
// loopback/private/link-local addresses and names only the
// browser can resolve (mDNS/LAN DNS).
func (g *browserGuard) resolvePublic(ctx context.Context, host string) error {
	// Percent-encoded and non-ASCII hosts are canonicalised by
	// browsers (percent-decode + IDNA/punycode) in ways the
	// daemon resolver does not reproduce: refuse rather than
	// guess which host the browser will actually reach.
	for _, r := range host {
		if r > 127 || r == '%' {
			return fmt.Errorf("refusing host %q with percent-encoding or non-ASCII characters", host)
		}
	}
	if ip, ok := parseBrowserHostIP(host); ok {
		if !ipAllowed(ip, g.trusted, g.allowPrivate) {
			return fmt.Errorf("%w: refusing to open a non-public address %q (loopback/private/link-local targets are blocked)", errNonPublicBrowserTarget, host)
		}
		return nil
	}
	resolveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := fetchResolver.LookupIP(resolveCtx, "ip", host)
	if err != nil {
		if g.allowPrivate {
			// Full access: the browser resolves names the
			// daemon cannot (mDNS .local, LAN DNS). The main
			// user could open the name by hand; do not refuse
			// what only the browser can resolve.
			return nil
		}
		return fmt.Errorf("cannot resolve host %q: %w", host, err)
	}
	if len(ips) == 0 {
		if g.allowPrivate {
			return nil
		}
		return fmt.Errorf("host %q has no addresses", host)
	}
	if g.allowPrivate {
		// Any allowed address suffices: the browser picks, and
		// in full mode private picks are the owner's own LAN.
		for _, ip := range ips {
			if ipAllowed(ip, g.trusted, true) {
				return nil
			}
		}
		return fmt.Errorf("%w: refusing to open host %q: it resolves only to non-routable addresses", errNonPublicBrowserTarget, host)
	}
	for _, ip := range ips {
		if !isPublicIP(ip, g.trusted) {
			return fmt.Errorf("%w: refusing to open host %q: it resolves to non-public address %s (loopback/private/link-local targets are blocked)", errNonPublicBrowserTarget, host, ip)
		}
	}
	return nil
}

// handlePaused answers one Fetch.requestPaused event: continue
// the request when the guard allows its URL, fail it inside the
// browser otherwise. Runs on its own goroutine (CDP event
// dispatch), so DNS here never stalls the reader.
func (g *browserGuard) handlePaused(ctx context.Context, client *cdpClient, params json.RawMessage, sessionID string) {
	var p struct {
		RequestID string `json:"requestId"`
		Request   struct {
			URL string `json:"url"`
		} `json:"request"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.RequestID == "" {
		client.poison() // blocked request we cannot fail by id
		return
	}
	// Detached from the action ctx: the verdict must still be
	// delivered if the action timed out, or teardown would
	// release the blocked request.
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interceptVerdictTimeout)
	defer cancel()
	fail := func() bool {
		if _, err := client.callWithSession(callCtx, sessionID, "Fetch.failRequest", map[string]any{
			"requestId":   p.RequestID,
			"errorReason": "BlockedByClient",
		}); err != nil {
			client.poison() // fail verdict unproven: teardown must not release it
			return false
		}
		return true
	}
	if client.isClosing() || !g.acquire() {
		fail() // teardown fail-fast, or verdict slots exhausted
		return
	}
	defer g.release()
	if err := g.checkRequestURL(callCtx, p.Request.URL); err != nil {
		fail()
		return
	}
	if _, err := client.callWithSession(callCtx, sessionID, "Fetch.continueRequest", map[string]any{
		"requestId": p.RequestID,
	}); err != nil {
		// r328b: continue verdict undelivered — the approved
		// request is still paused. Fail it closed in-browser
		// (poison via fail() if that also fails) and record
		// evidence instead of stalling silently to nav timeout.
		g.recordContinueFailed328b(fail())
	}
}

// handleAttachedTarget guards a child target (popup tab,
// worker, OOPIF) the page created during an intercepted action:
// Fetch interception is installed on its session before it is
// resumed (waitForDebuggerOnStart), so a window.open to a
// private URL is verdicted like any in-tab request. If
// interception cannot be installed the target is closed and
// the client poisoned — never resumed unguarded.
func handleAttachedTarget(handlerCtx context.Context, client *cdpClient, params json.RawMessage) {
	var p struct {
		SessionID  string `json:"sessionId"`
		TargetInfo struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
		} `json:"targetInfo"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.SessionID == "" {
		client.poison()
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(handlerCtx), 5*time.Second)
	defer cancel()
	if _, err := client.callWithSession(ctx, p.SessionID, "Fetch.enable", map[string]any{
		"patterns":           []map[string]any{{"urlPattern": "*"}},
		"handleAuthRequests": true,
	}); err != nil {
		client.poison()
		if p.TargetInfo.TargetID != "" {
			_, _ = client.call(ctx, "Target.closeTarget", map[string]any{"targetId": p.TargetInfo.TargetID})
		}
		return
	}
	// r325+r345, restored r363: enable Page on child
	// page/iframe targets before resume so a popup JS dialog
	// fires Page.javascriptDialogOpening on its session and
	// drivePage can dismiss it; workers have no Page domain.
	// Refusal fails closed (poison + close, no resume) like
	// the Fetch leg above — resuming unguarded hangs silently
	// on a dialog (browser_childpage345.go). Dropped by the
	// finalurl346 promotion (893b1fbe) whole-file browser.go
	// replacement; helper survived with zero callers.
	if !enableChildPage345(ctx,
		func(callCtx context.Context, sess, method string, prm map[string]any) error {
			_, err := client.callWithSession(callCtx, sess, method, prm)
			return err
		},
		func(callCtx context.Context, method string, prm map[string]any) error {
			_, err := client.call(callCtx, method, prm)
			return err
		},
		client.poison, p.SessionID, p.TargetInfo.TargetID, p.TargetInfo.Type) {
		return
	}
	// r336b: resume refusal fails closed (poison + close child)
	// like the Fetch.enable leg above — a discarded result left
	// the paused child hanging the main page silently
	// (browser_childresume336b.go).
	resumeChildTarget336b(ctx,
		func(callCtx context.Context, sess, method string, prm map[string]any) error {
			_, err := client.callWithSession(callCtx, sess, method, prm)
			return err
		},
		func(callCtx context.Context, method string, prm map[string]any) error {
			_, err := client.call(callCtx, method, prm)
			return err
		},
		client.poison, p.SessionID, p.TargetInfo.TargetID)
}

// cdpEvaluateIsolated runs a fixed script in an isolated world
// the page cannot monkey-patch (its JSON/querySelector/prototype
// overrides live in the main world). No main-world fallback: if
// the isolated world cannot be created, evaluation is refused.
func cdpEvaluateIsolated(ctx context.Context, client *cdpClient, expr string) (string, error) {
	raw, err := client.call(ctx, "Page.getFrameTree", map[string]any{})
	if err != nil {
		return "", fmt.Errorf("CDP Page.getFrameTree: %w", err)
	}
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := json.Unmarshal(raw, &tree); err != nil || tree.FrameTree.Frame.ID == "" {
		return "", fmt.Errorf("CDP Page.getFrameTree returned no frame")
	}
	raw, err = client.call(ctx, "Page.createIsolatedWorld", map[string]any{
		"frameId": tree.FrameTree.Frame.ID, "worldName": "orion",
		"grantUniveralAccess": false,
	})
	if err != nil {
		return "", fmt.Errorf("CDP Page.createIsolatedWorld: %w", err)
	}
	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := json.Unmarshal(raw, &world); err != nil || world.ExecutionContextID == 0 {
		return "", fmt.Errorf("CDP Page.createIsolatedWorld returned no context")
	}
	raw, err = client.call(ctx, "Runtime.evaluate", map[string]any{
		"expression": expr, "returnByValue": true, "awaitPromise": true,
		"contextId": world.ExecutionContextID,
	})
	if err != nil {
		return "", err
	}
	// r342: non-string result fails closed naming the type
	// instead of returning "" nil (browser_evaltype342.go).
	return decodeCDPEvaluate342(raw)
}

// overflowVerdict turns an intercept event that arrived while
// handler capacity was exhausted into a fire-and-forget fail
// command (see cdpClient.onOverflow): bounded goroutines, and
// the blocked request is failed rather than dropped/released.
func overflowVerdict(method string, params json.RawMessage) (string, any, bool) {
	switch method {
	case "Fetch.requestPaused":
		var p struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(params, &p) == nil && p.RequestID != "" {
			return "Fetch.failRequest", map[string]any{
				"requestId": p.RequestID, "errorReason": "BlockedByClient"}, true
		}
	case "Page.javascriptDialogOpening":
		// r325: a dropped dialog event leaves page JS blocked;
		// dismiss fire-and-forget (never accept), evidence is
		// lost on this path but the page unblocks.
		return "Page.handleJavaScriptDialog", map[string]any{"accept": false}, true
	case "Fetch.authRequired":
		// r327b: a dropped auth event leaves the request paused;
		// cancel fire-and-forget (never credentials), evidence
		// is lost on this path but the page unblocks.
		var p struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(params, &p) == nil && p.RequestID != "" {
			return "Fetch.continueWithAuth", map[string]any{
				"requestId":             p.RequestID,
				"authChallengeResponse": map[string]any{"response": "CancelAuth"},
			}, true
		}
	case "network.authRequired":
		// r329: a dropped auth event leaves the request
		// blocked; cancel fire-and-forget (never credentials),
		// evidence is lost on this path but the page unblocks.
		var p struct {
			IsBlocked bool `json:"isBlocked"`
			Request   struct {
				Request string `json:"request"`
			} `json:"request"`
		}
		if json.Unmarshal(params, &p) == nil && p.IsBlocked && p.Request.Request != "" {
			return "network.continueWithAuth", map[string]any{
				"request": p.Request.Request, "action": "cancel"}, true
		}
	case "network.beforeRequestSent":
		var p struct {
			IsBlocked bool `json:"isBlocked"`
			Request   struct {
				Request string `json:"request"`
			} `json:"request"`
		}
		if json.Unmarshal(params, &p) == nil && p.IsBlocked && p.Request.Request != "" {
			return "network.failRequest", map[string]any{"request": p.Request.Request}, true
		}
	}
	return "", nil, false
}

// redactBrowserURL renders a URL for error messages without any
// embedded credentials or a long data: payload. r677: u.Redacted()
// masks only the userinfo password — query/fragment passed through
// verbatim, so navigation-failure / session-refusal / browser-auto
// errors echoed an email-code login link's ?code=/#token to the
// model (r674 scrubbed only chainWrap668 base errors). Pure
// strings/net-url core (Windows-ready): http/https with a host
// keeps scheme/host/path (stripURLSecrets policy) and drops
// userinfo/query/fragment; about:blank is verbatim; every other
// scheme is scheme-only, its payload is the secret.
func redactBrowserURL(raw string) string {
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		return "data:text/html (inline)"
	}
	if raw == "about:blank" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return "(unparseable URL)"
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" {
		return scheme + ": (redacted)"
	}
	u.Scheme = scheme
	u.User, u.RawQuery, u.ForceQuery, u.Fragment = nil, "", false, ""
	u.RawFragment = ""
	return u.String()
}
