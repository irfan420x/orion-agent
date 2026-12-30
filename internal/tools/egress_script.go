package tools

// Egress identity resolver + exec seams (contract r61 D5/D6/D7c):
// the gate (permissions) must not grow FS/cwd knowledge, so the
// tools layer — which owns sandbox config — resolves each
// detected script form (shell_exec, and launch argv since slice
// 5) to its bound identity at gate time (card shows
// path/hash/verdict, approval binds them) and the shell/launch
// exec seams re-resolve and compare before spawn/candidate.
// Approve-X-run-Y, blind approval of an unresolvable script,
// script-carried blocked/metadata payloads, and detected forms
// with absent identity are refused, never carded/run. The one
// unbound run is the child-contained marker under re-verified
// M1 posture (no approver exists; the empty netns is the
// control). Friction + disclosure, labelled heuristic, not
// containment: unbound forms (module, remote code, stdin,
// make includes, go package) are labelled as such on the card.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/filelock"
	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/security"
)

// maxScriptScanBytes caps the text scan (D5): over it the form is
// identity-only fresh approval labelled `oversize unscanned`,
// hash still bound. Hashing itself is streamed, uncapped.
const maxScriptScanBytes = 1 << 20

type scriptResolver struct {
	cfg  sandbox.Config
	mode accessmode.Mode
}

// effectiveSandboxConfig is the ONE sandbox-posture decision for
// shell_exec (P0-4, r214): full access is the owner's explicit
// main-user mode, so the shell runs unsandboxed — sandbox off by
// decision, never via allow_unsandboxed_fallback (which this
// function never flips). Every other mode (default, zero, bogus —
// Normalize fails closed) returns cfg unchanged, so default-mode
// behaviour is byte-identical. Gate-time identity binding, the
// exec seam and Execute all consult this, so scripts always
// resolve in the FS view the shell will actually use.
func effectiveSandboxConfig(cfg sandbox.Config, mode accessmode.Mode) sandbox.Config {
	if mode.Full() {
		cfg.Enabled = false
	}
	return cfg
}

// NewEgressIdentityResolver builds the gate identity resolver for
// the given sandbox posture. Wired in app.newPermissionGate so
// every entrypoint (Telegram, CLI --yes) binds the same identity.
func NewEgressIdentityResolver(cfg sandbox.Config, mode accessmode.Mode) permissions.IdentityResolver {
	r := scriptResolver{cfg: effectiveSandboxConfig(cfg, mode), mode: mode}
	return func(tool, argsJSON string, forms []security.EgressForm) (permissions.EgressIdentity, error) {
		if permissions.NormalizeToolName(tool) == "launch" {
			return r.resolveLaunch(argsJSON, forms)
		}
		cmd := ""
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(argsJSON), &raw); err == nil {
			_ = json.Unmarshal(raw["command"], &cmd)
		}
		return r.resolve(tool, cmd, forms)
	}
}

func refusal(source, format string, args ...any) error {
	return &permissions.IdentityRefusal{Source: source, Msg: fmt.Sprintf(format, args...)}
}

// resolve maps detected forms + the command's script forms to the
// bound identity. A refusal error denies with no card.
func (r scriptResolver) resolve(tool, cmd string, forms []security.EgressForm) (permissions.EgressIdentity, error) {
	return r.resolveForms(tool, "shell", forms, security.ScriptForms(cmd))
}

// resolveLaunch is the D7c launch row: script argv forms resolve
// in launch's cwd/FS view (daemon cwd, unsandboxed — launch never
// runs in the shell sandbox), hash-bound and re-checked at the
// launch exec seam before any candidate is tried.
func (r scriptResolver) resolveLaunch(argsJSON string, forms []security.EgressForm) (permissions.EgressIdentity, error) {
	a, err := launchargs.Parse([]byte(argsJSON))
	if err != nil {
		return permissions.EgressIdentity{}, refusal("identity-unresolved", "launch identity unresolvable: invalid launch arguments; cannot approve blind")
	}
	seg, _ := a.Segment()
	daemon := scriptResolver{cfg: sandbox.Config{}, mode: r.mode}
	return daemon.resolveForms("launch", "launch", forms, security.ScriptFormsArgv(seg))
}

func (r scriptResolver) resolveForms(tool, prefix string, forms []security.EgressForm, scriptForms []security.ScriptForm) (permissions.EgressIdentity, error) {
	var scripts []permissions.BoundScript
	for _, f := range scriptForms {
		entries, err := r.resolveForm(f)
		if err != nil {
			return permissions.EgressIdentity{}, err
		}
		scripts = append(scripts, entries...)
	}
	dests := permissions.DestinationEntries(forms)
	var entries []string
	entries = append(entries, dests...)
	for _, s := range scripts {
		entries = append(entries, renderBoundScript(s))
	}
	if len(entries) == 0 {
		// Detected but formless (unparseable args): name the
		// uncertainty, never a guessed destination (slice 2).
		entries = append(entries, "unparseable "+prefix+" call (destination unknown)")
	}
	line := prefix + " network: "
	if len(dests) == 0 && len(scripts) > 0 {
		line = prefix + " script: "
	}
	if extra := len(entries) - 8; extra > 0 {
		line += fmt.Sprintf("+%d more; ", extra)
		entries = entries[:8]
	}
	line += strings.Join(entries, ", ")
	return permissions.EgressIdentity{
		State:   permissions.EgressIdentityBound,
		Tool:    tool,
		Line:    line,
		Forms:   forms,
		Scripts: scripts,
	}, nil
}

// renderBoundScript renders one identity entry: hash and verdict
// before path display (D6 amend2), so elision can only cut
// display, never the identity.
func renderBoundScript(s permissions.BoundScript) string {
	if !s.Bound {
		if s.Path != "" {
			return fmt.Sprintf("%s %s %s", s.Label, s.Verdict, permissions.PathDisplay(s.Path))
		}
		return fmt.Sprintf("%s %s", s.Label, s.Verdict)
	}
	out := fmt.Sprintf("%s sha256:%s %s", s.Label, s.Hash[:16], s.Verdict)
	if strings.Contains(s.Verdict, "unscanned") {
		out += fmt.Sprintf(" %dB", s.Size)
	}
	if s.Path != "" {
		out += " " + permissions.PathDisplay(s.Path)
	}
	return out
}

// baseDir is the resolution base matching the FS view the shell
// will use: sandboxed commands run in /work (host <root>/work);
// unsandboxed inherit the process cwd (shell.go sets no Dir).
func (r scriptResolver) baseDir() (string, error) {
	if r.cfg.Enabled {
		root := r.cfg.Resolve("").Root
		if root == "" {
			return "", refusal("identity-unresolved", "script identity unresolvable: sandbox root unknown; cannot approve blind")
		}
		return filepath.Join(root, "work"), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", refusal("identity-unresolved", "script identity unresolvable: working directory unknown; cannot approve blind")
	}
	return wd, nil
}

// resolvePath maps one operand under one possible cwd to a host
// path. Sandboxed absolute paths outside /work have no host
// mapping the resolver can name: refuse (contract D5 table).
func (r scriptResolver) resolvePath(base, cwd, operand string) (string, error) {
	if operand == "" || strings.ContainsAny(operand, "$`*?[") {
		return "", refusal("identity-unresolved", "script identity unresolvable: operand is not a literal path; cannot approve blind")
	}
	if operand == "~" || strings.HasPrefix(operand, "~/") {
		if r.cfg.Enabled {
			operand = "/work" + strings.TrimPrefix(operand, "~")
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			operand = filepath.Join(home, strings.TrimPrefix(operand, "~/"))
		} else {
			return "", refusal("identity-unresolved", "script identity unresolvable: home directory unknown; cannot approve blind")
		}
	}
	if filepath.IsAbs(operand) {
		if r.cfg.Enabled {
			if operand == "/work" || strings.HasPrefix(operand, "/work/") {
				return filepath.Join(base, strings.TrimPrefix(operand, "/work")), nil
			}
			return "", refusal("identity-unresolved", "script identity unresolvable: sandboxed path outside /work cannot be named; cannot approve blind")
		}
		return filepath.Clean(operand), nil
	}
	if cwd == "?" {
		return "", refusal("identity-unresolved", "script identity unresolvable: working directory unknown; cannot approve blind")
	}
	dir := base
	if cwd != "" {
		if filepath.IsAbs(cwd) {
			if r.cfg.Enabled {
				if cwd == "/work" || strings.HasPrefix(cwd, "/work/") {
					dir = filepath.Join(base, strings.TrimPrefix(cwd, "/work"))
				} else {
					return "", refusal("identity-unresolved", "script identity unresolvable: sandboxed cwd outside /work cannot be named; cannot approve blind")
				}
			} else {
				dir = cwd
			}
		} else {
			dir = filepath.Join(base, cwd)
		}
	}
	return filepath.Join(dir, operand), nil
}

// bindFile hashes (streamed) and scans one resolved file.
func (r scriptResolver) bindFile(label, hostPath, kind string, unscanned bool) (permissions.BoundScript, error) {
	canon, err := filepath.EvalSymlinks(hostPath)
	if err != nil {
		return permissions.BoundScript{}, refusal("identity-unresolved", "script identity unresolvable: %s file cannot be resolved; cannot approve blind", label)
	}
	// statecap30 r279: canon is EvalSymlinks-resolved, so
	// NOFOLLOW+NONBLOCK — a swap-to-FIFO after resolution
	// blocked plain os.Open before the regular check below.
	f, err := filelock.OpenFile(canon, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return permissions.BoundScript{}, refusal("identity-unresolved", "script identity unresolvable: %s file cannot be read; cannot approve blind", label)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return permissions.BoundScript{}, refusal("identity-unresolved", "script identity unresolvable: %s operand is not a regular file; cannot approve blind", label)
	}
	h := sha256.New()
	var scanBuf []byte
	buf := make([]byte, 64*1024)
	var size int64
	// statecap30 r279: hash at most fstat size+1 — a file
	// growing mid-hash (or swapped content) is identity
	// change, refused below, not an unbounded read.
	limit := info.Size() + 1
	for size < limit {
		want := buf
		if rem := limit - size; rem < int64(len(want)) {
			want = want[:rem]
		}
		n, rerr := f.Read(want)
		if n > 0 {
			size += int64(n)
			h.Write(buf[:n])
			if len(scanBuf) < maxScriptScanBytes {
				take := maxScriptScanBytes - len(scanBuf)
				if take > n {
					take = n
				}
				scanBuf = append(scanBuf, buf[:take]...)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return permissions.BoundScript{}, refusal("identity-unresolved", "script identity unresolvable: %s file cannot be read; cannot approve blind", label)
		}
	}
	if size > info.Size() {
		return permissions.BoundScript{}, refusal("identity-unresolved", "script identity unresolvable: %s file changed while hashing; cannot approve blind", label)
	}
	entry := permissions.BoundScript{
		Label: label,
		Path:  canon,
		Hash:  hex.EncodeToString(h.Sum(nil)),
		Size:  size,
		Bound: true,
	}
	switch {
	case unscanned:
		entry.Verdict = "unscanned binary"
	case size > maxScriptScanBytes:
		entry.Verdict = "oversize unscanned"
	default:
		verdict, err := r.scanVerdict(label, string(scanBuf), kind)
		if err != nil {
			return permissions.BoundScript{}, err
		}
		entry.Verdict = verdict
	}
	return entry, nil
}

// scanVerdict applies the D5 scan: blocked payload and metadata
// literal refuse (script-scan); egress/loopback disclose.
func (r scriptResolver) scanVerdict(label, code, kind string) (string, error) {
	scan := security.ScanScriptBytes(code, kind, r.mode)
	if scan.Blocked {
		return "", refusal("script-scan", "script scan refused a blocked payload in %s; cannot be approved", label)
	}
	if scan.Metadata {
		return "", refusal("script-scan", "script scan refused a metadata destination in %s; cannot be approved", label)
	}
	switch {
	case scan.Egress && scan.Loopback:
		return "egress markers, loopback literal", nil
	case scan.Egress:
		return "egress markers", nil
	case scan.Loopback:
		return "loopback literal", nil
	default:
		return "clean scan", nil
	}
}

func (r scriptResolver) bindCode(label, code, kind string) (permissions.BoundScript, error) {
	verdict, err := r.scanVerdict(label, code, kind)
	if err != nil {
		return permissions.BoundScript{}, err
	}
	sum := sha256.Sum256([]byte(code))
	return permissions.BoundScript{
		Label: label, Hash: hex.EncodeToString(sum[:]),
		Size: int64(len(code)), Verdict: verdict, Bound: true,
	}, nil
}

// bindOperand binds one file operand under every possible cwd:
// the identity is the whole set, so whichever file the shell
// actually opens was on the card and hash-checked at exec.
func (r scriptResolver) bindOperand(label string, f security.ScriptForm, operand, kind string, unscanned bool) ([]permissions.BoundScript, error) {
	base, err := r.baseDir()
	if err != nil {
		return nil, err
	}
	var out []permissions.BoundScript
	seen := map[string]bool{}
	for _, cwd := range f.Cwds {
		hostPath, err := r.resolvePath(base, cwd, operand)
		if err != nil {
			return nil, err
		}
		entry, err := r.bindFile(label, hostPath, kind, unscanned)
		if err != nil {
			return nil, err
		}
		if seen[entry.Path] {
			continue
		}
		seen[entry.Path] = true
		out = append(out, entry)
	}
	return out, nil
}

func (r scriptResolver) resolveForm(f security.ScriptForm) ([]permissions.BoundScript, error) {
	switch f.Form {
	case security.ScriptFormStdinNetwork:
		return nil, refusal("script-scan", "script code from a network producer cannot be approved: bytes are unknowable at approval time")
	case security.ScriptFormModule:
		verdict := "unbound — resolved via sys.path"
		if f.Operand == "pip" || strings.HasPrefix(f.Operand, "pip.") {
			verdict += " (package install)"
		}
		return []permissions.BoundScript{{Label: f.Binary + " -m " + f.Operand, Verdict: verdict}}, nil
	case security.ScriptFormRemote:
		return []permissions.BoundScript{{Label: f.Binary + " run", Path: f.Operand, Verdict: "remote code unbound"}}, nil
	case security.ScriptFormStdinUnbound:
		return []permissions.BoundScript{{Label: f.Binary + " stdin", Verdict: "stdin unbound"}}, nil
	case security.ScriptFormInline:
		entry, err := r.bindCode("inline "+f.Binary, f.Code, f.Kind)
		return []permissions.BoundScript{entry}, err
	case security.ScriptFormHeredoc:
		entry, err := r.bindCode("heredoc "+f.Binary, f.Code, f.Kind)
		return []permissions.BoundScript{entry}, err
	case security.ScriptFormHerestring:
		entry, err := r.bindCode("herestring "+f.Binary, f.Code, f.Kind)
		return []permissions.BoundScript{entry}, err
	case security.ScriptFormJar:
		return r.bindOperand("java -jar", f, f.Operand, "", true)
	case security.ScriptFormDirect:
		if !strings.Contains(f.Operand, "/") {
			// Bare name: the shell searches PATH, not cwd. Bind
			// the PATH-resolved file or refuse — binding a
			// same-named cwd file would claim a false identity.
			path, err := lookPathFile(f.Operand)
			if err != nil {
				return nil, err
			}
			entry, err := r.bindFile(f.Binary, path, f.Kind, f.Kind == "")
			return []permissions.BoundScript{entry}, err
		}
		return r.bindOperand(f.Binary, f, f.Operand, f.Kind, f.Kind == "")
	case security.ScriptFormStdinFile:
		return r.bindOperand(f.Binary+" stdin", f, f.Operand, f.Kind, false)
	case security.ScriptFormFile:
		label := f.Binary + " script"
		if f.Binary == "source" || f.Binary == "." {
			label = "source"
		}
		return r.bindOperand(label, f, f.Operand, f.Kind, false)
	case security.ScriptFormMake:
		return r.resolveMake(f)
	case security.ScriptFormGoRun:
		var out []permissions.BoundScript
		for _, file := range f.Files {
			entries, err := r.bindOperand("go run", f, file, "go", false)
			if err != nil {
				return nil, err
			}
			out = append(out, entries...)
		}
		mod, err := r.bindGoMod(f)
		if err != nil {
			return nil, err
		}
		return append(out, mod...), nil
	case security.ScriptFormGoPackage:
		for _, cwd := range f.Cwds {
			if cwd == "?" && !filepath.IsAbs(f.Operand) {
				return nil, refusal("identity-unresolved", "script identity unresolvable: working directory unknown; cannot approve blind")
			}
		}
		out := []permissions.BoundScript{{Label: "go run " + f.Operand, Verdict: "package unbound"}}
		mod, err := r.bindGoMod(f)
		if err != nil {
			return nil, err
		}
		return append(out, mod...), nil
	}
	return nil, refusal("identity-unresolved", "script identity unresolvable: unknown script form; cannot approve blind")
}

func (r scriptResolver) resolveMake(f security.ScriptForm) ([]permissions.BoundScript, error) {
	label := "make"
	if f.Target != "" {
		label = "make " + f.Target
	}
	base, err := r.baseDir()
	if err != nil {
		return nil, err
	}
	var out []permissions.BoundScript
	seen := map[string]bool{}
	for _, cwd := range f.Cwds {
		dir := cwd
		if f.Dir != "" {
			if filepath.IsAbs(f.Dir) || dir == "" || dir == "?" {
				dir = f.Dir
				if cwd == "?" && !filepath.IsAbs(f.Dir) {
					dir = "?"
				}
			} else {
				dir = filepath.Join(dir, f.Dir)
			}
		}
		makefile := f.Operand
		if makefile == "" {
			for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
				hostPath, err := r.resolvePath(base, dir, name)
				if err != nil {
					return nil, err
				}
				if _, err := os.Stat(hostPath); err == nil {
					makefile = name
					break
				}
			}
			if makefile == "" {
				return nil, refusal("identity-unresolved", "script identity unresolvable: no Makefile found for make; cannot approve blind")
			}
		}
		hostPath, err := r.resolvePath(base, dir, makefile)
		if err != nil {
			return nil, err
		}
		entry, err := r.bindFile(label, hostPath, "make", false)
		if err != nil {
			return nil, err
		}
		entry.Verdict += ", includes unbound"
		if seen[entry.Path] {
			continue
		}
		seen[entry.Path] = true
		out = append(out, entry)
	}
	return out, nil
}

// bindGoMod binds go.mod when present in a possible cwd (D5
// table); absence is not a refusal.
func (r scriptResolver) bindGoMod(f security.ScriptForm) ([]permissions.BoundScript, error) {
	base, err := r.baseDir()
	if err != nil {
		return nil, err
	}
	var out []permissions.BoundScript
	seen := map[string]bool{}
	for _, cwd := range f.Cwds {
		hostPath, err := r.resolvePath(base, cwd, "go.mod")
		if err != nil {
			continue // unknown cwd already refused by the file leg
		}
		if _, err := os.Stat(hostPath); err != nil {
			continue
		}
		entry, err := r.bindFile("go.mod", hostPath, "go", false)
		if err != nil {
			return nil, err
		}
		if seen[entry.Path] {
			continue
		}
		seen[entry.Path] = true
		out = append(out, entry)
	}
	return out, nil
}

// verifyEgressIdentity is the shell exec seam (D5/D6): re-detect,
// re-resolve, re-scan, and judge the identity in ctx. Three
// states (contract D6 cells): bound ⇒ hash-set comparison;
// child-contained marker ⇒ run unbound iff tool+command hash
// match AND posture re-verifies M1 (sandbox active,
// allow_network=false; establishment-fallback voids it in
// Execute, reported via the contained result); absent ⇒ detected
// form denied identity-absent (nil-gate/direct Execute breaking
// change, stated in D10). Blocked/metadata/network-stdin refuse
// in every state — the marker waives only identity binding, never
// denylist/D2/scan. Innocent forms (and clean inline code, scan
// passed) run without identity. Returns the bound-hash result
// line and whether this run rides the child-contained marker.
func (t *shellExecTool) verifyEgressIdentity(ctx context.Context, cmdStr string) (string, bool, error) {
	verdict := security.DetectEgress(cmdStr)
	if verdict.Absolute {
		return "", false, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf("destination is in the absolute-refusal set (%s destination) and cannot be approved", verdict.Category)}
	}
	detected := len(verdict.Forms) > 0
	scriptForms := security.ScriptForms(cmdStr)
	if !detected && len(scriptForms) == 0 {
		return "", false, nil
	}
	bound, hasBound := permissions.EgressIdentityFrom(ctx)
	r := scriptResolver{cfg: t.effectiveSandbox(), mode: t.mode}
	deny := func(format string, args ...any) (string, bool, error) {
		return "", false, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf(format, args...)}
	}
	if hasBound && bound.State == permissions.EgressIdentityChildContained {
		sum := sha256.Sum256([]byte(cmdStr))
		if bound.Tool != "shell_exec" || bound.CommandHash != hex.EncodeToString(sum[:]) {
			return deny("identity absent: child-contained marker does not match this command; re-request approval")
		}
		if !r.cfg.Enabled || r.cfg.AllowNetwork {
			return deny("identity absent: child-contained marker void — sandbox posture is not M1 (sandbox active with allow_network=false required)")
		}
		// Scan still applies: a readable blocked/metadata script
		// refuses even contained. An unresolvable script is a
		// contained failure in the empty netns, not an identity
		// denial (no approver exists to re-ask).
		if _, err := r.resolve("shell_exec", cmdStr, verdict.Forms); err != nil {
			var refusalErr *permissions.IdentityRefusal
			if asIdentityRefusal(err, &refusalErr) && refusalErr.Source == "script-scan" {
				return deny("%s", refusalErr.Msg)
			}
		}
		return "", true, nil
	}
	id, err := r.resolve("shell_exec", cmdStr, verdict.Forms)
	if err != nil {
		var refusalErr *permissions.IdentityRefusal
		if asIdentityRefusal(err, &refusalErr) && refusalErr.Source == "script-scan" {
			return deny("%s", refusalErr.Msg)
		}
		if hasBound && bound.State == permissions.EgressIdentityBound {
			return deny("script identity changed since approval; re-request approval")
		}
		if detected {
			return deny("identity absent: detected network/script form has no bound approval identity")
		}
		return "", false, nil
	}
	if !hasBound || bound.State != permissions.EgressIdentityBound || bound.Tool != "shell_exec" {
		if detected {
			return deny("identity absent: detected network/script form has no bound approval identity")
		}
		return "", false, nil // clean inline, scan passed
	}
	sum := sha256.Sum256([]byte(cmdStr))
	if bound.CommandHash != "" && bound.CommandHash != hex.EncodeToString(sum[:]) {
		return deny("script identity does not match this command; re-request approval")
	}
	if !sameBoundScripts(bound.Scripts, id.Scripts) {
		return deny("script identity changed since approval; re-request approval")
	}
	var parts []string
	for _, s := range id.Scripts {
		if s.Bound {
			parts = append(parts, fmt.Sprintf("%s sha256:%s", s.Label, s.Hash[:16]))
		}
	}
	if len(parts) == 0 {
		return "", false, nil
	}
	return "script identity: " + strings.Join(parts, ", "), false, nil
}

// verifyLaunchIdentity is the launch exec seam (D7c/D7d):
// denylist token-wise + D2 absolute re-checked before any
// candidate is built (nil-gate/direct Execute parity), detected
// segment forms require the bound identity the card showed
// (absent — including a child-contained marker, which can never
// authorise launch — denies), and script argv hash-binding is
// re-resolved in the daemon cwd. Plain public URL and innocent
// app/binary launches carry no detected form and run as before
// (D7a). The browser-auto internal fallback does not pass here:
// its URL was already guard-judged.
func (t *launchTool) verifyLaunchIdentity(ctx context.Context, a launchargs.Args) error {
	deny := func(format string, args ...any) error {
		return &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf(format, args...)}
	}
	seg, hasSeg := a.Segment()
	if hasSeg && security.IsBlockedArgvMode(seg, t.mode) {
		return deny("launch target is blocked by the shell denylist and cannot be approved")
	}
	var forms []security.EgressForm
	if hasSeg {
		v := security.DetectEgressArgv(seg)
		if v.Absolute {
			return deny("destination is in the absolute-refusal set (%s destination) and cannot be approved", v.Category)
		}
		forms = v.Forms
	} else if a.IsURLTarget() {
		v := security.DetectEgressArgv([]string{a.Target})
		if v.Absolute {
			return deny("destination is in the absolute-refusal set (%s destination) and cannot be approved", v.Category)
		}
	}
	if len(forms) == 0 {
		return nil
	}
	bound, hasBound := permissions.EgressIdentityFrom(ctx)
	if !hasBound || bound.State != permissions.EgressIdentityBound || bound.Tool != "launch" {
		return deny("identity absent: detected launch form has no bound approval identity")
	}
	if bound.CommandHash != a.IdentityHash() {
		return deny("launch identity does not match this call; re-request approval")
	}
	r := scriptResolver{mode: t.mode}
	id, err := r.resolveForms("launch", "launch", forms, security.ScriptFormsArgv(seg))
	if err != nil {
		var refusalErr *permissions.IdentityRefusal
		if asIdentityRefusal(err, &refusalErr) && refusalErr.Source == "script-scan" {
			return deny("%s", refusalErr.Msg)
		}
		return deny("launch script identity changed since approval; re-request approval")
	}
	if !sameBoundScripts(bound.Scripts, id.Scripts) {
		return deny("launch script identity changed since approval; re-request approval")
	}
	return nil
}

func asIdentityRefusal(err error, out **permissions.IdentityRefusal) bool {
	for err != nil {
		if r, ok := err.(*permissions.IdentityRefusal); ok {
			*out = r
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// sameBoundScripts compares the whole bound set (label, path,
// hash, bound-ness). Verdict is derived from the bytes, so the
// hash already covers it.
func sameBoundScripts(a, b []permissions.BoundScript) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Label != b[i].Label || a[i].Path != b[i].Path ||
			a[i].Hash != b[i].Hash || a[i].Bound != b[i].Bound {
			return false
		}
	}
	return true
}

// lookPathFile resolves a bare command name through PATH the way
// /bin/sh will, returning the first executable regular file.
func lookPathFile(name string) (string, error) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", refusal("identity-unresolved", "script identity unresolvable: bare script name not found on PATH; cannot approve blind")
}
