package skills

// Curated builtin default skills (M-D2, P2-11).
//
// Orion ships a small, curated set of default skills embedded in
// the binary (defaults/*.md) and seeds them into <dataDir>/skills
// on startup (app.loadSkills), so a fresh install has useful
// workflows instead of an empty catalogue. The set is deliberately
// small and its catalogue cost is pinned by a test: breadth dumped
// into every system prompt is the failure mode this avoids.
//
// Seeding is conservative — the user's data dir always wins:
//
//   - A manifest (.orion-builtin-manifest.json in the skills dir)
//     records each default's file name, version, content hash and
//     state. It is the tombstone store: once a default is known,
//     deleting its file keeps it deleted across restarts.
//   - A user file with the same file name, or a user skill with
//     the same name in another file, wins: the default is not
//     seeded over it, ever.
//   - A seeded file the user edited (hash differs from the
//     manifest) is never overwritten. A seeded file left untouched
//     is upgraded in place when a newer binary ships a new
//     version — the hash proves it is still our copy.
//   - A corrupt, newer-version, or versionless (null / version < 1)
//     manifest fails closed: nothing
//     is seeded or overwritten, and the caller logs the error.
//     Deleting the manifest resets seeding (existing files are
//     then treated as the user's own and still never overwritten;
//     a previously deleted default would seed again).
//
// Each default carries a provenance marker comment
// (<!-- orion-builtin: version=N -->) under its description, per
// the existing skill format (first "# name" heading, first
// paragraph is the description, optional "## Tools").

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

//go:embed defaults/*.md
var builtinFS embed.FS

// BuiltinManifestName is the seeding manifest file inside the
// skills directory. It is not a .md file, so LoadDir never tries
// to load it as a skill.
const BuiltinManifestName = ".orion-builtin-manifest.json"

// builtinManifestVersion is the manifest schema version this
// binary writes. A manifest with a higher version was written by
// a newer Orion; seeding refuses to touch it (fail closed).
const builtinManifestVersion = 1

// Manifest entry states.
const (
	builtinStateSeeded   = "seeded"   // we wrote it; hash is our copy's hash
	builtinStateUser     = "user"     // a user file occupied the file name
	builtinStateShadowed = "shadowed" // a user skill occupied the name
	builtinStateDeleted  = "deleted"  // tombstone: stays deleted
)

// BuiltinSkill is one embedded default skill.
type BuiltinSkill struct {
	// Name is the skill name (its "# name" heading).
	Name string
	// FileName is the file it seeds as, e.g. "web-research.md".
	FileName string
	// Version is the provenance-marker version.
	Version int
	// Content is the full skill file text.
	Content string
}

// SeedResult counts what one SeedDefaults run did.
type SeedResult struct {
	Seeded     int // defaults written for the first time
	Updated    int // untouched seeded copies upgraded to a new version
	Skipped    int // defaults left alone (user file/name wins, edited, deleted)
	Tombstoned int // defaults newly recorded as deleted this run
}

var builtinMarker = regexp.MustCompile(`<!--\s*orion-builtin:\s*version=(\d+)\s*-->`)

// BuiltinDefaults returns the embedded default skills, sorted by
// name. Every embedded file must parse and carry a provenance
// marker; a malformed embedded file is a build-time bug and is
// reported as an error rather than seeded.
func BuiltinDefaults() ([]BuiltinSkill, error) {
	entries, err := builtinFS.ReadDir("defaults")
	if err != nil {
		return nil, fmt.Errorf("skills: read embedded defaults: %w", err)
	}
	var out []BuiltinSkill
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".md") {
			continue
		}
		data, err := builtinFS.ReadFile("defaults/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("skills: read embedded default %q: %w", entry.Name(), err)
		}
		content := string(data)
		m := builtinMarker.FindStringSubmatch(content)
		if m == nil {
			return nil, fmt.Errorf("skills: embedded default %q has no orion-builtin version marker", entry.Name())
		}
		version, err := strconv.Atoi(m[1])
		if err != nil || version < 1 {
			return nil, fmt.Errorf("skills: embedded default %q has bad version %q", entry.Name(), m[1])
		}
		parsed, _ := parseSkill(entry.Name(), content)
		if strings.TrimSpace(parsed.Name) == "" {
			return nil, fmt.Errorf("skills: embedded default %q has no skill name", entry.Name())
		}
		out = append(out, BuiltinSkill{
			Name: parsed.Name, FileName: entry.Name(), Version: version, Content: content,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SeedDefaults seeds the embedded defaults into skillDir (created
// 0700 when missing) following the conservative rules in the file
// doc. It is idempotent: a second run over an unchanged directory
// seeds and updates nothing and leaves the manifest byte-identical.
// Per-file failures are collected and returned joined; the other
// defaults still seed.
func SeedDefaults(skillDir string) (SeedResult, error) {
	defaults, err := BuiltinDefaults()
	if err != nil {
		return SeedResult{}, err
	}
	return seedDefaultsFrom(skillDir, defaults)
}

// builtinManifest is the on-disk seeding record.
type builtinManifest struct {
	Version int                     `json:"version"`
	Skills  map[string]builtinEntry `json:"skills"`
}

type builtinEntry struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
	SHA256  string `json:"sha256"`
	State   string `json:"state"`
}

func contentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// maxBuiltinManifestBytes caps the seeding manifest read. The
// writer stores one small entry per builtin default, so 1 MiB is
// generous while still bounded (statecap17 r265).
const maxBuiltinManifestBytes = 1 << 20

// errSkillStateRefused marks a bounded-read refusal (over-cap or
// non-regular/symlink where refused): callers whose existing
// semantics already skip such files map it onto their skip leg,
// distinct from a genuine read error.
var errSkillStateRefused = errors.New("skills: state file refused")

// Bounded state-file read (statecap17 r265): plain os.ReadFile
// blocked forever on a FIFO at the manifest path and loaded an
// arbitrarily large file into memory; the .md legs Lstat-checked
// then loaded whole, so a race-swapped or huge regular file was
// read unbounded. O_NONBLOCK open, regular file only, cap+1
// read, refuse over-cap (never truncate, never repair). The
// manifest leg follows symlinks (current behaviour); the .md
// legs refuse them (their Lstat pre-checks already did, matching
// parseFile policy), closing the check/read race.
func readSkillStateBounded(path string, capBytes int64, followSymlink bool) ([]byte, error) {
	flags := os.O_RDONLY | filelock.Nonblock
	if !followSymlink {
		flags |= filelock.NoFollow
	}
	f, err := filelock.OpenFile(path, flags, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%w: state file %q is not a regular file; refusing to load", errSkillStateRefused, path)
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: state file %q is not a regular file; refusing to load", errSkillStateRefused, path)
	}
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("%w: state file %q over %d byte cap; refusing to load", errSkillStateRefused, path, capBytes)
	}
	return data, nil
}

// readBuiltinManifest loads the manifest in skillDir. A missing
// manifest is an empty one (first run); a corrupt, newer-version,
// or versionless (null / version < 1) manifest is an error, so
// seeding fails closed instead of guessing what the user deleted
// or edited.
func readBuiltinManifest(skillDir string) (*builtinManifest, error) {
	data, err := readSkillStateBounded(filepath.Join(skillDir, BuiltinManifestName), maxBuiltinManifestBytes, true)
	if errors.Is(err, os.ErrNotExist) {
		return &builtinManifest{Version: builtinManifestVersion, Skills: map[string]builtinEntry{}}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("skills: read builtin manifest: %w", err)
	}
	var man builtinManifest
	if err := json.Unmarshal(data, &man); err != nil {
		return nil, fmt.Errorf("skills: builtin manifest %s is corrupt (%v); refusing to seed — fix or delete it to reset", BuiltinManifestName, err)
	}
	if man.Version > builtinManifestVersion {
		return nil, fmt.Errorf("skills: builtin manifest version %d is newer than this binary supports (%d); refusing to seed", man.Version, builtinManifestVersion)
	}
	if man.Version < 1 {
		// JSON null, a missing version, or version 0/negative
		// unmarshals without error but is not a manifest this
		// binary wrote. Fail closed like the corrupt/newer
		// cases: accepting it as a first run would lose the
		// tombstones and re-seed deleted defaults.
		return nil, fmt.Errorf("skills: builtin manifest %s has no usable version (%d); refusing to seed — fix or delete it to reset", BuiltinManifestName, man.Version)
	}
	if man.Skills == nil {
		man.Skills = map[string]builtinEntry{}
	}
	man.Version = builtinManifestVersion
	return &man, nil
}

// checkSkillDir refuses a symlinked or non-directory skills dir
// (skillseed1298): MkdirAll no-ops on a planted symlink at
// <dataDir>/skills and every manifest/seed/upgrade leg then
// resolves into the link target, outside the intended dir. Only
// the final component is checked — symlinked ancestors (including
// above the data dir) keep working. An absent dir is allowed only
// where the caller is about to create it.
func checkSkillDir(dir string, allowAbsent bool) error {
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if allowAbsent && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("skills: stat skills dir %q: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("skills: skills dir %q is a symlink; refusing to follow it", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("skills: skills dir %q is not a directory; refusing", dir)
	}
	return nil
}

// writeBuiltinManifest replaces the manifest atomically (temp file
// + rename, 0600) through the anchored skills-dir root, so a crash
// mid-write cannot leave a corrupt manifest behind and a dir
// swapped for a symlink after the check cannot redirect the write.
func writeBuiltinManifest(root *os.Root, man *builtinManifest) error {
	data, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return fmt.Errorf("skills: encode builtin manifest: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(root, BuiltinManifestName, data)
}

// writeFileAtomic writes data to name inside root via a temp file
// in the same directory and a rename, with 0600 permissions. The
// temp is O_EXCL through the anchored root (skillseed1298), so
// neither it nor the rename can escape through a swapped dir; a
// symlinked target file is replaced, not followed.
func writeFileAtomic(root *os.Root, name string, data []byte) error {
	var tmp *os.File
	var tmpName string
	for attempt := 0; attempt < 100; attempt++ {
		tmpName = fmt.Sprintf(".orion-tmp-%d-%d-%d", os.Getpid(), time.Now().UnixNano(), attempt)
		f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			tmp = f
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("skills: create temp file for %q: %w", name, err)
		}
	}
	if tmp == nil {
		return fmt.Errorf("skills: create temp file for %q: too many name collisions", name)
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("skills: write %q: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("skills: write %q: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("skills: write %q: %w", name, err)
	}
	if err := root.Rename(tmpName, name); err != nil {
		return fmt.Errorf("skills: replace %q: %w", name, err)
	}
	return nil
}

// existingSkillNames maps skill name -> file name for the regular
// .md files already in skillDir, so a user skill with a default's
// name (in any file) can shadow that default. Symlinks and
// unreadable files are skipped: LoadDir refuses them anyway, and
// seeding must not follow a symlink to decide ownership.
func existingSkillNames(skillDir string) map[string]string {
	names := map[string]string{}
	entries, err := os.ReadDir(skillDir)
	if err != nil {
		return names
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".md") {
			continue
		}
		path := filepath.Join(skillDir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, err := readSkillStateBounded(path, maxFileSize, false)
		if err != nil {
			continue
		}
		parsed, _ := parseSkill(entry.Name(), string(data))
		if parsed.Name != "" {
			if _, taken := names[parsed.Name]; !taken {
				names[parsed.Name] = entry.Name()
			}
		}
	}
	return names
}

func seedDefaultsFrom(skillDir string, defaults []BuiltinSkill) (SeedResult, error) {
	var res SeedResult
	if strings.TrimSpace(skillDir) == "" {
		return res, errors.New("skills: SeedDefaults called with empty directory path")
	}
	// skillseed1298: MkdirAll no-ops on a planted symlink, so
	// refuse a symlinked/non-directory skills dir before creating
	// or reading anything, and re-check after MkdirAll (the dir
	// may have appeared since the first check). Writes go through
	// a root anchored at the checked dir.
	if err := checkSkillDir(skillDir, true); err != nil {
		return res, err
	}
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		return res, fmt.Errorf("skills: create skills dir %q: %w", skillDir, err)
	}
	if err := checkSkillDir(skillDir, false); err != nil {
		return res, err
	}
	root, err := os.OpenRoot(skillDir)
	if err != nil {
		return res, fmt.Errorf("skills: open skills dir %q: %w", skillDir, err)
	}
	defer root.Close()
	man, err := readBuiltinManifest(skillDir)
	if err != nil {
		return res, err
	}
	before, _ := json.Marshal(man)
	existing := existingSkillNames(skillDir)

	var errs []error
	for _, d := range defaults {
		path := filepath.Join(skillDir, d.FileName)
		entry, known := man.Skills[d.FileName]
		info, statErr := os.Lstat(path)
		fileExists := statErr == nil
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("skills: stat %q: %w", path, statErr))
			continue
		}

		if !known {
			switch {
			case fileExists:
				// The user's own file (or a symlink) occupies
				// the name: it wins, untouched.
				man.Skills[d.FileName] = builtinEntry{Name: d.Name, Version: d.Version, State: builtinStateUser}
				res.Skipped++
			case existing[d.Name] != "":
				man.Skills[d.FileName] = builtinEntry{Name: d.Name, Version: d.Version, State: builtinStateShadowed}
				res.Skipped++
			default:
				if err := writeNewSkillFile(root, d.FileName, d.Content); err != nil {
					errs = append(errs, err)
					continue
				}
				man.Skills[d.FileName] = builtinEntry{
					Name: d.Name, Version: d.Version,
					SHA256: contentHash(d.Content), State: builtinStateSeeded,
				}
				res.Seeded++
			}
			continue
		}

		switch entry.State {
		case builtinStateSeeded:
			if !fileExists {
				entry.State = builtinStateDeleted
				man.Skills[d.FileName] = entry
				res.Tombstoned++
				res.Skipped++
				continue
			}
			if !info.Mode().IsRegular() {
				// Replaced by a symlink/dir: the user's move,
				// never write through it.
				res.Skipped++
				continue
			}
			data, err := readSkillStateBounded(path, maxFileSize, false)
			if errors.Is(err, errSkillStateRefused) {
				// Over-cap/non-regular: the seeded content and
				// the manifest hash are of the small embedded
				// default, so this file can match neither —
				// user-edited leg, never overwritten.
				res.Skipped++
				continue
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("skills: read %q: %w", path, err))
				continue
			}
			hash := contentHash(string(data))
			switch {
			case hash == contentHash(d.Content):
				if entry.Version != d.Version || entry.SHA256 != hash {
					entry.Version, entry.SHA256 = d.Version, hash
					man.Skills[d.FileName] = entry
				}
				res.Skipped++
			case hash == entry.SHA256:
				// Untouched seeded copy, older version: upgrade.
				if err := writeFileAtomic(root, d.FileName, []byte(d.Content)); err != nil {
					errs = append(errs, err)
					continue
				}
				entry.Version, entry.SHA256 = d.Version, contentHash(d.Content)
				man.Skills[d.FileName] = entry
				res.Updated++
			default:
				// User-edited: never overwritten.
				res.Skipped++
			}
		case builtinStateUser:
			if !fileExists {
				entry.State = builtinStateDeleted
				man.Skills[d.FileName] = entry
				res.Tombstoned++
			}
			res.Skipped++
		case builtinStateShadowed:
			if !fileExists && existing[d.Name] == "" {
				entry.State = builtinStateDeleted
				man.Skills[d.FileName] = entry
				res.Tombstoned++
			}
			res.Skipped++
		default: // deleted (tombstone) or an unknown state: leave it.
			res.Skipped++
		}
	}

	after, _ := json.Marshal(man)
	if string(before) != string(after) {
		if err := writeBuiltinManifest(root, man); err != nil {
			errs = append(errs, err)
		}
	}
	return res, errors.Join(errs...)
}

// writeNewSkillFile creates a seeded skill file exclusively
// (O_EXCL through the anchored root, skillseed1298, so a file
// that appeared since the check is never clobbered and a swapped
// dir cannot redirect the create) with 0600 permissions.
func writeNewSkillFile(root *os.Root, name, content string) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("skills: create seeded skill %q: %w", name, err)
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		root.Remove(name)
		return fmt.Errorf("skills: write seeded skill %q: %w", name, err)
	}
	if err := f.Close(); err != nil {
		root.Remove(name)
		return fmt.Errorf("skills: write seeded skill %q: %w", name, err)
	}
	return nil
}

// builtinSource reports whether the skill loaded from fileName
// with the given content is an untouched seeded default
// ("builtin") or the user's own ("user"): the manifest must record
// it as seeded and the content hash must still match. A missing or
// corrupt manifest means everything reads as user — LoadDir must
// not fail over seeding bookkeeping.
func builtinSource(fileName, content string, man *builtinManifest) string {
	if man == nil {
		return "user"
	}
	entry, ok := man.Skills[fileName]
	if ok && entry.State == builtinStateSeeded && entry.SHA256 == contentHash(content) {
		return "builtin"
	}
	return "user"
}
