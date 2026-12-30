// Package tools — self_setup: capability detection + setup proposals.
//
// When a computer-use tool needs a capability the machine does not
// have yet (no screenshot backend, /dev/uinput not writable, the
// ydotoold socket absent), Orion must not dead-end with a bare
// error, and must NEVER collect or persist a sudo password — not in
// chat, config, logs or code. Instead it explains what is missing
// and why, asks permission in chat (the ask_user_question Telegram
// approval card), and offers a one-time command the OWNER runs in
// their own terminal (their password, if sudo asks, is typed there
// and never reaches Orion). Only where a rule can be genuinely
// scoped to one exact command line does it also offer a sudoers
// rule the owner approves once (validated with visudo before it is
// installed). Where the passwordless version would be
// root-equivalent — /dev/uinput, whose setup needs tee into
// /etc/udev/rules.d plus udevadm — there is NO sudoers alternative:
// owner-command only, and the consent text says why instead of
// claiming a scope the rule does not have.
//
// This tool is the detection + proposal half: read-only probes and
// proposal text. It executes nothing, installs nothing and runs no
// sudo itself — execution under an approved sudoers rule is a later
// slice, gated on the owner's explicit approval of the exact rule
// text this tool produces.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"strconv"
	"strings"

	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// Capability IDs, stable in tool results and error hints.
const (
	capScreenshotBackend = "screenshot_backend"
	capUinput            = "uinput"
	capYdotoolSocket     = "ydotool_socket"
)

// capabilityProbes are the injectable seams: production probes touch
// PATH, /dev and the runtime dir; tests substitute fakes so the
// detection logic is verified without depending on the host.
type capabilityProbes struct {
	lookPath   func(name string) (string, error)
	writable   func(path string) bool
	stat       func(path string) (os.FileInfo, error)
	socketPath func() (string, error)
	getenv     func(string) string
	username   func() string
}

// setupLookPath1236 resolves name against the scrubbed +
// ~/.local/bin-augmented child env's PATH (path1216), not the
// daemon PATH exec.LookPath would use, so the capability probe
// agrees with the input/screenshot exec legs: a user-installed
// ydotool/backend only in ~/.local/bin counts as installed.
// Scrub runs first — no secret can return. Slash names keep
// exec.LookPath semantics via lookPathInEnv1227.
func setupLookPath1236(name string) (string, error) {
	return lookPathInEnv1227(name, shellEnv1216(scrubEnv()))
}

func defaultCapabilityProbes() capabilityProbes {
	return capabilityProbes{
		lookPath:   setupLookPath1236,
		writable:   defaultWritable,
		stat:       os.Stat,
		socketPath: defaultYdotoolSocketPath,
		getenv:     os.Getenv,
		username:   defaultUsername,
	}
}

// accessWOK is W_OK from unistd.h (syscall does not export it).
const accessWOK uint32 = 0x2

// defaultWritable reports whether this process may write path via
// access(W_OK) — the kernel's own answer, honouring POSIX ACLs
// (the uaccess grant a successful setup installs), group
// membership and root, where mode-bit arithmetic was blind: an
// ACL-granted /dev/uinput read not-writable forever and setup
// looped. access() opens nothing, so probing cannot create or
// disturb the device. (access uses real uid/gid; Orion runs as
// the owner, so real == effective in the supported deployment.)
func defaultWritable(path string) bool {
	return accessWritable(path, launchargs.Access)
}

func accessWritable(path string, access func(string, uint32) error) bool {
	return access(path, accessWOK) == nil
}

// defaultUsername resolves the owner account name for sudoers text
// from the passwd entry for this process's uid — never $USER,
// which any caller can spoof (USER=ALL would otherwise mint a
// blanket rule). Unresolvable returns "": the sudoers alternative
// is then omitted entirely, because a placeholder username in an
// installed rule breaks sudo.
func defaultUsername() string {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return ""
	}
	return sanitiseUsername(u.Username)
}

// sanitiseUsername admits only names safe in a sudoers user field:
// no reserved ALL, no leading digit or dash (option-shaped), no
// exotic characters. Anything else is unresolvable ("").
func sanitiseUsername(name string) string {
	if name == "" || len(name) > 32 || name == "ALL" {
		return ""
	}
	if c := name[0]; c >= '0' && c <= '9' || c == '-' {
		return ""
	}
	for _, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' ||
			r >= '0' && r <= '9' || r == '_' || r == '-'
		if !ok {
			return ""
		}
	}
	return name
}

// capabilityStatus is one probed capability.
type capabilityStatus struct {
	ID      string `json:"id"`
	Present bool   `json:"present"`
	Detail  string `json:"detail"`
}

// probeCapabilities checks every known capability. Pure apart from
// the injected probes; spawns nothing.
func probeCapabilities(p capabilityProbes) []capabilityStatus {
	return []capabilityStatus{
		probeScreenshotBackend(p),
		probeUinput(p),
		probeYdotoolSocket(p),
	}
}

// probeScreenshotBackend mirrors the real capture chain
// (screenshot.go captureBackends + sessionKindFrom): a backend
// only counts if it can capture THIS session — scrot on Wayland
// or grim on X11 is installed-but-unusable, and with no graphical
// session nothing can capture.
func probeScreenshotBackend(p capabilityProbes) capabilityStatus {
	session := sessionKindFrom(p.getenv)
	if session == "" {
		return capabilityStatus{ID: capScreenshotBackend,
			Detail: "no graphical session (WAYLAND_DISPLAY and DISPLAY both unset), so no screenshot backend can capture"}
	}
	var unusable, checked []string
	for _, b := range captureBackends {
		path, err := p.lookPath(b.binaryName())
		if !backendSupports(b, session) {
			if err == nil && path != "" {
				unusable = append(unusable, b.name)
			}
			continue
		}
		checked = append(checked, b.name)
		if err == nil && path != "" {
			detail := "screenshot backend present for this " + session + " session: " + b.name + " (" + path + ")"
			if b.name == "portal" {
				// gdbus on PATH is not proof the portal
				// service offers Screenshot; the capture
				// chain probes the interface per call and
				// falls through when it is absent.
				detail += "; the portal Screenshot interface itself is verified at capture time"
			}
			return capabilityStatus{ID: capScreenshotBackend, Present: true, Detail: detail}
		}
	}
	detail := "no screenshot backend for this " + session + " session on PATH (checked " +
		strings.Join(checked, ", ") + ")"
	if len(unusable) > 0 {
		detail += "; installed but cannot capture " + session + ": " + strings.Join(unusable, ", ")
	}
	return capabilityStatus{ID: capScreenshotBackend, Detail: detail}
}

func probeUinput(p capabilityProbes) capabilityStatus {
	if p.writable("/dev/uinput") {
		return capabilityStatus{ID: capUinput, Present: true,
			Detail: "/dev/uinput is writable by this user"}
	}
	return capabilityStatus{ID: capUinput,
		Detail: "/dev/uinput is not writable by this user (missing device or no uaccess/group permission)"}
}

func probeYdotoolSocket(p capabilityProbes) capabilityStatus {
	if _, err := p.lookPath("ydotool"); err != nil {
		return capabilityStatus{ID: capYdotoolSocket,
			Detail: "ydotool is not installed (no ydotool binary on PATH), so no ydotoold socket can exist"}
	}
	sock, err := p.socketPath()
	if err != nil {
		return capabilityStatus{ID: capYdotoolSocket,
			Detail: "cannot resolve the ydotool socket path: " + err.Error()}
	}
	fi, err := p.stat(sock)
	if err != nil || fi.Mode()&os.ModeSocket == 0 {
		return capabilityStatus{ID: capYdotoolSocket,
			Detail: "ydotool is installed but there is no ydotoold socket at " + sock + " (daemon not running, or socket elsewhere)"}
	}
	return capabilityStatus{ID: capYdotoolSocket, Present: true,
		Detail: "ydotoold socket file present at " + sock + " (existence only, not connect-tested)"}
}

// setupProposal is the structured ask for one missing capability:
// what is missing, why Orion needs it, the exact one-time command
// for the owner's terminal, and — only where genuinely scopable —
// the sudoers alternative (otherwise the text explains why there
// is none). Neither path ever asks the owner for a password.
type setupProposal struct {
	Capability         string `json:"capability"`
	Missing            string `json:"missing"`
	Why                string `json:"why"`
	OwnerCommand       string `json:"owner_command"`
	SudoersAlternative string `json:"sudoers_alternative"`
}

// setupProposals builds a proposal per missing capability, in
// probe order. Present capabilities get none.
func setupProposals(statuses []capabilityStatus, p capabilityProbes) []setupProposal {
	var out []setupProposal
	for _, s := range statuses {
		if s.Present {
			continue
		}
		switch s.ID {
		case capScreenshotBackend:
			out = append(out, screenshotProposal(s, p))
		case capUinput:
			out = append(out, uinputProposal(s, p))
		case capYdotoolSocket:
			out = append(out, ydotoolProposal(s, p))
		}
	}
	return out
}

// screenshotPackage picks the capture route for the owner's
// desktop: KDE→spectacle, wlroots→grim, everything else→the
// portal Screenshot packages (GNOME Shell denies the Screenshot
// D-Bus API gnome-screenshot uses, so on GNOME/Ubuntu the
// sanctioned route is xdg-desktop-portal + its GNOME backend +
// gdbus from libglib2.0-bin).
func screenshotPackage(p capabilityProbes) string {
	desktop := strings.ToLower(p.getenv("XDG_CURRENT_DESKTOP"))
	switch {
	case strings.Contains(desktop, "kde") || strings.Contains(desktop, "plasma"):
		return "spectacle"
	case strings.Contains(desktop, "sway") || strings.Contains(desktop, "hyprland") ||
		strings.Contains(desktop, "wlroots"):
		return "grim"
	default:
		return "xdg-desktop-portal xdg-desktop-portal-gnome libglib2.0-bin"
	}
}

func screenshotProposal(s capabilityStatus, p capabilityProbes) setupProposal {
	if sessionKindFrom(p.getenv) == "" {
		// No graphical session: installing a package cannot fix
		// that, so no apt command and no sudoers alternative —
		// point at the session itself.
		return setupProposal{
			Capability:         s.ID,
			Missing:            s.Detail,
			Why:                "the screenshot and ground tools capture the desktop through the desktop's own tool; without a graphical session there is no desktop to capture, whatever is installed",
			OwnerCommand:       "log into a graphical desktop session on this machine and run Orion from within it (so WAYLAND_DISPLAY or DISPLAY is set), then ask again — no install is needed for this step",
			SudoersAlternative: "not offered: there is no graphical session to capture, and installing a package cannot create one — once Orion runs inside a graphical session, re-check and any missing backend will get its own proposal",
		}
	}
	pkg := screenshotPackage(p)
	return setupProposal{
		Capability:   s.ID,
		Missing:      s.Detail,
		Why:          "the screenshot and ground tools capture the desktop through the desktop's own tool; without one Orion cannot see the screen at all",
		OwnerCommand: "sudo apt install -y " + pkg,
		SudoersAlternative: sudoersText(p, "screenshot",
			"/usr/bin/apt-get install -y "+pkg,
			"note: apt maintainer scripts run as root, so even this scoped rule is broad — the one-time command above is the safer choice"),
	}
}

func uinputProposal(s capabilityStatus, p capabilityProbes) setupProposal {
	return setupProposal{
		Capability: s.ID,
		Missing:    s.Detail,
		Why:        "ydotoold injects mouse/keyboard input through /dev/uinput; without write access the input tool cannot move, click or type (this is the ydotoold permission crash)",
		OwnerCommand: `echo 'KERNEL=="uinput", TAG+="uaccess"' | sudo tee /etc/udev/rules.d/99-orion-uinput.rules` +
			" && sudo udevadm control --reload-rules && sudo udevadm trigger --name-match=uinput",
		// Owner-command ONLY. A passwordless version would need
		// NOPASSWD tee into /etc/udev/rules.d (caller-chosen
		// content: a udev RUN+= line executes as root) plus
		// udevadm trigger — that is root-equivalent, not scoped,
		// so no sudoers alternative is offered at all.
		SudoersAlternative: "none — owner-command only: a passwordless version would have to let Orion write a udev rule and trigger udev, and a udev rule can run commands as root, so that would be root-equivalent rather than scoped. Run the one-time command above in your own terminal; it grants the locally logged-in user (uaccess), not everyone",
	}
}

func ydotoolProposal(s capabilityStatus, p capabilityProbes) setupProposal {
	if _, err := p.lookPath("ydotool"); err != nil {
		return setupProposal{
			Capability:   s.ID,
			Missing:      s.Detail,
			Why:          "the input tool drives the mouse and keyboard through the ydotool client and its ydotoold daemon socket",
			OwnerCommand: "sudo apt install -y ydotool && systemctl --user enable --now ydotoold",
			SudoersAlternative: sudoersText(p, "ydotool",
				"/usr/bin/apt-get install -y ydotool",
				"note: apt maintainer scripts run as root, so even this scoped rule is broad — the one-time command above is the safer choice; enabling the user daemon needs no sudo"),
		}
	}
	// Daemon down only: a user service, no sudo involved at all.
	return setupProposal{
		Capability:         s.ID,
		Missing:            s.Detail,
		Why:                "the input tool drives the mouse and keyboard through the ydotoold daemon socket; the client is installed but no daemon socket was found",
		OwnerCommand:       "systemctl --user enable --now ydotoold",
		SudoersAlternative: "not needed: ydotoold is a user service and starting it requires no sudo at all",
	}
}

// sudoersText renders the approve-once alternative for a command
// that can be genuinely scoped to one exact command line. The
// rule NEVER touches an owner-writable file: a predictable /tmp
// staging path invites a pre-planted symlink (redirecting the
// owner's printf) and a swap between validation and install
// (installing unvalidated content as root), defeating
// validate-then-install. Instead the rule literal appears once,
// in a shell variable, and travels by stdin to both
// `visudo -cf -` (validated BEFORE anything lands in
// /etc/sudoers.d — a broken file there breaks sudo itself) and
// `sudo install ... /dev/stdin` into a root-owned 0440 dot-temp
// name sudo ignores, then atomically renamed into place — so the
// validated bytes and the installed bytes are identical by
// construction. Each capability gets its own file, so approving
// one never overwrites another. The owner runs these in their
// own terminal; Orion never sees a password. An unresolvable
// username omits the alternative — never a placeholder in
// installable text. (The rule is single-quoted in the shell text;
// the sanitised username and the fixed apt command lines contain
// no single quote.)
func sudoersText(p capabilityProbes, slug, commands, note string) string {
	name := sanitiseUsername(p.username())
	if name == "" {
		return "not offered: Orion could not resolve your account name from the system password database, and a sudoers rule must name it exactly — run the one-time command above in your own terminal instead"
	}
	rule := name + " ALL=(root) NOPASSWD: " + commands
	file := "orion-selfsetup-" + slug
	return "approve once instead: run in your terminal: rule='" + rule +
		"'; printf '%s\\n' \"$rule\" | visudo -cf -" +
		" && printf '%s\\n' \"$rule\" | sudo install -o root -g root -m 0440 /dev/stdin /etc/sudoers.d/." + file + ".tmp" +
		" && sudo mv /etc/sudoers.d/." + file + ".tmp /etc/sudoers.d/" + file +
		" — the exact rule above is validated from stdin before it is installed (no temp file anyone could swap), in its own file so it cannot overwrite another capability's rule; afterwards Orion can run that exact command line without a password (" + note + ")"
}

// ---------------------------------------------------------------- tool

func init() {
	RegisterFactory("self_setup", func(deps ToolDeps) (Tool, error) {
		return &selfSetupTool{probes: defaultCapabilityProbes()}, nil
	})
}

type selfSetupTool struct {
	probes capabilityProbes
}

func (t *selfSetupTool) Name() string { return "self_setup" }

// RiskClass: read-only probes + proposal text; executes nothing.
func (t *selfSetupTool) RiskClass() permissions.Class { return permissions.ClassSafe }

func (t *selfSetupTool) Description() string {
	return "Check Orion's own machine capabilities (screenshot backend, /dev/uinput write access, ydotoold socket) and, for anything missing, get a structured setup proposal: what is missing, why, the exact one-time command the owner can run in their terminal, and, only where a rule can be genuinely scoped to one exact command, a sudoers alternative the owner can approve once (uinput is owner-command only: a passwordless udev-rule write would be root-equivalent). Call this when screenshot/ground/input fails for a missing backend, daemon or permission, then present the proposal and ask permission with ask_user_question before anything is set up. NEVER ask the user for their sudo password and never run sudo yourself: the owner either runs the command in their own terminal or, where one is offered, approves the sudoers rule once."
}

func (t *selfSetupTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"capability": map[string]any{
					"type":        "string",
					"description": "Optional: check only one capability — screenshot_backend, uinput or ydotool_socket. Omit to check all.",
				},
			},
		},
	}
}

type selfSetupArgs struct {
	Capability string `json:"capability"`
}

type selfSetupReport struct {
	AllPresent   bool               `json:"all_present"`
	Capabilities []capabilityStatus `json:"capabilities"`
	Proposals    []setupProposal    `json:"proposals,omitempty"`
	NextStep     string             `json:"next_step"`
}

func (t *selfSetupTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a selfSetupArgs
	if len(args) > 0 {
		if err := decodeArgs(t.Name(), args, &a); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	statuses := probeCapabilities(t.probes)
	if a.Capability != "" {
		var filtered []capabilityStatus
		for _, s := range statuses {
			if s.ID == a.Capability {
				filtered = append(filtered, s)
			}
		}
		if len(filtered) == 0 {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args",
				Err: fmt.Errorf("unknown capability %q (want screenshot_backend, uinput or ydotool_socket)", a.Capability)}
		}
		statuses = filtered
	}
	report := selfSetupReport{AllPresent: true, Capabilities: statuses}
	for _, s := range statuses {
		if !s.Present {
			report.AllPresent = false
		}
	}
	report.Proposals = setupProposals(statuses, t.probes)
	if report.AllPresent {
		report.NextStep = "everything checked is present; no setup needed"
	} else {
		report.NextStep = "present each proposal to the owner (what is missing, why, the exact command), ask permission with ask_user_question, and let the owner choose: run the one-time command in their own terminal, or — only where a proposal offers one — approve its sudoers rule once (uinput has none, by design). Never ask for or accept a sudo password in chat, and never run sudo yourself."
	}
	out, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "internal", Err: err}
	}
	return string(out), nil
}
