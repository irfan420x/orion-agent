package permissions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

// RuleStore persists per-tool allow/deny rules as JSON under the
// app's DataDir (permissions.json, 0600, atomic temp-file + rename +
// dir fsync — the same pattern the memory and session stores use, so
// a crash mid-write never leaves a torn rules file). A missing file
// means no rules; a corrupt file means no rules plus a load error
// the caller logs — a bad rules file must never stop the daemon
// starting, and must never silently grant anything (fail closed: no
// rules, so every gated call prompts). Nor is a corrupt/unsupported
// file ever overwritten (locks P0 slice 1, contract §2.2): the load
// error is sticky, every save refuses for the store's lifetime and
// the file stays byte-identical until the operator fixes or deletes
// it and restarts — starting empty and saving over it would destroy
// the only copy of the owner's allow/deny decisions, and a refused
// allow must not take effect in-process either.
//
// Mutations are operation-rebased under flock (locks contract r58
// S4, slice 7): each Set/Delete takes permissions.json.lock via
// internal/filelock, re-reads fresh disk state, applies only its
// own (chat,tool) delta, writes atomically, and refreshes the
// in-memory snapshot from the merged result — a stale instance
// cannot resurrect a deleted allow or erase a concurrent rule.
// A not-landed persist failure rolls back to the fresh disk state
// and returns the error, so an allow that did not persist never
// takes effect in-process (the gate discards the error; rollback
// is what keeps it fail-closed). No pending-op queue: a failed
// allow must not land silently on a later unrelated op. Reads
// stay in-memory and may be stale until the next mutating op or
// restart (contract §2, stated).
//
// Rules are per-chat (F-A16-3): a rule is keyed by (chatID, tool),
// so "Always allow shell_exec" tapped in one chat never approves
// the tool in another chat — the permission layer keeps the same
// per-chat isolation the history/model/budget layers already have.
// chatID 0 is the legacy global scope: rules written by rc21 and
// earlier (version 1 files, keyed by tool name only) carry no chat,
// so they load as global rules and keep applying everywhere rather
// than being silently dropped. Every rule written by rc22 or later
// is per-chat; the global scope exists only for those legacy
// entries (and for the pre-existing Lookup/Set API, which tests use
// to seed legacy state — the gate itself never writes a new global
// rule, F-25). The two scopes combine deny-wins (F-25): a deny in
// either scope beats an allow in the other, so a per-chat allow can
// never override a deliberate global deny.
type RuleStore struct {
	mu      sync.RWMutex
	path    string
	rules   map[ruleKey]Action
	loadErr error
	// warnedLegacy records the tools a legacy-global fallback
	// warning has already been logged for (F-A17-6 migration):
	// the first use of a legacy global rule logs once per tool,
	// so a long-lived global rule does not spam the log on
	// every turn that consults it.
	warnedLegacy map[string]bool
}

// ruleKey is one rule's identity: the chat it applies to (0 =
// legacy global) plus the tool name.
type ruleKey struct {
	chatID int64
	tool   string
}

// encodeRuleKey renders a key for the on-disk map: a bare tool name
// for a global rule, "<chatID>:<tool>" for a per-chat rule. The
// version 1 file shape is therefore unchanged for global rules — a
// v1 file loads verbatim — and per-chat rules are just new keys in
// the same map.
func encodeRuleKey(k ruleKey) string {
	if k.chatID == 0 {
		return k.tool
	}
	return strconv.FormatInt(k.chatID, 10) + ":" + k.tool
}

// decodeRuleKey parses an on-disk map key. A "<digits>:<tool>" key
// is a per-chat rule; anything else is a global rule for the whole
// key as the tool name. Tool names never contain ":", so a key with
// a non-numeric prefix before the first ":" cannot be a per-chat
// key and is read as a (global) tool name instead of being dropped.
func decodeRuleKey(key string) ruleKey {
	if i := strings.Index(key, ":"); i > 0 {
		if id, err := strconv.ParseInt(key[:i], 10, 64); err == nil {
			if tool := strings.TrimSpace(key[i+1:]); tool != "" {
				return ruleKey{chatID: id, tool: tool}
			}
		}
	}
	return ruleKey{chatID: 0, tool: key}
}

// NewRuleStore opens the store rooted at path (e.g.
// <DataDir>/permissions.json). An empty path builds an in-memory-only
// store (used by tests and by hand-built apps): Set persists nowhere
// and Lookup still works.
func NewRuleStore(path string) *RuleStore {
	// permclean1316: Clean the caller-spelled path (empty
	// preserved) so ".." after a symlinked component resolves
	// lexically on every leg. Dir(path) already Cleans, so the
	// rulessave1277 dir check saw the lexical dir while
	// readDiskRules opened s.path verbatim and filesystem-
	// resolved link/.. to the parent of the link target,
	// loading pre-planted allow rules (no MAC) from outside
	// the intended dir. Prod Join(DataDir, file) paths are
	// already Clean; real-dir "a/../file" is the same file.
	if path != "" {
		path = filepath.Clean(path)
	}
	s := &RuleStore{path: path, rules: map[ruleKey]Action{}, warnedLegacy: map[string]bool{}}
	s.loadErr = s.load()
	return s
}

// LoadError returns the error from loading the rules file at
// construction, or nil when the file loaded (or was absent).
func (s *RuleStore) LoadError() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadErr
}

// persistedRules is the on-disk shape for the rules file. The
// "rules" map is keyed by encodeRuleKey: a bare tool name is a
// legacy global rule (version 1), "<chatID>:<tool>" is a per-chat
// rule (version 2). Version 1 files therefore load without any
// migration step and without losing a rule; saving writes version
// 2, which older readers (version 1) still parse — they see the
// per-chat keys as unknown tool names and ignore them, they never
// crash on the file.
type persistedRules struct {
	Version int               `json:"version"`
	Rules   map[string]Action `json:"rules"`
}

func (s *RuleStore) load() error {
	rules, err := s.readDiskRules()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules = rules
	return nil
}

// maxRulesBytes caps the rules-file read (r238): a planted huge
// file must not load whole into memory at startup or on every
// reload-under-flock — the bound neighbouring state files already
// have (planning 32 MiB, telegram offset 256 KiB, pending-cards
// 4 MiB). 4 MiB is orders above any legitimate rule set (one
// short entry per chat/tool).
const maxRulesBytes = 4 << 20

// readDiskRules reads and parses the rules file. A missing or
// empty file (or an in-memory-only store) is an empty base. A
// corrupt or unsupported-version file is an error — never
// silently discarded or overwritten (contract §2.2, at open and
// at reload-under-flock alike). A symlinked/non-regular or
// over-cap file is the same error (r238): plain os.ReadFile
// followed a planted link (allow rules from an attacker-chosen
// target; rules carry no MAC), blocked on a FIFO/device — at
// reload time wedging every mutation behind mu+flock — and
// loaded a planted huge file whole. Refusal grants nothing and
// the save side stays refused, so the planted file is untouched;
// the write side already replaced a symlink via rename, so no
// legitimate symlink setup is broken by refusing the read.
func (s *RuleStore) readDiskRules() (map[ruleKey]Action, error) {
	rules := map[ruleKey]Action{}
	if s.path == "" {
		return rules, nil
	}
	// rulessave1277: the file leg above was guarded, the dir leg
	// was not — a planted symlink at the rules dir made the read
	// load a regular permissions.json from the resolved target
	// (allow rules from an attacker-chosen dir; rules carry no
	// MAC), at construction and at reload-under-flock alike.
	// Refuse a symlinked/non-directory dir fail-closed (sticky
	// load error, empty rules, prompt every time); an absent dir
	// falls through to the missing-file leg. A legitimately
	// symlinked dir stops loading/persisting — consistent with
	// cardsave1275/keysave1276. A symlinked ancestor above the
	// final dir is still allowed.
	if dinfo, derr := os.Lstat(filepath.Dir(s.path)); derr == nil && !dinfo.IsDir() {
		return nil, fmt.Errorf("permissions: rules dir %q is not a directory (symlink refused)", filepath.Dir(s.path))
	}
	info, err := os.Lstat(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return rules, nil
		}
		return nil, fmt.Errorf("permissions: read rules %q: %w", s.path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("permissions: rules %q is not a regular file (symlink or special file refused)", s.path)
	}
	if info.Size() > maxRulesBytes {
		return nil, fmt.Errorf("permissions: rules %q is %d bytes, over the %d-byte cap (refused)", s.path, info.Size(), maxRulesBytes)
	}
	// O_NONBLOCK + post-open regular check (statecap18 r266)
	// close the Lstat->Open race: a FIFO swapped in after the
	// Lstat must refuse into the error leg, not block the open
	// under mu+flock.
	f, err := os.OpenFile(s.path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return rules, nil
		}
		return nil, fmt.Errorf("permissions: read rules %q: %w", s.path, err)
	}
	if info, serr := f.Stat(); serr != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("permissions: rules %q is not a regular file (symlink or special file refused)", s.path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRulesBytes+1))
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("permissions: read rules %q: %w", s.path, err)
	}
	if len(data) > maxRulesBytes {
		return nil, fmt.Errorf("permissions: rules %q grew over the %d-byte cap while reading (refused)", s.path, maxRulesBytes)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return rules, nil
	}
	var p persistedRules
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("permissions: corrupt rules %q: %w", s.path, err)
	}
	if p.Version != 0 && p.Version != 1 && p.Version != 2 {
		return nil, fmt.Errorf("permissions: unsupported rules version %d in %q", p.Version, s.path)
	}
	for key, action := range p.Rules {
		if !action.Valid() || strings.TrimSpace(key) == "" {
			continue
		}
		k := decodeRuleKey(key)
		// Fold the tool name on load (F-A22-6/F-A22-7): a rule
		// persisted under a mixed-case spelling ("SHELL_EXEC")
		// is the same rule as the folded spelling, and every
		// lookup folds too — otherwise a legacy rule and its
		// lookup would silently disagree.
		k.tool = NormalizeToolName(k.tool)
		if k.tool == "" {
			continue
		}
		rules[k] = action
	}
	return rules, nil
}

// permissionsSyncDir is the directory-fsync seam for the
// ambiguous-landed pair (contract §5 S4): a dir-fsync error
// after a successful rename means the write landed and must
// return nil. Tests swap it; production is syncRulesDir.
var permissionsSyncDir = syncRulesDir

// syncRulesDir fsyncs a directory so renames into it survive a
// crash.
func syncRulesDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("dir-sync: %q is not a directory; refusing to sync", dir)
	}
	return d.Sync()
}

// Per-path in-process mutexes, canonicalised and refcounted.
// filelock's registry errors a second Acquire of a held path by
// name (ErrHeldInProcess), assuming planned seams serialize
// same-file same-process contention on the store mu — but
// RuleStore's mu is per-instance, so two instances on one path
// in one process queue here instead of erroring. Order
// everywhere: s.mu -> path mu -> flock (contract §2). No
// callbacks run under any of these locks, so no nesting path
// exists.
type ruleStorePathMu struct {
	mu   sync.Mutex
	refs int
}

var ruleStorePathMus = struct {
	sync.Mutex
	byPath map[string]*ruleStorePathMu
}{byPath: map[string]*ruleStorePathMu{}}

// lockPath takes the per-path in-process mu for this store's
// file and returns its release func. Callers must hold s.mu
// (write).
func (s *RuleStore) lockPath() func() {
	dir := filepath.Dir(s.path)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	} else if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	key := filepath.Join(dir, filepath.Base(s.path))
	ruleStorePathMus.Lock()
	entry, ok := ruleStorePathMus.byPath[key]
	if !ok {
		entry = &ruleStorePathMu{}
		ruleStorePathMus.byPath[key] = entry
	}
	entry.refs++
	ruleStorePathMus.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		ruleStorePathMus.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(ruleStorePathMus.byPath, key)
		}
		ruleStorePathMus.Unlock()
	}
}

// Lookup returns the standing GLOBAL rule for tool, if one exists.
// It is the pre-rc22 API: global rules are the legacy scope (a
// version 1 file, or a rule set through Set). Per-chat checks must
// use LookupForChat, which combines this global rule with the
// chat's own rule deny-wins (F-25).
func (s *RuleStore) Lookup(tool string) (Action, bool) {
	return s.LookupForChat(0, tool)
}

// CombineRuleActions is the ONE deny-wins resolution (F-25)
// of a per-chat rule and a legacy global rule: a deny in either
// scope beats an allow in the other; with no deny, an allow in
// either scope applies; neither scope holding a rule reports
// ok=false. LookupForChat uses it, and so does the cron
// schedule warning's List()-snapshot resolution (which must not
// call LookupForChat — that would consume the warn-once log).
func CombineRuleActions(perChat Action, hasPerChat bool, global Action, hasGlobal bool) (Action, bool) {
	switch {
	case hasPerChat && perChat == ActionDeny:
		return ActionDeny, true
	case hasGlobal && global == ActionDeny:
		return ActionDeny, true
	case hasPerChat:
		return perChat, true
	case hasGlobal:
		return global, true
	}
	return "", false
}

// LookupForChat returns the standing rule for tool in chatID,
// combining the chat's own rule with the legacy global rule
// DENY-WINS (F-25): a deny in either scope beats an allow in the
// other — a per-chat "always allow" must never override a
// deliberate global deny, and a per-chat deny likewise beats a
// legacy global allow. With no deny, an allow in either scope
// applies (the legacy global allow fallback is kept: a rule
// written before rules were per-chat carries no chat, so it still
// applies — dropping it would silently revoke a decision the user
// already made). A chat with neither reports no rule, so the gate
// prompts as before. A direct global lookup (chatID 0) is the
// global scope alone.
//
// F-A17-6 migration: when the legacy global rule decides the
// outcome for a chat — the fallback, or a global deny overriding
// a per-chat allow (F-25) — the FIRST such use per tool logs a
// warning (once per tool per store lifetime), naming the tool
// and the chat, so the owner learns the pre-rc22 rule is still
// live everywhere and can scope or delete it with the owner-only
// /rules command. A chat's own rule deciding alone never warns,
// and a direct global lookup never warns — the warning is about
// the global rule reaching into a chat, not the rule itself.
func (s *RuleStore) LookupForChat(chatID int64, tool string) (Action, bool) {
	if s == nil {
		return "", false
	}
	tool = NormalizeToolName(tool)
	s.mu.RLock()
	perChat, hasPerChat := s.rules[ruleKey{chatID: chatID, tool: tool}]
	global, hasGlobal := s.rules[ruleKey{chatID: 0, tool: tool}]
	s.mu.RUnlock()
	if chatID == 0 {
		return global, hasGlobal
	}
	// Deny-wins combine (CombineRuleActions, shared with the
	// cron warning's snapshot resolution so the two cannot
	// drift). globalDecides marks the outcomes the legacy
	// global rule is responsible for (fallback, or deny
	// overriding a per-chat allow) for the warn-once below.
	action, ok := CombineRuleActions(perChat, hasPerChat, global, hasGlobal)
	globalDecides := hasGlobal && (!hasPerChat || (global == ActionDeny && perChat != ActionDeny))
	if !ok || !globalDecides {
		return action, ok
	}
	s.mu.Lock()
	if s.warnedLegacy == nil {
		s.warnedLegacy = map[string]bool{}
	}
	warned := s.warnedLegacy[tool]
	if !warned {
		s.warnedLegacy[tool] = true
	}
	s.mu.Unlock()
	if !warned {
		log.Printf("permissions: legacy global rule for tool %q (action %q) applied to chat %d — global rules predate per-chat rules and apply to every chat; scope it to one chat or delete it with the owner-only /rules command", tool, global, chatID)
	}
	return action, true
}

// Set stores a GLOBAL rule and persists it. An invalid action or an empty
// tool name is an error and stores nothing. This is the pre-rc22
// API, kept so tests can seed legacy state: no production caller
// writes a new global rule (F-25 — the gate persists per-chat
// rules through SetForChat only, and a chatless approval is
// approve-once). The denylist stays absolute at this layer too: a rule cannot be the way a denylisted
// command gets approved, and Set refuses an allow rule for a tool
// whose calls the denylist can block — in practice that is
// shell_exec, whose individual commands are checked per call in
// Gate.Check. (An allow rule for shell_exec would only ever approve
// non-denylisted commands; refusing it outright would make the
// "always allow" button dead for the most common gated tool, so Set
// accepts it and the per-call denylist check in Check remains the
// absolute guard.)
func (s *RuleStore) Set(tool string, action Action) error {
	return s.SetForChat(0, tool, action)
}

// SetForChat stores a rule for tool in chatID and persists it. A
// chatID of 0 stores a global rule (the legacy scope — see
// LookupForChat). An invalid action or an empty tool name is an
// error and stores nothing.
func (s *RuleStore) SetForChat(chatID int64, tool string, action Action) error {
	if s == nil {
		return fmt.Errorf("permissions: rule store is nil")
	}
	tool = NormalizeToolName(tool)
	if tool == "" {
		return fmt.Errorf("permissions: rule tool must not be empty")
	}
	if !action.Valid() {
		return fmt.Errorf("permissions: invalid rule action %q (want %q or %q)", action, ActionAllow, ActionDeny)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(ruleOp{key: ruleKey{chatID: chatID, tool: tool}, action: action})
}

// Delete removes the GLOBAL rule for tool (a no-op when none exists) and
// persists.
func (s *RuleStore) Delete(tool string) error {
	return s.DeleteForChat(0, tool)
}

// DeleteForChat removes the rule for tool in chatID and persists.
// The delete is issued against fresh disk state even when the
// rule is absent locally (it may have been added by another
// process after load); absent on disk too is a no-op success
// with no write. It removes only that chat's rule: a legacy
// global rule for the same tool, if one exists, is untouched.
func (s *RuleStore) DeleteForChat(chatID int64, tool string) error {
	if s == nil {
		return fmt.Errorf("permissions: rule store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mutateLocked(ruleOp{key: ruleKey{chatID: chatID, tool: NormalizeToolName(tool)}, del: true})
}

// ruleOp is one RuleStore mutation delta, rebased onto fresh
// disk state at flush time.
type ruleOp struct {
	key    ruleKey
	action Action // set only
	del    bool
}

// mutateLocked rebases op onto fresh disk state under flock
// (contract §2): per-path mu, then permissions.json.lock (10s
// bound), re-read, apply only this op's delta, atomic write,
// refresh in-memory from the merged result. No net change
// (delete absent everywhere) writes nothing. A corrupt/
// unsupported reload refuses with the file byte-identical and
// in-memory state kept. A not-landed persist error rolls
// in-memory back to the fresh disk state and returns the error
// (the op is dropped, never queued — see the RuleStore
// comment); a landed write (post-rename dir-fsync error)
// returns nil with a warning log. Callers hold s.mu (write).
func (s *RuleStore) mutateLocked(op ruleOp) error {
	if err := s.saveRefusedLocked(); err != nil {
		return err
	}
	if s.path == "" {
		applyRuleOp(s.rules, op)
		return nil
	}
	dir := filepath.Dir(s.path)
	// rulessave1277: MkdirAll is a no-op on a planted symlink
	// dir, after which the flock, the reload read and the
	// CreateTemp+rename write all landed in the resolved target,
	// outside the intended dir (same class as cardsave1275/
	// keysave1276). Refuse a symlinked/non-directory dir before
	// any of them with an error — the op is dropped, in-memory
	// state is untouched, and a refused allow never takes effect
	// (fail-closed). writeStateLocked then writes through
	// os.OpenRoot so a post-check swap cannot escape either.
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("permissions: rules dir %q is not a directory; refusing to persist", dir)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("permissions: create rules dir: %w", err)
	} else if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("permissions: rules dir %q is not a directory; refusing to persist", dir)
	}
	unlockPath := s.lockPath()
	defer unlockPath()
	lock, err := filelock.Acquire(context.Background(), s.path)
	if err != nil {
		return err
	}
	defer lock.Release()
	fresh, err := s.readDiskRules()
	if err != nil {
		return err
	}
	// Rollback snapshot: fresh disk state, before the delta.
	orig := make(map[ruleKey]Action, len(fresh))
	for k, action := range fresh {
		orig[k] = action
	}
	if !applyRuleOp(fresh, op) {
		s.rules = fresh
		return nil
	}
	landed, err := s.writeStateLocked(fresh)
	if err != nil && !landed {
		s.rules = orig
		return err
	}
	if err != nil {
		// Landed: rename succeeded, only the dir fsync failed.
		// Returning the error would invite a retry/rollback
		// against state already on disk (contract §2).
		log.Printf("permissions: %q write landed but dir fsync failed: %v", s.path, err)
	}
	s.rules = fresh
	return nil
}

// applyRuleOp applies one delta to fresh state, reporting
// whether it changed. A set always writes (even to the same
// action, matching the memory AddFact precedent); a delete of
// an absent key changes nothing.
func applyRuleOp(rules map[ruleKey]Action, op ruleOp) bool {
	if op.del {
		if _, ok := rules[op.key]; !ok {
			return false
		}
		delete(rules, op.key)
		return true
	}
	rules[op.key] = op.action
	return true
}

// List returns all rules sorted by chat, then tool name. ChatID 0
// entries are the legacy global rules.
func (s *RuleStore) List() []Rule {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Rule, 0, len(s.rules))
	for k, action := range s.rules {
		out = append(out, Rule{ChatID: k.chatID, Tool: k.tool, Action: action})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ChatID != out[j].ChatID {
			return out[i].ChatID < out[j].ChatID
		}
		return out[i].Tool < out[j].Tool
	})
	return out
}

// saveRefusedLocked reports the sticky load error when the rules
// file did not load cleanly at construction. Callers must hold
// s.mu. Checked in mutateLocked before any in-memory mutation,
// so a refused allow never takes effect in-process.
func (s *RuleStore) saveRefusedLocked() error {
	if s.loadErr != nil {
		return fmt.Errorf("permissions: save refused, rules file did not load cleanly (fix or delete it and restart): %w", s.loadErr)
	}
	return nil
}

// writeStateLocked writes rules to disk atomically: encode to a
// temp file in the same directory (0600), fsync it, then rename
// over the rules file. It reports whether the write landed
// (rename succeeded): pre-rename errors are not-landed, a
// post-rename dir-fsync error is landed (contract §2). Callers
// must hold s.mu (write) and the flock.
func (s *RuleStore) writeStateLocked(rules map[ruleKey]Action) (bool, error) {
	dir := filepath.Dir(s.path)
	data, err := json.MarshalIndent(persistedRules{Version: 2, Rules: encodeRules(rules)}, "", "  ")
	if err != nil {
		return false, fmt.Errorf("permissions: encode rules: %w", err)
	}
	data = append(data, '\n')
	// rulessave1277: write through os.OpenRoot so a dir swapped
	// for a symlink after mutateLocked's Lstat check cannot make
	// the temp+rename land outside the intended dir. Rename
	// replaces a symlinked target file itself, never follows it.
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, fmt.Errorf("permissions: open rules dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return false, fmt.Errorf("permissions: temp rules file suffix: %w", err)
		}
		tmpName = ".permissions-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return false, fmt.Errorf("permissions: create temp rules file: %w", err)
		}
	}
	if tmp == nil {
		return false, fmt.Errorf("permissions: create temp rules file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return false, fmt.Errorf("permissions: chmod temp rules file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return false, fmt.Errorf("permissions: write temp rules file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return false, fmt.Errorf("permissions: sync temp rules file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return false, fmt.Errorf("permissions: close temp rules file: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(s.path)); err != nil {
		return false, fmt.Errorf("permissions: rename temp rules file: %w", err)
	}
	if err := permissionsSyncDir(dir); err != nil {
		return true, fmt.Errorf("permissions: sync rules dir %q: %w", dir, err)
	}
	return true, nil
}

// encodeRules renders rules as the on-disk map (see
// encodeRuleKey).
func encodeRules(rules map[ruleKey]Action) map[string]Action {
	out := make(map[string]Action, len(rules))
	for k, action := range rules {
		out[encodeRuleKey(k)] = action
	}
	return out
}

// newRequestID returns 32 hex chars (128 bits) of cryptographic
// randomness for a pending approval request (M-F9: cards now
// persist across restart, so the ID is a longer-lived capability).
// Callback data carries it, so it must not be guessable or
// sequential: an attacker who could guess the next ID could
// approve their own tool call.
func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is catastrophic and unrecoverable
		// here; fall back to a timestamp-derived value rather than
		// returning a duplicate ID. (In practice this never
		// happens on a working system.)
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}
