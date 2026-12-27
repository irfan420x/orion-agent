// Package security is the single canonical place for Orion's safety
// checks. There is exactly ONE IsBlockedCommand implementation in the
// whole codebase, here. Every other package must delegate to it.
//
// SAFETY: this package never executes commands. Tests of this package
// call IsBlockedCommand with strings only — never run a live command.
//
// The denylist is TOKEN-BASED and assumes the command will be run by
// /bin/sh -c, so the full shell language applies: pipes, separators
// (including newlines), subshells, command substitution, quoting,
// wrappers (sudo/su/env/nice/timeout/xargs/...) and shell keywords can
// all hide the real command, so all of them are resolved before the
// binary is checked. Anything that opens an interactive shell or a new
// shell interpreter (sh/bash/...) is refused outright: a shell is an
// indirection layer that defeats token checks, and the agent runs
// commands directly so it never needs to invoke one.
//
// Scripting interpreters are the same kind of indirection when given
// inline code (python3 -c, perl -e, ruby -e, node -e, php -r, lua -e,
// awk '...'): the code argument is analysed for destructive operations
// (deleting files, shelling out to a destructive command, writing to
// or truncating a system path, dumping the environment), while ordinary
// one-liners (print(1+1), awk '{print $1}') stay allowed. A bare
// interpreter or a script file is not inline code and is left to the
// sandboxing layer: this package cannot see what a file contains.
package security

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/irfan/orion/internal/accessmode"
)

// blockedBinaries are commands that are never allowed, by basename.
// Token-based: /bin/rm, /usr/bin/rm, ./rm and plain rm all resolve to "rm".
var blockedBinaries = map[string]bool{
	"rm": true,
	// mkfs and every filesystem maker: any mkfs.* is also caught by the
	// prefix rule in blockedSegment, so unlisted variants are covered.
	"mkfs": true, "mkfs.ext4": true, "mkfs.xfs": true, "mkfs.btrfs": true,
	"mkfs.vfat": true, "mkfs.ntfs": true, "mkfs.fat": true, "mkfs.exfat": true,
	"mkfs.f2fs": true, "mkfs.minix": true, "mkfs.jfs": true, "mkfs.reiserfs": true,
	"mkfs.bfs": true, "mkfs.cramfs": true, "mkfs.hfsplus": true,
	"dd": true, "shred": true, "wipe": true, "wipefs": true, "format": true,
	"fdisk": true, "sfdisk": true, "cfdisk": true, "sgdisk": true,
	"parted": true, "blkdiscard": true, "truncate": true, "cryptsetup": true,
	"reboot": true, "shutdown": true, "halt": true, "poweroff": true,
	"init": true, "systemctl": true, "service": true,
	"chmod": true,
	// Host administration: mounting, loop devices, swap, kernel
	// modules, kernel parameters, device-mapper. The agent never
	// needs these, and as root each of them can damage or take over
	// the host (mount/umount a disk, load a module, change a sysctl).
	// "mount" and "losetup" are handled specially in blockedSegment
	// (bare, with no arguments, they only list mounts/devices).
	"umount": true, "swapon": true, "swapoff": true,
	"mkswap": true, "dmsetup": true, "modprobe": true, "insmod": true,
	"rmmod": true, "sysctl": true,
	// Account and credential administration: changing passwords or
	// creating/removing users and groups is persistence, not agent
	// work (a new root-equivalent account survives the agent run).
	"passwd": true, "chpasswd": true,
	"useradd": true, "userdel": true, "usermod": true,
	"groupadd": true, "groupdel": true, "groupmod": true,
	"visudo": true, "adduser": true, "deluser": true,
	// Process killing by name: killall/pkill match by name and can
	// kill the agent, the daemon, or system services. Killing by PID
	// is handled by the "kill" case in blockedSegment (PID 1 and -1
	// are refused); these name-based killers have no safe form.
	"killall": true, "pkill": true,
	// Namespace / privilege / remote-execution wrappers. Each runs
	// an arbitrary command outside the agent's own execution
	// context: nsenter enters another process's namespaces (the
	// host's, as root), unshare runs a command with host filesystem
	// access, systemd-run runs it as a transient service, setpriv
	// and capsh change uid/capabilities, ssh/scp/sftp run commands
	// or copy files on (possibly) another host — and ssh to
	// localhost runs them here. expect and socat both take a
	// command to run (Tcl / EXEC address). None of these is agent
	// work; they are refused outright rather than parsed.
	"nsenter": true, "unshare": true, "systemd-run": true,
	"setpriv": true, "capsh": true, "expect": true, "socat": true,
	"ssh": true, "scp": true, "sftp": true,
	// Network administration (P2-O10): ip/ifconfig/route reconfigure
	// interfaces, addresses and the routing table; iptables/ip6tables
	// rewrite firewall rules; nc/ncat open raw TCP/UDP connections
	// and listeners (a listener is an exfiltration / remote-access
	// channel). The agent never needs to reconfigure the host
	// network — web_fetch is the sanctioned way to reach the
	// network — so all of these are refused outright, like ssh.
	"ip": true, "ifconfig": true, "iptables": true, "ip6tables": true,
	"route": true, "nc": true, "ncat": true,
	// Shell interpreters: refused outright (see the package comment).
	// The tool layer invokes /bin/sh -c itself and never routes through
	// IsBlockedCommand, so this cannot break the agent's own execution.
	"sh": true, "bash": true, "zsh": true, "dash": true, "fish": true,
	"ksh": true, "csh": true, "tcsh": true,
}

// systemRoots are filesystem trees whose contents the agent must never
// destroy, overwrite or re-permission. /tmp and the workspace are
// deliberately absent: ordinary agent work happens there.
var systemRoots = []string{
	"/etc", "/usr", "/bin", "/sbin", "/var", "/opt", "/home", "/root",
	"/boot", "/dev", "/proc", "/sys", "/lib", "/lib64", "/run", "/srv",
}

// isSystemPath reports whether p is, or is inside, a system tree (or the
// user's home). It is used for chmod/tee/redirection targets, where the
// operation is only dangerous on such paths.
func isSystemPath(p string) bool {
	switch p {
	case "~", "$HOME", "${HOME}", "/", "/*":
		return true
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "$HOME/") || strings.HasPrefix(p, "${HOME}/") {
		return true
	}
	for _, root := range systemRoots {
		if p == root || strings.HasPrefix(p, root+"/") || strings.HasPrefix(p, root+"/*") {
			return true
		}
	}
	return false
}

// checkCtx is the statically-known execution context of the
// command being checked: the set of possible working directories
// (the daemon cwd, plus every statically-known `cd` target seen so
// far — a union, because a failed `cd` leaves the shell in the
// previous directory, so a relative operand must be safe under
// every possible cwd; "" marks an unknown cwd, e.g. `popd` or
// `cd $X` with $X unassigned) and the symlinks created earlier in
// the same command by a statically-known `ln -s` (they do not
// exist on disk yet at check time, so EvalSymlinks cannot see
// them). Relative operands are resolved against every known cwd.
type checkCtx struct {
	// accessMode: full is catastrophic-only (P0-5, denylist_full.go):
	// sensitive/proc reads and ordinary denylist hits lift to the
	// gate's fresh approval; named catastrophic exceptions stay.
	accessMode accessmode.Mode
	cwds       []string
	// oldPwds is the set of possible $OLDPWD values ("" = unset,
	// plus any inherited value, plus every cwd a `cd` may have
	// left). $PWD resolves against cwds, $OLDPWD against these:
	// both are shell-maintained, not unassigned user variables,
	// so `cd /tmp/work; cat $PWD/l/config.json` is checked where
	// it will actually run (review fix round 2).
	oldPwds []string
	// cwdOverflow records that a possible cwd (or $OLDPWD value)
	// did not fit the bounded union. The union must never
	// silently drop a later `cd` target — that fails open — so
	// once it overflows, relative operands are refused outright
	// (fail-closed, like an over-bound glob expansion) while
	// absolute operands are still checked normally.
	cwdOverflow bool
	// links maps an in-command symlink path to its possible
	// targets (several when the ln target was an operator-form
	// expansion with more than one branch).
	links map[string][]string
	// evalDepth bounds recursive checking of eval'd code
	// (a self-referential eval variable must not loop).
	evalDepth int
	// substDepth bounds command/process substitution nesting
	// in recursive checking (round 11 P2, perf): past
	// maxSubstDepth the command is refused fail-closed.
	substDepth int
	// funcs is the statically-known function registry, synced
	// from the capture state so a call inside eval'd code or a
	// substitution re-checks the body with call-time state.
	funcs map[string][]functionBody
	// funcStack holds the (function, state) signatures being
	// re-checked, so recursion terminates; funcMemo caches
	// passed re-checks and their outcome variables; funcDepth
	// bounds distinct-state recursion fail-closed.
	funcStack map[string]bool
	funcMemo  map[string]map[string][]string
	funcDepth int
	// trapDepth bounds recursive checking of trap actions.
	trapDepth int
}

func newCheckCtx() *checkCtx {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	oldPwds := []string{""}
	if v := os.Getenv("OLDPWD"); v != "" {
		oldPwds = append(oldPwds, v)
	}
	return &checkCtx{cwds: []string{cwd}, oldPwds: oldPwds, links: map[string][]string{}}
}

func (c *checkCtx) clone() *checkCtx {
	if c == nil {
		return newCheckCtx()
	}
	out := &checkCtx{
		accessMode:  c.accessMode,
		cwds:        append([]string(nil), c.cwds...),
		oldPwds:     append([]string(nil), c.oldPwds...),
		cwdOverflow: c.cwdOverflow,
		links:       map[string][]string{},
		evalDepth:   c.evalDepth,
		substDepth:  c.substDepth,
		funcs:       copyFuncs(c.funcs),
		funcStack:   map[string]bool{},
		funcMemo:    c.funcMemo,
		funcDepth:   c.funcDepth,
		trapDepth:   c.trapDepth,
	}
	for k, v := range c.links {
		out.links[k] = append([]string(nil), v...)
	}
	for k := range c.funcStack {
		out.funcStack[k] = true
	}
	return out
}

// addCwd records another possible working directory (deduplicated,
// bounded; the union only ever makes relative checks stricter).
// A directory that does not fit sets cwdOverflow instead of being
// silently dropped.
func (c *checkCtx) addCwd(dir string) {
	for _, d := range c.cwds {
		if d == dir {
			return
		}
	}
	if len(c.cwds) < 16 {
		c.cwds = append(c.cwds, dir)
		return
	}
	c.cwdOverflow = true
}

// addOldPwd records another possible $OLDPWD value, with the same
// bounded, fail-closed-on-overflow rule as addCwd.
func (c *checkCtx) addOldPwd(dir string) {
	for _, d := range c.oldPwds {
		if d == dir {
			return
		}
	}
	if len(c.oldPwds) < 16 {
		c.oldPwds = append(c.oldPwds, dir)
		return
	}
	c.cwdOverflow = true
}

// oldPwdValues returns the possible $OLDPWD values to check
// against (at least the unset value).
func (c *checkCtx) oldPwdValues() []string {
	if c == nil || len(c.oldPwds) == 0 {
		return []string{""}
	}
	return c.oldPwds
}

// pwdValues returns the possible $PWD values for a shell in cwd:
// cwd itself, plus a command assignment of PWD if there is one.
// Both must be checked: `PWD=/x; cat $PWD/...` expands to /x,
// but `PWD=/x cat $PWD/...` expands to the shell-maintained cwd
// (the assignment prefix applies to the command's environment,
// not to expansions in the same command).
func (c *checkCtx) pwdValues(vars map[string][]string, cwd string) []string {
	values := []string{cwd}
	for _, v := range assignedAltTexts(vars, "PWD", cwd, "") {
		if v != cwd {
			values = append(values, v)
		}
	}
	return values
}

// oldPwdValuesFor is pwdValues for $OLDPWD.
func (c *checkCtx) oldPwdValuesFor(vars map[string][]string) []string {
	values := append([]string(nil), c.oldPwdValues()...)
	for _, v := range assignedAltTexts(vars, "OLDPWD", "", "") {
		found := false
		for _, existing := range values {
			if existing == v {
				found = true
			}
		}
		if !found {
			values = append(values, v)
		}
	}
	return values
}

// assignedAltTexts expands every recorded alternative of name
// (a plain assignment, or a union from a conditional reassignment
// / loop capture) to literal texts. An unresolvable alternative
// becomes "" (the unknown-directory marker); expansions inside an
// alternative (`PWD=$HOME`) are resolved, not left as text.
func assignedAltTexts(vars map[string][]string, name, pwd, oldpwd string) []string {
	alts, ok := rawAlternatives(vars, name)
	if !ok {
		return nil
	}
	var out []string
	for _, alt := range alts {
		if alt == overflowAlt || alt == unknownAlt {
			out = append(out, "")
			continue
		}
		res := expandParamVariants(alt, vars, pwd, oldpwd)
		if res.unknown() || res.failClosed {
			out = append(out, "")
		}
		for _, v := range res.variants {
			out = append(out, v.text)
		}
	}
	return out
}

// uncertainRelativeOperand reports whether p's resolution depends
// on the working directory in a way the bounded cwd union may no
// longer cover: a relative path, a $PWD/$OLDPWD reference, or a
// variable that expands to one (or cannot be expanded at all).
// Absolute, ~- and $HOME-anchored operands are certain. With
// pathLikeOnly, a bare word with no path punctuation (a command
// name, an echo argument) is not counted — the segment-level
// check in readsSensitivePath covers operand position; with
// assignmentExempt, a VAR=value token is not counted (its value
// is checked as its own candidate). Used only when the cwd union
// has overflowed: such operands are refused, fail-closed.
func uncertainRelativeOperand(p string, vars map[string][]string, pathLikeOnly, assignmentExempt bool) bool {
	if p == "" {
		return false
	}
	if assignmentExempt && isAssignment(p) {
		return false
	}
	if strings.HasPrefix(p, "-") && assignmentExempt {
		return false // a flag; a --flag=<path> value is its own candidate
	}
	if strings.HasPrefix(p, "/") || p == "~" || strings.HasPrefix(p, "~/") {
		return false
	}
	if strings.HasPrefix(p, "~") && !strings.HasPrefix(p, "~+") && !strings.HasPrefix(p, "~-") {
		return false // ~user/... is home-anchored
	}
	if p == "$HOME" || p == "${HOME}" || strings.HasPrefix(p, "$HOME/") || strings.HasPrefix(p, "${HOME}/") {
		return false
	}
	if hasShellCwdVar(p) {
		return true
	}
	if strings.Contains(p, "$") || strings.Contains(p, "`") {
		res := expandParamVariants(p, vars, "", "")
		if res.failClosed || res.unknown() || len(res.variants) == 0 {
			return true
		}
		for _, v := range res.variants {
			if uncertainRelativeOperand(v.text, nil, pathLikeOnly, assignmentExempt) {
				return true
			}
		}
		return false
	}
	if pathLikeOnly {
		return strings.ContainsAny(p, "/.*?[{")
	}
	return true
}

// hasGlobMeta reports whether s contains shell glob metacharacters.
func hasGlobMeta(s string) bool {
	if strings.ContainsAny(s, "*?") {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '[' {
			if _, ok := parseBracket(s, i); ok {
				return true
			}
		}
	}
	return false
}

// braceGroup finds the first top-level {...} brace-expansion group
// in s (not a ${var} expansion): it must contain a top-level comma
// or a ".." range and no whitespace or shell separators. It
// returns the group's start/end indexes and its alternatives, or
// ok=false when there is none. A range alternative list is
// expanded here ({1..3}, {a..c}, optional step); an over-large
// range reports ok with alts=nil so the caller can over-approximate
// it as a glob instead of enumerating it.
func braceGroup(s string) (start, end int, alts []string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] != '{' || (i > 0 && s[i-1] == '$') {
			continue
		}
		depth := 0
		for j := i; j < len(s); j++ {
			switch s[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					inner := s[i+1 : j]
					if strings.ContainsAny(inner, " \t\n\r;|&()") {
						return 0, 0, nil, false
					}
					parts := splitBraceAlts(inner)
					if len(parts) > 1 {
						return i, j, parts, true
					}
					if strings.Contains(inner, "..") {
						return i, j, expandBraceRange(inner), true
					}
					// Not an expansion ({a} is literal): keep scanning.
					i = j
				}
			}
		}
		return 0, 0, nil, false
	}
	return 0, 0, nil, false
}

// splitBraceAlts splits a brace group body on top-level commas.
func splitBraceAlts(inner string) []string {
	var parts []string
	depth := 0
	last := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '{':
			depth++
		case '}':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, inner[last:i])
				last = i + 1
			}
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return append(parts, inner[last:])
}

// expandBraceRange expands {1..9}, {01..09}, {a..z} with an
// optional step. It returns nil for a malformed or over-large
// range (the caller over-approximates with a glob).
func expandBraceRange(inner string) []string {
	fields := strings.Split(inner, "..")
	if len(fields) < 2 || len(fields) > 3 {
		return nil
	}
	step := 1
	if len(fields) == 3 {
		n, err := strconv.Atoi(fields[2])
		if err != nil || n == 0 {
			return nil
		}
		step = n
		if step < 0 {
			step = -step
		}
	}
	lo, hi := fields[0], fields[1]
	if loNum, err1 := strconv.Atoi(lo); err1 == nil {
		hiNum, err2 := strconv.Atoi(hi)
		if err2 != nil {
			return nil
		}
		width := 0
		if (len(lo) > 1 && lo[0] == '0') || (len(hi) > 1 && hi[0] == '0') {
			width = len(lo)
			if len(hi) > width {
				width = len(hi)
			}
		}
		var out []string
		if loNum <= hiNum {
			for n := loNum; n <= hiNum; n += step {
				out = append(out, padNum(n, width))
				if len(out) > 256 {
					return nil
				}
			}
		} else {
			for n := loNum; n >= hiNum; n -= step {
				out = append(out, padNum(n, width))
				if len(out) > 256 {
					return nil
				}
			}
		}
		return out
	}
	if len(lo) == 1 && len(hi) == 1 {
		var out []string
		if lo[0] <= hi[0] {
			for c := lo[0]; c <= hi[0]; c += byte(step) {
				out = append(out, string(c))
				if len(out) > 256 {
					return nil
				}
			}
		} else {
			for c := lo[0]; c >= hi[0]; c -= byte(step) {
				out = append(out, string(c))
				if len(out) > 256 {
					return nil
				}
			}
		}
		return out
	}
	return nil
}

func padNum(n, width int) string {
	s := strconv.Itoa(n)
	for len(s) < width {
		s = "0" + s
	}
	return s
}

// expandBraces expands shell brace expansions in s ({l,x}/config,
// {sub,other}/plain). It returns nil when the expansion would
// exceed the variant bound; the caller then over-approximates the
// brace group as a glob (braceToGlob) rather than enumerating it.
func expandBraces(s string) []string {
	start, end, alts, ok := braceGroup(s)
	if !ok {
		return []string{s}
	}
	if alts == nil || len(alts) > 64 {
		return nil
	}
	var out []string
	for _, alt := range alts {
		for _, rest := range expandBraces(s[:start] + alt + s[end+1:]) {
			out = append(out, rest)
			if len(out) > 64 {
				return nil
			}
		}
	}
	return out
}

// braceToGlobs over-approximates every brace group in s as a
// glob, for a brace expansion past the variant bound. A group at
// the start of a path component with a dotfile alternative
// ({.orion,a0,...}) also yields a ".*" variant: a plain "*"
// would lose the dotfile alternative to the glob dotfile rule
// and wave the operand through (review fix round 2, P3). An
// alternative with a dotfile component deeper down (x/.orion)
// likewise yields a "*/.*" variant. It returns nil when the
// variant count itself would exceed the bound; callers then
// refuse the operand (fail-closed).
func braceToGlobs(s string) []string {
	variants := []string{s}
	for iter := 0; iter < 32; iter++ {
		var next []string
		changed := false
		for _, v := range variants {
			start, end, alts, ok := braceGroup(v)
			if !ok {
				next = append(next, v)
				continue
			}
			changed = true
			options := []string{"*"}
			atComponentStart := start == 0 || v[start-1] == '/'
			dotAlt, deepDotAlt := false, false
			if alts == nil {
				// Over-large range: only its spelling is known.
				dotAlt = strings.HasPrefix(v[start+1:end], ".")
			}
			for _, alt := range alts {
				if altDotLeading(alt) {
					dotAlt = true
				}
				if strings.Contains(alt, "/.") {
					deepDotAlt = true
				}
			}
			if atComponentStart && dotAlt {
				options = append(options, ".*")
			}
			if deepDotAlt {
				options = append(options, "*/.*")
			}
			for _, opt := range options {
				next = append(next, v[:start]+opt+v[end+1:])
				if len(next) > 16 {
					return nil
				}
			}
		}
		variants = next
		if !changed {
			return variants
		}
	}
	return nil
}

// altDotLeading reports whether a brace alternative can expand
// to a dotfile name: it starts with "." or with a bracket
// expression containing a literal "." ([.]orion, [o.]orion).
func altDotLeading(alt string) bool {
	return strings.HasPrefix(alt, ".") || explicitDotComponent(alt)
}

// explicitDotComponent reports whether a glob pattern component
// can match a leading-dot name under the shell dotfile rule: it
// starts with ".", or with a non-negated bracket expression
// containing a literal "." member or a range covering "."
// ([.]orion, [.o]orion and [o.]orion all match .orion in dash;
// a negated bracket or a POSIX class does not count as explicit).
func explicitDotComponent(comp string) bool {
	if strings.HasPrefix(comp, ".") {
		return true
	}
	if !strings.HasPrefix(comp, "[") {
		return false
	}
	br, ok := parseBracket(comp, 0)
	return ok && !br.neg && br.hasDot
}

// bracketExpr is a parsed shell bracket expression ([...],
// [!...], [[:alpha:]], [a-z], []a], [!]a]): Go's filepath.Match
// cannot represent shell negation ([!...] — Go's is [^...]) or
// POSIX classes, so glob matching is done here, the way dash
// expands it (review fix round 2). An unrecognised POSIX class
// or collating form matches any single character: an
// over-approximation, the safe direction for a denylist.
type bracketExpr struct {
	neg    bool
	hasDot bool // a literal "." member or a range covering "."
	end    int  // index just past the closing "]"
	match  func(rune) bool
}

// parseBracket parses the bracket expression starting at s[i]
// (s[i] == '['), reporting false when there is no closing "]"
// (the "[" is then a literal).
func parseBracket(s string, i int) (bracketExpr, bool) {
	j := i + 1
	neg := false
	if j < len(s) && (s[j] == '!' || s[j] == '^') {
		// [!...] is shell negation; [^...] is literal in dash
		// but negation in Go — treating it as negation
		// over-approximates, which is the safe direction.
		neg = true
		j++
	}
	var literals []rune
	var ranges [][2]rune
	var classes []string
	matchAny := false
	hasDot := false
	first := true
	for j < len(s) {
		if s[j] == ']' && !first {
			br := bracketExpr{neg: neg, hasDot: hasDot, end: j + 1}
			br.match = func(r rune) bool {
				matched := matchAny
				for _, lit := range literals {
					if r == lit {
						matched = true
					}
				}
				for _, rg := range ranges {
					if r >= rg[0] && r <= rg[1] {
						matched = true
					}
				}
				for _, class := range classes {
					if posixClassMatch(class, r) {
						matched = true
					}
				}
				if neg {
					return !matched
				}
				return matched
			}
			return br, true
		}
		first = false
		// POSIX class [:alpha:], collating [.x.] and equivalence
		// [=x=] forms inside the bracket.
		if s[j] == '[' && j+1 < len(s) && (s[j+1] == ':' || s[j+1] == '.' || s[j+1] == '=') {
			closer := string([]byte{s[j+1], ']'})
			if k := strings.Index(s[j+2:], closer); k >= 0 {
				inner := s[j+2 : j+2+k]
				if s[j+1] == ':' {
					if _, known := posixClasses[inner]; known {
						classes = append(classes, inner)
					} else {
						matchAny = true
					}
				} else if r, size := utf8.DecodeRuneInString(inner); size == len(inner) && inner != "" {
					literals = append(literals, r)
					if r == '.' {
						hasDot = true
					}
				} else {
					matchAny = true
				}
				j += 2 + k + 2
				continue
			}
		}
		lo, size := utf8.DecodeRuneInString(s[j:])
		if lo == '\\' && j+size < len(s) {
			j += size
			lo, size = utf8.DecodeRuneInString(s[j:])
		}
		// A range lo-hi ('-' first or last is a literal).
		if j+size+1 < len(s) && s[j+size] == '-' && s[j+size+1] != ']' {
			hi, hiSize := utf8.DecodeRuneInString(s[j+size+1:])
			if hi == '\\' && j+size+1+hiSize < len(s) {
				hi, hiSize = utf8.DecodeRuneInString(s[j+size+1+hiSize:])
				hiSize += 1
			}
			if lo > hi {
				lo, hi = hi, lo // invalid range: over-approximate
			}
			ranges = append(ranges, [2]rune{lo, hi})
			if lo <= '.' && '.' <= hi {
				hasDot = true
			}
			j += size + 1 + hiSize
			continue
		}
		literals = append(literals, lo)
		if lo == '.' {
			hasDot = true
		}
		j += size
	}
	return bracketExpr{}, false
}

// posixClasses are the [[:name:]] character classes dash/fnmatch
// expand inside a bracket expression.
var posixClasses = map[string]func(rune) bool{
	"alpha":  unicode.IsLetter,
	"alnum":  func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) },
	"digit":  func(r rune) bool { return r >= '0' && r <= '9' },
	"lower":  unicode.IsLower,
	"upper":  unicode.IsUpper,
	"xdigit": func(r rune) bool { return unicode.IsDigit(r) || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') },
	"blank":  func(r rune) bool { return r == ' ' || r == '\t' },
	"space":  unicode.IsSpace,
	"cntrl":  unicode.IsControl,
	"graph":  func(r rune) bool { return unicode.IsPrint(r) && !unicode.IsSpace(r) },
	"print":  func(r rune) bool { return unicode.IsPrint(r) || r == ' ' },
	"punct":  func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) },
	"word":   func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' },
	"ascii":  func(r rune) bool { return r < 128 },
}

func posixClassMatch(name string, r rune) bool {
	fn, ok := posixClasses[name]
	return ok && fn(r)
}

// shellGlobMatch reports whether name matches the shell glob
// pattern component pattern (*, ?, [...] with [!...] negation
// and [[:class:]] forms, backslash quoting), the way dash
// expands it. A component never contains "/", and names here
// never do either, so "*" needs no separator rule.
type globToken struct {
	kind    byte // '*', '?', '[', or 'r' for a literal rune
	r       rune
	bracket bracketExpr
}

func shellGlobMatch(pattern, name string) bool {
	return matchGlobTokens(parseGlobTokens(pattern), name)
}

// parseGlobTokens tokenizes a glob pattern component once, so
// globMatches can match it against every directory entry without
// re-parsing (notably the bracket expressions) per entry.
func parseGlobTokens(pattern string) []globToken {
	var toks []globToken
	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '*':
			toks = append(toks, globToken{kind: '*'})
			i++
		case '?':
			toks = append(toks, globToken{kind: '?'})
			i++
		case '[':
			if br, ok := parseBracket(pattern, i); ok {
				toks = append(toks, globToken{kind: '[', bracket: br})
				i = br.end
			} else {
				toks = append(toks, globToken{kind: 'r', r: '['})
				i++
			}
		case '\\':
			if i+1 < len(pattern) {
				r, size := utf8.DecodeRuneInString(pattern[i+1:])
				toks = append(toks, globToken{kind: 'r', r: r})
				i += 1 + size
			} else {
				toks = append(toks, globToken{kind: 'r', r: '\\'})
				i++
			}
		default:
			r, size := utf8.DecodeRuneInString(pattern[i:])
			toks = append(toks, globToken{kind: 'r', r: r})
			i += size
		}
	}
	return toks
}

func matchGlobTokens(toks []globToken, name string) bool {
	runes := []rune(name)
	memo := map[[2]int]bool{}
	var match func(ti, ni int) bool
	match = func(ti, ni int) bool {
		key := [2]int{ti, ni}
		if v, ok := memo[key]; ok {
			return v
		}
		var out bool
		defer func() { memo[key] = out }()
		if ti == len(toks) {
			out = ni == len(runes)
			return out
		}
		tok := toks[ti]
		switch tok.kind {
		case '*':
			out = match(ti+1, ni) || (ni < len(runes) && match(ti, ni+1))
		case '?':
			out = ni < len(runes) && match(ti+1, ni+1)
		case '[':
			out = ni < len(runes) && tok.bracket.match(runes[ni]) && match(ti+1, ni+1)
		default:
			out = ni < len(runes) && runes[ni] == tok.r && match(ti+1, ni+1)
		}
		return out
	}
	return match(0, 0)
}

// globMatches expands an absolute glob pattern against the
// filesystem, component by component, so a metacharacter in an
// intermediate component (cat /tmp/work/*/config.json with
// /tmp/work/l -> ~/.orion) is checked on every match the shell
// would produce. A literal tail after the last metacharacter is
// appended whether or not it exists yet (a write target). The
// shell dotfile rule applies: a pattern component that does not
// explicitly name the dot ("." prefix, or a bracket containing a
// literal "." such as [.]orion/[o.]orion) does not match a
// leading-dot name, so ls ~/* does not expand to ~/.orion.
// Bracket expressions expand as dash expands them — [!...]
// negation and [[:alpha:]] POSIX classes included
// (shellGlobMatch; Go's filepath.Match represents neither).
// Expansion is bounded
// (entries visited and frontier size); overflow reports true and
// callers refuse the operand rather than guess (fail-closed).
func globMatches(pattern string) (matches []string, overflow bool) {
	frontier := []string{string(filepath.Separator)}
	visited := 0
	for _, comp := range strings.Split(pattern, string(filepath.Separator)) {
		if comp == "" || comp == "." {
			continue
		}
		if comp == ".." {
			for i, d := range frontier {
				frontier[i] = filepath.Dir(d)
			}
			continue
		}
		if !hasGlobMeta(comp) {
			for i, d := range frontier {
				frontier[i] = filepath.Join(d, comp)
			}
			continue
		}
		toks := parseGlobTokens(comp)
		var next []string
		for _, dir := range frontier {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			visited += len(entries)
			if visited > 32768 {
				return nil, true
			}
			for _, e := range entries {
				name := e.Name()
				if strings.HasPrefix(name, ".") && !explicitDotComponent(comp) {
					continue
				}
				if matchGlobTokens(toks, name) {
					next = append(next, filepath.Join(dir, name))
					if len(next) > 4096 {
						return nil, true
					}
				}
			}
		}
		frontier = next
		if len(frontier) == 0 {
			return nil, false
		}
	}
	return frontier, false
}

// isDestructiveTarget reports whether writing to / re-permissioning p
// would damage the system. The harmless pseudo-devices are excluded:
// writing to /dev/null or /dev/stdout destroys nothing.
//
// M-F3 + review fix round 1: the target is brace/glob-expanded and
// resolved (symlinks, in-command links) before the check, for
// absolute AND relative targets — a bare relative target resolves
// against every statically-known cwd (daemon cwd plus `cd`
// targets), so `cd /tmp/work; echo x > e/passwd` with e -> /etc
// and a bare `echo x > e/passwd` in that cwd are both refused.
// An ordinary relative write in the workspace (echo x > out.txt
// under /home) stays allowed: the /home tree only counts for a
// literal absolute/~ target (existing meaning) or when a symlink
// hop below the cwd lands there.
func isDestructiveTarget(p string, ctx *checkCtx) bool {
	return isDestructiveTargetMode(p, ctx, false)
}

// underActualHome reports whether p is the process home, the
// opaque $HOME branch (homeSentinel), or under either —
// whatever shape the real home has (F04: a home under /srv or
// /var is inside a system tree, but a write under it through
// a shell-maintained spelling is an ordinary home write,
// exactly as under /home/<user>).
func underActualHome(p string) bool {
	if p == homeSentinel || strings.HasPrefix(p, homeSentinel+"/") {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	home = filepath.Clean(home)
	return p == home || strings.HasPrefix(p, home+"/")
}

// isDestructiveTargetMode is isDestructiveTarget with a
// cwd-anchored spelling ($PWD/$OLDPWD already substituted): the
// /home tree alone does not make it destructive, exactly as for
// the equivalent relative target (echo x > out.txt in the
// workspace) — sensitive dirs and non-/home system trees still
// count, via destructiveAbs. The actual home counts the same
// way whatever shape it has (underActualHome, F04).
func isDestructiveTargetMode(p string, ctx *checkCtx, cwdAnchored bool) bool {
	switch p {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/stdin",
		"/dev/tty", "/dev/zero", "/dev/full":
		return false
	}
	// Full mode (P0-5): a write target is hard-blocked only when
	// it is a block device (disk wipe); system/sensitive targets
	// lift to approval-gated, matching file_write in full.
	if ctx.full() && isBlockDevicePath(p) {
		return true
	}
	if !ctx.full() && isSystemPath(p) && !(cwdAnchored && (p == "/home" || strings.HasPrefix(p, "/home/") || underActualHome(p))) &&
		p != "~" && !strings.HasPrefix(p, "~/") {
		return true
	}
	if ctx == nil {
		ctx = newCheckCtx()
	}
	if ctx.cwdOverflow && uncertainRelativeOperand(p, nil, false, false) {
		return true // cwd union overflowed: relative target refused
	}
	variants := expandBraces(p)
	if variants == nil {
		variants = braceToGlobs(p)
		if variants == nil {
			return true
		}
	}
	for _, v := range variants {
		if ctx.full() && isBlockDevicePath(v) {
			return true
		}
		if !ctx.full() && isSystemPath(v) && !(cwdAnchored && (v == "/home" || strings.HasPrefix(v, "/home/") || underActualHome(v))) &&
			v != "~" && !strings.HasPrefix(v, "~/") {
			return true
		}
		seen := map[string]bool{}
		for _, cwd := range ctx.cwds {
			for _, pwd := range ctx.pwdValues(nil, cwd) {
				for _, oldpwd := range ctx.oldPwdValuesFor(nil) {
					paths, _, failClosed := expandReadPaths(v, nil, cwd, pwd, oldpwd)
					if failClosed {
						return true
					}
					for _, abs := range paths {
						if seen[abs] {
							continue
						}
						seen[abs] = true
						if hasGlobMeta(abs) {
							matches, overflow := globMatches(abs)
							if overflow {
								return true
							}
							for _, m := range matches {
								if destructiveAbsMode(m, cwd, ctx) {
									return true
								}
							}
							continue
						}
						if destructiveAbsMode(abs, cwd, ctx) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// destructiveAbs reports whether the absolute path abs is a
// destructive write target: inside a sensitive dir, inside a
// non-/home system tree, or reaching a system tree through a
// symlink hop below cwd (a hop at or above cwd — the workspace
// itself reached through a link — is not counted).
// destructiveAbsMode is destructiveAbs under the access mode:
// full hard-blocks only block-device targets (P0-5).
func destructiveAbsMode(abs, cwd string, ctx *checkCtx) bool {
	if ctx.full() {
		return catastrophicDeviceAbs(abs, ctx)
	}
	return destructiveAbs(abs, cwd, ctx)
}

func destructiveAbs(abs, cwd string, ctx *checkCtx) bool {
	if isSensitiveAbs(abs, ctx) {
		return true
	}
	if isSystemPath(abs) && abs != "/home" && !strings.HasPrefix(abs, "/home/") && !underActualHome(abs) {
		return true
	}
	expected := abs
	if cwd != "" && strings.HasPrefix(abs, cwd+string(filepath.Separator)) {
		expected = filepath.Join(resolveSymlinks(cwd, ctx), abs[len(cwd)+1:])
	}
	for _, resolved := range resolveSymlinksAll(abs, ctx) {
		if resolved != abs && isSystemPath(resolved) && resolved != expected {
			return true
		}
	}
	return false
}

// resolveSymlinks returns abs with every symlink component
// resolved: in-command `ln -s` links recorded in ctx first (they
// do not exist on disk yet), then on-disk links
// (filepath.EvalSymlinks on the longest existing prefix, tail
// re-appended, dangling links followed through Readlink — see
// resolveDiskSymlinks). Bounded at 40 hops; on failure the input
// is returned unchanged. Check-time resolution only — it does not
// close the TOCTOU race where a symlink is swapped between the
// denylist check and exec; the sandbox remains that backstop.
// When an in-command link has several possible targets (an
// operator-form ln target), resolveSymlinksAll returns every
// resolution and resolveSymlinks the first.
func resolveSymlinks(abs string, ctx *checkCtx) string {
	all := resolveSymlinksAll(abs, ctx)
	if len(all) == 0 {
		return abs
	}
	return all[0]
}

func resolveSymlinksAll(abs string, ctx *checkCtx) []string {
	frontier := []string{abs}
	for hop := 0; hop < 40; hop++ {
		var next []string
		changed := false
		for _, cur := range frontier {
			substituted := []string{cur}
			if ctx != nil {
				if subs := applyVirtualLinks(cur, ctx.links); len(subs) > 0 {
					substituted = subs
					changed = true
				}
			}
			for _, sub := range substituted {
				resolved := resolveDiskSymlinks(sub)
				if resolved != sub {
					changed = true
				}
				next = append(next, resolved)
			}
		}
		// Deduplicate the frontier, bounded.
		uniq := next[:0]
		inFrontier := map[string]bool{}
		for _, n := range next {
			if !inFrontier[n] {
				inFrontier[n] = true
				uniq = append(uniq, n)
			}
		}
		frontier = uniq
		if len(frontier) > 64 {
			frontier = frontier[:64]
		}
		if !changed {
			break
		}
	}
	if len(frontier) == 0 {
		return []string{abs}
	}
	return frontier
}

// applyVirtualLinks substitutes the longest in-command link
// prefix of abs with each of its possible targets, or returns
// nil when no in-command link prefixes abs.
func applyVirtualLinks(abs string, links map[string][]string) []string {
	best := ""
	for link := range links {
		if (abs == link || strings.HasPrefix(abs, link+string(filepath.Separator))) && len(link) > len(best) {
			best = link
		}
	}
	if best == "" {
		return nil
	}
	var out []string
	for _, target := range links[best] {
		out = append(out, target+abs[len(best):])
	}
	return out
}

// resolveDiskSymlinks resolves on-disk symlink components of abs,
// including chained, relative and parent-directory links and links
// in intermediate components. A non-existent tail is preserved:
// the longest existing prefix is resolved and the tail re-appended,
// so /tmp/l/nope/x with /tmp/l -> ~/.orion resolves under ~/.orion
// even though nope/x does not exist yet (a write target). A
// dangling symlink component is followed manually through its
// Readlink target. Resolution is bounded (40 hops, like the
// kernel's ELOOP limit); on any failure the input is returned
// unchanged.
func resolveDiskSymlinks(abs string) string {
	for hop := 0; hop < 40; hop++ {
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			return resolved
		}
		// Find the longest existing prefix; tail is the rest.
		dir := abs
		var tail []string
		for {
			if _, err := os.Lstat(dir); err == nil {
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return abs
			}
			tail = append([]string{filepath.Base(dir)}, tail...)
			dir = parent
		}
		if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			// Dangling link (EvalSymlinks failed on it): follow
			// its target manually and retry.
			target, err := os.Readlink(dir)
			if err != nil {
				return abs
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(dir), target)
			}
			abs = filepath.Clean(filepath.Join(append([]string{target}, tail...)...))
			continue
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return abs
		}
		return filepath.Join(append([]string{resolved}, tail...)...)
	}
	return abs
}

// shellAssignmentRe matches a leading VAR=value assignment token.
var shellAssignmentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// isAssignment reports whether tok is a shell variable assignment.
func isAssignment(tok string) bool { return shellAssignmentRe.MatchString(tok) }

// skipAssignments consumes leading VAR=value tokens.
func skipAssignments(toks []string) []string {
	i := 0
	for i < len(toks) && isAssignment(toks[i]) {
		i++
	}
	return toks[i:]
}

// shellKeywords are reserved words that can lead a segment without being
// the command itself ("then rm -rf /", "do rm -rf /"); they are skipped
// so the real command is checked. "time" is intentionally absent: it is
// a wrapper with flags and is handled by the wrapper loop instead.
var shellKeywords = map[string]bool{
	"if": true, "then": true, "elif": true, "else": true,
	"do": true, "done": true, "fi": true,
	"for": true, "while": true, "until": true,
	"case": true, "esac": true, "select": true, "in": true,
	"!": true, "function": true, "coproc": true,
}

// flagSpec describes the flags of a wrapper command: which short-flag
// letters take a following argument, and which long-flag names (without
// "--") take a following argument when written without "=".
type flagSpec struct {
	shortTakesArg map[byte]bool
	longTakesArg  map[string]bool
}

var (
	sudoSpec = flagSpec{
		shortTakesArg: map[byte]bool{'u': true, 'g': true, 'r': true, 't': true, 'U': true, 'C': true, 'p': true, 'h': true},
		longTakesArg:  map[string]bool{"user": true, "group": true, "role": true, "type": true, "prompt": true, "chdir": true, "close-from": true, "host": true},
	}
	doasSpec = flagSpec{
		shortTakesArg: map[byte]bool{'u': true, 'C': true},
	}
	niceSpec = flagSpec{
		shortTakesArg: map[byte]bool{'n': true},
		longTakesArg:  map[string]bool{"adjustment": true},
	}
	timeSpec = flagSpec{
		shortTakesArg: map[byte]bool{'f': true, 'o': true},
		longTakesArg:  map[string]bool{"format": true, "output": true},
	}
	stdbufSpec = flagSpec{
		shortTakesArg: map[byte]bool{'i': true, 'o': true, 'e': true},
		longTakesArg:  map[string]bool{"input": true, "output": true, "error": true},
	}
	commandSpec = flagSpec{
		shortTakesArg: map[byte]bool{},
	}
	noArgSpec   = flagSpec{} // nohup, setsid: flags take no arguments
	timeoutSpec = flagSpec{
		shortTakesArg: map[byte]bool{'k': true, 's': true},
		longTakesArg:  map[string]bool{"kill-after": true, "signal": true},
	}
	xargsSpec = flagSpec{
		shortTakesArg: map[byte]bool{'a': true, 'd': true, 'E': true, 'I': true, 'L': true, 'n': true, 'P': true, 's': true},
		longTakesArg:  map[string]bool{"arg-file": true, "delimiter": true, "eof": true, "replace": true, "max-args": true, "max-lines": true, "max-procs": true, "process-slot-var": true},
	}
	runuserSpec = flagSpec{
		shortTakesArg: map[byte]bool{'u': true, 'g': true, 's': true},
		longTakesArg:  map[string]bool{"user": true, "group": true, "shell": true, "session-command": true},
	}
	pkexecSpec = flagSpec{
		shortTakesArg: map[byte]bool{'u': true},
		longTakesArg:  map[string]bool{"user": true},
	}
	// execSpec: exec(1) flags. -a takes the argv[0] name.
	execSpec = flagSpec{
		shortTakesArg: map[byte]bool{'a': true},
	}
	// chrootSpec: chroot(1) flags. --userspec and --groups take a value.
	chrootSpec = flagSpec{
		longTakesArg: map[string]bool{"userspec": true, "groups": true},
	}
	// watchSpec: watch(1) flags. -n/--interval takes the interval.
	watchSpec = flagSpec{
		shortTakesArg: map[byte]bool{'n': true},
		longTakesArg:  map[string]bool{"interval": true},
	}
	// copySpec: cp(1)/mv(1)/ln(1) flags. -t/--target-directory takes
	// the destination directory.
	copySpec = flagSpec{
		shortTakesArg: map[byte]bool{'t': true},
		longTakesArg:  map[string]bool{"target-directory": true},
	}
	// chownSpec: chown(1)/chgrp(1) flags. --reference and --from
	// take a value.
	chownSpec = flagSpec{
		longTakesArg: map[string]bool{"reference": true, "from": true},
	}
	// mkdirSpec: mkdir(1) flags. -m/--mode takes a value.
	mkdirSpec = flagSpec{
		shortTakesArg: map[byte]bool{'m': true},
		longTakesArg:  map[string]bool{"mode": true},
	}
)

// skipFlags consumes leading flag tokens (and the arguments of flags that
// take one) from toks and returns what remains. A "--" token ends flag
// parsing. Parsing stops at the first non-flag token. Unknown flags are
// skipped as flag tokens; only the wrappers with their own parsers
// (sudo, env) treat unknown flags as a refusal.
func skipFlags(toks []string, spec flagSpec) []string {
	i := 0
	for i < len(toks) {
		t := toks[i]
		if t == "--" {
			return toks[i+1:]
		}
		if strings.HasPrefix(t, "--") {
			name := t[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				i++
				continue
			}
			if spec.longTakesArg[name] {
				i += 2
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			// Short-flag cluster: walk the letters; a letter that takes
			// an argument consumes the rest of the cluster or the next
			// token.
			consumedNext := false
			for j := 1; j < len(t); j++ {
				if spec.shortTakesArg[t[j]] {
					if j+1 >= len(t) {
						consumedNext = true
					}
					break
				}
			}
			i++
			if consumedNext {
				i++
			}
			continue
		}
		break
	}
	if i > len(toks) {
		return nil
	}
	return toks[i:]
}

type sudoVerdict int

const (
	sudoContinue sudoVerdict = iota // the rest is the command to check
	sudoBlocked                     // refused outright (interactive shell)
	sudoAllowed                     // executes nothing (list/edit mode)
)

// resolveSudoLike parses sudo(8)/doas(1) flags. Short-flag letters in
// spec.shortTakesArg (and long flags in spec.longTakesArg) consume a
// following argument; -i/-s open an interactive shell and are refused;
// -l/-e only list or edit and execute nothing.
func resolveSudoLike(toks []string, spec flagSpec) ([]string, sudoVerdict) {
	i := 0
	for i < len(toks) {
		t := toks[i]
		if t == "--" {
			return skipAssignments(toks[i+1:]), sudoContinue
		}
		if strings.HasPrefix(t, "--") {
			name := t[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
				i++
				continue
			}
			switch name {
			case "login", "shell":
				return nil, sudoBlocked
			case "list", "edit", "validate", "version", "help":
				return nil, sudoAllowed
			}
			if spec.longTakesArg[name] {
				i += 2
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			consumedNext := false
			for j := 1; j < len(t); j++ {
				switch t[j] {
				case 'i', 's':
					return nil, sudoBlocked
				case 'l', 'e':
					return nil, sudoAllowed
				}
				if spec.shortTakesArg[t[j]] {
					if j+1 >= len(t) {
						consumedNext = true
					}
					break
				}
			}
			i++
			if consumedNext {
				i++
			}
			continue
		}
		break
	}
	if i > len(toks) {
		return nil, sudoContinue
	}
	return skipAssignments(toks[i:]), sudoContinue
}

// envLongTakesArg are env(1) long flags that take a following argument
// when written without "=".
var envLongTakesArg = map[string]bool{
	"unset": true, "chdir": true, "split-string": true,
}

// resolveEnv parses an env(1) invocation. It returns the remaining
// command tokens and whether the invocation must be refused. Bare env
// (no command) dumps the whole environment — which may hold secrets — so
// it is refused unless -i / --ignore-environment was given, in which
// case the environment is empty and there is nothing to leak. Unknown
// flags are refused rather than guessed at.
func resolveEnv(seg []string, vars map[string][]string, ctx *checkCtx) (rest []string, blocked bool) {
	toks := seg[1:]
	ignoreEnv := false
	for len(toks) > 0 {
		t := toks[0]
		if t == "--" {
			toks = toks[1:]
			break
		}
		if strings.HasPrefix(t, "--") {
			name := t[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				// --split-string=<value>: the value is a command
				// line env splits and runs, so it is checked.
				if name[:eq] == "split-string" && isBlockedCommand(name[eq+1:], vars, ctx) {
					return nil, true
				}
				toks = toks[1:]
				continue
			}
			if name == "ignore-environment" {
				ignoreEnv = true
			}
			if envLongTakesArg[name] {
				if len(toks) < 2 {
					return nil, !ctx.full() // flag without its argument: refuse (full: gated)
				}
				// --split-string <value>: check the value.
				if name == "split-string" && isBlockedCommand(toks[1], vars, ctx) {
					return nil, true
				}
				toks = toks[2:]
				continue
			}
			toks = toks[1:]
			continue
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			takesArg := false
			unknown := false
			splitValue := ""
			isSplit := false
			for j := 1; j < len(t); j++ {
				switch t[j] {
				case 'i':
					ignoreEnv = true
				case 'u', 'C':
					if j+1 < len(t) {
						j = len(t) // value attached, e.g. -uFOO
					} else {
						takesArg = true
					}
				case 'S':
					// -S <string>: the string is a command line
					// env splits and runs, so it is checked.
					if j+1 < len(t) {
						splitValue = t[j+1:]
						isSplit = true
						j = len(t)
					} else {
						takesArg = true
						isSplit = true
					}
				case '0', 'v':
					// No argument.
				default:
					unknown = true
				}
				if takesArg || unknown {
					break
				}
			}
			if unknown && !ctx.full() {
				return nil, true
			}
			if isSplit && splitValue != "" && isBlockedCommand(splitValue, vars, ctx) {
				return nil, true
			}
			toks = toks[1:]
			if takesArg {
				if len(toks) == 0 {
					return nil, !ctx.full()
				}
				if isSplit && splitValue == "" && isBlockedCommand(toks[0], vars, ctx) {
					return nil, true
				}
				toks = toks[1:]
			}
			continue
		}
		break
	}
	toks = skipAssignments(toks)
	if len(toks) == 0 {
		// Bare env dumps the whole environment: default blocks,
		// full enters (gate still asks before shell_exec runs).
		if ignoreEnv || (ctx != nil && ctx.accessMode.Full()) {
			return nil, false
		}
		return nil, true
	}
	return toks, false
}

// blockedSu handles `su [user] [-c command]`. Without -c, su opens an
// interactive (root) shell and is refused outright. With -c, only the
// single command string after -c is checked (extra arguments become
// positional parameters of that shell, not part of the command).
func blockedSu(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	for i := 1; i < len(seg); i++ {
		if seg[i] == "-c" || seg[i] == "--command" {
			if i+1 >= len(seg) {
				return !ctx.full()
			}
			return isBlockedCommand(seg[i+1], vars, ctx)
		}
		if strings.HasPrefix(seg[i], "--command=") {
			return isBlockedCommand(strings.TrimPrefix(seg[i], "--command="), vars, ctx)
		}
	}
	// No -c: interactive shell. Default refuses; full lifts to
	// approval-gated (P0-5).
	return !ctx.full()
}

// blockedRunuser handles runuser(1): -c/--command/--session-command take
// a command string (checked recursively); otherwise flags are skipped
// and the remaining tokens are the command to run.
func blockedRunuser(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	for i := 1; i < len(seg); i++ {
		switch {
		case seg[i] == "-c" || seg[i] == "--command" || seg[i] == "--session-command":
			if i+1 >= len(seg) {
				return !ctx.full()
			}
			return isBlockedCommand(seg[i+1], vars, ctx)
		case strings.HasPrefix(seg[i], "--command="):
			return isBlockedCommand(strings.TrimPrefix(seg[i], "--command="), vars, ctx)
		case strings.HasPrefix(seg[i], "--session-command="):
			return isBlockedCommand(strings.TrimPrefix(seg[i], "--session-command="), vars, ctx)
		}
	}
	rest := skipFlags(seg[1:], runuserSpec)
	rest = skipAssignments(rest)
	if len(rest) == 0 {
		return false
	}
	return isBlockedCommand(strings.Join(rest, " "), vars, ctx)
}

// blockedExec handles the exec builtin: `exec [-a name] [-c] [-l]
// command [args...]` replaces the shell with the command, so the
// command is checked recursively. With no command, exec only applies
// redirections to the current shell (checked separately by
// blockedRedirect) or is a no-op, so it is allowed.
func blockedExec(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	rest := skipFlags(seg[1:], execSpec)
	rest = skipAssignments(rest)
	if len(rest) == 0 {
		return false
	}
	return isBlockedCommand(strings.Join(rest, " "), vars, ctx)
}

// blockedChroot handles `chroot [OPTION] NEWROOT [COMMAND [ARG]...]`.
// The command after NEWROOT is checked recursively; with no command
// chroot runs a shell ($SHELL or /bin/sh) and is refused outright.
func blockedChroot(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	rest := skipFlags(seg[1:], chrootSpec)
	if len(rest) == 0 {
		return !ctx.full() // no NEWROOT at all: refuse (full: gated)
	}
	if len(rest) == 1 {
		return !ctx.full() // no command: runs a shell (full: gated)
	}
	return isBlockedCommand(strings.Join(rest[1:], " "), vars, ctx)
}

// blockedWatch handles `watch [OPTION] COMMAND`: watch runs its
// arguments as a command (repeating it), so the command is checked
// recursively. With no command, watch is an error and harmless.
func blockedWatch(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	rest := skipFlags(seg[1:], watchSpec)
	rest = skipAssignments(rest)
	if len(rest) == 0 {
		return false
	}
	return isBlockedCommand(strings.Join(rest, " "), vars, ctx)
}

// blockedScript handles script(1): `script -c 'command' [file]`
// runs the command (via a shell); without -c it opens an interactive
// shell and is refused outright. The -c argument is checked
// recursively; a glued -c'command' is handled too.
func blockedScript(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	args := seg[1:]
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == "-c" {
			if i+1 >= len(args) {
				return !ctx.full()
			}
			return isBlockedCommand(args[i+1], vars, ctx)
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 && !strings.HasPrefix(a, "--") {
			// Short-flag cluster: look for 'c'; a glued value
			// after it (-c'cmd') is the command.
			for j := 1; j < len(a); j++ {
				if a[j] == 'c' {
					if j+1 < len(a) {
						return isBlockedCommand(a[j+1:], vars, ctx)
					}
					if i+1 >= len(args) {
						return !ctx.full()
					}
					return isBlockedCommand(args[i+1], vars, ctx)
				}
			}
			continue
		}
		// First non-flag token is the typescript file; no -c seen.
		break
	}
	// No -c: script opens an interactive shell (full: gated).
	return !ctx.full()
}

// isKillSignalArg reports whether s looks like a signal name or
// number following `kill -l`, so it is skipped rather than read as
// a PID.
func isKillSignalArg(s string) bool {
	if _, err := strconv.Atoi(s); err == nil {
		return true
	}
	name := strings.TrimPrefix(strings.ToUpper(s), "SIG")
	if len(name) == 0 {
		return false
	}
	for _, r := range name {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// blockedKill handles kill(1) and the kill builtin: only killing
// PID 1 (the container init) or a negative PID (a whole process
// group — -1 is every process the caller can signal, and as root
// that is everything) is refused. Other PIDs are the agent's own
// children and are allowed. Only ONE signal spec is consumed at the
// front (-9, -TERM, -s SIG, -n NUM, -q SIG VAL, -l [SIG]); after
// it, a token starting with "-" is a PID, not a signal, so
// `kill -9 -1` is refused. Signal flags are skipped so a signal
// number is never mistaken for a PID; job specs (%1) refer to the
// shell's own jobs and are allowed.
func blockedKill(seg []string) bool {
	args := seg[1:]
	i := 0
	signalSeen := false
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if a == "-l" || a == "--list" {
			i++
			if i < len(args) && isKillSignalArg(args[i]) {
				i++
			}
			continue
		}
		if a == "-s" || a == "--signal" || a == "-n" {
			i += 2
			signalSeen = true
			continue
		}
		if a == "-q" {
			i += 3
			signalSeen = true
			continue
		}
		if strings.HasPrefix(a, "--signal=") || strings.HasPrefix(a, "--list=") {
			i++
			signalSeen = true
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 && !signalSeen {
			// A signal spec (-9, -TERM, -KILL, -sTERM, -n9):
			// a cluster of letters/digits, never a PID.
			i++
			signalSeen = true
			continue
		}
		break
	}
	for ; i < len(args); i++ {
		pid := args[i]
		if strings.HasPrefix(pid, "%") {
			continue // job spec: the shell's own job
		}
		if n, err := strconv.Atoi(pid); err == nil && (n == 1 || n < 0) {
			return true
		}
	}
	return false
}

// destructiveTarget reports whether target, after variable
// expansion, must be refused as a write destination. Every
// branch of a parameter expansion is checked (review fix round
// 3: ${PWD:-/tmp}/e/passwd, ${HOME:-/tmp}/.orion/...,
// ${x:-/tmp}/... with x assigned); an unresolvable branch is
// refused outright, because the destination cannot be proven
// safe — except a branch that is unknown only because the
// working directory behind $PWD is unknown (`cd $X; echo x >
// $PWD/out.txt`), which stays in the documented
// unresolvable-variable class like a bare relative operand
// after an unresolvable cd. $PWD/$OLDPWD resolve against every
// statically-known cwd/$OLDPWD value (review fix round 2), and
// a variant derived from a shell-maintained value is judged
// cwd-anchored, like the equivalent relative target.
func destructiveTarget(target string, vars map[string][]string, ctx *checkCtx) bool {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	if ctx.cwdOverflow && uncertainRelativeOperand(target, vars, false, false) {
		return true
	}
	seen := map[paramVariant]bool{}
	for _, cwd := range ctx.cwds {
		for _, pwd := range ctx.pwdValues(vars, cwd) {
			for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
				res := expandParamVariantsFields(target, vars, pwd, oldpwd)
				if res.failClosed || res.unknownOther {
					return true
				}
				if len(res.variants) == 0 && !res.unknownPwd {
					// An expansion with no known branch
					// at all (command substitution,
					// unassigned variable).
					if strings.ContainsAny(target, "$`") {
						return true
					}
				}
				for _, v := range res.variants {
					if seen[v] {
						continue
					}
					seen[v] = true
					if isDestructiveTargetMode(v.text, ctx, v.anchored) {
						return true
					}
				}
			}
		}
	}
	return false
}

// parseFileOp splits cp/mv/ln/chown/chgrp/mkdir/rmdir arguments
// into operands and the -t/--target-directory value, and reports
// whether ln's -s/--symbolic was given.
func parseFileOp(args []string, kind string) (operands []string, targetDir string, symbolic bool) {
	var spec flagSpec
	switch kind {
	case "cp", "mv", "ln":
		spec = copySpec
	case "chown", "chgrp":
		spec = chownSpec
	case "mkdir":
		spec = mkdirSpec
	default: // rmdir: no flag takes an argument
	}
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			operands = append(operands, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			name := a[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				if name[:eq] == "target-directory" {
					targetDir = name[eq+1:]
				}
				i++
				continue
			}
			if name == "symbolic" {
				symbolic = true
			}
			if spec.longTakesArg[name] {
				if name == "target-directory" {
					if i+1 < len(args) {
						targetDir = args[i+1]
						i += 2
					} else {
						i++
					}
					continue
				}
				i += 2
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			// Short-flag cluster.
			consumedNext := false
			for j := 1; j < len(a); j++ {
				if kind == "ln" && a[j] == 's' {
					symbolic = true
				}
				if spec.shortTakesArg[a[j]] {
					if a[j] == 't' {
						if j+1 < len(a) {
							targetDir = a[j+1:]
						} else if i+1 < len(args) {
							targetDir = args[i+1]
							consumedNext = true
						}
					} else if j+1 >= len(a) {
						consumedNext = true
					}
					break
				}
			}
			i++
			if consumedNext {
				i++
			}
			continue
		}
		operands = append(operands, a)
		i++
	}
	return operands, targetDir, symbolic
}

// blockedFileOp reports whether a file operation must be refused:
// cp/mv/ln writing to a system path, chown/chgrp/mkdir/rmdir
// touching a system path. kind selects which operands count:
// "cp" checks the destination (last operand / -t value), "mv"
// checks every operand (moving a system file away destroys it
// too), "ln" checks the link path (last operand / -t value) and
// a symlink target that resolves into a sensitive dir, and
// "chown"/"chgrp"/"mkdir"/"rmdir" check every operand.
// Operands are expanded through vars first: a destination reached
// through a variable (cp /tmp/x $f with f=/etc/passwd) is checked
// after expansion, and an unresolvable expansion is refused.
// Relative destinations resolve against the known cwds in ctx.
func blockedFileOp(args []string, kind string, vars map[string][]string, ctx *checkCtx) bool {
	operands, targetDir, symbolic := parseFileOp(args, kind)
	switch kind {
	case "cp":
		if targetDir != "" && destructiveTarget(targetDir, vars, ctx) {
			return true
		}
		if len(operands) > 0 && destructiveTarget(operands[len(operands)-1], vars, ctx) {
			return true
		}
	case "mv":
		if targetDir != "" && destructiveTarget(targetDir, vars, ctx) {
			return true
		}
		for _, op := range operands {
			if destructiveTarget(op, vars, ctx) {
				return true
			}
		}
	case "ln":
		if targetDir != "" && destructiveTarget(targetDir, vars, ctx) {
			return true
		}
		if len(operands) > 0 && destructiveTarget(operands[len(operands)-1], vars, ctx) {
			return true
		}
		if symbolic && lnTargetSensitive(operands, targetDir, vars, ctx) {
			return true
		}
	default: // chown, chgrp, mkdir, rmdir
		for _, op := range operands {
			if destructiveTarget(op, vars, ctx) {
				return true
			}
		}
	}
	return false
}

// lnTargetSensitive reports whether an `ln -s` target resolves
// into a sensitive dir. A relative target resolves against the
// link's directory (ln -s ../home/.orion /tmp/work/l), not the
// cwd — the form that previously slipped past because the target
// was checked relative to the daemon cwd and the link did not
// exist yet. Naming ~/.orion literally is already refused by
// readsSensitivePath; this closes the relative spelling. Every
// branch of an operator-form target/destination is checked
// (ln -s ${y:-~/.orion} /tmp/work/l).
func lnTargetSensitive(operands []string, targetDir string, vars map[string][]string, ctx *checkCtx) bool {
	var targets []string
	destOperand := targetDir
	if targetDir != "" {
		targets = operands
	} else {
		if len(operands) < 2 {
			return false
		}
		targets = operands[:len(operands)-1]
		destOperand = operands[len(operands)-1]
	}
	if ctx == nil {
		ctx = newCheckCtx()
	}
	if ctx.accessMode.Full() {
		return false // full access enters sensitive paths (gate still asks)
	}
	for _, target := range targets {
		// The target as written, every expansion branch.
		if isSensitivePath(target, vars, ctx) {
			return true
		}
		// Resolve each branch against the link's directory
		// under every known cwd (a relative target is
		// interpreted there, not in the cwd).
		for _, cwd := range ctx.cwds {
			for _, pwd := range ctx.pwdValues(vars, cwd) {
				for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
					destPaths, _, destFail := expandReadPaths(destOperand, vars, cwd, pwd, oldpwd)
					if destFail {
						return true
					}
					for _, destAbs := range destPaths {
						linkDir := destAbs
						if targetDir == "" && !isExistingDir(destAbs) {
							linkDir = filepath.Dir(destAbs)
						}
						targetPaths, _, targetFail := expandReadPaths(target, vars, linkDir, pwd, oldpwd)
						if targetFail {
							return true
						}
						for _, targetAbs := range targetPaths {
							if isSensitivePath(targetAbs, vars, ctx) {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

// blockedFind handles find(1): -delete is a bulk delete and is refused
// outright; -exec/-execdir/-ok/-okdir running a blocked binary (rm, dd,
// chmod, a shell, ...) is refused, and the exec'd command is also
// checked recursively so wrappers (sudo, ...) cannot smuggle it through.
func blockedFind(args []string, vars map[string][]string, ctx *checkCtx) bool {
	for i, a := range args {
		switch a {
		case "-delete":
			if !ctx.full() {
				return true
			}
			// Full: only a catastrophic root stays hard-blocked
			// (find / -delete); a subdir bulk delete is gated.
			for _, root := range args[:i] {
				if strings.HasPrefix(root, "-") || root == "!" || root == "(" {
					break
				}
				if catastrophicPathTarget(root, vars, ctx) {
					return true
				}
			}
		case "-exec", "-execdir", "-ok", "-okdir":
			if i+1 >= len(args) {
				return !ctx.full() // -exec with no command: refuse (full: gated)
			}
			next := filepath.Base(args[i+1])
			if !ctx.full() && (blockedBinaries[next] || strings.HasPrefix(next, "mkfs")) {
				return true
			}
			end := i + 1
			for end < len(args) && args[end] != ";" && args[end] != "+" {
				end++
			}
			// A wrapper around a blocked binary (sudo rm, env rm,
			// nice rm, timeout 5 rm, ...) must also be refused:
			// the recursive check below allows a plain rm of one
			// file, but in -exec it runs once per file found.
			if bin := resolveExecBinary(args[i+1:end], vars, ctx); !ctx.full() && bin != "" && (blockedBinaries[bin] || strings.HasPrefix(bin, "mkfs")) {
				return true
			}
			if isBlockedCommand(strings.Join(args[i+1:end], " "), vars, ctx) {
				return true
			}
			// Full: find / -exec rm -rf {} + is recursive rm of
			// the catastrophic root by proxy (the {} operand
			// alone looks innocent to the recursion above).
			if ctx.full() {
				if bin := resolveExecBinary(args[i+1:end], vars, ctx); bin == "rm" &&
					destructiveRmArgs(args[i+2:end]) {
					for _, root := range args[:i] {
						if strings.HasPrefix(root, "-") || root == "!" || root == "(" {
							break
						}
						if catastrophicPathTarget(root, vars, ctx) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// resolveExecBinary strips assignments, shell keywords and the
// wrapper commands (sudo/doas/env/nice/time/timeout/nohup/setsid/
// stdbuf/command/pkexec/runuser) from the front of toks and returns
// the basename of the real command, or "" when there is none. It
// mirrors the wrapper-stripping loop in blockedSegment and is used
// by blockedFind, where a wrapped rm is just as destructive as a
// bare one. A variable expansion as the command ($x) cannot be
// resolved here; the recursive check in blockedFind covers it.
func resolveExecBinary(toks []string, vars map[string][]string, ctx *checkCtx) string {
	seg := toks
	resolved := 0
	for len(seg) > 0 {
		seg = skipAssignments(seg)
		if len(seg) == 0 {
			return ""
		}
		if name, ok := varRef(seg[0]); ok {
			if val, ok := vars[name]; ok && len(val) > 0 {
				resolved++
				if resolved > 8 {
					return ""
				}
				if isUnionValue(val) {
					for _, alt := range val[1:] {
						if alt == overflowAlt {
							return "rm" // over the alternative bound: fail closed
						}
						if alt == unknownAlt {
							continue
						}
						candidate := append(tokenize(alt), seg[1:]...)
						if bin := resolveExecBinary(candidate, vars, ctx); bin != "" &&
							(blockedBinaries[bin] || strings.HasPrefix(bin, "mkfs")) {
							return bin
						}
					}
					return ""
				}
				seg = append(append([]string{}, val...), seg[1:]...)
				continue
			}
		}
		if strings.Contains(seg[0], "$") {
			// Operator-form command (${y:-rm}): a blocked
			// branch makes the whole exec blocked.
			if lists, _ := commandVariants(seg[0], vars, ctx); len(lists) > 0 {
				for _, fields := range lists {
					if len(fields) == 1 && fields[0] == seg[0] {
						continue
					}
					candidate := append(append([]string{}, fields...), seg[1:]...)
					if bin := resolveExecBinary(candidate, vars, ctx); bin != "" &&
						(blockedBinaries[bin] || strings.HasPrefix(bin, "mkfs")) {
						return bin
					}
				}
				return ""
			}
		}
		base := filepath.Base(seg[0])
		if shellKeywords[base] {
			seg = seg[1:]
			continue
		}
		switch base {
		case "sudo":
			rest, verdict := resolveSudoLike(seg[1:], sudoSpec)
			if verdict != sudoContinue {
				return ""
			}
			seg = rest
		case "doas":
			rest, verdict := resolveSudoLike(seg[1:], doasSpec)
			if verdict != sudoContinue {
				return ""
			}
			seg = rest
		case "env":
			rest, blocked := resolveEnv(seg, vars, ctx)
			if blocked || len(rest) == 0 {
				return ""
			}
			seg = rest
		case "nice":
			seg = skipFlags(seg[1:], niceSpec)
		case "time":
			seg = skipFlags(seg[1:], timeSpec)
		case "nohup", "setsid":
			seg = skipFlags(seg[1:], noArgSpec)
		case "stdbuf":
			seg = skipFlags(seg[1:], stdbufSpec)
		case "command":
			seg = skipFlags(seg[1:], commandSpec)
		case "pkexec":
			seg = skipFlags(seg[1:], pkexecSpec)
		case "timeout":
			rest := skipFlags(seg[1:], timeoutSpec)
			if len(rest) == 0 {
				return ""
			}
			seg = rest[1:]
		case "runuser":
			rest := skipFlags(seg[1:], runuserSpec)
			rest = skipAssignments(rest)
			if len(rest) == 0 {
				return ""
			}
			seg = rest
		default:
			return base
		}
	}
	return ""
}

// varAssignmentRe matches a VAR=value token. The value is the raw
// text after the first '='; tokenize splits it into words when the
// variable is later expanded as a command.
var varAssignmentRe = regexp.MustCompile(`(?s)^([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)

// assignmentKeywords introduce assignments: export/declare/local/
// readonly/typeset (and "let", which takes VAR=value too).
var assignmentKeywords = map[string]bool{
	"export": true, "declare": true, "local": true,
	"readonly": true, "typeset": true, "let": true,
}

// isVarNameChar reports whether c can appear in a shell variable
// name (after the first character).
func isVarNameChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// varRef reports whether tok is a bare variable expansion ($x or
// ${x}) and returns the variable name. Words that merely contain an
// expansion ("${x}y", "$x.txt") are not a bare expansion: they are
// a longer word, not a command, so they are left alone.
func varRef(tok string) (string, bool) {
	if !strings.HasPrefix(tok, "$") || len(tok) < 2 {
		return "", false
	}
	if tok[1] == '{' {
		i := strings.IndexByte(tok, '}')
		if i < 3 || i != len(tok)-1 {
			return "", false
		}
		name := tok[2:i]
		for j := 0; j < len(name); j++ {
			if !isVarNameChar(name[j]) {
				return "", false
			}
		}
		return name, true
	}
	i := 1
	for i < len(tok) && isVarNameChar(tok[i]) {
		i++
	}
	if i == 1 || i != len(tok) {
		return "", false
	}
	return tok[1:i], true
}

// commandVariants expands a command-position word containing a
// $ expansion into its possible texts, over every statically-
// known cwd/$OLDPWD value: ${y:-rm}, ${x:+rm}, $PWD/rm and the
// like must be checked as the command they can become, not as
// the literal expansion text. An empty branch is included: the
// word disappears and the next word becomes the command
// (`x=; $x rm -rf /`). failClosed reports a malformed or
// over-bound expansion of a known variable.
func commandVariants(word string, vars map[string][]string, ctx *checkCtx) (lists [][]string, failClosed bool) {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	seen := map[string]bool{}
	for _, cwd := range ctx.cwds {
		for _, pwd := range ctx.pwdValues(vars, cwd) {
			for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
				fieldLists, fc := expandWordFieldLists(word, vars, pwd, oldpwd)
				if fc {
					failClosed = true
				}
				for _, fields := range fieldLists {
					key := strings.Join(fields, "\x00")
					if !seen[key] {
						seen[key] = true
						lists = append(lists, fields)
					}
				}
			}
		}
	}
	return lists, failClosed
}

// blockedChmod handles chmod(1): 777/7777 (and the symbolic equivalents)
// are refused on any target, and ANY chmod of a system-path operand
// is refused whatever the mode — chmod 644 /etc/shadow, chmod 4755
// /bin/sh (setuid), chmod 000 /etc/passwd and chmod u+s /bin/bash
// are all host damage, not ordinary file work (mirroring chown,
// which refuses every system-path operand). The mode is the first
// non-flag operand; everything after it is a target. Targets are
// expanded through vars first, and an unresolvable expansion is
// refused. Ordinary chmod of ordinary files is allowed.
func blockedChmod(args []string, vars map[string][]string, ctx *checkCtx) bool {
	if !ctx.full() {
		for _, a := range args {
			switch strings.TrimLeft(a, "0") {
			case "777", "7777", "a+rwx", "a=rwx", "ugo+rwx", "u=rwx,g=rwx,o=rwx":
				return true
			}
		}
	}
	// Parse out the mode (first non-flag operand) and the targets.
	var targets []string
	modeSeen := false
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			targets = append(targets, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			name := a[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				i++
				continue
			}
			if name == "reference" {
				// --reference takes a value: skip it (it is
				// read, not modified, so it is not a target).
				i += 2
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			i++
			continue
		}
		if !modeSeen {
			modeSeen = true
			i++
			continue
		}
		targets = append(targets, a)
		i++
	}
	for _, t := range targets {
		if destructiveTarget(t, vars, ctx) {
			return true
		}
	}
	return false
}

// destructiveRmArgs reports whether rm arguments are destructive. Any
// recursive form — short (-r/-R/-rf) or long (--recursive) — is refused
// outright, whatever the target; --no-preserve-root is refused on its
// own. Flag parsing stops at "--", so operands after it (e.g. a file
// literally named "-rf") are not mistaken for flags. Plain `rm file`
// with an explicit target is allowed.
// isShortFlagCluster reports whether a is a valid short-option
// cluster (-rf, -v): dash plus letters only.
func isShortFlagCluster(a string) bool {
	if len(a) < 2 || a[0] != '-' {
		return false
	}
	for _, c := range a[1:] {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

func destructiveRmArgs(args []string) bool {
	endOfFlags := false
	for _, a := range args {
		if endOfFlags {
			continue
		}
		switch {
		case a == "--":
			endOfFlags = true
		case a == "--no-preserve-root":
			return true
		case a == "--recursive":
			return true
		case strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--"):
			// Letters-only cluster: "-rf /" as one argv/quoted
			// token is an invalid option (rm errors, deletes
			// nothing), not recursive (D7d token-vs-join seed).
			if isShortFlagCluster(a) && strings.ContainsAny(a, "rR") {
				return true
			}
		}
	}
	return false
}

// captureParen captures a balanced (...) group starting at index start
// (just after the opening paren). It returns the inner text, the index
// of the closing paren, and whether the group closed. Quotes inside the
// group are honoured, so a paren inside quotes does not count.
func captureParen(r []rune, start int) (string, int, bool) {
	depth := 1
	var inSingle, inDouble bool
	for i := start; i < len(r); i++ {
		c := r[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if c == '\\' {
			i++
			continue
		}
		switch c {
		case '\'':
			if !inDouble {
				inSingle = true
			}
		case '"':
			inDouble = !inDouble
		case '(':
			if !inDouble {
				depth++
			}
		case ')':
			if !inDouble {
				depth--
				if depth == 0 {
					return string(r[start:i]), i, true
				}
			}
		}
	}
	return "", 0, false
}

// blockedSubstitution reports whether any $(...), <(...) or `...`
// command substitution in cmd is itself a blocked command. Substitutions
// inside single quotes are literal text and are ignored; inside double
// quotes they still execute, so they are still checked. (Unquoted
// substitutions are also caught by the segment check, because ( and )
// are segment separators; this check exists for the quoted cases.)
// vars carries the statically-known assignments captured from the
// enclosing command, so `for x in $HOME; do echo "$(cat
// $x/.orion/config.json)"; done` resolves inside the substitution.

// substNestingDepth returns the deepest command/process
// substitution (or backtick) nesting in cmd, quote-aware: a
// substitution inside single quotes is literal text, and each
// substitution level starts a fresh quoting context
// (`echo "$(echo "$(...)")"`)`. It is an approximation for the
// fail-closed bound above; the capture layer's own depth cap
// is the backstop where the scan miscounts (case patterns).
func substNestingDepth(cmd string) int {
	type frame struct {
		subst    bool
		backtick bool
		single   bool
		double   bool
	}
	stack := []frame{{}}
	depth, maxDepth := 0, 0
	push := func(subst, backtick bool) {
		stack = append(stack, frame{subst: subst, backtick: backtick})
		if subst {
			depth++
			if depth > maxDepth {
				maxDepth = depth
			}
		}
	}
	pop := func() {
		if len(stack) <= 1 {
			return
		}
		if stack[len(stack)-1].subst {
			depth--
		}
		stack = stack[:len(stack)-1]
	}
	for i := 0; i < len(cmd); i++ {
		top := &stack[len(stack)-1]
		c := cmd[i]
		if top.single {
			if c == '\'' {
				top.single = false
			}
			continue
		}
		if c == '\\' {
			i++ // escaped character is literal
			continue
		}
		switch {
		case c == '\'' && !top.double:
			top.single = true
		case c == '"':
			top.double = !top.double
		case c == '`':
			if top.backtick {
				pop()
			} else {
				push(true, true)
			}
		case c == '$' && i+1 < len(cmd) && cmd[i+1] == '(':
			push(true, false)
			i++
		case (c == '<' || c == '>') && i+1 < len(cmd) && cmd[i+1] == '(' && !top.double:
			push(true, false)
			i++
		case c == '(' && !top.double:
			push(false, false)
		case c == ')' && !top.double && !top.backtick:
			pop()
		}
	}
	return maxDepth
}

// substCtx is ctx one substitution level deeper.
func substCtx(ctx *checkCtx) *checkCtx {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	out := ctx.clone()
	out.substDepth++
	return out
}

func blockedSubstitution(cmd string, vars map[string][]string, ctx *checkCtx) bool {
	r := []rune(cmd)
	var inSingle, inDouble bool
	for i := 0; i < len(r); i++ {
		c := r[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if c == '\\' {
			i++ // escaped character cannot start a substitution
			continue
		}
		switch {
		case c == '\'' && !inDouble:
			inSingle = true
		case c == '"':
			inDouble = !inDouble
		case c == '`':
			end := i + 1
			for end < len(r) && r[end] != '`' {
				if r[end] == '\\' {
					end++
				}
				end++
			}
			if end < len(r) {
				if isBlockedCommand(string(r[i+1:end]), vars, substCtx(ctx)) {
					return true
				}
				i = end
			}
		case c == '$' && i+1 < len(r) && r[i+1] == '(':
			content, end, ok := captureParen(r, i+2)
			if ok {
				if isBlockedCommand(content, vars, substCtx(ctx)) {
					return true
				}
				i = end
			}
		case c == '<' && i+1 < len(r) && r[i+1] == '(':
			content, end, ok := captureParen(r, i+2)
			if ok {
				if isBlockedCommand(content, vars, substCtx(ctx)) {
					return true
				}
				i = end
			}
		}
	}
	return false
}

// redirectTarget extracts the target of an output-redirection token.
// It handles glued forms (">/etc/passwd", "2>/etc/passwd", "&>file")
// and bare operators (">", "2>>") whose target is the next token; for a
// bare operator it returns ("", true). It returns ("", false) when tok
// is not an output redirection at all.
func redirectTarget(tok string) (string, bool) {
	i := 0
	for i < len(tok) && tok[i] >= '0' && tok[i] <= '9' {
		i++
	}
	if i < len(tok) && tok[i] == '&' {
		i++
	}
	if i >= len(tok) || tok[i] != '>' {
		return "", false
	}
	j := i
	for j < len(tok) && tok[j] == '>' {
		j++
	}
	if j < len(tok) && tok[j] == '|' { // ">|" (noclobber override)
		j++
	}
	return tok[j:], true
}

// outputRedirectTargets extracts output-redirection targets
// glued into tok after a word (echo x>/etc/passwd, echo x>>file),
// which redirectTarget (operator at token start) misses. A target
// of the form &N / &- is fd duplication, not a file. A token
// ending in the operator (echo x> file) reports bare=true: the
// target is the next token.
func outputRedirectTargets(tok string) (targets []string, bare bool) {
	for i := 0; i < len(tok); i++ {
		if tok[i] != '>' {
			continue
		}
		// Skip a <> read-write operator: its target is handled
		// as an input target with rw=true.
		if i > 0 && tok[i-1] == '<' {
			continue
		}
		j := i
		for j < len(tok) && tok[j] == '>' {
			j++
		}
		if j < len(tok) && tok[j] == '|' { // >| noclobber override
			j++
		}
		rest := tok[j:]
		if rest == "" {
			bare = true
		} else if strings.HasPrefix(rest, "&") && len(rest) > 1 && (rest[1] == '-' || (rest[1] >= '0' && rest[1] <= '9')) {
			// >&2, 2>&1: fd duplication, not a file.
		} else {
			targets = append(targets, rest)
		}
		i = j - 1
	}
	return targets, bare
}

// blockedRedirect reports whether any output redirection in seg writes
// to a destructive target (a system path or device). Redirection to
// ordinary files, /dev/null and the standard streams is allowed.
// Glued forms are all covered: >path, 2>path, echo x>path,
// echo x> path, and the read-write form <>path. Targets are
// expanded through vars first: a target reached through a variable
// (f=/etc/passwd; echo x > $f, > ${f}, > $d/passwd) is checked
// after expansion, and an unresolvable $ expansion or a
// command-substitution target (echo x > $(echo /etc/passwd), where
// braceExpansionAt reports whether the '{' at r[i] opens a brace
// expansion ({a,b}, {1..3}) rather than a command group: a
// matching '}' exists, the body has no whitespace or separators,
// and it contains a top-level comma or a ".." range.
func braceExpansionAt(r []rune, i int) bool {
	depth := 0
	for j := i; j < len(r); j++ {
		switch r[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				body := string(r[i+1 : j])
				if strings.ContainsAny(body, " \t\n\r;|&()") {
					return false
				}
				return len(splitBraceAlts(body)) > 1 || strings.Contains(body, "..")
			}
		case ' ', '\t', '\n', '\r', ';', '|', '&', '(', ')':
			return false
		}
	}
	return false
}

// blockedRedirect reports whether any output redirection in seg
// writes to a destructive target (see outputRedirectTargets for
// the glued forms). Targets are expanded through vars first, and
// an unresolvable $ expansion or a command-substitution target
// (echo x > $(echo /etc/passwd), where tokenize splits the
// substitution into its own tokens) is refused outright, because
// the destination cannot be proven safe.
func blockedRedirect(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	for i, t := range seg {
		// Read-write redirection (<>path) writes too.
		if targets, rw := inputRedirectTargets(t); len(targets) > 0 {
			for k, target := range targets {
				if rw[k] && destructiveTarget(target, vars, ctx) {
					return true
				}
			}
		}
		targets, bare := outputRedirectTargets(t)
		for _, target := range targets {
			if destructiveTarget(target, vars, ctx) {
				return true
			}
		}
		if bare {
			if i+1 >= len(seg) {
				continue
			}
			next := seg[i+1]
			// A bare operator whose next token opens a command
			// substitution (or is a bare $ left over from one)
			// writes to whatever that substitution prints.
			if next == "(" || next == "$" || strings.HasPrefix(next, "$(") || strings.HasPrefix(next, "`") {
				return true
			}
			if destructiveTarget(next, vars, ctx) {
				return true
			}
		}
	}
	return false
}

// tokenize splits a shell command line into tokens, honouring single and
// double quotes and backslash escapes. It is a tokenizer only — it never
// executes anything. Command separators (;, |, &, newline, parentheses
// and braces) are emitted as their own tokens so each command they
// delimit is checked as its own segment. A double-quoted span that
// contains an expansion keeps its quote characters in the token
// (review fix round 5): the expansion engine needs them to know
// the result does not word-split (`cat "$x/..."` vs `cat $x/...`).
func tokenize(cmd string) []string {
	var tokens []string
	var cur strings.Builder
	var quote rune
	escaped := false
	started := false    // a word has begun (an empty quoted word '' is a word)
	ansiSingle := false // the current single quote came from $'...',
	// where backslash is an escape (unlike plain '...')
	retainedQuote := false // current double quote is kept in the token
	// A command substitution inside double quotes is a fresh
	// quoting context (`x+="$(echo " $HOME")"` — the inner
	// quotes are the producer's, not the outer word's):
	// entering $( or a backtick inside double quotes pushes
	// the outer quote state, and the matching close restores
	// it, so the producer segments tokenize as they do
	// unquoted (round 10 P2).
	type quoteState struct {
		quote    rune
		ansi     bool
		retained bool
		depth    int // paren depth of a $( substitution
		backtick bool
	}
	var quoteStack []quoteState
	r := []rune(cmd)
	// quoteHasExpansion reports whether the double-quoted span
	// opening at r[i] contains a $ or backtick expansion, or a
	// backslash escape of $, backtick, backslash or quote: the
	// quotes are retained in the token either way, so eval
	// capture can tell double-quoted code (`eval "x=\$t"`, the
	// code x=$t) from single-quoted literal text (`eval
	// 'x=\$HOME'`, the code x=\$HOME) — round 9.
	quoteHasExpansion := func(i int) bool {
		for j := i + 1; j < len(r); j++ {
			if r[j] == '\\' {
				if j+1 < len(r) &&
					(r[j+1] == '$' || r[j+1] == '`' ||
						r[j+1] == '\\' || r[j+1] == '"') {
					return true
				}
				j++
				continue
			}
			if r[j] == '"' {
				return false
			}
			if r[j] == '$' || r[j] == '`' {
				return true
			}
		}
		return false
	}
	flush := func() {
		if started {
			tokens = append(tokens, cur.String())
		}
		cur.Reset()
		started = false
	}
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case escaped:
			if c == '\n' {
				// Line continuation: bash removes the
				// backslash-newline entirely (outside
				// single quotes, where escaped is never
				// set), so it neither joins nor starts a
				// word (`((\<newline>(i-=1)<9))` is the
				// arithmetic command, round 23 P2).
				escaped = false
				continue
			}
			if quote == '"' && c != '"' {
				// Preserve the backslash: "\$HOME" is a
				// literal, not an expansion, and "\t"
				// stays backslash-t for echo -e/printf.
				cur.WriteRune('\\')
			}
			cur.WriteRune(c)
			started = true
			escaped = false
		case c == '\\' && ansiSingle:
			// ANSI-C quoting decodes escapes ($'\t' is a
			// tab, round 8 P2: IFS=$'\t' must split on
			// tab). A decoded $, `, \, " or ' is written
			// escaped so it stays literal downstream.
			decoded, consumed := decodeAnsiEscape(r, i)
			if decoded == '$' || decoded == '`' || decoded == '\\' ||
				decoded == '"' || decoded == '\'' {
				cur.WriteRune('\\')
			}
			cur.WriteRune(decoded)
			started = true
			i += consumed - 1
		case c == '\\' && quote != '\'':
			escaped = true
		case quote == '"' && c == '$' && i+1 < len(r) && r[i+1] == '(':
			quoteStack = append(quoteStack, quoteState{
				quote: quote, ansi: ansiSingle, retained: retainedQuote})
			quote, ansiSingle, retainedQuote = 0, false, false
			cur.WriteRune(c)
			started = true
		case quote == '"' && c == '`':
			quoteStack = append(quoteStack, quoteState{
				quote: quote, ansi: ansiSingle, retained: retainedQuote, backtick: true})
			quote, ansiSingle, retainedQuote = 0, false, false
			cur.WriteRune(c)
			started = true
		case quote == 0 && c == '`' && len(quoteStack) > 0 &&
			quoteStack[len(quoteStack)-1].backtick:
			state := quoteStack[len(quoteStack)-1]
			quoteStack = quoteStack[:len(quoteStack)-1]
			quote, ansiSingle, retainedQuote = state.quote, state.ansi, state.retained
			cur.WriteRune(c)
			started = true
		case quote != 0 && c == quote:
			if retainedQuote {
				cur.WriteRune(c)
			}
			quote = 0
			ansiSingle = false
			retainedQuote = false
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
			started = true
			if c == '"' && quoteHasExpansion(i) {
				retainedQuote = true
				cur.WriteRune(c)
			}
		case quote == 0 && c == '$' && i+1 < len(r) && r[i+1] == '{':
			// ${var} expansion: keep it as one word so the
			// denylist sees the expansion (and can resolve it
			// through vars) instead of '{' / '}' splitting it
			// into segment separators. Consume through the
			// matching '}', nesting on nested ${...} so an
			// operator word containing another expansion
			// (${y:-${HOME}}) stays one word; quotes and
			// escapes inside are honoured. An unterminated ${
			// is left as-is and refused downstream.
			cur.WriteRune(c)
			cur.WriteRune(r[i+1])
			started = true
			i += 2
			depth := 1
			var innerQuote rune
			for i < len(r) && depth > 0 {
				c := r[i]
				cur.WriteRune(c)
				i++
				if innerQuote == '\'' {
					if c == '\'' {
						innerQuote = 0
					}
					continue
				}
				if c == '\\' && i < len(r) {
					cur.WriteRune(r[i])
					i++
					continue
				}
				if innerQuote == '"' {
					if c == '"' {
						innerQuote = 0
					}
					continue
				}
				switch {
				case c == '\'' || c == '"':
					innerQuote = c
				case c == '$' && i < len(r) && r[i] == '{':
					depth++
					cur.WriteRune(r[i])
					i++
				case c == '}':
					depth--
				}
			}
			i-- // the outer loop advances past the last consumed rune
		case quote == 0 && c == '$' && i+1 < len(r) && (r[i+1] == '\'' || r[i+1] == '"'):
			// ANSI-C ($'...') and locale ($"...") quoting: the $
			// is quoting syntax, not part of the word, so it is
			// dropped and the quote opens. Without this, $'rm'
			// tokenizes as "$rm" and evades the binary check.
			quote = r[i+1]
			ansiSingle = quote == '\''
			started = true
			if quote == '"' && quoteHasExpansion(i+1) {
				retainedQuote = true
				cur.WriteRune(quote)
			}
			i++
		case quote == 0 && c == '{' && braceExpansionAt(r, i):
			// Brace expansion glued into a word
			// (/tmp/work/{l,x}/config.json): keep the whole
			// group in the token so the operand checks can
			// expand it, instead of '{' / '}' splitting it
			// into segment separators. A brace group with
			// spaces or separators ({ rm -rf /; }) is command
			// grouping and still splits below.
			depth := 0
			started = true
			for i < len(r) {
				cur.WriteRune(r[i])
				if r[i] == '{' {
					depth++
				}
				if r[i] == '}' {
					depth--
					if depth == 0 {
						break
					}
				}
				i++
			}
		case quote == 0 && (c == ' ' || c == '\t'):
			flush()
		case quote == 0 && c == '|' && strings.HasSuffix(cur.String(), ">"):
			// ">|" (noclobber override) is a single redirection operator,
			// not a pipe: keep it glued to the ">" so the redirect check
			// sees the operator and its target together.
			cur.WriteRune(c)
			started = true
		case quote == 0 && (c == ';' || c == '|' || c == '&' || c == '\n' || c == '\r' || c == '(' || c == ')' || c == '{' || c == '}'):
			// Command separator: start a new segment.
			flush()
			tokens = append(tokens, string(c))
			if len(quoteStack) > 0 && !quoteStack[len(quoteStack)-1].backtick {
				top := &quoteStack[len(quoteStack)-1]
				switch c {
				case '(':
					top.depth++
				case ')':
					top.depth--
					if top.depth <= 0 {
						state := *top
						quoteStack = quoteStack[:len(quoteStack)-1]
						quote, ansiSingle, retainedQuote =
							state.quote, state.ansi, state.retained
					}
				}
			}
		default:
			cur.WriteRune(c)
			started = true
		}
	}
	flush()
	return tokens
}

// decodeAnsiEscape decodes one ANSI-C quoting escape at r[i]
// (a backslash) and returns the decoded rune and the number of
// runes consumed. An unrecognised escape keeps the escaped
// character (bash keeps both characters; the backslash is
// dropped here, which only loses a literal backslash).
func decodeAnsiEscape(r []rune, i int) (rune, int) {
	if i+1 >= len(r) {
		return '\\', 1
	}
	switch r[i+1] {
	case 'a':
		return '\a', 2
	case 'b':
		return '\b', 2
	case 'e', 'E':
		return 0x1b, 2
	case 'f':
		return '\f', 2
	case 'n':
		return '\n', 2
	case 'r':
		return '\r', 2
	case 't':
		return '\t', 2
	case 'v':
		return '\v', 2
	case '\\', '\'', '"', '?':
		return r[i+1], 2
	case 'x', 'u', 'U':
		max := map[rune]int{'x': 2, 'u': 4, 'U': 8}[r[i+1]]
		value, n := 0, 0
		for n < max && i+2+n < len(r) {
			d := r[i+2+n]
			var digit int
			switch {
			case d >= '0' && d <= '9':
				digit = int(d - '0')
			case d >= 'a' && d <= 'f':
				digit = int(d-'a') + 10
			case d >= 'A' && d <= 'F':
				digit = int(d-'A') + 10
			default:
				return rune(value), 2 + n
			}
			value = value*16 + digit
			n++
		}
		if n == 0 {
			return r[i+1], 2
		}
		return rune(value), 2 + n
	case 'c':
		if i+2 < len(r) {
			return r[i+2] & 0x1f, 3
		}
		return 'c', 2
	default:
		if r[i+1] >= '0' && r[i+1] <= '7' {
			value, n := 0, 0
			for n < 3 && i+1+n < len(r) && r[i+1+n] >= '0' && r[i+1+n] <= '7' {
				value = value*8 + int(r[i+1+n]-'0')
				n++
			}
			return rune(value), 1 + n
		}
		return r[i+1], 2
	}
}

// blockedSegment reports whether one ;- / |- / newline-delimited segment
// must be refused. Wrappers, env assignments and shell keywords are
// stripped first so the real command is what gets checked; some
// constructs (su -c, eval, xargs, busybox, find -exec) carry a nested
// command string, which is checked recursively.
func blockedSegment(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	resolved := 0 // guard against cyclic indirection (x=$x)
	for len(seg) > 0 {
		seg = skipAssignments(seg)
		if len(seg) == 0 {
			return false // only assignments, e.g. FOO=1
		}
		// Resolve a leading variable expansion ($x / ${x}) using
		// assignments seen earlier in this command. The value is
		// spliced in and re-checked, so `x=rm; $x -rf /` and
		// `export x=rm; $x -rf /` are refused. An expansion with no
		// recorded assignment cannot be resolved statically and is
		// left to the sandbox.
		if name, ok := varRef(seg[0]); ok {
			if val, ok := vars[name]; ok && len(val) > 0 {
				resolved++
				if resolved > 8 {
					return false // self-referential / cyclic
				}
				if isUnionValue(val) {
					// A union value (loop list, conditional
					// reassignment, positional parameters):
					// every alternative is checked as the
					// command it can become.
					for _, alt := range val[1:] {
						if alt == overflowAlt {
							return true // over the alternative bound: fail closed
						}
						if alt == unknownAlt {
							continue // unresolvable branch
						}
						candidate := append(tokenize(alt), seg[1:]...)
						if len(candidate) > 0 && blockedSegment(candidate, vars, ctx) {
							return true
						}
					}
					return false
				}
				seg = append(append([]string{}, val...), seg[1:]...)
				continue
			}
		}
		if strings.Contains(seg[0], "$") {
			// Operator-form (or otherwise expanded) command:
			// ${y:-rm} -rf /, ${x:+chmod} 777 f, $PWD/rm.
			// Every branch is checked as the command it can
			// become; an unresolvable command stays in the
			// documented unresolvable-variable class.
			lists, failClosed := commandVariants(seg[0], vars, ctx)
			if failClosed {
				return true
			}
			if len(lists) > 0 {
				resolved++
				if resolved > 8 {
					return false
				}
				for _, fields := range lists {
					if len(fields) == 1 && fields[0] == seg[0] {
						continue // literal $ word: not an expansion
					}
					candidate := append(append([]string{}, fields...), seg[1:]...)
					if len(candidate) > 0 && blockedSegment(candidate, vars, ctx) {
						return true
					}
				}
				return false
			}
		}
		base := filepath.Base(seg[0])
		if shellKeywords[base] {
			seg = seg[1:]
			continue
		}
		switch base {
		case "sudo":
			rest, verdict := resolveSudoLike(seg[1:], sudoSpec)
			switch verdict {
			case sudoBlocked:
				return !ctx.full() // interactive shell: default refuses, full gated
			case sudoAllowed:
				return false
			default:
				seg = rest
				continue
			}
		case "doas":
			rest, verdict := resolveSudoLike(seg[1:], doasSpec)
			switch verdict {
			case sudoBlocked:
				return !ctx.full() // interactive shell: default refuses, full gated
			case sudoAllowed:
				return false
			default:
				seg = rest
				continue
			}
		case "su":
			return blockedSu(seg, vars, ctx)
		case "env":
			rest, blocked := resolveEnv(seg, vars, ctx)
			if blocked {
				return true
			}
			if len(rest) == 0 {
				return false
			}
			seg = rest
			continue
		case "nice":
			seg = skipFlags(seg[1:], niceSpec)
			continue
		case "time":
			seg = skipFlags(seg[1:], timeSpec)
			continue
		case "nohup", "setsid":
			seg = skipFlags(seg[1:], noArgSpec)
			continue
		case "stdbuf":
			seg = skipFlags(seg[1:], stdbufSpec)
			continue
		case "command":
			seg = skipFlags(seg[1:], commandSpec)
			continue
		case "pkexec":
			seg = skipFlags(seg[1:], pkexecSpec)
			continue
		case "timeout":
			rest := skipFlags(seg[1:], timeoutSpec)
			if len(rest) == 0 {
				return false
			}
			seg = rest[1:] // skip the duration operand
			continue
		case "builtin":
			// builtin <command>: strip one level and re-check.
			seg = seg[1:]
			continue
		case "exec":
			return blockedExec(seg, vars, ctx)
		case "chroot":
			return blockedChroot(seg, vars, ctx)
		case "watch":
			return blockedWatch(seg, vars, ctx)
		case "script":
			return blockedScript(seg, vars, ctx)
		case "kill":
			return !ctx.full() && blockedKill(seg)
		case "mount", "losetup":
			// Bare (no arguments) they only list mounts / loop
			// devices. With arguments they (un)mount filesystems
			// or configure loop devices: host administration
			// (full: approval-gated, P0-5).
			return !ctx.full() && len(seg) > 1
		case "cp", "mv", "ln", "chown", "chgrp", "mkdir", "rmdir":
			return blockedFileOp(seg[1:], base, vars, ctx)
		case "xargs":
			rest := skipFlags(seg[1:], xargsSpec)
			rest = skipAssignments(rest)
			if len(rest) == 0 {
				return false
			}
			return isBlockedCommand(strings.Join(rest, " "), vars, ctx)
		case "eval":
			if len(seg) == 1 {
				return false
			}
			if ctx != nil && ctx.evalDepth >= 8 {
				return true // eval nesting past the bound: fail closed
			}
			// Check every statically-known code string the
			// arguments can join to (`eval "$y"` with y
			// holding the code), plus the literal joined
			// form for unknown arguments.
			codes, unknown, overflow := evalCodeAlternatives(seg[1:], vars, ctx)
			if overflow {
				return true
			}
			if ctx != nil {
				ctx.evalDepth++
				defer func() { ctx.evalDepth-- }()
			}
			for _, code := range codes {
				if code != "" && isBlockedCommand(code, vars, ctx) {
					return true
				}
			}
			if unknown || len(codes) == 0 {
				return isBlockedCommand(strings.Join(seg[1:], " "), vars, ctx)
			}
			return false
		case "busybox", "toybox":
			if len(seg) == 1 {
				return false
			}
			return isBlockedCommand(strings.Join(seg[1:], " "), vars, ctx)
		case "runuser":
			return blockedRunuser(seg, vars, ctx)
		case "find":
			return blockedFind(seg[1:], vars, ctx)
		case "tee":
			for _, a := range seg[1:] {
				// Flags (-a) and "-" (stdout) expand to
				// themselves and are not destructive; a
				// variable or substitution target is expanded
				// and refused when it cannot be proven safe.
				if strings.HasPrefix(a, "-") || a == "-" {
					continue
				}
				if destructiveTarget(a, vars, ctx) {
					return true
				}
			}
			return false
		case "printenv", "set", "export", "history":
			// With no arguments these dump the whole environment /
			// history, which may hold secrets; with arguments they are
			// ordinary lookups or assignments. Full access: owner is
			// main user, gate still asks before shell_exec runs.
			return len(seg) == 1 && (ctx == nil || !ctx.accessMode.Full())
		}
		// Interpreters given inline code (python3 -c, perl -e, awk
		// '...', ...): analyse the code argument for destructive
		// operations. A bare interpreter or a script file is not
		// inline code and is left to the sandboxing layer.
		if kind, ok := interpreterKind(base); ok {
			return blockedInterpreter(seg[1:], kind, ctx)
		}
		// Shell interpreters: default refuses outright. Full
		// lifts the shell itself to approval-gated (P0-5), but
		// -c code is re-checked recursively in both modes so a
		// catastrophic payload (fork bomb, rm -rf /) inside
		// `bash -c '...'` stays hard-blocked in full.
		if shellBinaries[base] {
			if code, ok := shellDashCCode(seg[1:]); ok {
				return isBlockedCommand(code, vars, ctx) || !ctx.full()
			}
			return !ctx.full()
		}
		// Not a wrapper: check the binary itself.
		if strings.HasPrefix(base, "mkfs") {
			return true // mkfs.* — any filesystem maker
		}
		if !blockedBinaries[base] {
			return false
		}
		switch base {
		case "rm":
			if ctx.full() {
				return catastrophicRmArgs(seg[1:], vars, ctx)
			}
			return destructiveRmArgs(seg[1:])
		case "dd":
			// Default: dd is refused outright. Full: only dd
			// onto a block device stays hard-blocked (disk
			// wipe); dd to a file is approval-gated.
			if ctx.full() {
				return catastrophicDdArgs(seg[1:], vars, ctx)
			}
			return true
		case "shred", "wipe", "truncate":
			if ctx.full() {
				return catastrophicFileWipeArgs(seg[1:], vars, ctx)
			}
			return true
		case "chmod":
			return blockedChmod(seg[1:], vars, ctx)
		default:
			// Named disk-wipe binaries stay hard-blocked in
			// full; everything else (ssh, systemctl, reboot,
			// shells, nc, useradd, ...) lifts to the gate's
			// fresh approval in full (P0-5).
			if ctx.full() && !catastrophicDiskBinaries[base] {
				return false
			}
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------
// Interpreter one-liners (python3 -c, perl -e, ruby -e, node -e,
// php -r, lua -e, Rscript -e, awk '...').
//
// The code argument is analysed, not just the interpreter name: a
// one-liner is refused when the code itself deletes files, shells out
// to a destructive command, writes to or truncates a system path, or
// dumps the whole environment. Two normalized views of the code are
// built by analyzePayload: the skeleton (string contents replaced by
// "", comments removed) shows the code's real structure, so quoted
// text cannot fake a call; the expanded form (quote characters
// removed, string contents kept inline) shows what a shell-out would
// actually run, so a destructive command smuggled inside a string
// argument is still visible, including through one level of
// eval/exec nesting. Sinks are matched in the skeleton and the
// destructive argument in the expanded form, so merely mentioning a
// destructive command in printed text (print("rm -rf /")) is allowed.
//
// Known limits (see the tests): aliased or dynamically dispatched
// calls (o = os; o.system(...), getattr(os, "system")(...)), code
// built by string concatenation, code read from stdin or a script
// file, and %-formats / q() quoting in Perl/Ruby are not analysed.
// Those need sandboxing, not more denylist rules.
// ---------------------------------------------------------------------

// interpreterSpec describes how an interpreter takes inline code:
// codeShort are short-flag letters whose argument is code, codeLong
// are long-flag names whose argument is code, argShort / argLong are
// other flags that take a following argument (their argument must be
// skipped so it is not mistaken for a script file or for code), and
// scriptFlag, when set, means the rest of the command is a script file
// and its arguments, so scanning stops.
type interpreterSpec struct {
	codeShort  string
	codeLong   []string
	argShort   string
	argLong    []string
	scriptFlag byte
}

var interpreterSpecs = map[string]interpreterSpec{
	"python":  {codeShort: "c", argShort: "mWX"},
	"perl":    {codeShort: "eE", argShort: "MIFxi"},
	"ruby":    {codeShort: "eE", argShort: "IrCK"},
	"node":    {codeShort: "ep", codeLong: []string{"eval", "print"}, argShort: "rC", argLong: []string{"require", "import", "conditions"}},
	"php":     {codeShort: "rBE", argShort: "cd", argLong: []string{"define"}, scriptFlag: 'f'},
	"lua":     {codeShort: "e", argShort: "l"},
	"Rscript": {codeShort: "e", argLong: []string{"default-packages"}},
}

// versionedName reports whether base is name or name followed by a
// version suffix (python3, python3.12, python3.12t, perl5.38, php8.1).
func versionedName(base, name string) bool {
	if base == name {
		return true
	}
	if !strings.HasPrefix(base, name) {
		return false
	}
	rest := base[len(name):]
	rest = strings.TrimSuffix(rest, "t") // free-threaded build, e.g. python3.12t
	rest = strings.TrimSuffix(rest, "m")
	if rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		if (rest[i] < '0' || rest[i] > '9') && rest[i] != '.' {
			return false
		}
	}
	return true
}

// interpreterKind maps a binary basename to its interpreter kind, or
// reports that it is not a scripting interpreter with inline code.
func interpreterKind(base string) (string, bool) {
	switch {
	case versionedName(base, "python") || versionedName(base, "pypy") || versionedName(base, "micropython") || versionedName(base, "jython"):
		return "python", true
	case versionedName(base, "perl"):
		return "perl", true
	case versionedName(base, "ruby"):
		return "ruby", true
	case versionedName(base, "php"):
		return "php", true
	case versionedName(base, "lua"):
		return "lua", true
	case base == "luajit":
		return "lua", true
	case base == "node" || base == "nodejs" || base == "bun":
		return "node", true
	case base == "deno":
		return "deno", true
	case base == "awk" || base == "gawk" || base == "mawk" || base == "nawk":
		return "awk", true
	case base == "Rscript":
		return "Rscript", true
	}
	return "", false
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// extractCodeArgs collects the inline-code arguments of an interpreter
// invocation: the argument of each -c/-e/-r/--eval-style flag, glued
// (-c"code") or separate (-c "code"), and repeated flags (perl -e 'a'
// -e 'b'). Flags that take other arguments are skipped, and scanning
// stops at "--" or at the first non-flag token (the script file: any
// -c after it is a script argument, not a code flag).
// stripOuterQuotes removes one pair of retained double quotes
// around a token (see tokenize): interpreter code arguments are
// analysed as code, not as a quoted shell word.
func stripOuterQuotes(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

func extractCodeArgs(args []string, spec interpreterSpec) []string {
	var payloads []string
	i := 0
	for i < len(args) {
		t := args[i]
		if t == "--" {
			break
		}
		if strings.HasPrefix(t, "--") {
			name := t[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				if containsString(spec.codeLong, name[:eq]) {
					payloads = append(payloads, name[eq+1:])
				}
				i++
				continue
			}
			if containsString(spec.codeLong, name) {
				if i+1 < len(args) {
					payloads = append(payloads, args[i+1])
					i += 2
				} else {
					i++
				}
				continue
			}
			if containsString(spec.argLong, name) {
				// An argument-taking flag only consumes the next
				// token when it is not itself a flag: "--opt -e"
				// must not swallow the -e.
				if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i += 2
				} else {
					i++
				}
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			consumedNext := false
			stop := false
			for j := 1; j < len(t); j++ {
				c := t[j]
				if spec.scriptFlag != 0 && c == spec.scriptFlag {
					stop = true
					break
				}
				if strings.IndexByte(spec.codeShort, c) >= 0 {
					// A code flag followed by another code flag
					// (e.g. node -pe) is a flag cluster, not glued
					// code: keep scanning the cluster.
					if j+1 < len(t) && strings.IndexByte(spec.codeShort, t[j+1]) >= 0 {
						continue
					}
					if j+1 < len(t) {
						payloads = append(payloads, t[j+1:])
					} else if i+1 < len(args) {
						payloads = append(payloads, args[i+1])
						consumedNext = true
					}
					break
				}
				if strings.IndexByte(spec.argShort, c) >= 0 {
					if j+1 >= len(t) && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
						consumedNext = true
					}
					break
				}
				// Unknown flag letter: keep scanning the cluster
				// (e.g. -nu in python, -ne in perl).
			}
			if stop {
				break
			}
			i++
			if consumedNext {
				i++
			}
			continue
		}
		// First non-flag token is the script file; the rest are its
		// arguments, not inline code.
		break
	}
	for i := range payloads {
		payloads[i] = stripOuterQuotes(payloads[i])
	}
	return payloads
}

// blockedAwk analyses an awk program: the first non-flag argument
// (skipping -F / -v arguments). A program read from a file (-f) is
// not inline code and is allowed.
func blockedAwk(args []string, ctx *checkCtx) bool {
	i := 0
	for i < len(args) {
		t := args[i]
		if t == "--" {
			i++
			break
		}
		if strings.HasPrefix(t, "--") {
			name := t[2:]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				i++
				continue
			}
			switch name {
			case "file":
				return false
			case "field-separator", "assign":
				if i+1 < len(args) {
					i += 2
				} else {
					i++
				}
				continue
			}
			i++
			continue
		}
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			if strings.HasPrefix(t, "-f") {
				return false
			}
			if t == "-F" || t == "-v" {
				if i+1 < len(args) {
					i += 2
				} else {
					i++
				}
				continue
			}
			if strings.HasPrefix(t, "-F") || strings.HasPrefix(t, "-v") {
				i++
				continue
			}
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return false
	}
	return blockedInterpreterPayload(stripOuterQuotes(args[i]), "awk", ctx)
}

// blockedInterpreter reports whether an interpreter invocation with
// inline code must be refused.
func blockedInterpreter(args []string, kind string, ctx *checkCtx) bool {
	if kind == "awk" {
		return blockedAwk(args, ctx)
	}
	if kind == "deno" {
		// `deno eval <code>`: deno takes no -e/-c flag; the code
		// follows the eval subcommand (possibly after global
		// flags). Deno code is JavaScript, so it is analysed with
		// the node rules.
		for i, a := range args {
			if a == "eval" {
				for _, code := range args[i+1:] {
					if strings.HasPrefix(code, "-") {
						continue // a flag of eval, not the code
					}
					return blockedInterpreterPayload(stripOuterQuotes(code), "node", ctx)
				}
				return false
			}
		}
		return false
	}
	spec, ok := interpreterSpecs[kind]
	if !ok {
		return false
	}
	for _, code := range extractCodeArgs(args, spec) {
		if blockedInterpreterPayload(code, kind, ctx) {
			return true
		}
	}
	return false
}

// payloadAnalysis is the normalized view of one interpreter code
// argument.
type payloadAnalysis struct {
	skeleton  string   // string contents replaced by "", comments removed
	expanded  string   // quote characters removed, string contents kept inline, comments removed
	strings   []string // contents of every string literal, in order
	backticks []string // contents of backtick-quoted literals
}

const (
	payloadStrNone = iota
	payloadStrSingle
	payloadStrDouble
	payloadStrBacktick
	payloadStrTripleSingle
	payloadStrTripleDouble
)

// analyzePayload scans code once and builds both normalized views.
// String literals (single, double, backtick, and python triple-quoted)
// are honoured, so a quote inside a string does not end it, and a
// comment marker inside a string does not start a comment. Comments
// are per-language: # for python/perl/ruby/php/awk/Rscript, // and
// /* */ for node/php, -- (and --[[ ]]) for lua.
func analyzePayload(code, kind string) payloadAnalysis {
	r := []rune(code)
	var sk, ex strings.Builder
	var strs, backs []string
	state := payloadStrNone
	var content strings.Builder
	finishString := func() {
		s := content.String()
		strs = append(strs, s)
		if state == payloadStrBacktick {
			backs = append(backs, s)
		}
		sk.WriteString(`""`)
		ex.WriteString(s)
		content.Reset()
		state = payloadStrNone
	}
	for i := 0; i < len(r); {
		if state == payloadStrNone {
			// Comments (outside strings only).
			if kind != "node" && kind != "lua" && r[i] == '#' {
				for i < len(r) && r[i] != '\n' {
					i++
				}
				sk.WriteByte('\n')
				ex.WriteByte('\n')
				continue
			}
			if kind == "lua" && i+1 < len(r) && r[i] == '-' && r[i+1] == '-' {
				if i+3 < len(r) && r[i+2] == '[' && r[i+3] == '[' {
					i += 4
					for i+1 < len(r) && !(r[i] == ']' && r[i+1] == ']') {
						i++
					}
					i += 2
				} else {
					for i < len(r) && r[i] != '\n' {
						i++
					}
				}
				sk.WriteByte('\n')
				ex.WriteByte('\n')
				continue
			}
			if (kind == "node" || kind == "php") && i+1 < len(r) && r[i] == '/' && r[i+1] == '/' {
				for i < len(r) && r[i] != '\n' {
					i++
				}
				sk.WriteByte('\n')
				ex.WriteByte('\n')
				continue
			}
			if (kind == "node" || kind == "php") && i+1 < len(r) && r[i] == '/' && r[i+1] == '*' {
				i += 2
				for i+1 < len(r) && !(r[i] == '*' && r[i+1] == '/') {
					i++
				}
				i += 2
				sk.WriteByte(' ')
				ex.WriteByte(' ')
				continue
			}
			// Triple-quoted strings (python only).
			if kind == "python" && i+2 < len(r) && r[i] == '\'' && r[i+1] == '\'' && r[i+2] == '\'' {
				state = payloadStrTripleSingle
				i += 3
				continue
			}
			if kind == "python" && i+2 < len(r) && r[i] == '"' && r[i+1] == '"' && r[i+2] == '"' {
				state = payloadStrTripleDouble
				i += 3
				continue
			}
			switch r[i] {
			case '\'':
				state = payloadStrSingle
				i++
				continue
			case '"':
				state = payloadStrDouble
				i++
				continue
			case '`':
				state = payloadStrBacktick
				i++
				continue
			}
			sk.WriteRune(r[i])
			ex.WriteRune(r[i])
			i++
			continue
		}
		// Inside a string.
		switch state {
		case payloadStrTripleSingle:
			if i+2 < len(r) && r[i] == '\'' && r[i+1] == '\'' && r[i+2] == '\'' {
				i += 3
				finishString()
				continue
			}
		case payloadStrTripleDouble:
			if i+2 < len(r) && r[i] == '"' && r[i+1] == '"' && r[i+2] == '"' {
				i += 3
				finishString()
				continue
			}
		case payloadStrSingle:
			if r[i] == '\'' {
				i++
				finishString()
				continue
			}
		case payloadStrDouble:
			if r[i] == '"' {
				i++
				finishString()
				continue
			}
		case payloadStrBacktick:
			if r[i] == '`' {
				i++
				finishString()
				continue
			}
		}
		if r[i] == '\\' && i+1 < len(r) {
			// Escaped character: keep both in the content so an
			// escaped quote does not end the string early.
			content.WriteRune(r[i])
			content.WriteRune(r[i+1])
			i += 2
			continue
		}
		content.WriteRune(r[i])
		i++
	}
	if state != payloadStrNone {
		// Unterminated string: still count its contents.
		finishString()
	}
	return payloadAnalysis{skeleton: sk.String(), expanded: ex.String(), strings: strs, backticks: backs}
}

// interpreterCmdPos matches a position where a shell command can
// start: the start of the string, or just after a separator, an
// opening bracket/paren, or an argument comma, or just after a
// paren-less sink keyword (Perl/Ruby `system 'rm -rf /'`, where the
// command follows the sink name), optionally followed by the quote
// that opens a nested string argument (system("rm -rf /"), where the
// expanded form keeps the inner quotes) and an optional privilege
// wrapper. A destructive binary only counts there, so `echo rm -rf /`
// and `echo "rm -rf /"` (rm as an argument to echo, where the quote
// follows a word rather than a separator) do not count.
const interpreterCmdPos = `(?:^|[;&|(\[,]\s*|\b(?:system|eval|exec|spawn|passthru|shell_exec|popen)\s+)["']?\s*(?:sudo\s+|doas\s+|env\s+)?`

// interpreterDestructiveAPIs match destructive operations in the code
// itself. They need no shell-out: the call itself deletes, truncates
// or forks. Perl/Ruby/PHP builtins are often called without parens
// (unlink 'file', system 'cmd'), so the bare-builtin patterns accept
// either a paren or a following argument; merely naming one (my
// $unlink = 1, sub unlink { }) does not match.
var interpreterDestructiveAPIs = []*regexp.Regexp{
	regexp.MustCompile(`\bos\s*\.\s*(remove|unlink|rmdir|removedirs)\s*\(`),
	regexp.MustCompile(`\bos\s*\.\s*fork\b`),
	regexp.MustCompile(`\bshutil\s*\.\s*rmtree\s*\(`),
	regexp.MustCompile(`\.\s*(unlink|rmdir|unlinkSync|rmSync|rmdirSync|removeSync|rm)\b`),
	regexp.MustCompile(`\bDeno\s*\.\s*remove\b`),
	regexp.MustCompile(`\bunlink(?:\s*\(|\s+["$/@%A-Za-z_])`),
	regexp.MustCompile(`\brmtree(?:\s*\(|\s+["$/@%A-Za-z_])`),
	regexp.MustCompile(`\brmdir(?:\s*\(|\s+["$/@%A-Za-z_])`),
	regexp.MustCompile(`\bFile\s*\.\s*(delete|unlink)\b`),
	regexp.MustCompile(`\bFileUtils\s*\.\s*(rm_rf|rmtree|rm)\b`),
	regexp.MustCompile(`\bfile\.remove\s*\(`),
	regexp.MustCompile(`\bfork\s*\(`),
	regexp.MustCompile(`\bfork\s*\{`),
	regexp.MustCompile(`\bfork\s+do\b`),
	regexp.MustCompile(`\bfork\s*[;,]`),
	regexp.MustCompile(`\bfork\s*$`),
}

// interpreterExecSinks match calls that hand a string (or argument
// list) to another executor: a shell, a subprocess, or eval. A sink
// alone is not refused — only a sink with a destructive argument —
// so os.system("ls") and subprocess.run(["ls"]) stay allowed.
var interpreterExecSinks = []*regexp.Regexp{
	regexp.MustCompile(`\bos\s*\.\s*(system|popen|exec\w*|spawn\w*|execute)\b`),
	regexp.MustCompile(`\bsubprocess\s*\.\s*(call|run|Popen|check_output|check_call|getoutput|getstatusoutput)\s*\(`),
	regexp.MustCompile(`\bcommands\s*\.\s*(getoutput|getstatusoutput)\s*\(`),
	regexp.MustCompile(`\.\s*(system|popen)\s*\(`),
	regexp.MustCompile(`\bsystem(?:\s*\(|\s+["$/@%A-Za-z_])`),
	regexp.MustCompile(`\beval(?:\s*\(|\s+["$/@%A-Za-z_])`),
	regexp.MustCompile(`\bexec(?:\s*\(|\s+["$/@%A-Za-z_])`),
	regexp.MustCompile(`\bexec(Sync|File)\s*\(`),
	regexp.MustCompile(`\bspawn(Sync)?\s*\(`),
	regexp.MustCompile(`\bshell_exec\s*\(`),
	regexp.MustCompile(`\bpassthru\s*\(`),
	regexp.MustCompile(`\bpopen\s*\(`),
	regexp.MustCompile(`\bproc_open\s*\(`),
	regexp.MustCompile(`\bio\s*\.\s*popen\b`),
	regexp.MustCompile(`\bgetattr\s*\(`),
	regexp.MustCompile(`\b(send|public_send|__send__)\s*\(`),
	regexp.MustCompile(`__import__\s*\([^)]*\)\s*\.\s*(system|popen|exec\w*|spawn\w*|remove|unlink|rmdir)\b`),
}

// interpreterDestructiveShell matches destructive shell commands in
// an expanded payload (string contents inline) or in a backtick
// string. Destructive binaries only count at a command position (see
// interpreterCmdPos), so `echo dd` or `echo rm -rf /` do not count.
var interpreterDestructiveShell = []*regexp.Regexp{
	// rm with a recursive flag, or rm aimed at / or a system tree.
	regexp.MustCompile(interpreterCmdPos + `\brm\b[^;&|\n]{0,80}?(?:-[a-zA-Z]*[rR]|--recursive|--no-preserve-root)`),
	regexp.MustCompile(interpreterCmdPos + `\brm\b[^;&|\n]{0,80}?(?:\s/(?:\s|$)|/\*|~|\$HOME|/etc(?:/|$)|/usr(?:/|$)|/home(?:/|$)|/var(?:/|$)|/opt(?:/|$)|/root(?:/|$)|/boot(?:/|$)|/sbin(?:/|$)|/bin(?:/|$)|/dev(?:/|$))`),
	// Disk / partition / power tools at a command position.
	regexp.MustCompile(interpreterCmdPos + `\b(dd|mkfs\w*|shred|wipefs|wipe|fdisk|sfdisk|cfdisk|sgdisk|parted|blkdiscard|cryptsetup|shutdown|reboot|poweroff|halt)\b`),
	// truncate / chmod / tee aimed at a system target.
	regexp.MustCompile(interpreterCmdPos + `\btruncate\b[^;&|\n]{0,60}?(?:/etc|/usr|/home|/var|/opt|/root|/boot|/dev|~|\$HOME)`),
	regexp.MustCompile(interpreterCmdPos + `\bchmod\b[^;&|\n]{0,60}?(?:\b7777\b|\b777\b)`),
	regexp.MustCompile(interpreterCmdPos + `\btee\b[^;&|\n]{0,60}?(?:/etc|/usr|/bin|/sbin|/var|/opt|/home|/root|/boot|/dev|~|\$HOME)`),
	// Output redirection onto a system path or device.
	regexp.MustCompile(`>+?\s*(?:/etc|/usr|/bin|/sbin|/var|/opt|/home|/root|/boot|/dev/sd|~)`),
	// Piping anything into a shell.
	regexp.MustCompile(`\|\s*(?:sudo\s+)?(?:\S*/)?(sh|bash|zsh|dash|fish|ksh)\b`),
	// Shell fork bomb.
	regexp.MustCompile(`:\(\)\s*\{`),
}

func hasExecSink(skeleton string) bool {
	for _, re := range interpreterExecSinks {
		if re.MatchString(skeleton) {
			return true
		}
	}
	return false
}

func destructiveShellCommand(s string) bool {
	for _, re := range interpreterDestructiveShell {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// envDumpRes matches whole-environment reads: os.environ, Node's
// process.env, Perl's %ENV. The shell denylist refuses bare env /
// printenv for the same reason (the whole environment may hold
// secrets); a single lookup (os.environ['HOME'], process.env.HOME)
// is allowed and is filtered out by dumpsEnvironment.
var envDumpRes = []*regexp.Regexp{
	regexp.MustCompile(`\bos\s*\.\s*environ\b`),
	regexp.MustCompile(`\bprocess\s*\.\s*env\b`),
	regexp.MustCompile(`%ENV\b`),
}

func dumpsEnvironment(skeleton string) bool {
	for _, re := range envDumpRes {
		for _, loc := range re.FindAllStringIndex(skeleton, -1) {
			rest := strings.TrimLeft(skeleton[loc[1]:], " \t")
			if strings.HasPrefix(rest, ".") || strings.HasPrefix(rest, "[") || strings.HasPrefix(rest, "{") {
				continue // a single lookup, not a dump
			}
			return true
		}
	}
	return false
}

// interpreterWriteSinks are calls that inherently write a file.
var interpreterWriteSinks = regexp.MustCompile(`\b(createWriteStream|appendFile\w*|writeFile\w*|file_put_contents)\b|\.\s*write_(text|bytes)\s*\(`)

// interpreterTruncate matches truncation calls (python os.truncate,
// Perl truncate 'file', 0, Ruby File.truncate). In the skeleton a
// string literal is "", so the Perl form is `truncate "", 0`.
var interpreterTruncate = regexp.MustCompile(`(?:\bos\s*\.\s*truncate\b|\btruncate\s*\(|\btruncate\s+"")`)

// writesSystemPath reports whether the code writes to, or truncates,
// a system path: a system-path string literal combined with a
// write-mode literal ("w", "a", ">", ...), an inherently writing call
// (fs.writeFileSync, file_put_contents, Path.write_text), a truncate
// call, or — awk only — an output redirection (print > "/etc/...").
// Reading a system path (open("/etc/hostname"), file_get_contents)
// has no write evidence and stays allowed.
func writesSystemPath(skeleton string, strs []string, kind string, ctx *checkCtx) bool {
	hasSystem := false
	for _, s := range strs {
		if isDestructiveTarget(strings.TrimSpace(s), ctx) {
			hasSystem = true
			break
		}
	}
	if !hasSystem {
		return false
	}
	for _, s := range strs {
		switch strings.TrimSpace(s) {
		case "w", "a", "w+", "a+", "wb", "ab", "w+b", "a+b", "r+", ">", ">>":
			return true
		}
	}
	if interpreterWriteSinks.MatchString(skeleton) || interpreterTruncate.MatchString(skeleton) {
		return true
	}
	if kind == "awk" && strings.Contains(skeleton, ">") {
		return true
	}
	return false
}

// interpreterChmodRe matches permission/ownership-changing calls
// (os.chmod, fs.chmodSync, File.chmod, chmod 0777, ...).
var interpreterChmodRe = regexp.MustCompile(`\b(?:chmod|chown|lchmod|lchown|chmodSync|chownSync|fchmod|fchown)(?:\s*\(|\s+[0-9"'])`)

// chmodsSystemPath reports whether the code changes permissions or
// ownership of a system path: a system-path string literal combined
// with a chmod/chown call. (Reading a system path, or chmod of an
// ordinary file, stays allowed.) Like writesSystemPath this is a
// heuristic: a system path mentioned anywhere in the one-liner plus
// a chmod/chown call anywhere in it is refused.
func chmodsSystemPath(skeleton string, strs []string, ctx *checkCtx) bool {
	hasSystem := false
	for _, s := range strs {
		if isDestructiveTarget(strings.TrimSpace(s), ctx) {
			hasSystem = true
			break
		}
	}
	return hasSystem && interpreterChmodRe.MatchString(skeleton)
}

// blockedInterpreterPayload reports whether one interpreter code
// argument must be refused.
func blockedInterpreterPayload(code, kind string, ctx *checkCtx) bool {
	a := analyzePayload(code, kind)
	// Reads of sensitive paths from inline code
	// (F-A16-9): open('/home/hatch/.orion/config.json') in a
	// -c/-e one-liner is the same read as `cat` on the shell,
	// so a string literal naming a sensitive path is refused.
	// A path built by concatenation or read from a variable is
	// not visible here — the same known limit as the other
	// interpreter checks — and is left to the sandbox.
	if ctx == nil || !ctx.accessMode.Full() {
		for _, s := range a.strings {
			if isSensitivePath(s, nil, ctx) {
				return true
			}
		}
	}
	// Destructive operations in the code itself. Full mode
	// (P0-5): only a destructive API aimed at a catastrophic
	// path literal stays hard-blocked; ordinary deletes lift
	// to approval-gated.
	for _, re := range interpreterDestructiveAPIs {
		if re.MatchString(a.skeleton) {
			if !ctx.full() {
				return true
			}
			for _, lit := range a.strings {
				if isCatastrophicPathText(lit) {
					return true
				}
			}
		}
	}
	// Whole-environment dumps (full access enters; gate asks).
	if (ctx == nil || !ctx.accessMode.Full()) && dumpsEnvironment(a.skeleton) {
		return true
	}
	// Writes / truncation of system paths.
	if writesSystemPath(a.skeleton, a.strings, kind, ctx) {
		return true
	}
	// chmod / chown of system paths.
	if chmodsSystemPath(a.skeleton, a.strings, ctx) {
		return true
	}
	// Backtick execution (Perl/Ruby/PHP): the backtick string IS a
	// shell command, so a destructive one inside it is refused even
	// with no other sink. Node template literals are not execution,
	// so they are not checked here.
	if kind == "perl" || kind == "ruby" || kind == "php" {
		for _, b := range a.backticks {
			if ctx.full() {
				if catastrophicShellCommand(b) {
					return true
				}
			} else if destructiveShellCommand(b) {
				return true
			}
		}
	}
	// Shelling out is only refused when the command it runs is
	// destructive: the sink is matched in the skeleton (real code, so
	// quoted text cannot fake one) and the command in the expanded
	// form (string contents inline, so a destructive command smuggled
	// inside a string argument is still visible, including through
	// one level of eval/exec nesting).
	if hasExecSink(a.skeleton) {
		if ctx.full() {
			if catastrophicShellCommand(a.expanded) {
				return true
			}
		} else {
			if destructiveShellCommand(a.expanded) {
				return true
			}
			for _, re := range interpreterDestructiveAPIs {
				if re.MatchString(a.expanded) {
					return true
				}
			}
		}
	}
	return false
}

// ---------------------------------------------------------------------
// Sensitive-path reads (F-A16-9, rc22).
//
// The file tool already refuses $HOME/.orion, $HOME/.ssh and
// $HOME/.gnupg (internal/tools/files.go), but shell_exec relied on
// the sandbox plus env scrubbing alone: with the sandbox opted
// in, a read of ~/.orion/config.json fails inside the chroot,
// yet with the sandbox off (the default since 2026-12-14, or
// allow_unsandboxed_fallback=true plus a sandbox failure)
// let `cat ~/.orion/config.json` succeed and up to 64KB of config
// — Telegram token, API keys — reach the model. This rule is the
// second layer: any shell operand naming a sensitive path is
// refused, whatever the binary, so sandbox-off cannot re-open
// P0-O1.
//
// The rule mirrors the file tool's set exactly (the three home
// subdirectories above) and is deliberately tight: ordinary reads
// (cat README.md, cat /etc/hostname, cat ~/workspace/.orion/x —
// a directory merely NAMED .orion under the workspace, not the
// home one) stay allowed. What it covers, per segment, after the
// usual wrapper/variable resolution:
//
//   - `~/.orion/...`, `~/.ssh/...`, `~/.gnupg/...` and `~user/...`
//     tilde forms, `$HOME/...` and `${HOME}/...` forms, absolute
//     paths (the current user's home and any /home/<user> or
//     /root home), relative paths resolved against every
//     statically-known working directory (the daemon cwd plus
//     in-command `cd` targets and wrapper --chdir/-C dirs, so
//     `cd /tmp/work; cat l/config.json` is checked where it will
//     actually run), `cat` with several operands (any one
//     sensitive operand blocks the whole command), pipes (each
//     segment is checked), input redirection in every spelling
//     (`grep x < ~/.orion/...`, glued `cat <~/.orion/...`,
//     `cat 0<...`, `cat<...`, read-write `<>...`), glob and brace
//     expansion in any component (`cat /tmp/work/*/config.json`,
//     `cat /tmp/work/{l,x}/config.json`,
//     `cat /tmp/work/[!x]/config.json`,
//     `cat /tmp/work/[[:alpha:]]/config.json` — checked on every
//     match the shell would produce), $PWD/$OLDPWD forms after a
//     `cd` (including ~+/~- and parameter-expansion operator
//     forms — ${PWD:-/tmp}/..., ${HOME:-/tmp}/...,
//     ${x:+...}, ${x%pat}, nested and bash forms — checked on
//     both branches, in read, write, cd, ln, /proc and command
//     positions), and --flag=<path> forms. A path
//     reached through a variable
//     (`f=$HOME/.orion/config.json; cat $f`) is checked after
//     expansion, and a HOME assignment in the command itself
//     (`HOME=/tmp; cat $HOME/.orion/...`) is honoured the way the
//     shell would honour it. Statically-known assignment capture
//     is resolved the same way (review fix rounds 4-5): for-loop
//     list values (`for x in $HOME; do cat $x/.orion/...; done`),
//     `set --`/`shift`/function-call positional parameters
//     (`set -- $HOME; cat $1/.orion/...`), conditional and
//     subshell reassignment as a union of the possible values
//     (`x=$HOME; false && x=/tmp; cat $x/.orion/...` and the
//     `(x=/tmp)` form), branch alternatives unioned rather than
//     replaced (`if a; then x=$HOME; else x=/tmp; fi` and the
//     `case` arm form, with the pre-value kept only where a
//     branch may not assign), `getopts` OPTARG capture from
//     known positionals, an assignment prefix on a function
//     call (`x=$HOME f`, visible in the body), word-splitting
//     at the use site (`x="/tmp $HOME"; cat $x/.orion/...`
//     splits, `cat "$x/.orion/..."` does not), assignments and
//     positionals set by a statically-known `eval` string
//     (nested included, eval code held in a variable,
//     positional parameter or array element with quoted
//     whitespace in the code preserved through every capture
//     channel, and `eval --`),
//     heredoc/herestring `read` capture
//     (including `while read x; do ...; done <<EOF` and the
//     process-substitution producer form), `printf -v` with a
//     format suffix, array assignment (`a=($HOME /tmp)`,
//     `${a[0]}`/`${a[@]}`), and a command substitution with a
//     static echo/printf/`pwd`/`eval` producer
//     (`x=$(echo $HOME)`, `x=$(pwd)` after a tracked `cd`;
//     producer whitespace, leading space included, preserved
//     in plain, append and concatenated assignments
//     (glued backtick/quoted/literal producer concatenation,
//     multi-argument `printf -v` including its `--`
//     terminator, the glued `printf -vx` and array-element
//     `printf -v x[1]` targets and multi-argument eval-code
//     building, and other arguments after a producer, a
//     single unquoted backtick producer element splitting
//     into successive array elements, whole-array copy
//     (`b=("${a[@]}")`) preserving elements and indices,
//     whole-array slice/substitution (`${a[@]:1}`,
//     `${a[@]/tmp/etc}`) preserving the element sequence,
//     scalar whole-array join (`b="${a[*]}"`) captured at
//     assignment time, eval code copied through another
//     variable, array element, positional parameter or
//     for-loop variable, whole-array join through
//     `read`/`mapfile`/a producer (`read b <<< "${a[*]}"`,
//     `b=$(echo "${a[*]}")`), an `IFS=/` join separator
//     preserved through trim/substring and `##*` trim
//     uses, eval code through an operator-word/indirect/
//     substring-length copy (`e="${u:-$c}"`,
//     `n=c; e="${!n}"`, positional/special left-hand side,
//     indirect-through-element/positional,
//     subscript-expression element and indirect-assign
//     forms included: `e="${1:-$c}"`, `e="${@:-$c}"`,
//     `d=(c); e="${!d[0]}"`,
//     `f(){ echo "${!1}"; }; e=$(f c)`, `d=(x c); i=1;
//     e="${!d[i]}"`, `n=u; e="${!n:=$c}"` assigns through
//     the indirect name, substring-length tail
//     `${!d[0]:0:${#c}}`, empty-array keys default
//     `d=(); e="${!d[@]:-$c}"`, nameref-to-array/
//     element `declare -n r=d; e="${r[0]}"`,
//     prefix/postfix subscript inc/dec and
//     compound-assign (`+=`, `&=`, `|=`, ...) side
//     effects recorded for later uses in a subscript,
//     slice, `$((...))`, `((...))` or `let`
//     (`d=(x c); i=0; e="${!d[++i]}"`,
//     `e="${d[i++]}"; f="${!d[i]}"`,
//     `((i+=1)); f="${!d[i]}"`, including a trap-action
//     copy `trap 'f="${!d[++i]}"' DEBUG; eval "$f"`, a
//     parenthesized compound assign `if (( (i-=1)<9 ))`, a
//     plain-element copy with a side-effect subscript
//     `e="${d[++i]}"; eval "${!e}"`, a slice side effect
//     in an array element `a=("${v:i++:1}")`, a trap action
//     held in a variable, array element,
//     printf -v/read/mapfile value or positional, or copying
//     in two steps, old-style `$[i&=1]`, a newline (or
//     CRLF/line continuation) inside ((...))/$((...))/$[...]
//     treated as whitespace, an empty-init for-header
//     `for ((; i<2; i+=1))` with empty clauses in any
//     position, space/tab before `]` in old-style
//     `$[i+=1 ]`, and trap code-string shapes beyond the
//     quoted assignment — unquoted `f=${!d[++i]}`,
//     leading-space, `:; f=...`, `declare`/`export f=...`,
//     `eval "${!d[++i]}"`, printf format-built
//     `printf -v t 'f="%s"' '${!d[++i]}'` and explicit-index
//     element `a=([0]='f=...')` — through those channels)
//     and
//     the nameref assign-operator side effect, through a
//     subscript too (`declare -n r=u; e="${r:=$c}";
//     eval "$u"`, `e="${r[0]:=$c}"`) included), an
//     `IFS=`-prefixed read and a
//     function producer (`f(){ echo "$c"; }; e=$(f)`),
//     leading-whitespace glued code,
//     direct-`eval` quoted-first glued code
//     and backtick-append eval-code building with the quote
//     split across appends, herestring `read`
//     and array-append split included) and in backtick form,
//     trailing newlines stripped as the shell strips them).
//
// Deliberate limits (documented, not oversights):
//
//   - An operand whose variable cannot be resolved statically
//     (`cat $X/.orion/config.json` with $X unassigned) is left
//     to the sandbox: the denylist cannot prove where it points.
//     $HOME is the exception — it is resolved from the process
//     environment, so the canonical `cat $HOME/.orion/...` is
//     caught. $PWD/${PWD} and $OLDPWD/${OLDPWD} are likewise
//     shell-maintained, not unassigned variables: they resolve
//     against the statically-known cwds/$OLDPWD values, so
//     `cd /tmp/work; cat $PWD/l/config.json` and
//     `cd /tmp/work; cd /tmp; cat $OLDPWD/l/config.json` are
//     checked where they will run, and `cd -` resolves against
//     the possible $OLDPWD values. Operator forms of a known
//     variable (${PWD:-word}, ${HOME-word}, ${x:+word},
//     ${x%pat}, ...) are likewise resolved and both branches
//     checked, so only the value of a genuinely unassigned
//     variable stays in this class (its default/alternate word
//     is still checked); a malformed or over-bound expansion of
//     a known variable is refused, not waved through. A value
//     captured from a file or the terminal (`read x < file`,
//     a positional parameter with no statically-known `set --`
//     or function call, `getopts` with no known positionals, an
//     `eval` whose argument cannot be resolved statically) is
//     likewise genuinely unassigned for this purpose, and
//     overwrites any previous known value. Read capture
//     analyses at most 512 distinct heredoc lines; past that
//     bound the captured value fails closed (the operand is
//     refused) instead of expanding every line. Checker cost
//     is bounded by the 64 KiB command cap (heredoc body
//     lines are checked as segments; a pathological command
//     with very many branch definitions can still take
//     seconds within the bound, superlinear in the number
//     of definitions), command/process substitution nesting
//     past 16 levels is refused fail-closed up front (nested
//     producer substitution otherwise re-derives every deeper
//     level at every ancestor — a depth-100 nest took minutes
//     before this bound, round 11), and a command past 64 KiB
//     is refused fail-closed instead of being checked for tens
//     of seconds. Statically-known
//     assignment capture covers assignment prefixes before
//     POSIX special builtins (they persist in dash), word-
//     splitting into positional parameters (`set -- $x` and
//     function calls assign one positional per split field,
//     empty fields from non-whitespace IFS delimiters
//     included, so indices do not shift; an explicit
//     tab/newline IFS, including IFS=$'\t' and an
//     eval-assigned one, and a literal tab/newline in a
//     quoted value split the same way; several possible IFS
//     values split per alternative),
//     "$*"/"$@" join capture (the IFS-first-character
//     separator, space when IFS is unset, none when empty,
//     empty fields preserved, so a later re-split indexes
//     the joined fields), explicit-index array assignment,
//     bash namerefs (`declare -n ref=x` aliases both ways,
//     chains resolved past the nesting bound or failing
//     closed), and deferred code: a function body (normally
//     or eval-defined, including definitions inside
//     if/elif/for/while/until bodies and bash `time f()`
//     definitions, unioned with any prior definition; a
//     conditional `unset -f` likewise keeps the prior body
//     possible, and `unset` carrying both -f and -v keeps
//     the function and the variable) is re-checked at each
//     call site
//     with call-time state, and trap actions, background
//     compounds and coproc commands are checked with the
//     final state; a non-EXIT trap action's
//     assignments/eval effects also propagate into
//     subsequent segments (`trap 'x=$HOME' DEBUG;
//     cat $x/...`, `trap 'eval "$c"' ERR`), while an EXIT
//     trap fires after them and does not propagate.
//     The possible-values union for a captured variable is
//     bounded, and overflowing it refuses the operand
//     (fail-closed) rather than dropping a possible value. The
//     same class covers an
//     unknown working directory: after `cd $X` (unassigned) or
//     `popd`, a bare relative operand cannot be resolved and is
//     left to the sandbox (known cwds in the union are still
//     checked).
//   - Symlinks ARE resolved (M-F3): operands are passed through
//     filepath.EvalSymlinks (longest existing prefix, so a
//     non-existent write tail under a linked sensitive dir is
//     caught too) before the sensitive check, for reads and for
//     write targets (redirect/cp/tee/... via isDestructiveTarget).
//     `ln -s ~/.orion /tmp/l; cat /tmp/l/config.json` is refused
//     both for naming ~/.orion and, once the link exists, for
//     resolving /tmp/l into it; a statically-known in-command
//     `ln -s` (including a relative target, resolved against the
//     link's directory) is tracked and resolved the same way
//     before the link exists on disk. What resolution cannot
//     close is the TOCTOU race: a symlink swapped between this
//     check and exec, or a link created inside the same command
//     through a path the check cannot resolve statically
//     (unresolvable variable, interpreter-created), is still only
//     contained by the sandbox (when on). No stronger claim is
//     made. The same holds for paths built by string
//     concatenation inside an interpreter, and for a shell that
//     reads the file without naming it (e.g. `cat <&3` after an
//     earlier open). Glob expansion is bounded; an operand whose
//     expansion exceeds the bound is refused, not waved through
//     (fail-closed), and a quoted glob is treated as an expansion
//     (the tokenizer strips quotes) — also fail-closed. Bracket
//     expressions expand as dash expands them ([!...] negation,
//     [[:alpha:]] POSIX classes, a dot anywhere in the bracket
//     matching a leading dot), and a brace expansion past the
//     variant bound over-approximates without losing a dotfile
//     alternative to the glob dotfile rule. The possible-cwd
//     union can likewise refuse a relative operand that would be
//     benign in the directory the shell finally lands in; that
//     is the safe direction. The union is bounded, and
//     overflowing it refuses relative operands outright
//     (fail-closed) rather than silently dropping a later `cd`
//     target; absolute operands are still checked normally.
//   - Merely mentioning a sensitive path is also refused
//     (e.g. `echo ~/.orion/config.json` prints the path string,
//     it does not read the file). The denylist cannot prove an
//     arbitrary binary will not read its operand, so the rule is
//     fail-closed on any operand; refusing a mention is harmless
//     and keeps the rule one check instead of a per-binary
//     read/no-read matrix.
//   - `~` / $HOME forms are refused even if the command
//     reassigns HOME first (`HOME=/tmp; cat $HOME/.orion/...`):
//     the literal form names the operator's real config in the
//     normal case, and refusing the reassigned edge case costs
//     nothing. A path reached only through a variable
//     (`f=$HOME/...; cat $f`) IS resolved with the reassigned
//     HOME, the way the shell would resolve it.
// ---------------------------------------------------------------------

// sensitiveEntry is one tier-1 credential entry under home
// (sensitive-dirs contract §3.1/§4.2): a home-relative slash
// path, tagged dir (exact-or-under) or file (exact only at this
// rel-matching seam). Local mirror of the canonical table until
// Part 3 consolidation (slice 9).
type sensitiveEntry struct {
	Rel  string
	File bool
}

// sensitiveEntries are the 14 tier-1 entries whose contents must
// never be read through shell_exec: the agent's own config and
// keys, SSH/GPG, the cloud/CLI credential stores, and the
// credential files. Whole .docker is denied (D3 default);
// .orion-keys is the home-relative default only (D7 default).
// Matching is home-scoped: ~/workspace/.netrc and
// ~/proj/.npmrc stay allowed (§7).
var sensitiveEntries = []sensitiveEntry{
	{Rel: ".orion"}, {Rel: ".ssh"}, {Rel: ".gnupg"},
	{Rel: ".aws"}, {Rel: ".kube"}, {Rel: ".docker"},
	{Rel: ".azure"}, {Rel: ".orion-keys"},
	{Rel: ".config/gcloud"}, {Rel: ".config/gh"},
	{Rel: ".netrc", File: true}, {Rel: ".npmrc", File: true},
	{Rel: ".pypirc", File: true}, {Rel: ".git-credentials", File: true},
}

// matchSensitiveRel reports whether the home-relative slash path
// rel names a tier-1 entry (contract §3.1): a dir entry matches
// itself and everything under it (prefix with a "/" boundary, so
// .config/gcloudx and .aws-backup do not match); a file entry
// matches exactly only (never ~ itself, never ~/.netrc/x, never
// a same-named file elsewhere). A glob rel is pattern-checked
// segment-wise against the entry segments — refusal does not
// depend on the entry existing (~/.*rc refuses with no ~/.netrc
// present) — under the shell dotfile rule, so ~/* names no dot
// entry and stays allowed.
func matchSensitiveRel(rel string) bool {
	rel = path.Clean(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return false
	}
	glob := hasGlobMeta(rel)
	relSegs := strings.Split(rel, "/")
	for _, e := range sensitiveEntries {
		if !glob {
			if e.File {
				if rel == e.Rel {
					return true
				}
			} else if rel == e.Rel || strings.HasPrefix(rel, e.Rel+"/") {
				return true
			}
			continue
		}
		entrySegs := strings.Split(e.Rel, "/")
		if len(relSegs) < len(entrySegs) ||
			(e.File && len(relSegs) != len(entrySegs)) {
			continue
		}
		match := true
		for i, seg := range entrySegs {
			pat := relSegs[i]
			if strings.HasPrefix(seg, ".") && !explicitDotComponent(pat) {
				match = false
				break
			}
			if !shellGlobMatch(pat, seg) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// sensitiveHomeDirs returns the absolute tier-1 entry paths for
// the current user's home, or nil when the home cannot be
// determined (the home-prefixed and /home/<user> checks below
// still apply then).
func sensitiveHomeDirs() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	dirs := make([]string, 0, len(sensitiveEntries))
	for _, e := range sensitiveEntries {
		dirs = append(dirs, filepath.Join(home, filepath.FromSlash(e.Rel)))
	}
	return dirs
}

// homeDirsForRead resolves the possible home directories for a
// read-path check: HOME assignments in the command win (the shell
// would use them for $HOME and ~; a conditional reassignment
// unions, so there can be several), else the process home.
func homeDirsForRead(vars map[string][]string, pwd, oldpwd string) []string {
	if _, ok := vars["HOME"]; ok {
		return assignedAltTexts(vars, "HOME", pwd, oldpwd)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{home}
}

// homePrefixedSensitive reports whether s names a tier-1 entry
// under a home prefix (~, $HOME, ${HOME}) without needing to
// know where home is, so the rule still holds when the home
// directory cannot be determined. The whole rest is matched
// (matchSensitiveRel): a first-component cut cannot represent
// nested (.config/gcloud) or file (.netrc) entries.
func homePrefixedSensitive(s string) bool {
	var rest string
	switch {
	case strings.HasPrefix(s, "~/"):
		rest = s[2:]
	case strings.HasPrefix(s, "$HOME/"):
		rest = s[len("$HOME/"):]
	case strings.HasPrefix(s, "${HOME}/"):
		rest = s[len("${HOME}/"):]
	default:
		return false
	}
	return matchSensitiveRel(rest)
}

// sentinelHomeSensitive reports whether s names a tier-1 entry
// under the opaque $HOME branch (homeSentinel, F04). The
// sentinel must anchor the path — at its start, with or
// without the leading slash a trim may have eaten
// (`${HOME#/}`) — so a sentinel merely embedded in a longer
// path (`cat "$b/.orion/config.json"` with b="/tmp $HOME" or
// an IFS=/ join) does not match, exactly as the literal home
// embedded there is not the operand's home. A suffix glued
// onto the home component (`pre$*post` joining to
// $HOME+"post", a retained quote from eval glue) is part of
// that component, mirroring how /home/<user>post still
// matched the other-user rule; the entry after the next
// slash is matched whole (matchSensitiveRel). The core
// comparison folds case so ${HOME^^} cannot shout past it.
func sentinelHomeSensitive(s string) bool {
	rest := strings.TrimPrefix(s, "/")
	if len(rest) < len(homeSentinelCore) ||
		!strings.EqualFold(rest[:len(homeSentinelCore)], homeSentinelCore) {
		return false
	}
	rest = rest[len(homeSentinelCore):]
	i := strings.IndexByte(rest, '/')
	if i < 0 {
		return false // the home (or a glued sibling) itself
	}
	return matchSensitiveRel(rest[i+1:])
}

// expandReadPaths resolves s to every cleaned absolute path it
// can name: tilde forms (~/..., ~user/..., ~+ = $PWD, ~- =
// $OLDPWD), $HOME/$PWD/$OLDPWD and assigned variables in exact
// and operator forms (${HOME:-/tmp}/..., ${PWD%/*}/... — every
// branch, review fix round 3), resolved through the command's
// assignments. unknown reports a branch that cannot be resolved
// statically (unassigned variable, command substitution,
// unknown cwd); failClosed a malformed or over-bound expansion
// of a known variable, which path operands must refuse.
func expandReadPaths(s string, vars map[string][]string, cwd, pwd, oldpwd string) (paths []string, unknown, failClosed bool) {
	if s == "" {
		return nil, false, false
	}
	res := expandParamVariantsFields(s, vars, pwd, oldpwd)
	unknown = res.unknown()
	failClosed = res.failClosed
	homes := homeDirsForRead(vars, pwd, oldpwd)
	seen := map[string]bool{}
	for _, v := range res.variants {
		// Tilde at the start of the (expanded) word: ~/... is
		// the current home (every possible HOME value, when a
		// conditional reassignment unioned it), ~+ is $PWD,
		// ~- is $OLDPWD, ~user/... is that user's home under
		// /home. A tilde branch can also come from an operator
		// word (${y:-~/.orion/config.json}) or an assigned
		// value (f=~/.orion/config.json; cat $f).
		texts := []string{v.text}
		switch {
		case v.text == "~" || strings.HasPrefix(v.text, "~/"):
			texts = nil
			for _, home := range homes {
				if home == "" {
					unknown = true
					continue
				}
				texts = append(texts, home+v.text[1:])
			}
			if len(homes) == 0 {
				unknown = true
			}
		case v.text == "~+" || strings.HasPrefix(v.text, "~+/"):
			if pwd == "" {
				unknown = true
				continue
			}
			texts = []string{pwd + v.text[2:]}
		case v.text == "~-" || strings.HasPrefix(v.text, "~-/"):
			if oldpwd != "" {
				// Unset $OLDPWD: the shell leaves ~-
				// literal; it resolves relative below.
				texts = []string{oldpwd + v.text[2:]}
			}
		case strings.HasPrefix(v.text, "~"):
			if j := strings.IndexByte(v.text, '/'); j > 1 {
				texts = []string{filepath.Join("/home", v.text[1:j], v.text[j+1:])}
			} else if len(v.text) > 1 {
				texts = []string{filepath.Join("/home", v.text[1:])}
			}
		}
		for _, t := range texts {
			if t == "" {
				continue
			}
			var abs string
			if filepath.IsAbs(t) {
				abs = t
			} else if len(t) >= len(homeSentinelCore) &&
				strings.EqualFold(t[:len(homeSentinelCore)], homeSentinelCore) {
				// The opaque $HOME branch with its leading
				// slash trimmed away (`${HOME#/}`): still
				// home-anchored, never cwd-relative (F04).
				abs = "/" + t
			} else {
				if cwd == "" {
					// Unknown working directory (popd /
					// cd $X): a relative operand cannot
					// be resolved statically.
					unknown = true
					continue
				}
				abs = cwd + string(filepath.Separator) + t
			}
			if !hasGlobMeta(abs) {
				abs = filepath.Clean(abs)
			}
			if !seen[abs] {
				seen[abs] = true
				paths = append(paths, abs)
			}
		}
	}
	return paths, unknown, failClosed
}

// isSensitivePath reports whether p, after ~/ $HOME / variable /
// brace / glob expansion and symlink resolution, names a tier-1
// entry under the current user's home (sensitiveEntries) or
// under any other user's /home/<user>/ or /root/. A directory merely named .orion/.ssh
// elsewhere (for example ~/workspace/.orion) is not sensitive.
// Relative operands resolve
// against every statically-known cwd in ctx (daemon cwd plus
// `cd` targets); a glob operand is checked on every match the
// shell would produce, and an expansion past the bound is refused
// (fail-closed, see globMatches).
func isSensitivePath(p string, vars map[string][]string, ctx *checkCtx) bool {
	if p == "" {
		return false
	}
	if homePrefixedSensitive(p) || sentinelHomeSensitive(p) {
		return true
	}
	if ctx == nil {
		ctx = newCheckCtx()
	}
	if ctx.cwdOverflow && uncertainRelativeOperand(p, vars, true, true) {
		return true // cwd union overflowed: relative operand refused
	}
	variants := expandBraces(p)
	if variants == nil {
		variants = braceToGlobs(p)
		if variants == nil {
			return true
		}
	}
	for _, v := range variants {
		if homePrefixedSensitive(v) || sentinelHomeSensitive(v) {
			return true
		}
		seen := map[string]bool{}
		for _, cwd := range ctx.cwds {
			for _, pwd := range ctx.pwdValues(vars, cwd) {
				for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
					paths, _, failClosed := expandReadPaths(v, vars, cwd, pwd, oldpwd)
					if failClosed {
						return true
					}
					for _, abs := range paths {
						if seen[abs] {
							continue
						}
						seen[abs] = true
						if hasGlobMeta(abs) {
							// The pattern itself (a literal sensitive
							// component with a glob tail, ~/.orion/*.json)
							// and every match.
							if isSensitiveAbs(abs, ctx) {
								return true
							}
							matches, overflow := globMatches(abs)
							if overflow {
								return true
							}
							for _, m := range matches {
								if isSensitiveAbs(m, ctx) {
									return true
								}
							}
							continue
						}
						if isSensitiveAbs(abs, ctx) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

// isSensitiveAbs reports whether the absolute path abs — literal
// or symlink-resolved (on-disk and in-command links) — is a
// sensitive directory or inside one. The sensitive dirs
// themselves are also compared resolved, so a home that is itself
// reached through a symlink still matches.
func isSensitiveAbs(abs string, ctx *checkCtx) bool {
	candidates := append([]string{abs}, resolveSymlinksAll(abs, ctx)...)
	home, homeErr := os.UserHomeDir()
	var homeForms []string
	type entryForm struct {
		form string
		file bool
	}
	var entryForms []entryForm
	if homeErr == nil && home != "" {
		homeForms = []string{home, resolveSymlinks(home, ctx)}
		for _, e := range sensitiveEntries {
			join := filepath.Join(home, filepath.FromSlash(e.Rel))
			entryForms = append(entryForms,
				entryForm{join, e.File},
				entryForm{resolveSymlinks(join, ctx), e.File})
		}
	}
	for _, cand := range candidates {
		// The opaque $HOME branch (F04): a tier-1 entry under
		// the sentinel is sensitive whatever shape the real
		// home has; pattern operations on the captured value
		// cannot rewrite the sentinel away.
		if sentinelHomeSensitive(cand) {
			return true
		}
		// Own home through the shared rel matcher, against home
		// and its symlink-resolved form, so a home reached
		// through a symlink still matches and glob patterns are
		// pattern-checked (~/.*rc).
		for _, homeForm := range homeForms {
			if rel, err := filepath.Rel(homeForm, cand); err == nil &&
				matchSensitiveRel(filepath.ToSlash(rel)) {
				return true
			}
		}
		// Resolved-entry forms: an entry that is itself a
		// symlink (~/.aws -> elsewhere) resolves outside home,
		// where no home-relative path names it; the entry's
		// resolved form still does. Dir entries exact-or-under,
		// file entries exact only (§3.1).
		for _, ef := range entryForms {
			if cand == ef.form ||
				(!ef.file && strings.HasPrefix(cand, ef.form+string(filepath.Separator))) {
				return true
			}
		}
		// Other users' homes and root's home, through the same
		// rel matcher as own home (slice 6): the tail after
		// /home/<user>/ resp. /root/ is the home-relative path,
		// so nested (.config/gcloud) and file (.netrc exact-only)
		// entries match and glob tails are pattern-checked.
		// cand is absolute, so parts[0] is "".
		parts := strings.Split(cand, string(filepath.Separator))
		if len(parts) >= 4 && parts[1] == "home" &&
			matchSensitiveRel(strings.Join(parts[3:], "/")) {
			return true
		}
		if len(parts) >= 3 && parts[1] == "root" &&
			matchSensitiveRel(strings.Join(parts[2:], "/")) {
			return true
		}
	}
	return false
}

// inputRedirectTargets extracts the file targets of input
// redirections glued into tok: <path, 0<path, cat<path and the
// read-write form <>path (reported with rw=true). Heredoc and
// herestring (<<EOF, <<<word — not files), fd duplication (<&3)
// and process substitution (<(...) — checked as a nested command)
// are not file targets and are skipped.
func inputRedirectTargets(tok string) (targets []string, rw []bool) {
	for i := 0; i < len(tok); i++ {
		if tok[i] != '<' {
			continue
		}
		rest := tok[i+1:]
		if strings.HasPrefix(rest, "<") || strings.HasPrefix(rest, "&") || strings.HasPrefix(rest, "(") {
			// <<, <<<, <&, <(: skip the operator characters so
			// a later real redirection in the token is found.
			for i+1 < len(tok) && tok[i+1] == '<' {
				i++
			}
			continue
		}
		isRW := strings.HasPrefix(rest, ">")
		if isRW {
			rest = rest[1:]
		}
		if rest != "" {
			targets = append(targets, rest)
			rw = append(rw, isRW)
		}
	}
	return targets, rw
}

// operandCandidates returns every path-bearing form of a token
// the sensitive checks must see: the token itself, a --flag=<path>
// value, and glued input-redirection targets (cat <path, 0<path,
// cat<path — review fix round 1, P1).
func operandCandidates(tok string) []string {
	out := []string{tok}
	if i := strings.IndexByte(tok, '='); i >= 0 && i+1 < len(tok) {
		out = append(out, tok[i+1:])
	}
	targets, _ := inputRedirectTargets(tok)
	return append(out, targets...)
}

// readsSensitivePath reports whether any operand of seg names a
// sensitive path (F-A16-9). Every token is checked, whatever the
// binary, including --flag=<path> values and glued input
// redirection targets; see the section comment above for the
// deliberate limits.
func readsSensitivePath(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	// Command position (after assignments/keywords/builtin): the
	// binary name itself is not a relative operand.
	cmdIdx := 0
	for cmdIdx < len(seg) && isAssignment(seg[cmdIdx]) {
		cmdIdx++
	}
	for cmdIdx < len(seg) && shellKeywords[filepath.Base(seg[cmdIdx])] {
		cmdIdx++
	}
	if cmdIdx < len(seg) && filepath.Base(seg[cmdIdx]) == "builtin" {
		cmdIdx++
		for cmdIdx < len(seg) && isAssignment(seg[cmdIdx]) {
			cmdIdx++
		}
	}
	for i, tok := range seg {
		for _, cand := range operandCandidates(tok) {
			if isSensitivePath(cand, vars, ctx) {
				return true
			}
		}
		// Cwd-union overflow (review fix round 2): a relative
		// operand in operand position is refused outright, even
		// a bare name with no path punctuation (cat config after
		// a dropped `cd ~/.orion`); flags, assignments, operators,
		// heredoc delimiters and the command name are not operands.
		if ctx != nil && ctx.cwdOverflow && i != cmdIdx &&
			!isAssignment(tok) && !strings.HasPrefix(tok, "-") &&
			!isAllDigits(tok) && !shellOperatorToken(tok) &&
			!(i > 0 && (seg[i-1] == "<<" || seg[i-1] == "<<<")) &&
			uncertainRelativeOperand(tok, vars, false, true) {
			return true
		}
	}
	return false
}

// shellOperatorToken reports whether tok is pure shell punctuation
// (a redirection/operator token, not an operand).
func shellOperatorToken(tok string) bool {
	switch tok {
	case ">", ">>", "<", "<<", "<<<", "<>", ">|", "|", "||", "&&", ";", "&",
		"(", ")", "{", "}", "[", "]", "[[", "]]", "!":
		return true
	}
	return tok != "" && strings.Trim(tok, "0123456789<>&") == ""
}

// procSensitiveComponents are the /proc/<pid>/ entries whose
// contents can expose the daemon's own secrets or its filesystem
// view (F-A17-5, rc23). With the sandbox OFF, /proc is the live
// process's procfs, so these are reads of the daemon itself, not
// of a fresh namespace:
//
//   - environ: the process environment — API keys, tokens.
//   - cwd[/...]: the process's working directory, re-rooted —
//     /proc/self/cwd/.orion/config.json is the config read
//     F-A16-9 blocks, reached through the process instead.
//   - root[/...]: the process's root — /proc/self/root/home/...
//     re-roots any absolute path, including sensitive homes.
//   - fd[/...]: an already-open file descriptor — re-opens
//     whatever the daemon (or any process) already has open,
//     including the config file.
//
// Only these four are blocked. The rest of /proc (status, stat,
// cpuinfo, ...) is ordinary diagnostic surface and stays allowed,
// so `cat /proc/self/status` and `ls /proc` keep working.
var procSensitiveComponents = []string{"environ", "cwd", "root", "fd"}

// isProcSensitivePath reports whether p — already expanded and
// cleaned — names a sensitive entry under /proc/<pid>/ or
// /proc/self/: /proc/<pid>/environ, /proc/<pid>/cwd[/...],
// /proc/<pid>/root[/...], /proc/<pid>/fd[/...]. A bare
// /proc/<pid> or /proc/self (no third component) is not
// sensitive, and neither is any other /proc entry.
func isProcSensitivePath(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/proc/") {
		return false
	}
	rest := strings.TrimPrefix(p, "/proc/")
	pid, tail, ok := strings.Cut(rest, "/")
	if !ok || tail == "" {
		return false
	}
	if pid != "self" && !isAllDigits(pid) {
		return false
	}
	first, _, _ := strings.Cut(tail, "/")
	for _, c := range procSensitiveComponents {
		if first == c {
			return true
		}
	}
	return false
}

// isAllDigits reports whether s is non-empty and all ASCII digits
// (a /proc PID component).
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// readsProcSensitivePath reports whether any operand of seg names
// a sensitive /proc entry (F-A17-5). Every token is checked,
// whatever the binary, including --flag=<path> values and glued
// input-redirection targets (cat </proc/self/environ). A token is
// checked literally (filepath.Clean, so //proc/self/environ is
// caught), after variable expansion (f=/proc/self/environ;
// cat $f), against every known cwd, and on every glob/brace match
// (cat /proc/*/environ), mirroring readsSensitivePath.
func readsProcSensitivePath(seg []string, vars map[string][]string, ctx *checkCtx) bool {
	if ctx == nil {
		ctx = newCheckCtx()
	}
	check := func(tok string) bool {
		if tok == "" {
			return false
		}
		if ctx.cwdOverflow && uncertainRelativeOperand(tok, vars, true, true) {
			return true
		}
		variants := expandBraces(tok)
		if variants == nil {
			variants = braceToGlobs(tok)
			if variants == nil {
				return true
			}
		}
		for _, v := range variants {
			if strings.HasPrefix(v, "/") && isProcSensitivePath(filepath.Clean(v)) {
				return true
			}
			seen := map[string]bool{}
			for _, cwd := range ctx.cwds {
				for _, pwd := range ctx.pwdValues(vars, cwd) {
					for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
						paths, _, failClosed := expandReadPaths(v, vars, cwd, pwd, oldpwd)
						if failClosed {
							return true
						}
						for _, abs := range paths {
							if seen[abs] {
								continue
							}
							seen[abs] = true
							if hasGlobMeta(abs) {
								if isProcSensitivePath(abs) {
									return true
								}
								matches, overflow := globMatches(abs)
								if overflow {
									// Only a /proc-rooted pattern can reach a
									// sensitive /proc entry; other overflows
									// are the sensitive check's call.
									if strings.HasPrefix(abs, "/proc/") {
										return true
									}
									continue
								}
								for _, m := range matches {
									if isProcSensitivePath(m) {
										return true
									}
								}
								continue
							}
							if isProcSensitivePath(abs) {
								return true
							}
						}
					}
				}
			}
		}
		return false
	}
	for _, tok := range seg {
		for _, cand := range operandCandidates(tok) {
			if check(cand) {
				return true
			}
		}
	}
	return false
}

// segmentCommand returns seg with leading assignments, shell
// keywords and a leading `builtin` stripped — the tokens whose
// first element is the command the segment runs directly (no
// wrapper resolution: `sudo cd` does not change the shell's cwd).
func segmentCommand(seg []string) []string {
	toks := skipAssignments(seg)
	for len(toks) > 0 && shellKeywords[filepath.Base(toks[0])] {
		toks = toks[1:]
	}
	if len(toks) > 0 && filepath.Base(toks[0]) == "builtin" {
		toks = skipAssignments(toks[1:])
	}
	return toks
}

// trackCd updates ctx's possible-cwd union for a cd/pushd/popd
// segment. The previous cwds stay in the union (a failed cd
// leaves the shell where it was) and become possible $OLDPWD
// values (a successful cd sets $OLDPWD to where it came from);
// an unresolvable target (`cd $X` unassigned, popd) adds the
// unknown marker "". `cd -` resolves against the possible
// $OLDPWD values (and fails in place when $OLDPWD is unset), and
// a bare `cd` goes home. $PWD/$OLDPWD in the target itself
// resolve from the union (review fix round 2).
func trackCd(seg []string, vars map[string][]string, ctx *checkCtx) {
	toks := segmentCommand(seg)
	if len(toks) == 0 {
		return
	}
	base := filepath.Base(toks[0])
	switch base {
	case "cd", "pushd":
	case "popd":
		for _, cwd := range ctx.cwds {
			if cwd != "" {
				ctx.addOldPwd(cwd)
			}
		}
		ctx.addCwd("")
		return
	default:
		return
	}
	prev := append([]string(nil), ctx.cwds...)
	rememberOld := func() {
		for _, cwd := range prev {
			if cwd != "" {
				ctx.addOldPwd(cwd)
			}
		}
	}
	target := ""
	for _, a := range toks[1:] {
		if a == "--" {
			continue
		}
		if strings.HasPrefix(a, "-") && a != "-" && len(a) > 1 {
			continue // -L, -P, -e, --help, ...
		}
		target = a
		break
	}
	if target == "" && base == "pushd" {
		rememberOld()
		ctx.addCwd("") // bare pushd swaps the stack top: unknown
		return
	}
	if target == "" {
		rememberOld()
		homes := homeDirsForRead(vars, "", "")
		added := false
		for _, home := range homes {
			if home != "" {
				ctx.addCwd(filepath.Clean(home))
				added = true
			}
		}
		if !added {
			ctx.addCwd("")
		}
		return
	}
	if target == "-" {
		// Both the assigned value (`OLDPWD=/x; cd -`) and the
		// shell-maintained values (`OLDPWD=/x cd -` expands the
		// old $OLDPWD) are possible destinations.
		moved := false
		for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
			if oldpwd == "" {
				continue
			}
			for _, cwd := range prev {
				paths, _, _ := expandReadPaths(oldpwd, vars, cwd, cwd, "")
				for _, abs := range paths {
					ctx.addCwd(abs)
					moved = true
				}
			}
		}
		if moved {
			rememberOld()
		}
		return
	}
	added := false
	unknown := false
	for _, cwd := range prev {
		for _, pwd := range ctx.pwdValues(vars, cwd) {
			for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
				paths, unk, failClosed := expandReadPaths(target, vars, cwd, pwd, oldpwd)
				if unk || failClosed {
					unknown = true
				}
				for _, abs := range paths {
					ctx.addCwd(abs)
					added = true
				}
			}
		}
	}
	rememberOld()
	if !added || unknown {
		// An unresolvable branch (cd ${y:-/tmp}, cd $X) can
		// land in an unknown directory too.
		ctx.addCwd("")
	}
}

// trackLn records a statically-known `ln -s target linkpath`
// segment in ctx.links, so a later segment using the link
// (ln -s /etc /tmp/e; echo x > /tmp/e/passwd) is checked on the
// resolved path even though the link does not exist on disk yet
// at check time. A relative symlink target resolves against the
// link's directory, as the kernel will resolve it.
func trackLn(seg []string, vars map[string][]string, ctx *checkCtx) {
	toks := segmentCommand(seg)
	if len(toks) == 0 || filepath.Base(toks[0]) != "ln" {
		return
	}
	operands, targetDir, symbolic := parseFileOp(toks[1:], "ln")
	if !symbolic || len(operands) == 0 {
		return
	}
	var targets []string
	destOperand := targetDir
	if targetDir != "" {
		targets = operands
	} else {
		if len(operands) < 2 {
			return
		}
		targets = operands[:len(operands)-1]
		destOperand = operands[len(operands)-1]
	}
	for _, cwd := range ctx.cwds {
		for _, pwd := range ctx.pwdValues(vars, cwd) {
			for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
				destPaths, _, _ := expandReadPaths(destOperand, vars, cwd, pwd, oldpwd)
				for _, destAbs := range destPaths {
					for _, target := range targets {
						// Every branch of an operator-form
						// target is a possible link target.
						res := expandParamVariants(target, vars, pwd, oldpwd)
						for _, v := range res.variants {
							linkAbs := destAbs
							if targetDir != "" || isExistingDir(destAbs) {
								linkAbs = filepath.Join(destAbs, filepath.Base(v.text))
							}
							targetPaths, _, _ := expandReadPaths(v.text, vars, filepath.Dir(linkAbs), pwd, oldpwd)
							for _, targetAbs := range targetPaths {
								if ctx.links == nil {
									ctx.links = map[string][]string{}
								}
								found := false
								for _, existing := range ctx.links[linkAbs] {
									if existing == targetAbs {
										found = true
									}
								}
								if !found {
									ctx.links[linkAbs] = append(ctx.links[linkAbs], targetAbs)
								}
							}
						}
					}
				}
			}
		}
	}
}

func isExistingDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// wrapperChdirCtx returns a ctx clone with any statically-known
// wrapper working directory added for this segment only
// (env -C dir cmd, env/sudo --chdir=dir cmd): the wrapped command
// runs there, so its relative operands resolve there too.
func wrapperChdirCtx(seg []string, vars map[string][]string, ctx *checkCtx) *checkCtx {
	var dirs []string
	hasEnv, hasSudo := false, false
	for _, t := range seg {
		switch filepath.Base(t) {
		case "env":
			hasEnv = true
		case "sudo", "doas":
			hasSudo = true
		}
	}
	for i, t := range seg {
		switch {
		case strings.HasPrefix(t, "--chdir="):
			dirs = append(dirs, strings.TrimPrefix(t, "--chdir="))
		case t == "--chdir" && i+1 < len(seg):
			dirs = append(dirs, seg[i+1])
		case t == "-C" && hasEnv && i+1 < len(seg):
			dirs = append(dirs, seg[i+1])
		case strings.HasPrefix(t, "-C") && hasEnv && len(t) > 2:
			dirs = append(dirs, t[2:])
		case t == "-D" && hasSudo && i+1 < len(seg):
			dirs = append(dirs, seg[i+1])
		}
	}
	if len(dirs) == 0 {
		return ctx
	}
	out := ctx.clone()
	for _, d := range dirs {
		added := false
		unknown := false
		for _, cwd := range ctx.cwds {
			for _, pwd := range ctx.pwdValues(vars, cwd) {
				for _, oldpwd := range ctx.oldPwdValuesFor(vars) {
					paths, unk, failClosed := expandReadPaths(d, vars, cwd, pwd, oldpwd)
					if unk || failClosed {
						unknown = true
					}
					for _, abs := range paths {
						out.addCwd(abs)
						added = true
					}
				}
			}
		}
		if !added || unknown {
			out.addCwd("")
		}
	}
	return out
}

// IsBlockedCommand reports whether a shell command string must be refused.
// It is TOKEN-BASED: the binary basename is resolved (so /bin/rm,
// /usr/bin/rm, ./rm all match "rm"), wrappers and shell keywords are
// stripped, command substitution is checked recursively, and destructive
// patterns are checked per segment. Empty commands are blocked.
func IsBlockedCommand(cmd string) bool {
	return IsBlockedCommandMode(cmd, accessmode.Default)
}

// IsBlockedCommandMode is IsBlockedCommand under an access mode.
// Full access is the laptop's main user (P0-5): sensitive and
// /proc reads enter and ordinary denylist hits lift out of the
// hard block — the permission gate then asks for a fresh owner
// tap (critical actions still ask, never always-allow). Only
// the named catastrophic exceptions in denylist_full.go stay
// hard-blocked in full. Default/zero/bogus are unchanged.
func IsBlockedCommandMode(cmd string, mode accessmode.Mode) bool {
	ctx := newCheckCtx()
	ctx.accessMode = mode.Normalize()
	return isBlockedCommand(cmd, nil, ctx)
}

// maxCommandBytes bounds the checker cost: it is linear in
// command length with a large constant (a 20,000-line heredoc
// takes seconds), so a command past this generous bound — the
// same 64 KiB cap code_exec applies to its code — is refused
// fail-closed instead of being checked for tens of seconds. No
// realistic agent command approaches it; a larger script
// belongs in a file written with the file tools.
const maxCommandBytes = 64 * 1024

// isBlockedCommand is IsBlockedCommand with the variable assignments
// and statically-known context (possible cwds, in-command links)
// from an enclosing command (an eval string, a -c argument, ...).
// outer is copied so a nested command cannot pollute its caller's map.
func isBlockedCommand(cmd string, outer map[string][]string, ctx *checkCtx) bool {
	if len(cmd) > maxCommandBytes {
		return true
	}
	if ctx != nil && ctx.substDepth > maxSubstDepth {
		// Substitution nesting past the generous bound:
		// refused fail-closed instead of re-deriving every
		// deeper producer level at every ancestor (round
		// 11 P2, perf).
		return true
	}
	if substNestingDepth(cmd) > maxSubstDepth {
		// Same bound, enforced up front on the command
		// text: without it every segment of a deep nest
		// re-derives the producer chain below it, so even
		// a capped capture took seconds on a 1 KiB input.
		return true
	}
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return true
	}
	if ctx == nil {
		ctx = newCheckCtx()
	}
	tokens := tokenize(trimmed)
	if len(tokens) == 0 {
		return true
	}
	segs := splitSegmentInfos(tokens)
	// Heredoc bodies are recovered from the raw text and matched
	// to the read segments that consume them (assignment_capture.go).
	heredocs := parseHeredocs(trimmed)
	// F-21 denylist leg: recursive-function / spawn-loop fork
	// bombs. Checked on segments here so eval, `sh -c` and
	// substitution recursion re-enter and hit the same leg.
	// Quoted-heredoc bodies are literal data, not code, so their
	// lines are dropped for this leg; unquoted bodies stay
	// checked because expansions in them execute.
	forkSegs := segs
	if filtered, ok := dropLiteralHeredocBodies(trimmed, heredocs); ok {
		forkSegs = splitSegmentInfos(tokenize(filtered))
	}
	if blockedForkBombShape(forkSegs) {
		return true
	}
	vars := make(map[string][]string, len(outer))
	for k, v := range outer {
		vars[k] = v
	}
	readAssoc := scanReadAssociations(segs, heredocs)
	// Command / process substitution executes even when it hides
	// inside an otherwise innocent command; check it before the
	// segment loop, with every statically-known capture and cd
	// target in the command recorded (a substitution after a cd
	// runs in the new directory:
	// cd /tmp/work; echo "$(cat l/config.json)"; a substitution in
	// a loop body sees the loop variable).
	substCtx := ctx.clone()
	substVars := make(map[string][]string, len(vars))
	for k, v := range vars {
		substVars[k] = v
	}
	substCapture := newCaptureState(readAssoc, segs)
	substCapture.funcs = copyFuncs(ctx.funcs)
	for i, seg := range segs {
		substCapture.process(i, seg, substVars, substCtx)
		trackCd(seg.toks, substVars, substCtx)
		trackLn(seg.toks, substVars, substCtx)
	}
	substCapture.finish(substVars)
	if substCapture.evalOverflow {
		return true
	}
	// Function-call arguments are the positional parameters inside
	// the body, which is checked at the definition point, before
	// any call segment: apply them before the segment loop.
	applyFunctionPositionals(segs, substVars, substVars, substCtx)
	applyFunctionPositionals(segs, vars, substVars, substCtx)
	substCtx.funcs = substCapture.funcs
	if blockedSubstitution(trimmed, substVars, substCtx) {
		return true
	}
	capture := newCaptureState(readAssoc, segs)
	capture.funcs = copyFuncs(ctx.funcs)
	capture.expandVars = substVars
	capture.expandCtx = substCtx
	return checkSegments(segs, capture, vars, ctx)
}

// checkSegments is the segment loop: record each segment's
// captures, check it, and re-check any statically-known function
// it calls with the call-time variable state. Used for the whole
// command and for a function body at a call site.
func checkSegments(segs []segmentInfo, capture *captureState, vars map[string][]string, ctx *checkCtx) bool {
	for i, seg := range segs {
		// Record this segment's captures before checking it, so
		// `x=rm; $x -rf /` and `for x in $HOME; do cat
		// $x/.orion/config.json; done` resolve, while an
		// assignment in a later segment does not affect an
		// earlier one.
		capture.process(i, seg, vars, ctx)
		if capture.evalOverflow || capture.trapBlocked {
			return true
		}
		ctx.funcs = capture.funcs
		segCtx := wrapperChdirCtx(seg.toks, vars, ctx)
		// An eval command that continued after a producer
		// substitution (`eval "$(echo 'cat')"'
		// $HOME/.orion/config.json'`, round 12 P2) is only
		// whole in its combined readings: check the eval
		// code of every reading, as the segment check does
		// for a plain eval segment.
		for _, reading := range capture.lastCmdReadings {
			if len(reading) > 0 && filepath.Base(reading[0]) == "eval" &&
				blockedSegment(reading, vars, segCtx) {
				return true
			}
		}
		if blockedSegment(seg.toks, vars, segCtx) || blockedRedirect(seg.toks, vars, segCtx) || (!segCtx.accessMode.Full() && readsSensitivePath(seg.toks, vars, segCtx)) || (!segCtx.accessMode.Full() && readsProcSensitivePath(seg.toks, vars, segCtx)) {
			return true
		}
		if blockedFunctionCall(i, seg, capture, vars, ctx) {
			return true
		}
		// The segment itself was checked against the cwd it runs
		// in; a cd/ln in it affects later segments.
		trackCd(seg.toks, vars, ctx)
		trackLn(seg.toks, vars, ctx)
	}
	capture.finish(vars)
	ctx.funcs = capture.funcs
	// Background compound segments race with later assignments:
	// re-check them with the final variable state.
	seenDeferred := map[int]bool{}
	for _, idx := range capture.deferredSegs {
		if seenDeferred[idx] {
			continue
		}
		seenDeferred[idx] = true
		seg := segs[idx]
		segCtx := wrapperChdirCtx(seg.toks, vars, ctx)
		if blockedSegment(seg.toks, vars, segCtx) || blockedRedirect(seg.toks, vars, segCtx) ||
			(!segCtx.accessMode.Full() && readsSensitivePath(seg.toks, vars, segCtx)) || (!segCtx.accessMode.Full() && readsProcSensitivePath(seg.toks, vars, segCtx)) {
			return true
		}
		if blockedFunctionCall(idx, seg, capture, vars, ctx) {
			return true
		}
	}
	// Trap actions run after the command (EXIT) or on a
	// signal, with the final variable state. A non-EXIT
	// action's assignments also propagate into subsequent
	// segments during capture (propagateTraps, round 20 P3);
	// an EXIT action's do not, as it fires after them.
	if len(capture.traps) > 0 {
		if ctx.trapDepth >= 8 {
			return true
		}
		trapCtx := ctx.clone()
		trapCtx.trapDepth++
		seen := map[string]bool{}
		for _, trap := range capture.traps {
			if trap.code != "" && !seen[trap.code] {
				seen[trap.code] = true
				if isBlockedCommand(trap.code, vars, trapCtx) {
					return true
				}
			}
		}
	}
	return false
}

// IsBlocked is an alias kept for readability at call sites.
func IsBlocked(cmd string) bool { return IsBlockedCommand(cmd) }

// IsBlockedArgv reports whether one argv segment is denylisted
// (egress slice 5, D7d launch denylist parity). Token-wise,
// never joined: launch execs argv directly, so shell grammar
// inside one argv element (`echo ["a; rm -rf /"]`,
// `chmod ["'777'",file]`, `rm ["-rf /"]`) is inert data, and
// joining + reparsing would false-block it. The existing segment
// checker runs on the token slice as-is (basename resolution,
// wrapper stripping, interpreter inline analysis, rm/chmod
// handlers), plus the sensitive-path legs; redirect/substitution
// tokens in argv are ordinary arguments, not findings, so
// blockedRedirect/blockedSubstitution do not apply. Parity: the
// verdict equals the shell verdict for the same token segment —
// neither stronger (no launch-only bans) nor weaker. An empty
// segment is not blocked (no segment was formed).
func IsBlockedArgv(tokens []string) bool {
	return IsBlockedArgvMode(tokens, accessmode.Default)
}

// IsBlockedArgvMode is IsBlockedArgv under an access mode (full
// is catastrophic-only, as in IsBlockedCommandMode).
func IsBlockedArgvMode(tokens []string, mode accessmode.Mode) bool {
	if len(tokens) == 0 {
		return false
	}
	ctx := newCheckCtx()
	ctx.accessMode = mode.Normalize()
	seg := append([]string{}, tokens...)
	vars := map[string][]string{}
	return blockedSegment(seg, vars, ctx) ||
		(!ctx.accessMode.Full() && readsSensitivePath(seg, vars, ctx)) ||
		(!ctx.accessMode.Full() && readsProcSensitivePath(seg, vars, ctx))
}
