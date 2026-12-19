// Package runs is the in-memory registry of live agent runs
// (multitask harness S1 — design
// muse-notes/hermes/2026-12-14-2330-hermes-multitask-roles-design.md).
//
// A Run is one agent-loop execution. The registry answers the
// "what is running, since when, last activity" question for /status
// with real live values — no model call, no disk read on the status
// path. It is safe for concurrent use (turns and children run on
// their own goroutines).
//
// S1 scope: main (interactive) runs are registered by
// app.runChatTurnWithImages. Children/cron get their own kinds here
// when the role slice (S6) wires them — the struct already carries
// Kind and Role. Persistence (runs.json, checkpoints) is S5.
package runs

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kind is what produced a run.
type Kind string

const (
	KindMain  Kind = "main"
	KindChild Kind = "child"
	KindCron  Kind = "cron"
)

// Status is a run's lifecycle state.
type Status string

const (
	StatusRunning     Status = "running"
	StatusDone        Status = "done"
	StatusFailed      Status = "failed"
	StatusCancelled   Status = "cancelled"
	StatusInterrupted Status = "interrupted"
)

// Run is one agent-loop execution. Values are copied out of the
// registry; a Run returned to a caller is a snapshot and cannot
// race with the next Update.
type Run struct {
	ID             string
	ChatID         int64
	Kind           Kind
	Role           string
	Status         Status
	StartedAt      time.Time
	LastActivityAt time.Time
	Step           int
	Tool           string
	Tokens         int
}

// Registry holds live runs. Zero value is not usable; call New.
type Registry struct {
	mu    sync.Mutex
	idFn  func() string
	nowFn func() time.Time
	byID  map[string]*Run
	order []string
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{idFn: newRunID, nowFn: time.Now, byID: map[string]*Run{}}
}

func newRunID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "r-00000000"
	}
	return "r-" + hex.EncodeToString(b[:])
}

// uniqueIDLocked returns an id not already in use. The generator is
// retried; if it keeps colliding (a broken/constant source) a numeric
// suffix is appended until the id is unique — Begin never overwrites
// an existing entry (Atlas S1 review P3-4).
func (r *Registry) uniqueIDLocked() string {
	base := r.idFn()
	if _, taken := r.byID[base]; !taken {
		return base
	}
	for i := 0; i < 16; i++ {
		id := r.idFn()
		if _, taken := r.byID[id]; !taken {
			return id
		}
	}
	for n := 2; ; n++ {
		id := fmt.Sprintf("%s-%d", base, n)
		if _, taken := r.byID[id]; !taken {
			return id
		}
	}
}

// Begin registers a new running run for chatID and returns its
// snapshot. The ID is unique within the registry (a rare clash is
// retried).
func (r *Registry) Begin(chatID int64, kind Kind, role string) Run {
	if r == nil {
		return Run{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.uniqueIDLocked()
	now := r.nowFn()
	run := &Run{
		ID:             id,
		ChatID:         chatID,
		Kind:           Kind(boundRunLabel(string(kind))),
		Role:           boundRunLabel(role),
		Status:         StatusRunning,
		StartedAt:      now,
		LastActivityAt: now,
	}
	r.byID[id] = run
	r.order = append(r.order, id)
	return *run
}

// Update records the current step and the tool the run is on
// (tool "" clears it — a between-tools / step-start state), and
// bumps LastActivityAt. Step 0 leaves the step number unchanged.
func (r *Registry) Update(id string, step int, tool string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	run, ok := r.byID[id]
	if !ok {
		return
	}
	if step > 0 {
		run.Step = step
	}
	run.Tool = boundRunLabel(tool)
	run.LastActivityAt = r.nowFn()
}

// Touch bumps LastActivityAt only. Unlike Update it leaves Step and
// Tool exactly as they are — calling Update(id, 0, "") here would
// silently clear the tool of a run that is still using it (Atlas
// S1 review residual P3).
func (r *Registry) Touch(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if run, ok := r.byID[id]; ok {
		run.LastActivityAt = r.nowFn()
	}
}

// SetTokens records the run's accumulated provider usage so far
// (the turn event carries the running total, not a delta, so this is
// an absolute set — visible in /status while the run is still live).
func (r *Registry) SetTokens(id string, n int) {
	if r == nil || n < 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if run, ok := r.byID[id]; ok {
		run.Tokens = n
		run.LastActivityAt = r.nowFn()
	}
}

// End closes a run: the entry is removed so the live view only ever
// shows what is running. The status is accepted here for the S3/S5
// history/checkpoint layers (a closed run's outcome will be
// persisted there); S1 records nothing — the in-memory live view
// drops ended runs. Ending an unknown or already-ended run is a
// no-op, which makes the deferred "cancel if still running" pattern
// safe.
func (r *Registry) End(id string, status Status) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byID[id]; !ok {
		return
	}
	delete(r.byID, id)
	for i, oid := range r.order {
		if oid == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

// Active returns the running runs of one chat, oldest first. The
// match is exact for any sign of chatID — Telegram group and
// supergroup ids are negative (-100…), so a negative value is a real
// chat, never a wildcard (Atlas S1 review P2). Use ActiveAll for
// every chat.
func (r *Registry) Active(chatID int64) []Run {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeLocked(func(run *Run) bool { return run.ChatID == chatID })
}

// ActiveAll returns the running runs of every chat, oldest first.
func (r *Registry) ActiveAll() []Run {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeLocked(func(*Run) bool { return true })
}

func (r *Registry) activeLocked(match func(*Run) bool) []Run {
	out := make([]Run, 0, len(r.order))
	for _, id := range r.order {
		run, ok := r.byID[id]
		if !ok || run.Status != StatusRunning || !match(run) {
			continue
		}
		out = append(out, *run)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.Before(out[j].StartedAt) })
	return out
}

// Format renders the /status Runs block for one chat. Empty string
// when nothing is running for that chat.
func (r *Registry) Format(chatID int64) string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	act := r.activeLocked(func(run *Run) bool { return run.ChatID == chatID })
	now := r.nowFn()
	r.mu.Unlock()
	return r.formatRuns(act, now)
}

// FormatAll renders the Runs block for every chat.
func (r *Registry) FormatAll() string {
	if r == nil {
		return ""
	}
	r.mu.Lock()
	act := r.activeLocked(func(*Run) bool { return true })
	now := r.nowFn()
	r.mu.Unlock()
	return r.formatRuns(act, now)
}

func (r *Registry) formatRuns(act []Run, now time.Time) string {
	if len(act) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "▶ running %d", len(act))
	for _, run := range act {
		fmt.Fprintf(&b, "\n  %s %s", run.ID, run.Kind)
		if run.Role != "" {
			fmt.Fprintf(&b, " %s", run.Role)
		}
		if run.Step > 0 {
			fmt.Fprintf(&b, " · step %d", run.Step)
		}
		if run.Tool != "" {
			fmt.Fprintf(&b, " · %s", run.Tool)
		}
		fmt.Fprintf(&b, " · %s", runElapsed(now.Sub(run.StartedAt)))
		if run.Tokens > 0 {
			fmt.Fprintf(&b, " · %s tok", runTokens(run.Tokens))
		}
		fmt.Fprintf(&b, " · since %s", run.StartedAt.Format("15:04"))
	}
	return b.String()
}

func runElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d >= time.Minute {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// maxRunLabelBytes bounds a Kind/Role/Tool label stored in the
// registry, mirroring tools.MaxEchoedNameBytes: real labels are
// short, and the tool name is model-supplied pre-validation text
// (the started event fires with raw tc.Name before any registry or
// gate check), so unbounded it bloats /status by itself.
const maxRunLabelBytes = 64

// boundRunLabel makes a label safe to store and render in /status
// (runlabel643): non-printable and invisible-format runes replaced
// with '_' (a newline in the name injected fake run lines;
// ZWSP/word-joiner/bidi controls are the fmtcap641 class), and
// truncated to maxRunLabelBytes on a rune boundary, ellipsis
// included in the bound. Pure stdlib on purpose: this package must
// stay Windows-buildable, so secret redaction stays at the caller
// seam — app/chats.go passes tools.BoundEchoedName(ev.ToolName),
// the same bound messaging/render.go applies to the same value.
// The registry was the one seam storing the raw name. Innocent
// labels pass through byte-identical, and "" stays "" (the
// between-tools clear).
func boundRunLabel(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if strconv.IsPrint(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s = b.String()
	if len(s) <= maxRunLabelBytes {
		return s
	}
	cut := maxRunLabelBytes - len("...")
	for cut > 0 && s[cut]&0xC0 == 0x80 {
		cut--
	}
	return s[:cut] + "..."
}

func runTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
