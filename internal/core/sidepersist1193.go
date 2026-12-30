package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

// r1193: persist the 1183/1187 side breaker across processes.
//
// The breaker state was an in-memory map, so every fresh CLI
// process (and the daemon after any >cooldown gap) re-burned the
// deterministic empty-content compaction+selector prompts before
// suppression tripped — side=12888, ~20% of the turn ceiling,
// pre-step-1 on song1191. Persisting per-task expiry plus the
// route fingerprint (provider name + model) under DataDir makes
// a fresh process degrade exactly as the in-process breaker
// does: suppressed error, zero provider calls, caller fallback.
// Expiry or a route-fingerprint change re-probes once; a usable
// success clears the entry; extraction empty never trips (1187).
// All IO fails open: a missing/corrupt/unwritable state file
// leaves today's in-memory behaviour untouched. Deterministic
// budget/state logic only; no language/phrasing logic.

type sideBreakerEntry1193 struct {
	Until time.Time `json:"until"`
	Route string    `json:"route"`
}

type sideBreakerState1193 struct {
	Entries map[string]sideBreakerEntry1193 `json:"entries"`
}

// sideRouteFingerprint1193 identifies the route a side call for
// task would take first (cheap tier when routed, else main),
// using the same name+model identity as sameRoute.
func (a *Agent) sideRouteFingerprint1193(task string) string {
	primary, _, _ := a.sideCallRoute(task)
	if primary == nil {
		return ""
	}
	modelName := ""
	if mn, ok := primary.(interface{ ModelName() string }); ok {
		modelName = mn.ModelName()
	}
	return primary.Name() + "\x00" + modelName
}

func (a *Agent) sideBreakerPath1193() string {
	if strings.TrimSpace(a.sideBreakerDir1193) == "" {
		return ""
	}
	return filepath.Join(a.sideBreakerDir1193, "side-breaker.json")
}

// maxSideBreakerStateBytes1267 caps side-breaker.json. The
// writer emits one small entry per side task (expiry + route
// fingerprint), so 64 KiB is generous while still bounded.
const maxSideBreakerStateBytes1267 = 64 << 10

// loadSideBreaker1193 reads persisted entries; any error fails
// open to an empty state. Caller holds sideRouteMu.
func (a *Agent) loadSideBreaker1193() sideBreakerState1193 {
	state := sideBreakerState1193{Entries: map[string]sideBreakerEntry1193{}}
	path := a.sideBreakerPath1193()
	if path == "" {
		return state
	}
	// Bounded read (sidestate1267, statecap pattern): plain
	// os.ReadFile blocked forever opening a FIFO at this path
	// (under sideRouteMu, wedging every side call) and loaded
	// an arbitrarily large file whole. O_NONBLOCK open,
	// regular file only, cap+1 read, over-cap refused into
	// the fail-open leg; symlink-to-regular still followed.
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return state
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return state
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSideBreakerStateBytes1267+1))
	if err != nil || int64(len(data)) > maxSideBreakerStateBytes1267 {
		return state
	}
	if err := json.Unmarshal(data, &state); err != nil || state.Entries == nil {
		return sideBreakerState1193{Entries: map[string]sideBreakerEntry1193{}}
	}
	return state
}

// saveSideBreaker1193 atomically replaces the state file
// (temp file in the same directory + rename, 0600). Errors are
// swallowed: persistence is an optimisation, never a gate.
// Caller holds sideRouteMu.
func (a *Agent) saveSideBreaker1193(state sideBreakerState1193) {
	path := a.sideBreakerPath1193()
	if path == "" {
		return
	}
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	dir := filepath.Dir(path)
	// sidesave1268: a planted symlink at the state dir made
	// MkdirAll no-op and CreateTemp+rename land the state file
	// in the resolved target, outside DataDir. Refuse a
	// symlinked or non-directory state dir into the fail-open
	// leg (a legitimately symlinked DataDir stops persisting;
	// load still follows), then write through os.OpenRoot so a
	// post-check swap cannot escape either. Rename replaces a
	// symlinked target file itself, never follows it.
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	} else if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return
		}
		tmpName = "side-breaker-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return
		}
	}
	if tmp == nil {
		return
	}
	defer root.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = root.Rename(tmpName, filepath.Base(path))
}

// persistedSuppression1193 returns the persisted expiry for task
// when it is live and recorded against the current route.
// Expired or route-mismatched entries are dropped (and the drop
// persisted) so the call re-probes. Caller holds sideRouteMu.
func (a *Agent) persistedSuppression1193(task, route string) (time.Time, bool) {
	state := a.loadSideBreaker1193()
	entry, ok := state.Entries[task]
	if !ok {
		return time.Time{}, false
	}
	if entry.Route != route || !time.Now().Before(entry.Until) {
		delete(state.Entries, task)
		a.saveSideBreaker1193(state)
		return time.Time{}, false
	}
	return entry.Until, true
}

// persistSideBreaker1193 records (or, with a zero until, clears)
// task's suppression. Clearing a task with no entry writes
// nothing, so tasks that never trip (extraction) never create
// the file. Caller holds sideRouteMu.
func (a *Agent) persistSideBreaker1193(task, route string, until time.Time) {
	state := a.loadSideBreaker1193()
	if until.IsZero() {
		if _, ok := state.Entries[task]; !ok {
			return
		}
		delete(state.Entries, task)
	} else {
		state.Entries[task] = sideBreakerEntry1193{Until: until, Route: route}
	}
	a.saveSideBreaker1193(state)
}
