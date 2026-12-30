package skills

// Skill lifecycle stats (M-I4): per-skill usage counters, stale
// flagging, and the report the owner reads before approving a
// prune/improve proposal (internal/review). Skill count is not
// the metric; hit rate is — in how many of the turns that listed
// a skill was it actually invoked.
//
// HONEST SIGNALS. What Orion can actually observe today:
//   - Listed: the skill was named in the system-prompt catalogue
//     for a turn (core.skillSection, once per turn).
//   - Invoked / InvokeFailed: the model called the skill tool
//     and the skill activated, or the call failed (unknown name —
//     a real signal the catalogue description misled the model).
//   - InvokeTurns: listed turns with at least one invoke — the
//     hit-rate numerator. Invoked alone is not: re-invoking in
//     one turn would push invoked/listed past 100%.
//   - Ended: the model explicitly ended the active skill.
//   - ToolCalls / ToolErrors: tools executed while the skill was
//     active, and how many of them errored.
//   - Blocked: tool calls refused by the skill's ## Tools list.
//
// What does NOT exist: a task-success signal. Nothing in the turn
// loop knows whether the skill's workflow achieved the user's
// goal, so no counter here claims success. ToolErrors while
// active is a friction proxy, labelled as such everywhere it is
// rendered — never as a success/failure rate for the skill.
//
// Stats never write skills. Pruning/improving happens only via
// owner-approved review proposals (internal/review lifecycle).
//
// Two budgets, because InvokeFailed names are model-supplied
// text: real entries (listed/invoked/ended/tool activity — names
// from the registry) get maxStatsEntries; ghost entries (only
// failed invokes of names that do not exist) get a separate,
// smaller maxGhostEntries with lowest-value eviction. A model
// inventing endless ghost names can therefore never blind the
// stats for real skills, and a real skill dropped at its own cap
// is a loud error, never silence.
//
// Cross-process: oriond and a CLI App each hold a store on the
// same file. Persist takes an flock on <path>.lock (the audit-log
// pattern) and merge-on-saves: disk counters plus this process's
// deltas since its last sync, so neither side clobbers the
// other's increments. Snapshot merges on read the same way.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/irfan/orion/internal/filelock"
)

// maxStatsEntries bounds real (registry-named) entries.
const maxStatsEntries = 500

// maxGhostEntries bounds ghost entries (failed invokes of
// unknown, model-supplied names) separately, so ghosts can
// never consume the real budget. Excess ghosts evict the
// lowest-value ghost (fewest failed invokes, then oldest).
const maxGhostEntries = 100

// maxStatsNameRunes bounds one recorded name.
const maxStatsNameRunes = 128

// maxStatsCounter clamps counters loaded from disk: a
// hand-edited file must not load negative or overflow-scale
// values into the stale/improve math.
const maxStatsCounter = 1_000_000_000_000

// toolCallPersistInterval debounces persistence of the
// model-paced counters (ToolCalls/ToolErrors, Blocked,
// InvokeFailed): they mark the store dirty and flush at most
// this often (the next Listed/Invoke/End record, or an explicit
// Flush — wired into App.Close — persists them sooner). Losing
// a few seconds of these counts in a crash is acceptable;
// fsyncing per model-paced event is not.
const toolCallPersistInterval = 2 * time.Second

// SkillStats is one skill's lifecycle counters.
type SkillStats struct {
	Name string `json:"name"`
	// Listed counts turns whose catalogue named the skill.
	Listed int64 `json:"listed"`
	// Invoked counts every successful invoke call.
	Invoked int64 `json:"invoked"`
	// InvokeTurns counts listed turns with at least one invoke.
	InvokeTurns  int64 `json:"invoke_turns"`
	InvokeFailed int64 `json:"invoke_failed"`
	Ended        int64 `json:"ended"`
	ToolCalls    int64 `json:"tool_calls"`
	ToolErrors   int64 `json:"tool_errors"`
	Blocked      int64 `json:"blocked"`
	// FirstSeen is when any counter first created the entry —
	// including a failed invoke of a name that did not exist
	// yet. It is NOT evidence of how long the skill has been
	// listed; FirstListed is.
	FirstSeen   time.Time `json:"first_seen"`
	FirstListed time.Time `json:"first_listed,omitempty"`
	LastListed  time.Time `json:"last_listed,omitempty"`
	LastInvoked time.Time `json:"last_invoked,omitempty"`
}

// HitRate is invoke-turns/listed-turns — the lifecycle metric,
// in [0,1] by construction (capped defensively for hand-edited
// or legacy counters). ok=false when the skill was never listed
// (no denominator, no invented rate).
func (s SkillStats) HitRate() (float64, bool) {
	if s.Listed <= 0 {
		return 0, false
	}
	r := float64(s.InvokeTurns) / float64(s.Listed)
	if r > 1 {
		r = 1
	}
	if r < 0 {
		r = 0
	}
	return r, true
}

// isGhostEntry reports whether the entry is only failed invokes
// of an unknown name — no registry-sourced activity at all.
func isGhostEntry(st *SkillStats) bool {
	return st.Listed == 0 && st.Invoked == 0 && st.Ended == 0 &&
		st.ToolCalls == 0 && st.Blocked == 0
}

type statsFile struct {
	Version int                    `json:"version"`
	Skills  map[string]*SkillStats `json:"skills"`
}

// StatsStore persists SkillStats to one JSON file (0600, atomic
// temp+fsync+rename+dir-sync, matching the review store). It is
// safe for concurrent use; per-chat agents share one store, and
// separate processes merge on save under an flock (see package
// comment).
type StatsStore struct {
	mu     sync.Mutex
	path   string
	skills map[string]*SkillStats
	// base is the on-disk state as of the last load/merge/persist;
	// persist applies (skills - base) deltas onto the current
	// disk state instead of overwriting it.
	base        map[string]SkillStats
	now         func() time.Time
	dirty       bool
	lastPersist time.Time
	// listedThisTurn / invokeCountedThisTurn scope InvokeTurns
	// to the current turn (one RecordListed call = one turn).
	listedThisTurn        map[string]bool
	invokeCountedThisTurn map[string]bool
}

// OpenStatsStore loads the stats file at path (a missing file is
// an empty store). A corrupt file is an error, never a silent
// reset: the caller logs it and runs without stats rather than
// destroying the owner's history.
func OpenStatsStore(path string) (*StatsStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("skills: stats path must not be empty")
	}
	loaded, err := loadStatsFile(path)
	if err != nil {
		return nil, err
	}
	s := &StatsStore{
		path: path, skills: loaded, now: time.Now,
		base: copyStatsMap(loaded),
	}
	return s, nil
}

const maxStatsFileBytes = 2 << 20

// Bounded state-file read (statecap12 r260): plain os.ReadFile
// blocked forever on a FIFO at the stats path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate).
// Symlink-to-regular preserved (follow variant, statecap3/6/7
// policy; local helper until internal/statefile promotes).
func readStatsFileBounded(path string, capBytes int64) ([]byte, error) {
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

// checkStatsDir refuses a symlinked or non-directory stats dir
// (statssave1297): MkdirAll no-ops on a planted symlink and every
// path-based load/lock/temp+rename leg then resolves into the
// link target, outside the intended dir. Only the final component
// is checked — symlinked ancestors (including above the data dir)
// keep working. An absent dir is allowed only where the caller
// preserves missing-file semantics or is about to create it.
func checkStatsDir(dir string, allowAbsent bool) error {
	info, err := os.Lstat(filepath.Clean(dir))
	if err != nil {
		if allowAbsent && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("skills: stat stats dir %q: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("skills: stats dir %q is a symlink; refusing to follow it", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("skills: stats dir %q is not a directory; refusing", dir)
	}
	return nil
}

// loadStatsFile reads and sanitises the stats file. A missing
// file is an empty map. Counters are clamped, legacy entries
// (pre-InvokeTurns) seed InvokeTurns = min(Invoked, Listed) — a
// bounded reconstruction, never over 100% — and entry counts are
// bounded to the two budgets (a hand-edited file cannot load
// unbounded state).
func loadStatsFile(path string) (map[string]*SkillStats, error) {
	out := map[string]*SkillStats{}
	if err := checkStatsDir(filepath.Dir(path), true); err != nil {
		return nil, err
	}
	data, err := readStatsFileBounded(path, maxStatsFileBytes)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("skills: read stats %q: %w", path, err)
	}
	var f statsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("skills: stats %q is corrupt (refusing to reset it): %w", path, err)
	}
	if f.Version != 1 {
		return nil, fmt.Errorf("skills: stats %q has unsupported version %d", path, f.Version)
	}
	for name, st := range f.Skills {
		if st == nil || !validStatsName(name) {
			continue
		}
		st.Name = name
		sanitizeStats(st)
		out[name] = st
	}
	boundLoadedEntries(out)
	return out, nil
}

func clampCounter(v int64) int64 {
	if v < 0 {
		return 0
	}
	if v > maxStatsCounter {
		return maxStatsCounter
	}
	return v
}

func sanitizeStats(st *SkillStats) {
	st.Listed = clampCounter(st.Listed)
	st.Invoked = clampCounter(st.Invoked)
	st.InvokeTurns = clampCounter(st.InvokeTurns)
	st.InvokeFailed = clampCounter(st.InvokeFailed)
	st.Ended = clampCounter(st.Ended)
	st.ToolCalls = clampCounter(st.ToolCalls)
	st.ToolErrors = clampCounter(st.ToolErrors)
	st.Blocked = clampCounter(st.Blocked)
	if st.InvokeTurns == 0 && st.Invoked > 0 {
		// Legacy entry from before InvokeTurns existed.
		st.InvokeTurns = st.Invoked
		if st.InvokeTurns > st.Listed {
			st.InvokeTurns = st.Listed
		}
	}
	if st.Listed > 0 && st.InvokeTurns > st.Listed {
		st.InvokeTurns = st.Listed
	}
}

// boundLoadedEntries enforces the two budgets on a loaded map:
// excess ghosts evict lowest-value first; excess real entries
// (only possible from a hand-edited file — creation is capped)
// keep the most-listed.
func boundLoadedEntries(m map[string]*SkillStats) {
	evictGhosts(m, maxGhostEntries)
	var real []string
	for name, st := range m {
		if !isGhostEntry(st) {
			real = append(real, name)
		}
	}
	if len(real) <= maxStatsEntries {
		return
	}
	sort.Slice(real, func(i, j int) bool {
		a, b := m[real[i]], m[real[j]]
		if a.Listed != b.Listed {
			return a.Listed > b.Listed
		}
		if a.Invoked != b.Invoked {
			return a.Invoked > b.Invoked
		}
		return real[i] < real[j]
	})
	for _, name := range real[maxStatsEntries:] {
		delete(m, name)
	}
}

// evictGhosts drops lowest-value ghost entries (fewest failed
// invokes, then oldest FirstSeen, then name) until at most
// limit ghosts remain. Real entries are never evicted here.
func evictGhosts(m map[string]*SkillStats, limit int) {
	for {
		ghosts := 0
		var victim string
		var victimStats *SkillStats
		for name, st := range m {
			if !isGhostEntry(st) {
				continue
			}
			ghosts++
			if victimStats == nil ||
				st.InvokeFailed < victimStats.InvokeFailed ||
				(st.InvokeFailed == victimStats.InvokeFailed && st.FirstSeen.Before(victimStats.FirstSeen)) ||
				(st.InvokeFailed == victimStats.InvokeFailed && st.FirstSeen.Equal(victimStats.FirstSeen) && name < victim) {
				victim, victimStats = name, st
			}
		}
		if ghosts <= limit || victim == "" {
			return
		}
		delete(m, victim)
	}
}

func copyStatsMap(m map[string]*SkillStats) map[string]SkillStats {
	out := make(map[string]SkillStats, len(m))
	for name, st := range m {
		out[name] = *st
	}
	return out
}

// validStatsName reports whether name may be recorded: non-empty,
// bounded, no control characters. Listed/invoked names come from
// the registry; InvokeFailed names are model text and get the
// same bound.
func validStatsName(name string) bool {
	if name == "" || len([]rune(name)) > maxStatsNameRunes {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// entry returns the counters for name, creating them (with
// FirstSeen stamped) when absent. real=true is a registry-named
// entry (listed/invoked/ended/tool activity) charged to the
// real budget; real=false is a ghost (failed invoke of an
// unknown name) charged to the ghost budget with eviction, so
// ghosts can never block real skills. An existing entry is
// always returned (a ghost that becomes listed converts in
// place). dropped=true only when a NEW real entry hits the real
// cap — callers surface that loudly. Caller holds mu.
func (s *StatsStore) entry(name string, real bool) (st *SkillStats, dropped bool) {
	if !validStatsName(name) {
		return nil, false
	}
	if st, ok := s.skills[name]; ok {
		return st, false
	}
	if real {
		realCount := 0
		for _, existing := range s.skills {
			if !isGhostEntry(existing) {
				realCount++
			}
		}
		if realCount >= maxStatsEntries {
			return nil, true
		}
	} else {
		// Make room in the ghost budget by evicting the
		// lowest-value ghost; the new ghost then records.
		evictGhosts(s.skills, maxGhostEntries-1)
	}
	st = &SkillStats{Name: name, FirstSeen: s.now().UTC()}
	s.skills[name] = st
	return st, false
}

// RecordListed counts one turn's catalogue: every name shown to
// the model that turn. Persisted immediately (once per turn).
// A listed name dropped at the real cap is returned as an error
// (the caller logs it) — never silent blindness.
func (s *StatsStore) RecordListed(names []string) error {
	if s == nil || len(names) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listedThisTurn = map[string]bool{}
	s.invokeCountedThisTurn = map[string]bool{}
	now := s.now().UTC()
	var dropped []string
	for _, name := range names {
		st, wasDropped := s.entry(name, true)
		if st == nil {
			if wasDropped {
				dropped = append(dropped, name)
			}
			continue
		}
		s.listedThisTurn[name] = true
		st.Listed++
		if st.FirstListed.IsZero() {
			st.FirstListed = now
		}
		st.LastListed = now
	}
	if err := s.persistLocked(); err != nil {
		return err
	}
	if len(dropped) > 0 {
		return fmt.Errorf("skills: stats real-entry cap (%d) reached; listed skill(s) not recorded: %s",
			maxStatsEntries, strings.Join(dropped, ", "))
	}
	return nil
}

// RecordInvoke counts a skill-tool invoke: ok=true when the
// skill activated, false when the call failed (unknown name).
// A successful invoke in a turn that listed the skill counts
// one InvokeTurn (hit-rate numerator), however often the model
// re-invokes within that turn.
func (s *StatsStore) RecordInvoke(name string, ok bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !ok {
		st, _ := s.entry(name, false)
		if st == nil {
			return nil
		}
		st.InvokeFailed++
		return s.maybePersistLocked()
	}
	st, dropped := s.entry(name, true)
	if st == nil {
		if dropped {
			return fmt.Errorf("skills: stats real-entry cap (%d) reached; invoke of %q not recorded", maxStatsEntries, name)
		}
		return nil
	}
	st.Invoked++
	st.LastInvoked = s.now().UTC()
	if s.listedThisTurn[name] && !s.invokeCountedThisTurn[name] {
		s.invokeCountedThisTurn[name] = true
		st.InvokeTurns++
	}
	return s.persistLocked()
}

// RecordEnd counts an explicit skill end.
func (s *StatsStore) RecordEnd(name string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, dropped := s.entry(name, true)
	if st == nil {
		if dropped {
			return fmt.Errorf("skills: stats real-entry cap (%d) reached; end of %q not recorded", maxStatsEntries, name)
		}
		return nil
	}
	st.Ended++
	return s.persistLocked()
}

// RecordBlocked counts a tool call refused by the active
// skill's ## Tools list — friction evidence for an improve
// proposal (the list may be too tight for the workflow).
// Persistence is debounced: it is model-paced.
func (s *StatsStore) RecordBlocked(name string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, _ := s.entry(name, true)
	if st == nil {
		return nil
	}
	st.Blocked++
	return s.maybePersistLocked()
}

// RecordToolCall counts a tool executed while the skill was
// active, and whether it errored. Persistence is debounced (see
// toolCallPersistInterval).
func (s *StatsStore) RecordToolCall(name string, failed bool) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, _ := s.entry(name, true)
	if st == nil {
		return nil
	}
	st.ToolCalls++
	if failed {
		st.ToolErrors++
	}
	return s.maybePersistLocked()
}

// maybePersistLocked marks the store dirty and persists at most
// once per toolCallPersistInterval. Caller holds mu.
func (s *StatsStore) maybePersistLocked() error {
	s.dirty = true
	if s.now().Sub(s.lastPersist) >= toolCallPersistInterval {
		return s.persistLocked()
	}
	return nil
}

// Flush persists any debounced counters.
func (s *StatsStore) Flush() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty {
		return nil
	}
	return s.persistLocked()
}

// Snapshot returns a copy of every skill's counters, merged
// with the current on-disk state first (another process may
// have recorded since this store last synced). A merge failure
// falls back to the in-memory state — Snapshot never errors.
func (s *StatsStore) Snapshot() map[string]SkillStats {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.mergeFromDiskLocked()
	return copyStatsMap(s.skills)
}

// mergeFromDiskLocked folds the on-disk state into memory:
// merged = disk + (memory - base) deltas, and base advances to
// the disk state read. Best-effort: any failure leaves memory
// untouched. Caller holds mu.
func (s *StatsStore) mergeFromDiskLocked() {
	// statssave1297: never create the lock or load through a
	// stats dir swapped for a symlink after open.
	if err := checkStatsDir(filepath.Dir(s.path), false); err != nil {
		return
	}
	if _, err := os.Stat(s.path); err != nil {
		return
	}
	release, err := acquireStatsLock(s.path + ".lock")
	if err != nil {
		return
	}
	defer release()
	disk, err := loadStatsFile(s.path)
	if err != nil {
		return
	}
	s.skills = s.mergeLocked(disk)
	s.base = copyStatsMap(disk)
}

// mergeLocked computes disk + this process's deltas since base.
// Entries another process created survive; entries this process
// evicted (ghosts) are removed only if the other process left
// them untouched; entries the other process removed keep only
// this process's post-base delta, if any. Caller holds mu.
func (s *StatsStore) mergeLocked(disk map[string]*SkillStats) map[string]*SkillStats {
	merged := make(map[string]*SkillStats, len(disk)+len(s.skills))
	for name, st := range disk {
		cp := *st
		merged[name] = &cp
	}
	for name, mem := range s.skills {
		baseSt, inBase := s.base[name]
		if diskSt, inDisk := merged[name]; inDisk {
			merged[name] = mergeEntry(diskSt, mem, baseSt)
		} else if inBase {
			if delta := deltaEntry(mem, baseSt); delta != nil {
				merged[name] = delta
			}
		} else {
			cp := *mem
			merged[name] = &cp
		}
	}
	// Evicted here, still on disk: remove only if untouched
	// by the other process since base.
	for name, baseSt := range s.base {
		if _, inMem := s.skills[name]; inMem {
			continue
		}
		if diskSt, inDisk := merged[name]; inDisk && countersEqual(*diskSt, baseSt) {
			delete(merged, name)
		}
	}
	evictGhosts(merged, maxGhostEntries)
	return merged
}

func countersEqual(a, b SkillStats) bool {
	return a.Listed == b.Listed && a.Invoked == b.Invoked &&
		a.InvokeTurns == b.InvokeTurns && a.InvokeFailed == b.InvokeFailed &&
		a.Ended == b.Ended && a.ToolCalls == b.ToolCalls &&
		a.ToolErrors == b.ToolErrors && a.Blocked == b.Blocked
}

// mergeEntry adds this process's counter deltas (mem - base,
// clamped at zero — counters only grow) onto the disk entry.
// First* times take the earliest, Last* the latest.
func mergeEntry(disk, mem *SkillStats, base SkillStats) *SkillStats {
	out := *disk
	out.Listed += delta(mem.Listed, base.Listed)
	out.Invoked += delta(mem.Invoked, base.Invoked)
	out.InvokeTurns += delta(mem.InvokeTurns, base.InvokeTurns)
	out.InvokeFailed += delta(mem.InvokeFailed, base.InvokeFailed)
	out.Ended += delta(mem.Ended, base.Ended)
	out.ToolCalls += delta(mem.ToolCalls, base.ToolCalls)
	out.ToolErrors += delta(mem.ToolErrors, base.ToolErrors)
	out.Blocked += delta(mem.Blocked, base.Blocked)
	out.FirstSeen = earliestTime(disk.FirstSeen, mem.FirstSeen)
	out.FirstListed = earliestTime(disk.FirstListed, mem.FirstListed)
	out.LastListed = latestTime(disk.LastListed, mem.LastListed)
	out.LastInvoked = latestTime(disk.LastInvoked, mem.LastInvoked)
	sanitizeStats(&out)
	return &out
}

// deltaEntry is what remains of an entry the other process
// removed: only this process's post-base increments, or nil if
// there were none.
func deltaEntry(mem *SkillStats, base SkillStats) *SkillStats {
	out := &SkillStats{
		Name:         mem.Name,
		Listed:       delta(mem.Listed, base.Listed),
		Invoked:      delta(mem.Invoked, base.Invoked),
		InvokeTurns:  delta(mem.InvokeTurns, base.InvokeTurns),
		InvokeFailed: delta(mem.InvokeFailed, base.InvokeFailed),
		Ended:        delta(mem.Ended, base.Ended),
		ToolCalls:    delta(mem.ToolCalls, base.ToolCalls),
		ToolErrors:   delta(mem.ToolErrors, base.ToolErrors),
		Blocked:      delta(mem.Blocked, base.Blocked),
		FirstSeen:    mem.FirstSeen,
		FirstListed:  mem.FirstListed,
		LastListed:   mem.LastListed,
		LastInvoked:  mem.LastInvoked,
	}
	if countersEqual(*out, SkillStats{}) {
		return nil
	}
	return out
}

func delta(mem, base int64) int64 {
	if mem <= base {
		return 0
	}
	return mem - base
}

func earliestTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	if b.IsZero() || a.Before(b) {
		return a
	}
	return b
}

func latestTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// acquireStatsLock takes an exclusive flock on the lock file
// (creating it 0600), returning a release function — the
// audit-log pattern. The lock file is never removed; flock is
// released automatically if a process dies.
func acquireStatsLock(lockPath string) (func(), error) {
	// statecap22 r271: O_NOFOLLOW + regular-only (see filelock).
	f, err := filelock.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|filelock.NoFollow, 0o600)
	if err != nil {
		return nil, fmt.Errorf("skills: open stats lock %s: %w", lockPath, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("skills: stats lock %s is not a regular file; refusing", lockPath)
	}
	if err := filelock.LockHandle(f, true); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("skills: lock stats %s: %w", lockPath, err)
	}
	return func() { _ = f.Close() }, nil
}

// createStatsTemp creates the persist temp file O_EXCL through
// the anchored root with an unpredictable-enough name (pid +
// nanotime, retried on collision), matching os.CreateTemp's
// never-clobber contract without resolving the dir by path again.
func createStatsTemp(root *os.Root) (*os.File, string, error) {
	for attempt := 0; attempt < 100; attempt++ {
		name := fmt.Sprintf(".skill-stats-%d-%d-%d.json", os.Getpid(), time.Now().UnixNano(), attempt)
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return f, name, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, "", fmt.Errorf("skills: create temp stats: %w", err)
		}
	}
	return nil, "", errors.New("skills: create temp stats: too many name collisions")
}

// persistLocked merge-on-saves under the cross-process flock:
// re-read disk, apply this process's deltas, write atomically.
// A corrupt on-disk file refuses the persist rather than
// clobbering it. Caller holds mu.
func (s *StatsStore) persistLocked() error {
	dir := filepath.Dir(s.path)
	// statssave1297: MkdirAll no-ops on a planted symlink, so
	// refuse a symlinked/non-directory stats dir before creating
	// anything, and re-check after MkdirAll (the dir may have
	// appeared since the first check).
	if err := checkStatsDir(dir, true); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("skills: create stats dir: %w", err)
	}
	if err := checkStatsDir(dir, false); err != nil {
		return err
	}
	release, err := acquireStatsLock(s.path + ".lock")
	if err != nil {
		return err
	}
	defer release()
	disk, err := loadStatsFile(s.path)
	if err != nil {
		return err
	}
	merged := s.mergeLocked(disk)
	data, err := json.MarshalIndent(statsFile{Version: 1, Skills: merged}, "", "  ")
	if err != nil {
		return fmt.Errorf("skills: marshal stats: %w", err)
	}
	data = append(data, '\n')
	// statssave1297: write through an os.Root anchored at the
	// checked dir, so a dir swapped for a symlink after the check
	// cannot redirect the temp file or the rename outside it.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("skills: open stats dir: %w", err)
	}
	defer root.Close()
	tmp, tmpName, err := createStatsTemp(root)
	if err != nil {
		return err
	}
	defer root.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("skills: chmod temp stats: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("skills: write stats: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("skills: sync stats: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("skills: close stats: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(s.path)); err != nil {
		return fmt.Errorf("skills: rename stats: %w", err)
	}
	if err := syncStatsDir(dir); err != nil {
		return err
	}
	s.skills = merged
	s.base = copyStatsMap(merged)
	s.dirty = false
	s.lastPersist = s.now()
	return nil
}

func syncStatsDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return fmt.Errorf("skills: open stats dir for sync: %w", err)
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return fmt.Errorf("skills: stat dir for sync: %w", err)
	} else if !info.IsDir() {
		return fmt.Errorf("skills: %q is not a directory; refusing to sync", dir)
	}
	if err := d.Sync(); err != nil {
		return fmt.Errorf("skills: sync stats dir: %w", err)
	}
	return nil
}

// StaleOptions bounds stale flagging. A skill is a prune
// CANDIDATE (never auto-pruned) only with enough exposure to
// judge: listed in at least MinListed turns, and either never
// invoked since first listed NeverInvokedAge ago, or not
// invoked for IdleAge.
type StaleOptions struct {
	MinListed       int64
	NeverInvokedAge time.Duration
	IdleAge         time.Duration
}

// DefaultStaleOptions: 20 listed turns, 30 days never invoked,
// 90 days idle.
func DefaultStaleOptions() StaleOptions {
	return StaleOptions{
		MinListed:       20,
		NeverInvokedAge: 30 * 24 * time.Hour,
		IdleAge:         90 * 24 * time.Hour,
	}
}

// StaleSkill is one flagged skill with the evidence reason.
type StaleSkill struct {
	Skill  Skill
	Stats  SkillStats
	Reason string
}

// StaleSkills flags prune candidates from the loaded list. A
// skill with no stats entry was never listed (new, or past the
// catalogue cap) — no evidence, never flagged. The
// never-invoked age runs from FirstListed, never FirstSeen: a
// failed invoke of the name before the skill existed must not
// backdate it, and an entry with no FirstListed (legacy file)
// has no truthful age and is not flagged on that branch.
func StaleSkills(list []Skill, snap map[string]SkillStats, now time.Time, opts StaleOptions) []StaleSkill {
	var out []StaleSkill
	for _, sk := range list {
		st, ok := snap[sk.Name]
		if !ok || st.Listed < opts.MinListed {
			continue
		}
		switch {
		case st.Invoked == 0 && !st.FirstListed.IsZero() && now.Sub(st.FirstListed) >= opts.NeverInvokedAge:
			out = append(out, StaleSkill{Skill: sk, Stats: st, Reason: fmt.Sprintf(
				"first listed %d days ago, listed in %d turns, never invoked (hit rate 0%%)",
				int(now.Sub(st.FirstListed).Hours()/24), st.Listed)})
		case st.Invoked > 0 && !st.LastInvoked.IsZero() && now.Sub(st.LastInvoked) >= opts.IdleAge:
			out = append(out, StaleSkill{Skill: sk, Stats: st, Reason: fmt.Sprintf(
				"listed in %d turns, invoked %d time(s), last invoked %d days ago",
				st.Listed, st.Invoked, int(now.Sub(st.LastInvoked).Hours()/24))})
		}
	}
	return out
}

// ImproveCandidate is a skill whose friction counters suggest
// its body or ## Tools list needs work. It is a flag for the
// owner/model to draft an improve proposal — the deterministic
// layer never invents a replacement body.
type ImproveCandidate struct {
	Skill  Skill
	Stats  SkillStats
	Reason string
}

// ImproveCandidates flags skills with a high tool-error rate
// while active (>=10 tool calls, >=50% errored) or repeated
// ## Tools refusals (>=5 blocked calls).
func ImproveCandidates(list []Skill, snap map[string]SkillStats) []ImproveCandidate {
	var out []ImproveCandidate
	for _, sk := range list {
		st, ok := snap[sk.Name]
		if !ok {
			continue
		}
		switch {
		case st.ToolCalls >= 10 && st.ToolErrors >= st.ToolCalls-st.ToolErrors:
			out = append(out, ImproveCandidate{Skill: sk, Stats: st, Reason: fmt.Sprintf(
				"%d of %d tool calls errored while active (friction proxy, not a task-success rate)",
				st.ToolErrors, st.ToolCalls)})
		case st.Blocked >= 5:
			out = append(out, ImproveCandidate{Skill: sk, Stats: st, Reason: fmt.Sprintf(
				"%d tool calls refused by its ## Tools list; the list may be too tight for the workflow",
				st.Blocked)})
		}
	}
	return out
}

// truncateStatsName bounds a name for report rendering: heading
// names can approach the skill-file size cap, and one skill
// must not flood the report.
func truncateStatsName(name string) string {
	const maxRunes = 64
	r := []rune(name)
	if len(r) <= maxRunes {
		return name
	}
	return string(r[:maxRunes]) + "..."
}

// FormatStatsReport renders the per-skill lifecycle report for
// /usage and `orion skills stats`: hit rate first, friction
// counters labelled as proxies, stale/improve flags, and
// unknown-name invoke attempts. Sorted by listed desc, then
// name; capped so a huge catalogue cannot flood the reply.
func FormatStatsReport(list []Skill, snap map[string]SkillStats, now time.Time, opts StaleOptions) string {
	stale := map[string]string{}
	for _, st := range StaleSkills(list, snap, now, opts) {
		stale[st.Skill.Name] = st.Reason
	}
	improve := map[string]string{}
	for _, c := range ImproveCandidates(list, snap) {
		improve[c.Skill.Name] = c.Reason
	}
	rows := append([]Skill(nil), list...)
	sort.Slice(rows, func(i, j int) bool {
		li, lj := snap[rows[i].Name].Listed, snap[rows[j].Name].Listed
		if li != lj {
			return li > lj
		}
		return rows[i].Name < rows[j].Name
	})
	var b strings.Builder
	b.WriteString("Skill lifecycle (hit rate = listed turns with an invoke / listed turns; tool errors while active are a friction proxy — Orion has no task-success signal, so none is claimed):")
	const maxRows = 20
	shown := 0
	for _, sk := range rows {
		if shown >= maxRows {
			fmt.Fprintf(&b, "\n- ... and %d more skill(s)", len(rows)-shown)
			break
		}
		shown++
		st := snap[sk.Name]
		rate := "n/a"
		if r, ok := st.HitRate(); ok {
			rate = fmt.Sprintf("%.0f%%", r*100)
		}
		fmt.Fprintf(&b, "\n- %s: hit %s (listed %d, invoked %d, ended %d, tool calls %d, tool errors %d, blocked %d)",
			truncateStatsName(sk.Name), rate, st.Listed, st.Invoked, st.Ended, st.ToolCalls, st.ToolErrors, st.Blocked)
		if st.Listed == 0 {
			b.WriteString(" [never listed — new, or past the catalogue cap]")
		}
		if reason, ok := stale[sk.Name]; ok {
			fmt.Fprintf(&b, " [stale: %s — prune candidate via `orion review propose-skills`]", reason)
		}
		if reason, ok := improve[sk.Name]; ok {
			fmt.Fprintf(&b, " [improve candidate: %s — draft a body and run `orion review propose-improve %s --body-file <file>`]",
				reason, truncateStatsName(sk.Name))
		}
	}
	// Unknown-name invoke attempts: names in stats but not in
	// the loaded list — the model tried to invoke a skill that
	// does not exist (or was pruned since).
	known := map[string]bool{}
	for _, sk := range list {
		known[sk.Name] = true
	}
	var ghosts []string
	for name, st := range snap {
		if !known[name] && st.InvokeFailed > 0 {
			ghosts = append(ghosts, fmt.Sprintf("%s (%d failed invoke(s))", truncateStatsName(name), st.InvokeFailed))
		}
	}
	sort.Strings(ghosts)
	if len(ghosts) > 0 {
		if len(ghosts) > 10 {
			ghosts = append(ghosts[:10], fmt.Sprintf("... and %d more", len(ghosts)-10))
		}
		fmt.Fprintf(&b, "\nUnknown skills the model tried to invoke: %s", strings.Join(ghosts, ", "))
	}
	return b.String()
}
