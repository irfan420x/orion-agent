// Package memory — typed memory files (Memory v2).
//
// Typed memories are markdown files under <dataDir>/memories/*.md with
// YAML-style frontmatter:
//
//	---
//	name: Favourite editor
//	description: Irfan prefers Zed over VS Code for Go work
//	type: user
//	---
//	<body>
//
// The four types come from the MEMORY_V2_PLAN (Claude Code-inspired,
// patterns only, re-implemented in Go):
//   - user      — who the user is: role, goals, knowledge, preferences.
//   - feedback  — guidance on how to work: corrections AND confirmations.
//     Body structure is enforced: rule first, then "Why:"
//     and "How to apply:" lines (see feedback.go).
//   - project   — ongoing work, goals, bugs, incidents. Relative dates
//     in the body are converted to absolute dates on save
//     (see dates.go).
//   - reference — pointers to external systems (a Linear project, a
//     Grafana board, a Slack channel).
//
// File names are slugified from the memory name. Writes are atomic
// (temp file in the same directory + fsync + rename + directory fsync,
// mode 0600, directory 0700), exactly like the JSON store in
// file_store.go, so a crash mid-write never leaves a torn file behind.
//
// The JSON store (FileStore / memory.json) stays authoritative for the
// Store interface. Typed memories are a separate layer on top of the
// same data directory; migration (migrate.go) copies JSON facts into
// typed files without touching the JSON store.
package memory

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/irfan/orion/internal/filelock"
)

// MemoryType is one of the four typed-memory types.
type MemoryType string

const (
	// TypeUser is a memory about who the user is.
	TypeUser MemoryType = "user"
	// TypeFeedback is guidance on how to work (correction or confirmation).
	TypeFeedback MemoryType = "feedback"
	// TypeProject is about ongoing work, goals, bugs, incidents.
	TypeProject MemoryType = "project"
	// TypeReference points at an external system.
	TypeReference MemoryType = "reference"
)

// AllMemoryTypes lists the valid types, in the order the plan defines them.
var AllMemoryTypes = []MemoryType{TypeUser, TypeFeedback, TypeProject, TypeReference}

// ValidMemoryType reports whether t is one of the four known types.
func ValidMemoryType(t MemoryType) bool {
	switch t {
	case TypeUser, TypeFeedback, TypeProject, TypeReference:
		return true
	}
	return false
}

// ParseMemoryType parses a type string, returning an error for anything
// unknown. A missing or unknown type is an error, never silently
// defaulted — a mistyped frontmatter value must be caught, not guessed.
func ParseMemoryType(s string) (MemoryType, error) {
	t := MemoryType(strings.TrimSpace(strings.ToLower(s)))
	if !ValidMemoryType(t) {
		return "", fmt.Errorf("memory: unknown memory type %q (want one of: user, feedback, project, reference)", s)
	}
	return t, nil
}

var (
	// ErrEmptyMemoryName is returned when a typed memory has no name.
	ErrEmptyMemoryName = errors.New("memory: typed memory name must not be empty")
	// ErrEmptyMemoryDescription is returned when a typed memory has no description.
	ErrEmptyMemoryDescription = errors.New("memory: typed memory description must not be empty")
	// ErrEmptyMemoryBody is returned when a typed memory has an empty body.
	ErrEmptyMemoryBody = errors.New("memory: typed memory body must not be empty")
)

// MemoryProvenance records where a typed memory came from. It is
// the prompt-injection defence (Audit 4 A P1-3): text the model
// produced must never be promoted to standing guidance, so every
// memory carries its origin and recall treats non-user provenance
// as data, never as an instruction.
//
//   - ProvenanceUser — written by the user (or by an explicit
//     user-confirmed save, e.g. NewFeedbackMemory). Only these may
//     become feedback memories.
//   - ProvenanceMigrated — copied from the JSON facts by
//     MigrateFacts. Always type project, never feedback.
//   - ProvenanceModelDerived — produced by the model (session
//     extraction, /compress summaries). Never feedback; rendered
//     as data.
//   - "" (empty) — legacy files written before provenance existed;
//     treated as user-written for rendering (grandfathered), but
//     TypedStore.Save refuses to CREATE a feedback memory with an
//     empty provenance through any path except NewFeedbackMemory,
//     which always sets it.
type MemoryProvenance string

const (
	ProvenanceUser         MemoryProvenance = "user"
	ProvenanceMigrated     MemoryProvenance = "migrated"
	ProvenanceModelDerived MemoryProvenance = "model-derived"
)

// ValidMemoryProvenance reports whether p is a known provenance
// (empty counts as valid: legacy files predate the field).
func ValidMemoryProvenance(p MemoryProvenance) bool {
	switch p {
	case "", ProvenanceUser, ProvenanceMigrated, ProvenanceModelDerived:
		return true
	}
	return false
}

// ParseMemoryProvenance parses a provenance string; anything
// unknown is an error, never silently defaulted.
func ParseMemoryProvenance(s string) (MemoryProvenance, error) {
	p := MemoryProvenance(strings.TrimSpace(strings.ToLower(s)))
	if !ValidMemoryProvenance(p) {
		return "", fmt.Errorf("memory: unknown memory provenance %q (want one of: user, migrated, model-derived)", s)
	}
	return p, nil
}

// TypedMemory is one typed memory file: frontmatter plus a body.
type TypedMemory struct {
	// Name is the human-readable name; it is slugified for the file name.
	Name string
	// Description is what recall matches on. Keep it a short summary
	// of what the memory is about.
	Description string
	// Type is one of the four MemoryTypes.
	Type MemoryType
	// Body is the markdown body below the frontmatter.
	Body string
	// Provenance records where the memory came from (user-written,
	// migrated from JSON facts, or model-derived). See
	// MemoryProvenance: only user provenance may be feedback, and
	// recall renders non-user provenance as data, never as an
	// instruction.
	Provenance MemoryProvenance
	// Source is the precise origin reference for backfilled
	// memories, e.g. "v1-migration:memory.json#deploy-day" or
	// "session-extraction:session-memory.md@2026-12-01 11:45:02 UTC"
	// (M-D3). Empty for memories saved directly.
	Source string
	// Confidence is a source-based prior in (0,1] recorded at
	// backfill time: an explicitly stored v1 fact outranks a
	// model-written summary section. 0 means unset (direct saves).
	// It is a ranking hint for recall, never a measured probability.
	Confidence float64
	// ContentHash is the hex SHA-256 of the normalised body content
	// the memory was backfilled from (before the provenance note).
	// Backfill dedups on name identity + this hash, so re-runs are
	// idempotent even across sources. Empty for direct saves.
	ContentHash string
	// UpdatedAt is the file's modification time when loaded from disk
	// (zero when the memory was constructed in memory and not saved).
	UpdatedAt time.Time
	// Stale marks a memory whose references drift verification proved
	// no longer exist in the current tree. Stale memories are never
	// re-surfaced by recall, but they are kept (and listed) until the
	// user forgets them, so the staleness is visible, not silent.
	Stale bool
}

// Validate checks the memory's structure: name, description and body
// non-empty, type known, and — for feedback memories — the rule / Why: /
// How to apply: structure (see ValidateFeedback).
//
// Name, description and provenance are frontmatter fields, written
// one per line by MarshalTypedMemory, so they must never carry a
// newline: a description containing "\ntype: feedback\nprovenance:
// user\n---\n…" would otherwise smuggle extra frontmatter lines and
// the file would load back as a different type with different
// provenance (frontmatter injection, M-D1 review P1). Rejecting here
// covers every writer (Save, Marshal, NewFeedbackMemory) at once.
func (m TypedMemory) Validate() error {
	if strings.TrimSpace(m.Name) == "" {
		return ErrEmptyMemoryName
	}
	if strings.ContainsAny(m.Name, "\r\n") {
		return fmt.Errorf("memory: typed memory name must be one line (frontmatter field)")
	}
	if strings.TrimSpace(m.Description) == "" {
		return ErrEmptyMemoryDescription
	}
	if strings.ContainsAny(m.Description, "\r\n") {
		return fmt.Errorf("memory: typed memory description must be one line (frontmatter field; a newline could inject type/provenance lines)")
	}
	if !ValidMemoryType(m.Type) {
		return fmt.Errorf("memory: unknown memory type %q (want one of: user, feedback, project, reference)", string(m.Type))
	}
	if !ValidMemoryProvenance(m.Provenance) {
		return fmt.Errorf("memory: unknown memory provenance %q (want one of: user, migrated, model-derived)", string(m.Provenance))
	}
	if strings.TrimSpace(m.Body) == "" {
		return ErrEmptyMemoryBody
	}
	// NaN fails both range comparisons, so it needs its own leg:
	// without it a NaN confidence validates clean and is then
	// silently dropped by MarshalTypedMemory (NaN > 0 is false).
	if math.IsNaN(m.Confidence) || m.Confidence < 0 || m.Confidence > 1 {
		return fmt.Errorf("memory: confidence %v out of range [0,1]", m.Confidence)
	}
	if m.Type == TypeFeedback {
		if err := ValidateFeedback(m); err != nil {
			return err
		}
	}
	return nil
}

// maxSlugBytes bounds a slug (the file ID stem) in BYTES, not
// runes: 100 Bengali runes are ~300 bytes, over the 255-byte
// filename limit (F08). 96 keeps slug+".md" far under the limit on
// every filesystem while leaving ordinary names untouched.
const maxSlugBytes = 96

// Slugify converts a memory name into a safe file-name stem:
// lowercase, runs of non-word characters become a single hyphen,
// leading and trailing hyphens trimmed. Word characters are
// letters, digits AND combining marks — Bengali vowel signs are
// marks, and dropping them made কাল and কুল collide on one slug
// (F07). A name with no word characters at all becomes "memory".
//
// The result is byte-bounded (maxSlugBytes). A name whose slug
// would exceed the bound is truncated on a rune boundary and
// suffixed with a hash of the full name, so long names sharing a
// prefix still get distinct file IDs; the full Unicode name lives
// in the frontmatter metadata, never only in the file name.
//
// A slug is a file ID, not an identity: different names can still
// slug-collide ("Deploy Day" / "deploy-day"), so every store
// operation verifies the stored name before reading, overwriting
// or deleting (see SameMemoryName).
func Slugify(name string) string {
	s := slugifyRunes(name, true)
	if s == "" {
		return "memory"
	}
	if len(s) <= maxSlugBytes {
		return s
	}
	sum := sha256.Sum256([]byte(MemoryIdentityKey(name)))
	suffix := "-" + hex.EncodeToString(sum[:8])
	prefix := s
	// Truncate on a rune boundary: a byte cut can split a
	// multi-byte rune and yield an invalid-UTF-8 slug.
	for len(prefix) > maxSlugBytes-len(suffix) {
		_, size := utf8.DecodeLastRuneInString(prefix)
		prefix = prefix[:len(prefix)-size]
	}
	prefix = strings.Trim(prefix, "-")
	if prefix == "" {
		prefix = "memory"
	}
	return prefix + suffix
}

// legacySlugify is the pre-F07 slug: combining marks dropped,
// capped at 100 runes. Existing files may live under it (কাল at
// ক-ল.md), so lookups check it as a fallback — always verifying
// the stored name, because the legacy slug is exactly where
// distinct names collide.
func legacySlugify(name string) string {
	s := slugifyRunes(name, false)
	if s == "" {
		return "memory"
	}
	if r := []rune(s); len(r) > 100 {
		s = strings.Trim(string(r[:100]), "-")
		if s == "" {
			return "memory"
		}
	}
	return s
}

// slugifyRunes is the shared slug core. keepMarks selects the
// current (true) or legacy (false) treatment of combining marks.
func slugifyRunes(name string, keepMarks bool) string {
	var b strings.Builder
	lastHyphen := true // treat the start as a hyphen so leading junk is dropped
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || (keepMarks && unicode.IsMark(r)):
			b.WriteRune(r)
			lastHyphen = false
		default:
			if !lastHyphen {
				b.WriteRune('-')
				lastHyphen = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// SameMemoryName reports whether two names identify the same
// typed memory: equal after trimming, case-insensitively. This —
// never slug equality — is the identity rule for save/load/delete
// and for pipeline/backfill merge lookups (F07).
func SameMemoryName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// MemoryIdentityKey is the map key form of SameMemoryName.
func MemoryIdentityKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// SlugMatchesMemoryName reports whether slug is a file ID this
// name could live under: the current slug, or the legacy
// mark-stripped slug a pre-F07 file (or a proposal stored before
// the fix) may still carry.
func SlugMatchesMemoryName(slug, name string) bool {
	return slug == Slugify(name) || slug == legacySlugify(name)
}

// memoriesDirName is the subdirectory of the data dir holding typed files.
const memoriesDirName = "memories"

// MaxMemoryFiles is the manifest cap from the v2 plan: recall scans at
// most this many headers, newest first.
const MaxMemoryFiles = 200

// Aggregate typed-memory caps (statecap36 r285): the per-file cap
// left List/Footprint/backfill-scan count and total bytes
// unbounded. Headers keeps its own MaxMemoryFiles semantics.
// Over either cap the aggregate readers refuse into their
// existing error legs; nothing is truncated or repaired.
const (
	maxTypedMemoryFiles        = 4096
	maxTypedMemoriesTotalBytes = 64 << 20 // 64 MiB
)

// checkTypedAggregate refuses an over-cap memories directory.
// Entry sizes are best-effort: an entry that cannot be stat'ed
// contributes 0 here and fails (or is counted malformed) in the
// caller's existing per-file leg, exactly as before.
func checkTypedAggregate(entries []os.DirEntry) error {
	if len(entries) > maxTypedMemoryFiles {
		return fmt.Errorf("memory: %d typed memory files exceeds %d file limit; refusing to load", len(entries), maxTypedMemoryFiles)
	}
	var total int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			total += info.Size()
			if total > maxTypedMemoriesTotalBytes {
				return fmt.Errorf("memory: typed memories total exceeds %d byte limit; refusing to load", maxTypedMemoriesTotalBytes)
			}
		}
	}
	return nil
}

// MemoryHeader is the recall manifest entry for one typed memory:
// everything needed to decide relevance without reading the body.
type MemoryHeader struct {
	Name        string
	Description string
	Type        MemoryType
	// FileName is the file name inside the memories directory.
	FileName string
	// UpdatedAt is the file's modification time.
	UpdatedAt time.Time
}

// TypedStore is the typed-memory layer over a data directory. It is
// safe for concurrent use.
type TypedStore struct {
	mu          sync.RWMutex
	dataDir     string
	memoriesDir string
}

// TypedStoreOption configures a TypedStore at open time.
type TypedStoreOption func(*typedStoreOptions)

type typedStoreOptions struct {
	// migrateFrom, when set, runs MigrateFacts against that JSON store
	// at open time. Migration is opt-in only: NewTypedStore never
	// migrates unless this option is given, so existing callers see
	// no behaviour change.
	migrateFrom *FileStore
}

// WithMigrateOnOpen opts a TypedStore into running MigrateFacts at
// open time against the given JSON store. The JSON facts are copied,
// never modified or deleted. If migration fails, NewTypedStore fails.
func WithMigrateOnOpen(store *FileStore) TypedStoreOption {
	return func(o *typedStoreOptions) { o.migrateFrom = store }
}

// checkMemoriesDir refuses a symlinked/non-directory memories dir
// (typedsave1279): MkdirAll is a no-op on a planted symlink dir,
// after which the temp+rename write, reads and Delete all landed
// in the resolved target, outside the intended dir — planted .md
// text entered typed recall context and Save/Delete wrote/removed
// the target's files (same CreateTemp+Rename class as
// sidesave1268..sesssave1278). Callers fail open (typed recall
// disabled). An absent dir is not an error here; creation
// re-checks after MkdirAll. A symlinked ancestor above the final
// dir is still allowed.
func checkMemoriesDir(dir string) error {
	// memclean1315: Clean first — Lstat("link/")/Lstat("link/.")
	// report the target dir, skipping the typedsave1279 refusal.
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("memory: stat memories dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("memory: memories dir %q is not a directory (symlink refused)", dir)
	}
	return nil
}

// NewTypedStore opens (or creates) the typed-memory layer rooted at
// dataDir: it creates <dataDir>/memories (0700) when missing. It does
// not read or validate existing files at open time — a corrupt file is
// reported by the call that touches it, not by opening the store —
// and it never migrates JSON facts unless WithMigrateOnOpen is given.
func NewTypedStore(dataDir string, opts ...TypedStoreOption) (*TypedStore, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, errors.New("memory: data directory must not be empty")
	}
	var o typedStoreOptions
	for _, opt := range opts {
		opt(&o)
	}
	memoriesDir := filepath.Join(dataDir, memoriesDirName)
	if err := checkMemoriesDir(memoriesDir); err != nil {
		return nil, err
	}
	// Only a directory this call creates gets its mode enforced
	// (0700); a pre-existing directory is left exactly as it is
	// (same rule as NewFileStore).
	_, statErr := os.Stat(memoriesDir)
	created := errors.Is(statErr, os.ErrNotExist)
	if err := os.MkdirAll(memoriesDir, 0o700); err != nil {
		return nil, fmt.Errorf("memory: create memories dir %q: %w", memoriesDir, err)
	}
	if err := checkMemoriesDir(memoriesDir); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(filepath.Clean(memoriesDir)); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("memory: memories dir %q is not a directory (symlink refused)", memoriesDir)
	}
	if created {
		// MkdirAll applies the mode subject to umask, so enforce
		// 0700 exactly. statecap28 r277: fd-bound NOFOLLOW chmod
		// — path Chmod followed a symlink swapped in after
		// MkdirAll onto its target.
		if err := chmodPlainDirNoFollow(memoriesDir, 0o700); err != nil {
			return nil, fmt.Errorf("memory: chmod memories dir %q: %w", memoriesDir, err)
		}
	}
	ts := &TypedStore{dataDir: dataDir, memoriesDir: memoriesDir}
	if o.migrateFrom != nil {
		if _, err := ts.MigrateFacts(o.migrateFrom); err != nil {
			return nil, err
		}
	}
	return ts, nil
}

// TypedStore returns the typed-memory layer over this FileStore's data
// directory. It is a convenience for the coordinator wiring the two
// layers together; it does not migrate anything.
func (s *FileStore) TypedStore() (*TypedStore, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.checkOpenLocked(); err != nil {
		return nil, err
	}
	return NewTypedStore(s.dataDir)
}

// MemoriesDir returns the directory holding the typed memory files.
func (s *TypedStore) MemoriesDir() string { return s.memoriesDir }

// DataDir returns the data directory this store is rooted at.
func (s *TypedStore) DataDir() string { return s.dataDir }

// resolvedMemoryFile is one on-disk typed file whose stored name
// was verified against a lookup.
type resolvedMemoryFile struct {
	fileName string
	mem      TypedMemory
}

// readNamedFileLocked reads and parses one file inside the
// memories directory. A missing file is exists=false, not an
// error; an unparseable file is an error — its identity cannot be
// verified, so no operation may treat it as absent and overwrite
// or delete it blind. Callers must hold s.mu.
func (s *TypedStore) readNamedFileLocked(fileName string) (TypedMemory, bool, error) {
	data, err := readMemoryFileBounded(filepath.Join(s.memoriesDir, fileName), maxTypedMemoryBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TypedMemory{}, false, nil
		}
		return TypedMemory{}, false, err
	}
	m, err := ParseTypedMemory(data)
	if err != nil {
		return TypedMemory{}, true, err
	}
	if info, err := os.Stat(filepath.Join(s.memoriesDir, fileName)); err == nil {
		m.UpdatedAt = info.ModTime().UTC()
	}
	return m, true, nil
}

// scanByNameLocked returns every parseable file whose stored name
// is the same memory as name (SameMemoryName), in file-name
// order. Unparseable files are skipped here — they surface via
// List/Headers, and the primary/legacy path checks in the callers
// refuse to touch an unparseable file at the addressed path.
// Callers must hold s.mu.
func (s *TypedStore) scanByNameLocked(name string) ([]resolvedMemoryFile, error) {
	entries, err := s.listEntriesLocked()
	if err != nil {
		return nil, err
	}
	if err := checkTypedAggregate(entries); err != nil {
		return nil, err
	}
	var out []resolvedMemoryFile
	for _, e := range entries {
		m, exists, err := s.readNamedFileLocked(e.Name())
		if err != nil || !exists {
			continue
		}
		if SameMemoryName(m.Name, name) {
			out = append(out, resolvedMemoryFile{fileName: e.Name(), mem: m})
		}
	}
	return out, nil
}

// candidateFileNames returns the preferred file ID for name plus
// the legacy ID when it differs, in lookup order.
func candidateFileNames(name string) []string {
	primary := Slugify(name) + ".md"
	// A legacy file name over the 255-byte filename limit can
	// never have been created (the old save failed on it, F08),
	// and probing it only yields ENAMETOOLONG.
	if legacy := legacySlugify(name) + ".md"; legacy != primary && len(legacy) <= 255 {
		return []string{primary, legacy}
	}
	return []string{primary}
}

// isSymlinkFile reports whether fileName inside the memories
// directory is a symlink. Save/Delete act on the link itself
// (rename replaces it, remove unlinks it) and never follow it to
// its target (typedsave1279), so a symlinked candidate needs no
// name verification of the target's contents.
func (s *TypedStore) isSymlinkFile(fileName string) bool {
	info, err := os.Lstat(filepath.Join(s.memoriesDir, fileName))
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// Save validates and writes a typed memory, atomically. The file
// name is the slug of the memory name plus ".md"; the full name
// is stored in the frontmatter. Identity is the name, not the
// slug (F07): saving a name whose slug file already holds a
// DIFFERENT memory is refused, never an overwrite. Saving the
// same name updates it in place — migrating a legacy-slug file
// to the current slug and removing duplicate copies of the same
// name, so a save never leaves two files for one memory. When
// the slug file belongs to another memory but this name already
// lives in an alternate file (backfill collision), that file is
// updated in place instead.
// Project memories have relative dates in the body converted to
// absolute dates relative to the save time before writing.
//
// Fail-closed provenance (Audit 4 A P1-3): a feedback memory may
// only be saved with user provenance (written by the user, or built
// by NewFeedbackMemory from an explicit user confirmation). A
// migrated or model-derived feedback memory is refused outright —
// model-derived text must never become standing guidance, however
// it reached the store.
func (s *TypedStore) Save(m TypedMemory) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if m.Type == TypeFeedback && m.Provenance != "" && m.Provenance != ProvenanceUser {
		return fmt.Errorf("memory: feedback memory %q has provenance %q; only user-written feedback may be saved (model-derived or migrated text must never become standing guidance)", m.Name, string(m.Provenance))
	}
	if m.Type == TypeProject {
		m.Body = ConvertRelativeDates(m.Body, time.Now())
	}
	data, err := MarshalTypedMemory(m)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkMemoriesDir(s.memoriesDir); err != nil {
		return err
	}
	primary := Slugify(m.Name) + ".md"
	existing, exists, err := s.readNamedFileLocked(primary)
	if s.isSymlinkFile(primary) {
		// A symlinked target is replaced by the atomic rename,
		// never followed: the link target's contents are not
		// this memory and must not block or be overwritten.
		existing, exists, err = TypedMemory{}, false, nil
	}
	if err != nil {
		return fmt.Errorf("memory: save typed memory %q: existing file %q cannot be verified, refusing to overwrite it: %w", m.Name, primary, err)
	}
	matches, err := s.scanByNameLocked(m.Name)
	if err != nil {
		return err
	}
	target := primary
	if exists && !SameMemoryName(existing.Name, m.Name) {
		// The slug file is another memory. Only an existing
		// alternate file for THIS name may be updated.
		if len(matches) == 0 {
			return fmt.Errorf("memory: save typed memory %q: slug %q already holds a different memory %q; refusing to overwrite it (rename one of them)", m.Name, Slugify(m.Name), existing.Name)
		}
		target = matches[0].fileName
	}
	if err := s.writeFileLocked(target, data); err != nil {
		return err
	}
	// Remove duplicate copies of this same name elsewhere (a
	// legacy-slug file being migrated, a backfill alternate):
	// one memory, one file.
	for _, dup := range matches {
		if dup.fileName == target {
			continue
		}
		if err := os.Remove(filepath.Join(s.memoriesDir, dup.fileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("memory: save typed memory %q: wrote %q but could not remove duplicate copy %q: %w", m.Name, target, dup.fileName, err)
		}
	}
	return nil
}

// Load reads a typed memory by exact name (SameMemoryName). It
// reports found=false when no file stores that name — a file at
// the slug path storing a different name is a different memory
// and is never returned (F07). Legacy-slug files and backfill
// alternate files are found by their stored name.
func (s *TypedStore) Load(name string) (TypedMemory, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := checkMemoriesDir(s.memoriesDir); err != nil {
		return TypedMemory{}, false, err
	}
	for _, fileName := range candidateFileNames(name) {
		m, exists, err := s.readNamedFileLocked(fileName)
		if err != nil {
			return TypedMemory{}, false, fmt.Errorf("memory: read typed memory %q: %w", name, err)
		}
		if exists && SameMemoryName(m.Name, name) {
			return m, true, nil
		}
	}
	matches, err := s.scanByNameLocked(name)
	if err != nil {
		return TypedMemory{}, false, err
	}
	if len(matches) == 0 {
		return TypedMemory{}, false, nil
	}
	return matches[0].mem, true, nil
}

// LoadBySlug reads the memory a stored proposal addresses by
// slug. A slug is not an identity, so this resolves only when
// exactly one distinct memory name matches the slug (current or
// legacy form); several distinct names slug-colliding is an
// ambiguity error, never first-wins. Callers that know the name
// must use Load instead.
func (s *TypedStore) LoadBySlug(slug string) (TypedMemory, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := checkMemoriesDir(s.memoriesDir); err != nil {
		return TypedMemory{}, false, err
	}
	entries, err := s.listEntriesLocked()
	if err != nil {
		return TypedMemory{}, false, err
	}
	if err := checkTypedAggregate(entries); err != nil {
		return TypedMemory{}, false, err
	}
	var matches []resolvedMemoryFile
	seen := map[string]bool{}
	consider := func(fileName string) {
		if seen[fileName] {
			return
		}
		seen[fileName] = true
		m, exists, err := s.readNamedFileLocked(fileName)
		if err == nil && exists && SlugMatchesMemoryName(slug, m.Name) {
			matches = append(matches, resolvedMemoryFile{fileName: fileName, mem: m})
		}
	}
	// The addressed file first (it may be a symlink the scan
	// skips), then every other file, so a collision hiding in an
	// alternate file is still seen.
	consider(slug + ".md")
	for _, e := range entries {
		consider(e.Name())
	}
	if len(matches) == 0 {
		return TypedMemory{}, false, nil
	}
	for _, other := range matches[1:] {
		if !SameMemoryName(other.mem.Name, matches[0].mem.Name) {
			return TypedMemory{}, false, fmt.Errorf("memory: slug %q is ambiguous: it matches both %q and %q; refusing to guess", slug, matches[0].mem.Name, other.mem.Name)
		}
	}
	return matches[0].mem, true, nil
}

// Delete removes every file storing exactly this name
// (SameMemoryName): the slug file, a legacy-slug file and any
// backfill alternate. A slug file storing a different name is
// left untouched (F07). Deleting a memory that does not exist
// is a no-op, not an error; an unparseable file at the addressed
// path is refused, since its identity cannot be verified.
func (s *TypedStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkMemoriesDir(s.memoriesDir); err != nil {
		return err
	}
	targets := map[string]bool{}
	for _, fileName := range candidateFileNames(name) {
		if s.isSymlinkFile(fileName) {
			// Unlinking removes the link, never its target.
			targets[fileName] = true
			continue
		}
		m, exists, err := s.readNamedFileLocked(fileName)
		if err != nil {
			return fmt.Errorf("memory: delete typed memory %q: existing file %q cannot be verified, refusing to delete it: %w", name, fileName, err)
		}
		if exists && SameMemoryName(m.Name, name) {
			targets[fileName] = true
		}
	}
	matches, err := s.scanByNameLocked(name)
	if err != nil {
		return err
	}
	for _, match := range matches {
		targets[match.fileName] = true
	}
	for fileName := range targets {
		err := os.Remove(filepath.Join(s.memoriesDir, fileName))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("memory: delete typed memory %q: %w", name, err)
		}
	}
	return nil
}

// MarkStale records that a typed memory's references no longer exist
// in the current tree (drift verification). The memory is kept, with
// `stale: true` in its frontmatter, so the staleness is visible in
// listings until the user forgets it; recall never re-surfaces it.
// Marking a memory that does not exist is a no-op, not an error.
func (s *TypedStore) MarkStale(name string) error {
	m, found, err := s.Load(name)
	if err != nil {
		return err
	}
	if !found || m.Stale {
		return nil
	}
	m.Stale = true
	return s.Save(m)
}

// List returns all typed memories sorted by name. A corrupt file is
// an error, not silently skipped — a bad memory file must be noticed,
// not hidden.
func (s *TypedStore) List() ([]TypedMemory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := s.listEntriesLocked()
	if err != nil {
		return nil, err
	}
	if err := checkTypedAggregate(entries); err != nil {
		return nil, err
	}
	out := make([]TypedMemory, 0, len(entries))
	for _, e := range entries {
		data, err := readMemoryFileBounded(filepath.Join(s.memoriesDir, e.Name()), maxTypedMemoryBytes)
		if err != nil {
			return nil, fmt.Errorf("memory: read typed memory %q: %w", e.Name(), err)
		}
		m, err := ParseTypedMemory(data)
		if err != nil {
			return nil, fmt.Errorf("memory: parse typed memory %q: %w", e.Name(), err)
		}
		if info, err := e.Info(); err == nil {
			m.UpdatedAt = info.ModTime().UTC()
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Headers returns the recall manifest: one header per typed memory
// (name, description, type, file, mtime), newest first, capped at
// MaxMemoryFiles. This is what recall v2 scans before selecting
// memories to load — bodies are only read for the selected few.
func (s *TypedStore) Headers() ([]MemoryHeader, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := s.listEntriesLocked()
	if err != nil {
		return nil, err
	}
	// Newest first.
	type entryInfo struct {
		entry os.DirEntry
		info  os.FileInfo
	}
	pairs := make([]entryInfo, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return nil, fmt.Errorf("memory: stat typed memory %q: %w", e.Name(), err)
		}
		pairs = append(pairs, entryInfo{entry: e, info: info})
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].info.ModTime().After(pairs[j].info.ModTime())
	})
	if len(pairs) > MaxMemoryFiles {
		pairs = pairs[:MaxMemoryFiles]
	}
	out := make([]MemoryHeader, 0, len(pairs))
	for _, p := range pairs {
		e := p.entry
		data, err := readMemoryFileBounded(filepath.Join(s.memoriesDir, e.Name()), maxTypedMemoryBytes)
		if err != nil {
			return nil, fmt.Errorf("memory: read typed memory %q: %w", e.Name(), err)
		}
		m, err := ParseTypedMemory(data)
		if err != nil {
			return nil, fmt.Errorf("memory: parse typed memory %q: %w", e.Name(), err)
		}
		out = append(out, MemoryHeader{
			Name:        m.Name,
			Description: m.Description,
			Type:        m.Type,
			FileName:    e.Name(),
			UpdatedAt:   p.info.ModTime().UTC(),
		})
	}
	return out, nil
}

// listEntriesLocked returns the *.md files in the memories directory.
// Callers must hold s.mu (read or write).
//
// typedlink1332: symlinked *.md entries are skipped. DirEntry.IsDir
// is false for a symlink to a file, so a planted link passed the
// filter and List/Headers/Footprint/scanExistingLocked read through
// it, pulling an outside .md into typed recall (the dir itself was
// already guarded by checkMemoriesDir). Enumeration therefore only
// ever yields real entries inside the memories dir; a symlinked
// ancestor above the dir is still allowed, and explicit Load(name)
// keeps its pinned symlink-follow semantics
// (TestStatecap16TypedSymlinkPinned). Residual: a real file swapped
// for a symlink between this ReadDir and a consumer's path read
// would still be followed — closing that needs root-bound reads in
// every consumer, left for reviewer decision.
func (s *TypedStore) listEntriesLocked() ([]os.DirEntry, error) {
	if err := checkMemoriesDir(s.memoriesDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.memoriesDir)
	if err != nil {
		return nil, fmt.Errorf("memory: list memories dir %q: %w", s.memoriesDir, err)
	}
	out := entries[:0]
	for _, e := range entries {
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// writeFileLocked atomically writes data as fileName inside the
// memories directory: temp file (0600) + fsync + rename + directory
// fsync, mirroring FileStore.saveLocked. Callers must hold s.mu (write).
func (s *TypedStore) writeFileLocked(fileName string, data []byte) error {
	// F10: the write cap matches the read cap, frontmatter
	// header included. An over-cap file would be accepted here
	// and refused by every later Load/List/Headers, so reject
	// before touching the previous good file.
	if len(data) > maxTypedMemoryBytes {
		return fmt.Errorf("memory: typed memory %q encoded %d bytes over %d byte cap; refusing to write (previous file preserved)", fileName, len(data), maxTypedMemoryBytes)
	}
	if err := checkMemoriesDir(s.memoriesDir); err != nil {
		return err
	}
	// typedsave1279: write through os.OpenRoot so a dir swapped
	// for a symlink after the Lstat check cannot make the
	// temp+rename land outside the intended dir. Rename replaces
	// a symlinked target file itself, never follows it.
	root, err := os.OpenRoot(s.memoriesDir)
	if err != nil {
		return fmt.Errorf("memory: open memories dir %q: %w", s.memoriesDir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("memory: temp file suffix: %w", err)
		}
		tmpName = ".memory-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("memory: create temp file: %w", err)
		}
	}
	if tmp == nil {
		return errors.New("memory: create temp file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("memory: chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("memory: write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("memory: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("memory: close temp file: %w", err)
	}
	if err := root.Rename(tmpName, fileName); err != nil {
		return fmt.Errorf("memory: rename temp file to %q: %w", fileName, err)
	}
	if err := syncDir(s.memoriesDir); err != nil {
		return fmt.Errorf("memory: sync memories dir %q: %w", s.memoriesDir, err)
	}
	return nil
}

// ParseTypedMemory parses a typed memory file's contents: a
// frontmatter block delimited by "---" lines, then the body. The
// frontmatter must contain name, description and type; type must be
// one of the four known types. The body must be non-empty.
func ParseTypedMemory(data []byte) (TypedMemory, error) {
	text := string(data)
	lines := strings.Split(text, "\n")
	if len(lines) < 3 || strings.TrimSpace(lines[0]) != "---" {
		return TypedMemory{}, errors.New("memory: typed memory must start with a frontmatter block delimited by ---")
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return TypedMemory{}, errors.New("memory: frontmatter block is not closed with ---")
	}
	fields := make(map[string]string)
	for _, line := range lines[1:end] {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return TypedMemory{}, fmt.Errorf("memory: malformed frontmatter line %q (want key: value)", line)
		}
		key = strings.TrimSpace(strings.ToLower(key))
		if key == "" {
			return TypedMemory{}, fmt.Errorf("memory: malformed frontmatter line %q (empty key)", line)
		}
		// A repeated key is the frontmatter-injection shape (a
		// smuggled second type:/provenance: line rewriting the
		// first). It is corrupt, never "later key wins".
		if _, dup := fields[key]; dup {
			return TypedMemory{}, fmt.Errorf("memory: duplicate frontmatter key %q", key)
		}
		fields[key] = unquote(strings.TrimSpace(value))
	}
	var m TypedMemory
	var ok bool
	if m.Name, ok = fields["name"]; !ok || strings.TrimSpace(m.Name) == "" {
		return TypedMemory{}, errors.New("memory: frontmatter is missing a non-empty name")
	}
	if m.Description, ok = fields["description"]; !ok || strings.TrimSpace(m.Description) == "" {
		return TypedMemory{}, errors.New("memory: frontmatter is missing a non-empty description")
	}
	typeStr, ok := fields["type"]
	if !ok || strings.TrimSpace(typeStr) == "" {
		return TypedMemory{}, errors.New("memory: frontmatter is missing a non-empty type")
	}
	t, err := ParseMemoryType(typeStr)
	if err != nil {
		return TypedMemory{}, err
	}
	m.Type = t
	if v, ok := fields["stale"]; ok {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			m.Stale = true
		case "false":
			// Explicitly not stale; the zero value already says so.
		default:
			return TypedMemory{}, fmt.Errorf("memory: frontmatter stale value %q is not true or false", v)
		}
	}
	if v, ok := fields["provenance"]; ok {
		p, err := ParseMemoryProvenance(v)
		if err != nil {
			return TypedMemory{}, err
		}
		m.Provenance = p
	}
	if v, ok := fields["source"]; ok {
		m.Source = strings.TrimSpace(v)
	}
	if v, ok := fields["confidence"]; ok {
		c, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		// ParseFloat accepts "NaN" with no error and NaN fails
		// both range comparisons — reject it explicitly, as
		// origin does for coordinates.
		if err != nil || math.IsNaN(c) || c < 0 || c > 1 {
			return TypedMemory{}, fmt.Errorf("memory: frontmatter confidence value %q is not a number in [0,1]", v)
		}
		m.Confidence = c
	}
	if v, ok := fields["hash"]; ok {
		m.ContentHash = strings.TrimSpace(v)
	}
	body := strings.Trim(strings.Join(lines[end+1:], "\n"), "\n")
	// Keep the body's internal blank lines; only the surrounding
	// newlines are trimmed. A body that is only whitespace is empty.
	if strings.TrimSpace(body) == "" {
		return TypedMemory{}, ErrEmptyMemoryBody
	}
	m.Body = body
	return m, nil
}

// MarshalTypedMemory renders a memory as file contents: frontmatter
// followed by the body. The result round-trips through
// ParseTypedMemory.
func MarshalTypedMemory(m TypedMemory) ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "name: %s\n", quoteValue(strings.TrimSpace(m.Name)))
	fmt.Fprintf(&b, "description: %s\n", quoteValue(strings.TrimSpace(m.Description)))
	fmt.Fprintf(&b, "type: %s\n", string(m.Type))
	if m.Provenance != "" {
		fmt.Fprintf(&b, "provenance: %s\n", string(m.Provenance))
	}
	if strings.TrimSpace(m.Source) != "" {
		fmt.Fprintf(&b, "source: %s\n", quoteValue(strings.TrimSpace(m.Source)))
	}
	if m.Confidence > 0 {
		fmt.Fprintf(&b, "confidence: %.2f\n", m.Confidence)
	}
	if strings.TrimSpace(m.ContentHash) != "" {
		fmt.Fprintf(&b, "hash: %s\n", quoteValue(strings.TrimSpace(m.ContentHash)))
	}
	if m.Stale {
		b.WriteString("stale: true\n")
	}
	b.WriteString("---\n")
	b.WriteString(strings.Trim(m.Body, "\n"))
	b.WriteString("\n")
	return []byte(b.String()), nil
}

// quoteValue quotes a frontmatter value when it contains characters
// that would confuse the simple key: value parser (a colon, a leading
// or trailing space, or a '#'), escaping backslashes and double
// quotes. Newlines, carriage returns and tabs are always escaped
// (\n, \r, \t) inside quotes, so no field value — name, description,
// source, hash — can break out of its line and forge frontmatter
// such as a fake type:/provenance: (M-D3 review F1). Plain values
// stay unquoted for readability.
func quoteValue(v string) string {
	if strings.ContainsAny(v, ":#\"\\\n\r\t") || strings.HasPrefix(v, " ") || strings.HasSuffix(v, " ") {
		r := strings.NewReplacer(
			"\\", "\\\\",
			"\"", "\\\"",
			"\n", "\\n",
			"\r", "\\r",
			"\t", "\\t",
		)
		return "\"" + r.Replace(v) + "\""
	}
	return v
}

// unquote removes one layer of matching single or double quotes from a
// frontmatter value, unescaping \\, \", \n, \r and \t inside double
// quotes (the inverse of quoteValue).
func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		inner := v[1 : len(v)-1]
		var b strings.Builder
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				switch inner[i+1] {
				case '\\':
					b.WriteByte('\\')
				case '"':
					b.WriteByte('"')
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				default:
					b.WriteByte(inner[i])
					b.WriteByte(inner[i+1])
				}
				i++
				continue
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return v[1 : len(v)-1]
	}
	return v
}

// chmodPlainDirNoFollow chmods a plain directory via a
// NOFOLLOW non-blocking fd (statecap28 r277); a symlink/FIFO
// plant is refused, never followed.
func chmodPlainDirNoFollow(dir string, perm os.FileMode) error {
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}
