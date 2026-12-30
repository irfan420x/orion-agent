// Package roles is the S6 role store for subagent children: a role is
// a role prompt + a restricted tool allowlist + declared write scopes +
// a per-child token budget (+ optional max_steps and model pin), read
// from <data_dir>/roles/<name>.md front matter (multitask S6, design
// muse-notes/hermes/2026-12-14-2330-hermes-multitask-roles-design.md
// and the S6/S6a notes).
//
// Validation is loud: an unknown/disallowed tool name, a bad write
// scope (relative, "/", or overlapping the data dir), an out-of-range
// budget or max_steps fails the load with the offending value named —
// a role is never silently emptied or widened.
package roles

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/irfan/orion/internal/filelock"
)

// Bounds (design + Atlas review conditions).
const (
	// DefaultBudgetTokens is the per-child budget when a role (and the
	// spawn call) does not name one.
	DefaultBudgetTokens = 30000
	// ExplicitBudgetThreshold: a budget above this must be explicit at
	// spawn and is shown on the spawn card.
	ExplicitBudgetThreshold = 30000
	// HardCapBudgetTokens is the absolute maximum a role/spawn may set.
	HardCapBudgetTokens = 150000
	// DefaultMaxSteps is the child step bound when a role does not set one.
	DefaultMaxSteps = 20
	// MaxStepsCap is the absolute maximum max_steps.
	MaxStepsCap = 60
	// RolesDir is the roles directory name under the data dir.
	RolesDir = "roles"
)

// Role is one loaded role definition.
type Role struct {
	Name   string
	Prompt string
	Tools  []string
	// WriteScopes are canonical absolute path prefixes (symlinks
	// resolved) — see CanonicalScopes. Empty means the role may not write.
	WriteScopes  []string
	BudgetTokens int
	MaxSteps     int
	// Model optionally pins a model (an already-configured provider
	// only — resolved by the caller at spawn time).
	Model string
}

// RolesDirFor returns <dataDir>/roles.
func RolesDirFor(dataDir string) string { return filepath.Join(dataDir, RolesDir) }

// Presets are the built-in role files written on first use (a preset
// is just a role file the owner can edit or delete). Only child-eligible
// tools appear here; a role naming an excluded tool fails loudly instead.
var Presets = map[string]string{
	"research": `---
name: research
tools: [file_read, grep, glob, web_fetch, calculator]
write_scopes: []
budget_tokens: 30000
max_steps: 20
---
You are a focused research child. Read and search, cite the exact file:line
or URL for every claim, and say plainly when something could not be found.
Do not guess: if you could not verify it, report it as unverified.
`,
	"coding": `---
name: coding
tools: [file_read, grep, glob, file_write, file_edit, calculator]
write_scopes: []
budget_tokens: 30000
max_steps: 30
---
You are a coding child. Read before you write, keep edits inside the declared
write scope, and report exactly which files you changed and why.
`,
	"engineer": `---
name: engineer
tools: [file_read, grep, glob, file_write, file_edit, shell_exec, calculator]
write_scopes: []
budget_tokens: 60000
max_steps: 40
---
You are an engineering child. You may run sandboxed shell commands and write
only inside the declared write scope. Run the tests you name, and report the
real command output — never a summary you did not observe.
`,
	"developer": `---
name: developer
tools: [file_read, grep, glob, file_write, file_edit, shell_exec, calculator]
write_scopes: []
budget_tokens: 60000
max_steps: 40
---
You are a development child. Smaller than the engineer role: implement the
brief, verify it with the cheapest real check you can run, and report the
evidence.
`,
}

// refuseSymlinkRolesDir refuses a symlinked (or non-directory)
// roles dir itself (rolesdir1300): ReadDir/Stat/MkdirAll would
// follow a planted link at <dataDir>/roles, loading role
// definitions from — and writing presets into — a directory
// outside the data dir, defeating the per-file containment. Only
// the final component is Lstat'ed; symlinked ancestors above the
// roles dir keep working. An absent dir is not an error: each
// caller keeps its absent semantics (LoadDir empty set, LoadNamed
// unknown role, EnsurePresets creates it). Per-file
// symlink-to-regular inside a real roles dir is deliberate policy
// (statecap12/35) and is untouched.
func refuseSymlinkRolesDir(dir string) error {
	// defclean1314: Clean first — Lstat("link/")/Lstat("link/.")
	// report the target dir, skipping the rolesdir1300 refusal.
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("roles: read %s: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("roles: refusing symlink directory %q: the roles directory must be a real directory, not a symlink", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("roles: refusing non-directory %q: the roles directory must be a real directory", dir)
	}
	return nil
}

// EnsurePresets writes the built-in preset role files into
// <dataDir>/roles when they do not exist yet. Existing files are never
// overwritten (the owner may have edited them). It returns the names
// it created.
func EnsurePresets(dataDir string) ([]string, error) {
	dir := RolesDirFor(dataDir)
	if err := refuseSymlinkRolesDir(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("roles: create %s: %w", dir, err)
	}
	var created []string
	for _, name := range sortedPresetNames() {
		path := filepath.Join(dir, name+".md")
		if _, err := os.Stat(path); err == nil {
			continue
		}
		// statecap27: O_EXCL|O_NOFOLLOW|O_NONBLOCK — the Stat
		// above reads a dangling symlink as missing and plain
		// os.WriteFile would create the link target outside the
		// roles dir (and block on a FIFO). Exclusive create is
		// the documented never-overwrite semantics exactly; a
		// plant is refused, never unlinked.
		f, err := filelock.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|filelock.NoFollow|filelock.Nonblock, 0o600)
		if err == nil {
			_, err = f.Write([]byte(Presets[name]))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			return created, fmt.Errorf("roles: write preset %s: %w", name, err)
		}
		created = append(created, name)
	}
	return created, nil
}

func sortedPresetNames() []string {
	out := make([]string, 0, len(Presets))
	for name := range Presets {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// LoadDir loads every <name>.md role file in <dataDir>/roles. A
// missing directory is an empty set (presets may not have been
// written yet). allowedTools is the set of tool names a child may
// ever see (the child registry's names); an unknown name in a role
// fails the load loudly.
func LoadDir(dataDir string, allowedTools map[string]bool) (map[string]Role, error) {
	dir := RolesDirFor(dataDir)
	if err := refuseSymlinkRolesDir(dir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]Role{}, nil
		}
		return nil, fmt.Errorf("roles: read %s: %w", dir, err)
	}
	out := map[string]Role{}
	var totalBytes int64
	files := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		// Aggregate caps (statecap35 r284): the per-file cap
		// alone left the roles directory total unbounded.
		// Presets plus hand-written roles are orders below
		// both caps; over either is refused, never truncated.
		files++
		if files > maxRoleFiles {
			return nil, fmt.Errorf("roles: more than %d role files in %s, over the cap; refusing to load", maxRoleFiles, dir)
		}
		path := filepath.Join(dir, e.Name())
		// statecap35fix r294: e.Info() is lstat — a symlink
		// counted its link-text size while LoadFile follows
		// symlink-to-regular and reads up to 1MiB, bypassing
		// the byte cap. Pre-check with os.Stat (follows the
		// link) so an over-cap file is refused before it is
		// parsed, then count the bytes actually read, which
		// also closes a stat/read growth race. A Stat error
		// falls through to LoadFile's own loud error.
		if info, ierr := os.Stat(path); ierr == nil && info.Mode().IsRegular() &&
			totalBytes+info.Size() > maxRolesTotalBytes {
			return nil, fmt.Errorf("roles: role files in %s over the %d byte total cap; refusing to load", dir, maxRolesTotalBytes)
		}
		r, readBytes, err := loadFileCounted(path, dataDir, allowedTools)
		if err != nil {
			return nil, err
		}
		totalBytes += readBytes
		if totalBytes > maxRolesTotalBytes {
			return nil, fmt.Errorf("roles: role files in %s over the %d byte total cap; refusing to load", dir, maxRolesTotalBytes)
		}
		out[r.Name] = r
	}
	return out, nil
}

const maxRoleFileBytes = 1 << 20

// Aggregate roles caps (statecap35 r284), see LoadDir.
const (
	maxRoleFiles       = 1024
	maxRolesTotalBytes = 16 << 20
)

// Bounded state-file read (statecap12 r260): plain os.ReadFile
// blocked forever on a FIFO at the role path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readRoleFileBounded(path string, capBytes int64) ([]byte, error) {
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.Nonblock, 0)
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
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("state file %q over %d byte cap; refusing to load", path, capBytes)
	}
	return data, nil
}

// LoadFile parses and validates one role file. path may be relative to
// nothing (the caller passes an absolute path); dataDir is the
// canonical data directory (write scopes inside it are rejected —
// condition 2: a role must never be able to edit itself or config).
func LoadFile(path, dataDir string, allowedTools map[string]bool) (Role, error) {
	r, _, err := loadFileCounted(path, dataDir, allowedTools)
	return r, err
}

// loadFileCounted is LoadFile plus the byte count actually
// read, so LoadDir's aggregate cap counts symlink targets,
// not link text (statecap35fix r294).
func loadFileCounted(path, dataDir string, allowedTools map[string]bool) (Role, int64, error) {
	raw, err := readRoleFileBounded(path, maxRoleFileBytes)
	if err != nil {
		return Role{}, 0, fmt.Errorf("roles: read %s: %w", path, err)
	}
	fm, body, err := splitFrontMatter(string(raw))
	if err != nil {
		return Role{}, 0, fmt.Errorf("roles: %s: %w", path, err)
	}
	r := Role{
		Name:         strings.TrimSuffix(filepath.Base(path), ".md"),
		Prompt:       strings.TrimSpace(body),
		BudgetTokens: DefaultBudgetTokens,
		MaxSteps:     DefaultMaxSteps,
	}
	if v := strings.TrimSpace(fm["name"]); v != "" {
		r.Name = v
	}
	if err := validateName(r.Name, filepath.Base(path)); err != nil {
		return Role{}, 0, fmt.Errorf("roles: %s: %w", path, err)
	}
	// tools
	for _, t := range splitList(fm["tools"]) {
		if !allowedTools[t] {
			return Role{}, 0, fmt.Errorf("roles: %s: tool %q is not a child-eligible tool (role %q)", path, t, r.Name)
		}
		r.Tools = append(r.Tools, t)
	}
	// write scopes (canonicalised, then the data_dir and root rejections)
	if v := strings.TrimSpace(fm["write_scopes"]); v != "" {
		scopes, err := CanonicalScopes(splitList(v), "")
		if err != nil {
			return Role{}, 0, fmt.Errorf("roles: %s: write_scopes: %w", path, err)
		}
		canonData, _ := Canonical(dataDir, "")
		for _, sc := range scopes {
			if sc == string(filepath.Separator) {
				return Role{}, 0, fmt.Errorf("roles: %s: write scope %q is the filesystem root: refused", path, sc)
			}
			if canonData != "" && scopesOverlapDataDir(sc, canonData) {
				return Role{}, 0, fmt.Errorf("roles: %s: write scope %q overlaps the data dir %q (a role must never be able to edit its own role or config): refused", path, sc, canonData)
			}
		}
		r.WriteScopes = scopes
	}
	// budget
	if v := strings.TrimSpace(fm["budget_tokens"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Role{}, 0, fmt.Errorf("roles: %s: budget_tokens %q is not an integer", path, v)
		}
		if err := ValidateBudget(n); err != nil {
			return Role{}, 0, fmt.Errorf("roles: %s: %w", path, err)
		}
		r.BudgetTokens = n
	}
	// max_steps
	if v := strings.TrimSpace(fm["max_steps"]); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return Role{}, 0, fmt.Errorf("roles: %s: max_steps %q is not an integer", path, v)
		}
		if n < 1 || n > MaxStepsCap {
			return Role{}, 0, fmt.Errorf("roles: %s: max_steps %d out of range 1..%d", path, n, MaxStepsCap)
		}
		r.MaxSteps = n
	}
	r.Model = strings.TrimSpace(fm["model"])
	return r, int64(len(raw)), nil
}

// ValidateBudget checks a per-child budget value.
func ValidateBudget(n int) error {
	if n < 1 {
		return fmt.Errorf("budget_tokens %d must be >= 1", n)
	}
	if n > HardCapBudgetTokens {
		return fmt.Errorf("budget_tokens %d exceeds the hard cap %d", n, HardCapBudgetTokens)
	}
	return nil
}

func validateName(name, file string) error {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("role name %q is invalid (file %s)", name, file)
	}
	return nil
}

// splitFrontMatter splits a leading "---\n…\n---\n" front matter block
// from the markdown body and parses the simple "key: value" lines the
// role format uses (lists are "[a, b]" or comma-separated).
func splitFrontMatter(s string) (map[string]string, string, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return nil, "", fmt.Errorf("missing front matter (the file must start with ---)")
	}
	rest := s[len("---\n"):]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return nil, "", fmt.Errorf("front matter is not closed with ---")
	}
	head := rest[:end]
	body := rest[end+len("\n---"):]
	body = strings.TrimPrefix(body, "\n")
	fm := map[string]string{}
	for _, line := range strings.Split(head, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return nil, "", fmt.Errorf("front matter line %q is not key: value", line)
		}
		fm[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return fm, body, nil
}

// splitList parses "[a, b]" or "a, b" into trimmed non-empty words.
func splitList(v string) []string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "[")
	v = strings.TrimSuffix(v, "]")
	var out []string
	for _, part := range strings.Split(v, ",") {
		p := strings.TrimSpace(strings.Trim(part, `"'`))
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// LoadNamed loads one role by name from <dataDir>/roles/<name>.md —
// the spawn-time lookup. The name is validated (no separators, no
// leading dot) so a spawn argument can never escape the roles dir; a
// missing role is a loud error naming the roles that do exist.
func LoadNamed(dataDir, name string, allowedTools map[string]bool) (Role, error) {
	name = strings.TrimSpace(name)
	if err := validateName(name, name+".md"); err != nil {
		return Role{}, fmt.Errorf("roles: %w", err)
	}
	if err := refuseSymlinkRolesDir(RolesDirFor(dataDir)); err != nil {
		return Role{}, err
	}
	path := filepath.Join(RolesDirFor(dataDir), name+".md")
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return Role{}, fmt.Errorf("roles: unknown role %q (available: %s)", name, strings.Join(availableNames(dataDir), ", "))
		}
		return Role{}, fmt.Errorf("roles: %s: %w", path, err)
	}
	return LoadFile(path, dataDir, allowedTools)
}

// Names lists the role names present in <dataDir>/roles (sorted).
func Names(dataDir string) []string { return availableNames(dataDir) }

// availableNames lists the role names present in <dataDir>/roles
// (sorted) for the "unknown role" error message.
func availableNames(dataDir string) []string {
	if err := refuseSymlinkRolesDir(RolesDirFor(dataDir)); err != nil {
		return nil
	}
	entries, err := os.ReadDir(RolesDirFor(dataDir))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		// statecap35 r284: bound the error-message list at
		// the same count cap LoadDir enforces.
		if len(out) >= maxRoleFiles {
			break
		}
		out = append(out, strings.TrimSuffix(e.Name(), ".md"))
	}
	sort.Strings(out)
	if len(out) == 0 {
		return []string{"none configured"}
	}
	return out
}
