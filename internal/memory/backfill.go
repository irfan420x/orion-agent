// Package memory — typed-memory backfill (M-D3, P2-12).
//
// Root cause this fixes: the typed store stayed empty live because
// its only automatic producer was startup MigrateFacts over the v1
// JSON facts, and the one fact the agent loop actually writes — the
// long, accumulating "conversation-summary" — was gate-skipped WHOLE
// whenever any sentence in it matched a derivable-content pattern
// (near-certain for a development summary). Session extraction, the
// ongoing producer, wrote only session-memory.md and was never
// promoted into typed memories. The migration result was also
// discarded silently, so created=0 was invisible.
//
// Backfill is the complete, idempotent promotion path from both
// existing sources:
//
//   - v1 facts (memory.json, read-only — the file is never written):
//     one typed memory per fact; the conversation-summary fact is
//     split into its dated sections, one memory each, and the
//     what-not-to-save gate filters derivable SENTENCES instead of
//     discarding the whole value.
//   - session-extraction logs (session-memory.md): one typed memory
//     per dated entry.
//
// Every created memory carries provenance, a precise source
// reference, a source-based confidence prior, and a content hash.
// Dedup is by name identity + content hash (across sources and
// against legacy files without a hash), so re-runs create nothing
// and a slug collision between different names keeps both facts
// instead of silently dropping one (F07: কাল/কুল are distinct
// memories, and a legacy mark-stripped file already holding one
// of them is recognised by its stored name, never duplicated). Secrets are redacted before
// anything is written. Malformed entries (header-only sections,
// unparseable existing files) are counted and skipped, never fatal
// and never overwritten. DryRun reports exactly what would happen
// and writes no memory files (opening the stores may still create
// the empty data/memories directories).
package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/irfan/orion/internal/security"
)

// Confidence priors by source. These are ranking hints recorded at
// backfill time, not measured probabilities: an explicitly stored
// fact outranks a model-written extraction entry, which outranks a
// section of an accumulated compaction summary.
const (
	confidenceV1Fact    = 0.9
	confidenceSession   = 0.7
	confidenceSummary   = 0.6
	sessionBackfillNote = "Backfilled from session extraction."
)

// BackfillOptions selects the backfill sources. Facts may be nil
// (session-only backfill); SessionPaths lists session-memory.md
// files to promote (missing files are fine — extraction may never
// have run). DryRun computes the report without writing any memory
// files.
type BackfillOptions struct {
	Facts        *FileStore
	SessionPaths []string
	DryRun       bool
}

// BackfillReport counts what one Backfill run did (or, in DryRun,
// would do). Names lists the created memories in source order.
//
// Count semantics (per run): every candidate ends in exactly one of
// Created, Duplicate, Skipped or (structurally invalid) Malformed.
// Redacted is a subset of Created
// (created memories whose text had a secret redacted), so an
// idempotent re-run reports Created=0 and Redacted=0. Malformed
// counts malformed source entries plus unparseable existing files
// encountered this run — it is not a change count and repeats on
// every run until the broken entry/file is fixed or removed, so a
// steady-state startup log can show malformed>0 indefinitely while
// created stays 0.
type BackfillReport struct {
	Created   int
	Skipped   int // empty, gate-filtered to nothing, or blocked by a malformed same-slug file
	Duplicate int // already present (name identity + content hash match)
	Redacted  int // subset of Created: text had a secret redacted before write
	Malformed int // malformed source entries / unparseable existing files encountered (repeats until fixed)
	Names     []string
	DryRun    bool
}

// backfillCandidate is one promotable entry from any source.
type backfillCandidate struct {
	name       string
	body       string
	source     string
	note       string
	provenance MemoryProvenance
	confidence float64
}

// Backfill promotes v1 facts and session-extraction entries into
// typed memories. It never writes the v1 store or the session logs.
// A real I/O failure writing a memory is returned with the partial
// report; malformed entries are counted, never fatal.
func (s *TypedStore) Backfill(opts BackfillOptions) (BackfillReport, error) {
	report := BackfillReport{DryRun: opts.DryRun}
	candidates, malformed, err := collectCandidates(opts)
	report.Malformed += malformed
	if err != nil {
		return report, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	existing, err := s.scanExistingLocked()
	if err != nil {
		return report, err
	}
	report.Malformed += existing.malformedCount

	for _, c := range candidates {
		if err := s.backfillOneLocked(c, existing, &report); err != nil {
			return report, err
		}
	}
	return report, nil
}

// collectCandidates reads the sources (outside the typed-store lock)
// and returns promotable entries plus a malformed count.
func collectCandidates(opts BackfillOptions) ([]backfillCandidate, int, error) {
	var out []backfillCandidate
	malformed := 0
	if opts.Facts != nil {
		facts, err := opts.Facts.ListFacts()
		if err != nil {
			return nil, 0, fmt.Errorf("memory: backfill: list JSON facts: %w", err)
		}
		for _, f := range facts {
			cs, bad := factCandidates(f)
			out = append(out, cs...)
			malformed += bad
		}
	}
	for _, path := range opts.SessionPaths {
		data, err := readMemoryFileBounded(path, maxSessionMemoryReadBytes)
		if errors.Is(err, os.ErrNotExist) {
			continue // extraction never ran; nothing to promote
		}
		if err != nil {
			// An unreadable session log must not fail startup
			// backfill; count it and move on.
			malformed++
			continue
		}
		cs, bad := sessionCandidates(path, string(data))
		out = append(out, cs...)
		malformed += bad
	}
	return out, malformed, nil
}

// factCandidates converts one v1 fact. The conversation-summary fact
// becomes one candidate per dated section (a headerless summary —
// manual /compress — stays a single candidate under its own name);
// every other fact is a single candidate named by its key. An empty
// value yields no candidate (the caller counts it via a sentinel:
// see below).
func factCandidates(f Fact) ([]backfillCandidate, int) {
	if strings.TrimSpace(f.Value) == "" {
		return []backfillCandidate{{name: f.Key, body: ""}}, 0
	}
	if f.Key != summaryFactKey {
		return []backfillCandidate{{
			name:       f.Key,
			body:       f.Value,
			source:     "v1-migration:memory.json#" + f.Key,
			note:       migrationNote,
			provenance: ProvenanceMigrated,
			confidence: confidenceV1Fact,
		}}, 0
	}
	sections := splitDatedSections(f.Value)
	if len(sections) == 1 && sections[0].header == "" {
		return []backfillCandidate{{
			name:       f.Key,
			body:       f.Value,
			source:     "v1-migration:memory.json#" + f.Key,
			note:       migrationNote,
			provenance: ProvenanceMigrated,
			confidence: confidenceSummary,
		}}, 0
	}
	var out []backfillCandidate
	malformed := 0
	for _, sec := range sections {
		if strings.TrimSpace(sec.body) == "" {
			malformed++
			continue
		}
		name := "conversation summary " + sec.header
		ref := sec.header
		if sec.header == "" {
			name = "conversation summary " + contentHash(sec.body)[:8]
			ref = contentHash(sec.body)[:8]
		}
		out = append(out, backfillCandidate{
			name:       name,
			body:       sec.body,
			source:     "v1-migration:memory.json#" + f.Key + "@" + ref,
			note:       migrationNote,
			provenance: ProvenanceMigrated,
			confidence: confidenceSummary,
		})
	}
	return out, malformed
}

// sessionCandidates converts one session-memory.md into candidates,
// one per dated entry. Header-only entries are malformed.
//
// A per-chat log (<data>/chats/<chat-id>/session-memory.md, promoted
// only via the owner's --include-chat-sessions) gets a hashed chat
// label in both name and source — "session <ts> chat-<hash8>" /
// "session-extraction:chats/chat-<hash8>/session-memory.md@<ts>" —
// so entries from different chats at the same timestamp stay
// distinct memories with honest provenance, without leaking the raw
// chat id into the shared typed store. The global log keeps its
// plain name/source.
func sessionCandidates(path, content string) ([]backfillCandidate, int) {
	chatLabel := ""
	sourcePrefix := "session-extraction:" + filepath.Base(path)
	if dir := filepath.Dir(path); filepath.Base(filepath.Dir(dir)) == "chats" {
		chatLabel = "chat-" + contentHash(filepath.Base(dir))[:8]
		sourcePrefix = "session-extraction:chats/" + chatLabel + "/" + filepath.Base(path)
	}
	var out []backfillCandidate
	malformed := 0
	for _, sec := range splitDatedSections(content) {
		if strings.TrimSpace(sec.body) == "" {
			if sec.header != "" || strings.TrimSpace(content) != "" {
				malformed++
			}
			continue
		}
		name := "session " + sec.header
		ref := sec.header
		if sec.header == "" {
			name = "session " + contentHash(sec.body)[:8]
			ref = contentHash(sec.body)[:8]
		}
		if chatLabel != "" {
			name += " " + chatLabel
		}
		out = append(out, backfillCandidate{
			name:       name,
			body:       sec.body,
			source:     sourcePrefix + "@" + ref,
			note:       sessionBackfillNote,
			provenance: ProvenanceModelDerived,
			confidence: confidenceSession,
		})
	}
	return out, malformed
}

// summaryFactKey is the v1 fact holding accumulated compaction
// summaries (see internal/core/compact.go appendSummaryFact).
const summaryFactKey = "conversation-summary"

// datedSection is one "## <timestamp>" section of a summary fact or
// session log. header is the timestamp text ("" for preamble text
// before the first dated header).
type datedSection struct {
	header string
	body   string
}

// splitDatedSections splits content on "## YYYY-MM-DD HH:MM:SS UTC"
// header lines only — a "## Decisions" heading inside an entry is
// content, not a section boundary.
func splitDatedSections(content string) []datedSection {
	var sections []datedSection
	cur := datedSection{}
	var body strings.Builder
	flush := func() {
		cur.body = strings.TrimSpace(body.String())
		sections = append(sections, cur)
		body.Reset()
	}
	for _, line := range strings.Split(content, "\n") {
		if ts, ok := datedHeader(line); ok {
			flush()
			cur = datedSection{header: ts}
			continue
		}
		body.WriteString(line)
		body.WriteString("\n")
	}
	flush()
	// Drop a leading empty preamble (content starting with a header).
	if len(sections) > 1 && sections[0].header == "" && sections[0].body == "" {
		sections = sections[1:]
	}
	return sections
}

func datedHeader(line string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "## ")
	if !ok {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	if _, err := time.Parse("2006-01-02 15:04:05 UTC", rest); err != nil {
		return "", false
	}
	return rest, true
}

// existingIndex is the dedup view of the memories directory.
type existingIndex struct {
	byHash         map[string]bool   // dedupKey(name identity, content hash) already present
	byName         map[string]string // name identity -> file name holding it
	byFile         map[string]string // parseable file name -> memory name
	malformed      map[string]bool   // file names present but unparseable
	malformedCount int
}

// dedupKey scopes a content hash by name identity: distinct
// memories that happen to share a value (or merely a slug) are
// both kept, while the same entry arriving from another source
// under the same name still dedups.
func dedupKey(identity, hash string) string { return identity + "\x00" + hash }

// scanExistingLocked indexes current typed files by content hash.
// Unparseable files are counted and remembered so backfill never
// overwrites them; they are not fatal. Callers must hold s.mu.
func (s *TypedStore) scanExistingLocked() (*existingIndex, error) {
	entries, err := s.listEntriesLocked()
	if err != nil {
		return nil, err
	}
	if err := checkTypedAggregate(entries); err != nil {
		return nil, err
	}
	idx := &existingIndex{
		byHash:    map[string]bool{},
		byName:    map[string]string{},
		byFile:    map[string]string{},
		malformed: map[string]bool{},
	}
	for _, e := range entries {
		data, err := readMemoryFileBounded(filepath.Join(s.memoriesDir, e.Name()), maxTypedMemoryBytes)
		if err != nil {
			idx.malformed[e.Name()] = true
			idx.malformedCount++
			continue
		}
		m, err := ParseTypedMemory(data)
		if err != nil {
			idx.malformed[e.Name()] = true
			idx.malformedCount++
			continue
		}
		idx.byFile[e.Name()] = m.Name
		identity := MemoryIdentityKey(m.Name)
		if _, ok := idx.byName[identity]; !ok {
			idx.byName[identity] = e.Name()
		}
		if m.ContentHash != "" {
			idx.byHash[dedupKey(identity, m.ContentHash)] = true
		}
		// Legacy/hand-written files carry no hash: index the
		// normalised body (provenance note stripped) so a
		// re-backfill of the same content still dedups.
		idx.byHash[dedupKey(identity, contentHash(stripBackfillNote(m.Body)))] = true
	}
	return idx, nil
}

// backfillOneLocked processes one candidate. Callers must hold s.mu.
func (s *TypedStore) backfillOneLocked(c backfillCandidate, idx *existingIndex, report *BackfillReport) error {
	name := sanitizeSingleLine(c.name)
	// The source ref is built from the raw fact key, so sanitize it
	// exactly like the name: a newline-bearing key must never inject
	// frontmatter lines and forge type/provenance (review F1; the
	// marshal layer escapes newlines too, as defence in depth).
	source := sanitizeSingleLine(c.source)
	body := strings.TrimSpace(c.body)
	if body == "" {
		report.Skipped++
		return nil
	}
	// Redact before anything is derived or written: description,
	// hash and file content all come from the redacted text.
	redactedName := security.RedactSecrets(name)
	redactedBody := security.RedactSecrets(body)
	redactedSource := security.RedactSecrets(source)
	redacted := redactedName != name || redactedBody != body || redactedSource != source
	name, body = redactedName, redactedBody
	if strings.TrimSpace(body) == "" || body == security.Redacted {
		report.Skipped++
		return nil
	}
	// Gate: keep the verbatim body when it passes; when it fails,
	// drop only the derivable sentences (the whole-value skip is
	// what left the live store empty).
	if !Gate(body).Save {
		kept, ok := FilterExplicitSave(body)
		if !ok {
			report.Skipped++
			return nil
		}
		body = kept
	}
	hash := contentHash(body)
	slug := Slugify(name)
	identity := MemoryIdentityKey(name)
	if idx.byHash[dedupKey(identity, hash)] {
		report.Duplicate++
		return nil
	}
	if _, ok := idx.byName[identity]; ok {
		// Same memory already stored — at its slug file, a
		// legacy-slug file, or a collision alternate — possibly
		// hand-edited since it was migrated: the existing file
		// wins, never overwritten and never duplicated under a
		// second file ID.
		report.Duplicate++
		return nil
	}
	fileName := slug + ".md"
	if idx.malformed[fileName] {
		// Never overwrite a file we cannot parse. The file itself
		// was counted once as Malformed by the scan; the blocked
		// candidate counts as Skipped so candidate counts reconcile.
		report.Skipped++
		return nil
	}
	if _, ok := idx.byFile[fileName]; ok {
		// Slug collision between different memories: keep both
		// instead of silently dropping one fact. The alternate
		// file ID is keyed by the name identity, so it is stable
		// across content changes; Load/Delete find it by the
		// stored name.
		fileName = slug + "-" + contentHash(identity)[:8] + ".md"
		if idx.malformed[fileName] {
			report.Skipped++ // file counted as Malformed by the scan
			return nil
		}
		if _, ok := idx.byFile[fileName]; ok {
			report.Skipped++
			return nil
		}
	}
	m := TypedMemory{
		Name:        name,
		Description: migrateDescription(body),
		Type:        TypeProject,
		Body:        body + "\n\n_" + c.note + "_\n",
		Provenance:  c.provenance,
		Source:      redactedSource,
		Confidence:  c.confidence,
		ContentHash: hash,
	}
	if err := m.Validate(); err != nil {
		report.Malformed++
		return nil
	}
	if !report.DryRun {
		data, err := MarshalTypedMemory(m)
		if err != nil {
			return fmt.Errorf("memory: backfill: marshal %q: %w", name, err)
		}
		if err := s.writeFileLocked(fileName, data); err != nil {
			return fmt.Errorf("memory: backfill: write %q: %w", name, err)
		}
	}
	// Record planned/created state so within-run duplicates and
	// dry-run counts match a real run.
	idx.byHash[dedupKey(identity, hash)] = true
	idx.byName[identity] = fileName
	idx.byFile[fileName] = name
	report.Created++
	if redacted {
		// Counted only on create, so idempotent re-runs (where the
		// candidate is a Duplicate) report redacted=0.
		report.Redacted++
	}
	report.Names = append(report.Names, name)
	return nil
}

// contentHash is the dedup hash: SHA-256 of whitespace-normalised
// text, so re-wrapped copies of the same content still dedup.
func contentHash(s string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(s), " ")))
	return hex.EncodeToString(sum[:])
}

// stripBackfillNote removes a trailing provenance note line so a
// legacy migrated file hashes like its source candidate.
func stripBackfillNote(body string) string {
	trimmed := strings.TrimSpace(body)
	for _, note := range []string{migrationNote, sessionBackfillNote} {
		if strings.HasSuffix(trimmed, "_"+note+"_") {
			return strings.TrimSpace(strings.TrimSuffix(trimmed, "_"+note+"_"))
		}
	}
	return trimmed
}

// sanitizeSingleLine collapses whitespace (including newlines) so a
// fact key — in a candidate name or source ref — can never break
// frontmatter.
func sanitizeSingleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
