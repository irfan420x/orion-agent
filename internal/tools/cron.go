// Package tools — cron: scheduled jobs (cron_schedule / cron_list /
// cron_cancel / cron_enable) and the scheduler that fires them.
//
// A job is a prompt the agent runs as a turn, on a 5-field cron
// expression, in the chat that created it. The four tools are
// deliberately separate (matching enter_plan_mode / exit_plan_mode)
// instead of one mega-tool: each has one job, one schema, and one
// risk story, and the model cannot confuse "list" arguments with
// "schedule" arguments.
//
// Design:
//
//   - Persistence: jobs live in the shared PlanningStore, in
//     <DataDir>/chats/<chatID>/cron.json (0600, atomic write,
//     flocked load-modify-save, symlink refusal — the exact
//     todo/task/plans pattern), so a daemon restart reloads them
//     with no extra work. In-memory buckets (no data dir) keep a
//     per-bucket copy, like todos. Times are stored in UTC;
//     a job may carry an IANA timezone (M-F7, below) in which
//     its expression is interpreted, and jobs without one are
//     UTC exactly as before.
//   - Ownership: the chat comes from the turn context, exactly as
//     for plans — a job is created in the caller's bucket, and
//     list/cancel resolve the same bucket, so chat B physically
//     cannot see or cancel chat A's jobs (there is no cross-chat
//     lookup to refuse; the bucket is the boundary). Scheduling
//     requires a Telegram chat: a CLI run has no chat to deliver
//     a scheduled turn to, so cron_schedule fails cleanly there
//     instead of creating an undeliverable job. In a GROUP chat,
//     scheduling and cancelling are OWNER-ONLY (F-C9): any
//     allowlisted member could otherwise commit the chat to 20
//     recurring agent turns or cancel the owner's jobs. The
//     owner is the resolved owner (the same owner the
//     TransportAware tools already receive as ToolHost.OwnerID,
//     and the same chat-or-sender rule as CommandEnv.isOwner):
//     in a group the sender must be the owner; in a private
//     chat (chat id == sender id) anyone allowlisted may
//     schedule, and with no owner configured a group refuses
//     everyone (fail closed). cron_list stays readable by any
//     allowlisted member: it is read-only, and the ids it
//     reveals cannot cancel anything without the owner check.
//   - Approval: cron_schedule is ClassNetwork (prompted, Audit 23
//     F-A23W2-15) — a scheduled job is a persistent recurring
//     agent turn, so creating one needs the user's approval.
//     cron_list, cron_cancel and cron_enable stay Safe — they only
//     read or stop Orion's own job files. The scheduled TURN is a normal agent
//     turn on the chat's agent, through the same gate machinery
//     as an interactive turn (the daemon's runner sets the
//     approval context to the job's chat and requester, and the
//     turn runs on the chat's agent with the installed gate) —
//     but the turn is UNATTENDED (F-C3), so it is NOT approved
//     like an interactive turn: persisted "always allow" rules
//     are IGNORED in a scheduled turn, and a destructive or
//     network action inside it is DENIED PROMPTLY, without a
//     prompt card and without waiting the gate's approval
//     window — nobody is present to approve, so waiting would
//     only burn the tick. The denial is fed back to the model
//     as a tool result and is visible in the reply the scheduler
//     sends to the chat, and a turn in which EVERY tool call was
//     gate-denied counts toward the job's consecutive failures
//     (F-C8) instead of recording "ok" — a job that needs a
//     gated tool backs off and is disabled after 5 such runs,
//     instead of firing the same doomed turn forever. A turn
//     refused for the chat's daily token budget (F-C7) is a third
//     outcome: it records last_result "budget-exceeded", leaves
//     the failure count alone, and waits for the budget-midnight
//     reset instead of the next cron slot — never "ok", never a
//     failure, never a minutely re-fire until midnight. Safe tools
//     still run freely in a scheduled turn, exactly as they do
//     interactively.
//   - Per-job provider/model override (M-E5): cron_schedule
//     accepts optional provider/model args. The override is
//     VALIDATED AT SCHEDULE TIME through the app-injected
//     CronOverrideValidator (ToolDeps): the provider must exist
//     in config and be buildable (key present), the model is
//     non-empty and bounded, and a provider-only override stores
//     the model it resolved to — so an invalid override fails
//     when scheduled, never first at 3am. With no validator
//     wired, an override fails closed rather than being stored
//     unvalidated. Only the provider/model NAMES are stored
//     (never keys or base URLs); cron_list shows the override.
//     At fire time the turn is PINNED to the override: the
//     daemon fallback chain does not apply (see
//     App.HandleStreamForChatWithProviderOverride), so a failing
//     override provider fails the job (backoff/disable) instead
//     of silently spending on a provider the job never named,
//     and usage is attributed to the actual provider/model. The
//     override never changes the chat's interactive route. A
//     provider removed from config after scheduling fails the
//     turn explicitly (never a silent default run) and
//     cron_enable re-validates before resuming a disabled job.
//     Jobs without an override are byte-compatible with before.
//   - Safety: a job that fails repeatedly backs off exponentially
//     (1, 2, 4, 8, 16 minutes) and is DISABLED after 5 consecutive
//     failures, so the backoff never grows past 16 minutes — never
//     a hot loop. A corrupt job never poisons the chat (F-C6):
//     each entry is validated on its own at load, and a bad one
//     is quarantined — skipped, listed in cron_list with its
//     reason, removable with cron_cancel — while the valid jobs
//     keep running. Only a file that is not valid JSON at all
//     still fails the whole file, since per-job quarantine needs
//     a parseable file.
//     A chat may hold at most 20 jobs, and the daemon at most 200
//     jobs across all chats (F-C10); a new job must fire at most
//     every 5 minutes — a faster schedule is rejected at creation,
//     never silently coarsened. A disabled job never
//     fires; it stays listed until cancelled, so the owner can
//     see what stopped and re-enable it with cron_enable (same
//     id, same history, failures reset) instead of re-creating
//     it.
//     A job scheduled from a process with no scheduler (F-C11 —
//     `orion daemon` / `orion telegram poll` never start one,
//     only oriond does) is created but WARNS in its confirmation
//     that it will not fire until oriond runs, instead of
//     returning a bare success that silently never delivers.
//   - One-shot jobs (M-F4, cron_once): a single scheduled turn
//     at an absolute (RFC3339) or relative ("in 2h30m") future
//     time, reusing this scheduler and the unattended path —
//     same approval class, owner rule, caps, and per-job
//     provider/model override (M-E5) as cron_schedule. A
//     one-shot fires exactly once and then disappears from the
//     job list, whatever the outcome (ok, error, stopped, or
//     budget-exceeded — there is no retry or backoff). Missed
//     while the daemon was down, it fires late within a 1-hour
//     grace window (cronOnceGrace); past the grace it EXPIRES:
//     never run, left listed disabled with an "expired" result
//     so the owner can see the reminder was missed, removable
//     with cron_cancel and not re-enableable (its moment has
//     passed — schedule a new cron_once). Fire is idempotent
//     (at-most-once): the claim (ClaimedAt) is persisted BEFORE
//     the turn runs, so a crash between fire and outcome record
//     can never double-fire — a claimed one-shot found on a
//     later tick is disabled with a "not re-fired" result
//     instead of running again. The trade-off is explicit: a
//     crash after the claim but before the turn starts loses
//     that one run rather than risking a duplicate.
//   - Per-job timezone (M-F7): cron_schedule and cron_once
//     accept an optional IANA timezone (e.g. "Asia/Singapore",
//     "America/New_York"), validated at schedule time (an
//     unknown zone, and "Local" — host-dependent, not IANA —
//     are rejected; a hand-edited invalid zone is quarantined
//     at load) and stored with the job, so each chat's jobs can
//     carry that chat's zone. A recurring expression is then
//     wall-clock time in that zone and the next run is computed
//     DST-correctly; cron_list shows the zone and the next run
//     in local time alongside the UTC instant. No timezone (or
//     explicit "UTC") is the legacy behaviour, byte-identical
//     on disk. DST policy, explicit: a wall time in the
//     spring-forward GAP (it does not exist) fires at the first
//     valid instant after the gap (02:30 on gap day fires at
//     03:00 local); a wall time in the fall-back OVERLAP (it
//     occurs twice) fires ONCE, at its first occurrence —
//     scheduling during the second pass for a later overlap
//     wall time therefore lands tomorrow, never a second fire
//     the same day. For cron_once, `at` may be a naive local
//     time ("2026-12-13T09:00:00") interpreted in the job's
//     timezone under the same DST policy; without a timezone a
//     naive `at` is ambiguous and rejected. The tzdata database
//     is embedded (time/tzdata) so zone resolution does not
//     depend on the host having one installed.
//   - Missed runs: a run missed by more than 10 minutes (the
//     daemon was down at the scheduled time) is SKIPPED, not run
//     late — a "remind me at 9am" job firing at 6pm after a day
//     of downtime is worse than no run, and a run-late policy
//     would fire a backlog of stale turns on every restart. The
//     skip is recorded in last_result and does NOT count as a
//     failure (downtime is not the job failing).
//   - Scheduler: CronScheduler scans the store's chat buckets on
//     a tick (30s) and runs due jobs through an injected
//     CronRunner — the tools package cannot import core/app (it
//     would cycle), so the daemon installs the runner, exactly
//     like the TransportAware pattern. The runner runs the turn
//     OUTSIDE the store lock (a turn takes minutes; the lock is
//     held only for load and for the ID-scoped outcome update),
//     and turns for one chat are serialised against user turns
//     by the per-chat turn lock in app.runChatTurn, so a
//     scheduled turn can never overlap a user turn in the same
//     chat. Chats run in PARALLEL, bounded by a worker pool
//     (cronMaxWorkers, F-C2): one chat's slow turn never delays
//     another chat's scan or run, and a tick never double-fires
//     a job — each chat is claimed per tick (inFlight), so an
//     overlapping tick skips only the chats still running, never
//     the whole tick. Within one chat, jobs still run strictly
//     one after another. Every scheduled turn gets a deadline
//     (cronTurnTimeout, F-C2): a hung provider or stuck tool
//     ends the turn as a failure (backoff/disable accounting),
//     never holds a worker forever. A job is judged against the
//     missed window at the time it is actually processed, not
//     the tick start — a job that crossed the window while
//     queued behind a slow chat is skipped, not run late.
//     Claim-before-run (F-C4): a due job's NextRun is advanced
//     in the store BEFORE its turn runs, so a daemon crash or
//     restart mid-turn cannot re-fire the same slot — the slot
//     is consumed even if the turn never finishes, and an
//     outcome-save failure is retried once with the failure
//     counted instead of silently dropping the outcome and
//     re-firing. A turn the owner stops deliberately (/stop, or
//     cron_cancel on the running job — F-C5) records "stopped",
//     consumes the slot, and does NOT count toward the 5-strike
//     disable: a stop is not a failure. A turn interrupted by
//     daemon shutdown (F-C19) records "shutdown" instead: same
//     accounting (slot consumed, no failure strike), honest
//     wording — a shutdown is not the job's fault either, and
//     its outcome is applied best-effort, not dropped.
//     A successful turn that runs longer than the gap to its
//     next slot (F-C18) does not leave a next run in the past:
//     the next run is the next cron occurrence after the turn
//     finished, so the next tick cannot re-fire it at once —
//     only slots the turn already outlasted are skipped, and
//     a turn that finishes before its next slot keeps it.
package tools

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	// Embedded tzdata (M-F7): IANA zone resolution for per-job
	// timezones must not depend on the host having a tzdata
	// package installed (a minimal container or a stripped
	// laptop install would otherwise reject every zone).
	_ "time/tzdata"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/security"
)

// cronJobsFile is the per-chat jobs file, next to todos.json,
// tasks.json and plans.json.
const cronJobsFile = "cron.json"

const (
	// cronMaxJobsPerChat bounds one chat's jobs. 20 recurring
	// turns is already a lot of unattended agent work; the cap
	// keeps one chat from scheduling a denial-of-service on its
	// own budget.
	cronMaxJobsPerChat = 20
	// cronMaxJobsTotal bounds jobs across ALL chats (F-C10).
	// The scheduler scans every chat bucket on each 30s tick
	// and runs due turns through an 8-worker pool, so the total
	// number of jobs bounds the tick scan and the worst-case
	// burst of due turns. 200 is ten chats at the per-chat cap:
	// far above what a single-operator daemon serves, far below
	// anything that would swamp the tick. The per-chat cap
	// still applies on top of this one.
	cronMaxJobsTotal = 200
	// cronMinInterval is the minimum interval between two runs
	// of one job (F-C10): a new job may fire at most every 5
	// minutes. Without a floor, one chat with 20 minutely jobs
	// commits 20 full agent turns a minute, and the only brake
	// is the per-chat daily token budget. 5 minutes matches the
	// scheduler's own granularity (a 30s tick, minute-granular
	// schedules) while still allowing genuinely frequent
	// reminders; anything faster is rejected at creation,
	// never silently coarsened.
	cronMinInterval = 5 * time.Minute
	// cronMinIntervalScanWindow bounds the minimum-interval
	// check: the fastest gap between two consecutive runs is
	// measured over the next 7 days. A schedule with fewer than
	// two runs in that window fires days apart by definition, so
	// it passes without a measurable gap. The scan covers the
	// WHOLE window — there is deliberately no run-count cap
	// (P2-D R3): the fastest gap can sit arbitrarily late in
	// the window (a schedule firing every 5 minutes all day
	// with a 22:57 → 23:00 gap puts its 3-minute gap 140+
	// runs in), and a cap would report a 5-minute minimum for
	// a schedule that fires 3 minutes apart. The scan stays
	// cheap without a cap: consecutive nextAfter calls scan
	// disjoint minutes, so the whole window costs at most its
	// own length in match tests (~10k), plus one overshoot call
	// past the window for sparse schedules.
	cronMinIntervalScanWindow = 7 * 24 * time.Hour
	// cronMaxFailures is the consecutive-failure count at which
	// a job is disabled (never a hot loop).
	cronMaxFailures = 5
	// cronMaxBackoff caps the exponential failure backoff.
	cronMaxBackoff = 60 * time.Minute
	// cronMissedWindow is how late a run may be before it is
	// skipped instead of run (see the header: missed runs are
	// skipped, not run late).
	cronMissedWindow = 10 * time.Minute
	// cronOnceGrace is how late a one-shot job (M-F4) may fire
	// after its scheduled time before it expires instead. It
	// is longer than the recurring missed window on purpose: a
	// recurring job skipped once fires again on its next slot,
	// but a one-shot reminder missed by an 11-minute restart
	// would be lost entirely — firing up to an hour late is
	// still useful, firing a day late is not.
	cronOnceGrace = time.Hour
	// cronMaxPromptRunes bounds one job's prompt.
	cronMaxPromptRunes = 2000
	// cronMaxJobIDRunes bounds a job id argument.
	cronMaxJobIDRunes = 64
	// cronMaxProviderRunes / cronMaxModelRunes bound a per-job
	// provider/model override (M-E5). Provider names are short
	// config keys; model ids can be long vendor paths but never
	// hundreds of characters. The bounds keep a hand-edited or
	// model-invented override from bloating the job record.
	cronMaxProviderRunes = 64
	cronMaxModelRunes    = 200
	// cronDefaultTick is the scheduler's scan interval. Jobs
	// fire at minute granularity, so 30s keeps the worst firing
	// delay under a minute without busy-scanning.
	cronDefaultTick = 30 * time.Second
	// cronMaxWorkers bounds how many chats' scheduled turns run
	// at once (F-C2), across all concurrent ticks: the pool is
	// scheduler-level, not per tick, so overlapping ticks share
	// one bound. A tick with more due chats than this queues
	// the rest behind the pool — bounded, so a burst of due
	// jobs cannot spawn an unbounded pile of agent turns, and
	// one chat's long turn delays other chats only up to the
	// pool bound. 8 is far above the chats a daemon normally
	// serves at once, and far below any resource concern.
	cronMaxWorkers = 8
	// cronTurnTimeout bounds one scheduled turn (F-C2). A turn
	// that has not finished within this long ends as a failure
	// (backoff/disable accounting), so a hung provider or a
	// stuck tool cannot hold a worker — or a chat — forever.
	// 10 minutes is five times the agent's per-step timeout
	// (120s, internal/core/agent.go) and the same length as the
	// missed window: a healthy multi-step turn finishes in a
	// few minutes, while a turn that has run longer than the
	// missed window is already too late by the scheduler's own
	// definition. The gate's 90s approval window never applies
	// here — unattended turns deny gated tools promptly (F-C3)
	// instead of waiting for approval.
	cronTurnTimeout = 10 * time.Minute
	// Cancellation can become visible before a runner publishes its
	// already-finishing outcome. Only daemon shutdown gets a bounded
	// handoff window; owner stop and the hard deadline stay immediate.
	cronShutdownResultGrace = 250 * time.Millisecond
	// cronSearchYears bounds the next-run search: a schedule
	// that cannot fire within 5 years (e.g. Feb 29 on a
	// non-leap cycle the search somehow misses) is an error,
	// not an unbounded loop.
	cronSearchYears = 5
)

// ---------------------------------------------------------------- expression

// cronFieldNames names the five fields, in order, for error
// messages that say WHICH field is bad.
var cronFieldNames = [5]string{"minute", "hour", "day-of-month", "month", "day-of-week"}

// cronFieldBounds are the valid ranges per field. Day-of-week
// accepts 0-7 (7 is Sunday, normalised to 0); the rest are the
// standard ranges.
var cronFieldBounds = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}

// cronSchedule is a parsed 5-field expression: one bitmask per
// field (bit n set = value n matches) plus whether the
// day-of-month / day-of-week fields were unrestricted ("*") —
// the OR semantics for those two fields need to know that.
type cronSchedule struct {
	minute, hour, dom, month, dow uint64
	domStar, dowStar              bool
}

// parseCronExpression parses a 5-field cron expression
// ("minute hour day-of-month month day-of-week"). Supported per
// field: "*" (any), lists ("1,2,5"), ranges ("1-5"), steps
// ("*/15", "1-30/5", "2/10"). Month/day names (JAN, MON) and
// @-shorthands (@daily) are NOT supported — they are rejected
// with an error naming the field, so a model that tries one
// learns the supported syntax instead of silently scheduling
// something else. Numbers must be in range; a step must be >= 1.
func parseCronExpression(expr string) (*cronSchedule, error) {
	// Bound the stored/re-parsed size first (cronexprcap616):
	// this is the single choke point, so creation rejects,
	// load quarantines, and fire paths error on the same cap.
	if err := cronExpressionCapError(expr); err != nil {
		return nil, err
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron expression %q must have exactly 5 fields (minute hour day-of-month month day-of-week), got %d", expr, len(fields))
	}
	s := &cronSchedule{}
	for i, f := range fields {
		mask, star, err := parseCronField(f, cronFieldNames[i], cronFieldBounds[i][0], cronFieldBounds[i][1])
		if err != nil {
			return nil, err
		}
		switch i {
		case 0:
			s.minute = mask
		case 1:
			s.hour = mask
		case 2:
			s.dom, s.domStar = mask, star
		case 3:
			s.month = mask
		case 4:
			s.dow, s.dowStar = mask, star
		}
	}
	// Day-of-week 7 is Sunday: fold it onto bit 0 so matching
	// only ever tests 0-6.
	if s.dow&(1<<7) != 0 {
		s.dow |= 1 << 0
		s.dow &^= 1 << 7
	}
	// Full-week dow spellings via the Sunday alias ("0-6",
	// "1-7") are unrestricted too (dowstar615): their masks
	// miss bit 7 / bit 0, so the 0-7 coverage check in
	// parseCronField left dowStar false.
	if cronDowUnrestricted(s.dow) {
		s.dowStar = true
	}
	return s, nil
}

// parseCronField parses one field into a bitmask. star reports
// whether the field is unrestricted: "*" or any spelling whose
// mask covers the whole range (cronstar614).
func parseCronField(field, name string, min, max int) (mask uint64, star bool, err error) {
	if field == "" {
		return 0, false, fmt.Errorf("cron expression: %s field is empty", name)
	}
	// A field is a comma-separated list of items; each item is
	// "base" or "base/step".
	for _, item := range strings.Split(field, ",") {
		if item == "" {
			return 0, false, fmt.Errorf("cron expression: %s field %q has an empty list item", name, field)
		}
		base, stepStr, hasStep := strings.Cut(item, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n < 1 {
				return 0, false, fmt.Errorf("cron expression: %s field %q has an invalid step %q (want a number >= 1)", name, field, stepStr)
			}
			step = n
		}
		lo, hi := min, max
		if base != "*" {
			if strings.Contains(base, "-") {
				a, b, found := strings.Cut(base, "-")
				if !found || a == "" || b == "" || strings.Contains(b, "-") {
					return 0, false, fmt.Errorf("cron expression: %s field %q has an invalid range %q (want \"low-high\")", name, field, base)
				}
				var err error
				lo, err = parseCronNumber(a, name, field, min, max)
				if err != nil {
					return 0, false, err
				}
				hi, err = parseCronNumber(b, name, field, min, max)
				if err != nil {
					return 0, false, err
				}
				if lo > hi {
					return 0, false, fmt.Errorf("cron expression: %s field %q has a reversed range %q (low must be <= high)", name, field, base)
				}
			} else {
				n, err := parseCronNumber(base, name, field, min, max)
				if err != nil {
					return 0, false, err
				}
				lo, hi = n, n
				// A bare number with a step ("2/10") means
				// n-max/step, as in standard cron: the step
				// runs from n up to the field max, so "2/10"
				// matches 2, 12, 22, ... — not just 2.
				if hasStep {
					hi = max
				}
			}
		} else if item == "*" && !hasStep && len(strings.Split(field, ",")) == 1 {
			star = true
		}
		for v := lo; v <= hi; v += step {
			mask |= 1 << uint(v)
		}
	}
	// Full coverage is unrestricted however spelled ("*/1",
	// "1-31"): without this, dayMatches OR semantics let a
	// matches-every-day field swallow its restricted partner.
	if cronFieldCoversAll(mask, min, max) {
		star = true
	}
	return mask, star, nil
}

// parseCronNumber parses one number in a field, rejecting
// non-numbers (JAN, MON, "@daily" fragments) and out-of-range
// values with an error naming the field.
func parseCronNumber(s, name, field string, min, max int) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("cron expression: %s field %q has a non-numeric value %q (month/day names and @-shorthands are not supported; use numbers)", name, field, s)
	}
	if n < min || n > max {
		return 0, fmt.Errorf("cron expression: %s field %q has value %d out of range %d-%d", name, field, n, min, max)
	}
	return n, nil
}

// matches reports whether t (in UTC) matches the schedule. The
// day-of-month / day-of-week rule is standard cron OR
// semantics: when both are restricted, the day matches when
// EITHER matches; when one is "*", the other decides; when both
// are "*", every day matches.
func (s *cronSchedule) matches(t time.Time) bool {
	if s.minute&(1<<uint(t.Minute())) == 0 {
		return false
	}
	if s.hour&(1<<uint(t.Hour())) == 0 {
		return false
	}
	if s.month&(1<<uint(t.Month())) == 0 {
		return false
	}
	return s.dayMatches(t)
}

// dayMatches is the day-of-month / day-of-week half of matches:
// a day matches when both fields are unrestricted, when the one
// restricted field matches, or — when both are restricted —
// when either matches (Vixie cron OR semantics).
func (s *cronSchedule) dayMatches(t time.Time) bool {
	domMatch := s.dom&(1<<uint(t.Day())) != 0
	dowMatch := s.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case s.domStar && s.dowStar:
		return true
	case s.domStar:
		return dowMatch
	case s.dowStar:
		return domMatch
	default:
		return domMatch || dowMatch
	}
}

// nextMinute returns the first set minute in the minute mask at
// or after min, or -1 when no minute later in the hour matches.
func (s *cronSchedule) nextMinute(min int) int {
	for m := min; m <= 59; m++ {
		if s.minute&(1<<uint(m)) != 0 {
			return m
		}
	}
	return -1
}

// nextAfter returns the next time strictly after `after` that
// matches the schedule. The search is field-wise, not minute by
// minute (F-C28): a month that cannot match jumps to the 1st of
// the next month, a day that cannot match jumps to midnight
// tomorrow, an hour that cannot match jumps to the next hour,
// and within an hour the next set minute is taken directly.
// Each step skips only times that cannot match — the month/day/
// hour/minute checks are exactly the matches() checks — so the
// returned time is identical to the old minute scan, but the
// worst case drops from ~2.6M iterations (Feb 29, 5-year cap)
// to a few thousand: at most 60 month jumps, ~1,826 day jumps,
// and the hours/minutes of the matching day. The search is
// still bounded: a schedule that cannot fire within
// cronSearchYears is an error, not an unbounded loop.
func (s *cronSchedule) nextAfter(after time.Time) (time.Time, error) {
	t := after.UTC().Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(cronSearchYears, 0, 0)
	for !t.After(limit) {
		if s.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, time.UTC)
			continue
		}
		if s.hour&(1<<uint(t.Hour())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
			continue
		}
		if m := s.nextMinute(t.Minute()); m >= 0 {
			return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), m, 0, 0, time.UTC), nil
		}
		t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, time.UTC)
	}
	return time.Time{}, fmt.Errorf("cron expression has no run in the next %d years", cronSearchYears)
}

// nextRunAfter parses expr and returns its next run strictly
// after `after`.
func nextRunAfter(expr string, after time.Time) (time.Time, error) {
	s, err := parseCronExpression(expr)
	if err != nil {
		return time.Time{}, err
	}
	return s.nextAfter(after)
}

// cronMaxTimezoneRunes bounds a stored IANA zone name; the
// longest real names are well under this.
const cronMaxTimezoneRunes = 64

// parseCronTimezone validates an IANA timezone name (M-F7) and
// returns its location and the canonical name to store. An empty
// name and explicit "UTC" both mean the legacy UTC behaviour and
// store as "" (byte-identical with pre-timezone jobs). "Local"
// is rejected: it is the host's zone, not an IANA name, so a job
// carrying it would silently change meaning if the daemon moved
// hosts.
func parseCronTimezone(name string) (loc *time.Location, stored string, err error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "UTC" {
		return time.UTC, "", nil
	}
	if utf8.RuneCountInString(name) > cronMaxTimezoneRunes {
		return nil, "", fmt.Errorf("timezone %q is too long (max %d characters)", name, cronMaxTimezoneRunes)
	}
	if name == "Local" {
		return nil, "", fmt.Errorf("timezone %q is not an IANA timezone name: use a zone like \"Asia/Singapore\" or \"America/New_York\" (or omit timezone for UTC)", name)
	}
	for _, r := range name {
		if r <= ' ' || r == 0x7f {
			return nil, "", fmt.Errorf("timezone %q must not contain whitespace or control characters (want an IANA name like \"Asia/Singapore\")", name)
		}
	}
	loc, err = time.LoadLocation(name)
	if err != nil {
		return nil, "", fmt.Errorf("timezone %q is not a known IANA timezone (want e.g. \"Asia/Singapore\" or \"America/New_York\")", name)
	}
	return loc, loc.String(), nil
}

// jobLocation resolves a stored job's timezone (M-F7). A loaded
// job's zone already passed validation; an error here means the
// record is corrupt and the caller must not guess a zone.
func (j *CronJob) jobLocation() (*time.Location, error) {
	loc, _, err := parseCronTimezone(j.Timezone)
	return loc, err
}

// sameWallClock reports whether t's wall-clock reading in its
// own location equals the naive wall time (carried in a UTC
// container).
func sameWallClock(t, wall time.Time) bool {
	return t.Year() == wall.Year() && t.Month() == wall.Month() && t.Day() == wall.Day() &&
		t.Hour() == wall.Hour() && t.Minute() == wall.Minute() && t.Second() == wall.Second()
}

// resolveWallTime maps a naive wall-clock time (carried in a UTC
// container) to the instant it denotes in loc, under the M-F7
// DST policy: an ambiguous wall time (fall-back overlap) maps to
// its FIRST occurrence; a nonexistent wall time (spring-forward
// gap) maps to the first valid instant after the gap (the
// transition instant itself, e.g. 03:00 local). Go's time.Date
// deliberately does not guarantee either choice, so the mapping
// is computed from the zone offsets around the wall time: every
// offset the zone uses near it yields a candidate instant, a
// candidate is real when its wall reading matches, and when no
// candidate matches the wall time is in a gap whose end is the
// offset-transition instant between the bracketing candidates.
func resolveWallTime(loc *time.Location, wall time.Time) time.Time {
	offsets := map[int]bool{}
	for _, d := range []time.Duration{-48 * time.Hour, -24 * time.Hour, 0, 24 * time.Hour, 48 * time.Hour} {
		_, off := wall.Add(d).In(loc).Zone()
		offsets[off] = true
	}
	var earliest time.Time
	var lo, hi time.Time // bracketing guesses for the gap search
	for off := range offsets {
		cand := wall.Add(-time.Duration(off) * time.Second)
		if lo.IsZero() || cand.Before(lo) {
			lo = cand
		}
		if hi.IsZero() || cand.After(hi) {
			hi = cand
		}
		if sameWallClock(cand.In(loc), wall) && (earliest.IsZero() || cand.Before(earliest)) {
			earliest = cand
		}
	}
	if !earliest.IsZero() {
		return earliest
	}
	// Gap: the transition instant lies between the guesses.
	// Binary-search the first instant carrying the new offset;
	// that instant's wall reading is the first valid local time
	// after the gap.
	_, loOff := lo.In(loc).Zone()
	if _, hiOff := hi.In(loc).Zone(); hiOff == loOff {
		// No transition between the guesses (should not happen
		// for a real gap): fall back to Go's normalisation
		// rather than inventing an instant.
		return time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, loc)
	}
	for hi.Sub(lo) > time.Second {
		mid := lo.Add(hi.Sub(lo) / 2)
		if _, off := mid.In(loc).Zone(); off == loOff {
			lo = mid
		} else {
			hi = mid
		}
	}
	return hi
}

// nextAfterLoc returns the next instant strictly after `after`
// whose wall-clock reading in loc matches the schedule (M-F7).
// The search runs in naive wall time (the existing field-jump
// nextAfter over a UTC container) and each candidate wall time
// is mapped to an instant by resolveWallTime, so the DST gap /
// overlap policy lives in exactly one place. A candidate whose
// instant is not after `after` — scheduling during the second
// pass of an overlap, whose first occurrence has passed — is
// skipped to the next wall candidate, which is what makes an
// overlap wall time fire once, at its first occurrence. UTC is
// the plain nextAfter, unchanged.
func (s *cronSchedule) nextAfterLoc(after time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil || loc == time.UTC {
		return s.nextAfter(after)
	}
	local := after.In(loc)
	wallAfter := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), 0, time.UTC)
	limit := wallAfter.AddDate(cronSearchYears, 0, 1)
	candidate, err := s.nextAfter(wallAfter)
	if err != nil {
		return time.Time{}, err
	}
	for {
		if candidate.After(limit) {
			return time.Time{}, fmt.Errorf("cron expression has no run in the next %d years", cronSearchYears)
		}
		if instant := resolveWallTime(loc, candidate); instant.After(after) {
			return instant, nil
		}
		candidate, err = s.nextAfter(candidate)
		if err != nil {
			return time.Time{}, err
		}
	}
}

// nextRunAfterTZ parses expr and returns its next run strictly
// after `after`, interpreting the expression in the named zone
// (M-F7; "" is UTC).
func nextRunAfterTZ(expr string, after time.Time, timezone string) (time.Time, error) {
	s, err := parseCronExpression(expr)
	if err != nil {
		return time.Time{}, err
	}
	loc, _, err := parseCronTimezone(timezone)
	if err != nil {
		return time.Time{}, err
	}
	return s.nextAfterLoc(after, loc)
}

// ---------------------------------------------------------------- job + store

// CronJob is one scheduled job. Times are stored as RFC3339
// UTC instants; the optional Timezone (M-F7) is the zone the
// expression is interpreted in (see the header). LastResult is a short
// human-readable outcome of the last run/skip ("ok", "error: ...",
// "skipped: ...", "disabled after 5 consecutive failures: ...",
// "budget-exceeded: ..." — the chat's daily token budget was
// exhausted, see ErrBudgetExceeded).
type CronJob struct {
	ID                  string `json:"id"`
	ChatID              int64  `json:"chat_id"`
	Requester           int64  `json:"requester"`
	Expression          string `json:"expression,omitempty"`
	Prompt              string `json:"prompt"`
	CreatedAt           string `json:"created_at"`
	NextRun             string `json:"next_run"`
	LastRun             string `json:"last_run,omitempty"`
	LastResult          string `json:"last_result,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	Disabled            bool   `json:"disabled"`
	// Provider/Model are the optional per-job override (M-E5):
	// both set (validated at schedule time, model resolved) or
	// both empty (the chat's effective route). Names only —
	// never a key or base URL. omitempty keeps pre-override
	// jobs byte-identical on disk.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// OneShot marks a cron_once job (M-F4): no Expression,
	// NextRun is its single fire time, and it is removed after
	// firing. ClaimedAt is the persisted pre-run claim that
	// makes the fire idempotent (see the header); it is only
	// ever set on a one-shot. omitempty keeps recurring jobs
	// byte-identical on disk.
	OneShot   bool   `json:"one_shot,omitempty"`
	ClaimedAt string `json:"claimed_at,omitempty"`
	// Timezone is the optional IANA zone the expression (or a
	// naive one-shot `at`) is interpreted in (M-F7). Empty is
	// UTC, the legacy behaviour; omitempty keeps pre-timezone
	// jobs byte-identical on disk.
	Timezone string `json:"timezone,omitempty"`
	// Watcher marks an owner-opt-in proactive watcher preset
	// (M-J3, watcher.go): morning/news/price with quiet hours,
	// dedupe state, and a daily token allowance. Nil for an
	// ordinary cron job; omitempty keeps pre-watcher jobs
	// byte-identical on disk. Only the owner-only /watch command
	// creates one — no model tool can.
	Watcher *WatcherState `json:"watcher,omitempty"`
}

// CronOverrideValidator validates a requested per-job
// provider/model override against live config at schedule time
// (M-E5) and returns the canonical pair to store: the provider
// key and the exact model (a provider-only request resolves the
// entry's model). The app injects it through ToolDeps because
// this package does not import config; it must reject a provider
// that is unknown, unconfigured or unbuildable (e.g. no API key)
// and must never return or name secret material.
type CronOverrideValidator func(provider, model string) (string, string, error)

// cronOverrideShapeError checks the override pair's SHAPE (no
// config knowledge): both set or both empty, bounded, and free
// of whitespace/control characters. It is the schedule-time
// check before the validator and the load-time quarantine check
// for hand-edited files, so the two can never drift.
func cronOverrideShapeError(provider, model string) error {
	if (provider == "") != (model == "") {
		return fmt.Errorf("provider and model override must be set together (got provider %q, model %q)", provider, model)
	}
	if provider == "" {
		return nil
	}
	if n := utf8.RuneCountInString(provider); n > cronMaxProviderRunes {
		return fmt.Errorf("provider override is too long (%d runes, max %d)", n, cronMaxProviderRunes)
	}
	if n := utf8.RuneCountInString(model); n > cronMaxModelRunes {
		return fmt.Errorf("model override is too long (%d runes, max %d)", n, cronMaxModelRunes)
	}
	for _, r := range provider {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("provider override %q must not contain whitespace or control characters", provider)
		}
	}
	for _, r := range model {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("model override %q must not contain whitespace or control characters", model)
		}
	}
	return nil
}

// nextRunTime parses the job's NextRun. A job that fails this
// never passed load validation; the scheduler treats it as
// corrupt and skips it rather than crashing.
func (j *CronJob) nextRunTime() (time.Time, error) {
	t, err := time.Parse(time.RFC3339, j.NextRun)
	if err != nil {
		return time.Time{}, fmt.Errorf("job %q has an unparsable next run %q: %w", j.ID, j.NextRun, err)
	}
	return t, nil
}

// loadCronJobs returns the chat's jobs in creation order. Call
// with s.mu held AND the cron file lock (lockState) already
// taken — flock first, then mu (F-C27: holding mu across the
// flock wait blocked every other chat's planning operation).
// For the in-memory path the flock is a no-op, so mu alone
// serialises. A corrupt file is an error, never a silent reset: silently dropping a chat's
// scheduled jobs would hide data loss — and a dropped job that
// keeps firing from a stale in-memory copy would be worse.
//
// Corruption is per job, not per file (F-C6): each entry is
// validated on its own, and an entry that fails validation is
// QUARANTINED — skipped, never run, but kept in the file in its
// original position with its reason, so the valid jobs keep
// running and the owner can see the bad one in cron_list and
// remove it with cron_cancel instead of hand-editing cron.json
// on disk. The validation rules are unchanged (missing or
// duplicate id, invalid expression, empty prompt, unparsable
// next run, negative failure count) plus the hand-edit checks
// (F-C14): a prompt over the 2000-rune cap, a chat id that is
// missing or does not match this bucket, a requester that is
// not a Telegram user id, and an unparsable created/last-run
// time. Only the handling changed, from whole-file failure to
// per-job quarantine. The one case that still fails the whole
// file is a file that cannot be parsed at all (not valid JSON):
// per-job quarantine is impossible without a parseable file, so
// that stays a loud error, exactly as before.
func loadCronJobs(s *PlanningStore, dir, key string) (*cronJobsDoc, error) {
	var raw []*CronJob
	if dir == "" {
		b := s.bucket(key)
		raw = make([]*CronJob, len(b.cronJobs))
		for i, j := range b.cronJobs {
			if j == nil {
				continue
			}
			cp := *j
			raw[i] = &cp
		}
		return validateCronJobs(raw, cronBucketChatID(s, dir, key)), nil
	}
	if err := checkPlanningDir(dir, s.dataDir); err != nil {
		return nil, err
	}
	data, err := readStateFile(filepath.Join(dir, cronJobsFile))
	if err != nil {
		if os.IsNotExist(err) {
			return &cronJobsDoc{}, nil
		}
		return nil, err
	}
	var doc struct {
		Jobs []*CronJob `json:"jobs"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("corrupt cron jobs file %q: %w (fix or remove the file to recover)", filepath.Join(dir, cronJobsFile), err)
	}
	if doc.Jobs == nil {
		return &cronJobsDoc{}, nil
	}
	return validateCronJobs(doc.Jobs, cronBucketChatID(s, dir, key)), nil
}

// cronBucketChatID returns the chat id a bucket belongs to, or 0
// when the bucket carries none to check against. The id is only
// trusted when the bucket's own shape says it: an on-disk bucket
// is <dataDir>/chats/<id> (a dirFunc directory, or the "local"
// directory, has no chat id to match — its parent is not
// <dataDir>/chats), and an in-memory bucket is "chat:<id>"
// ("local" has none). Callers pass 0 as "unknown": the shape
// checks in validateCronJobs still apply, only the bucket-match
// check is skipped.
func cronBucketChatID(s *PlanningStore, dir, key string) int64 {
	if dir != "" {
		if s != nil && s.dataDir != "" && filepath.Dir(dir) == filepath.Join(s.dataDir, "chats") {
			if id, err := strconv.ParseInt(filepath.Base(dir), 10, 64); err == nil && id != 0 {
				return id
			}
		}
		return 0
	}
	if strings.HasPrefix(key, "chat:") {
		if id, err := strconv.ParseInt(strings.TrimPrefix(key, "chat:"), 10, 64); err == nil && id != 0 {
			return id
		}
	}
	return 0
}

// cronJobEntry is one entry of a chat's cron file, in file
// order. reason is "" for a valid job; a non-empty reason means
// the job is quarantined (F-C6) — it never runs, but the entry
// stays in the file so a later save does not silently delete
// it, and so the owner can inspect and cancel it.
type cronJobEntry struct {
	job    *CronJob // as stored; nil for a null entry
	reason string   // "" = valid; otherwise why the job is quarantined
}

// cronJobsDoc is one chat's loaded cron file: every entry in
// file order, each either valid or quarantined with its reason.
// Callers work with validJobs() and save the whole doc, so a
// quarantined entry survives any load-modify-save round trip
// (schedule, cancel, outcome apply) until the owner cancels it.
type cronJobsDoc struct {
	entries []cronJobEntry
}

// validJobs returns the valid jobs in file order. The returned
// jobs share pointers with the doc's entries, so mutating one
// (an outcome apply) is visible when the doc is saved.
func (d *cronJobsDoc) validJobs() []*CronJob {
	out := make([]*CronJob, 0, len(d.entries))
	for _, e := range d.entries {
		if e.reason == "" {
			out = append(out, e.job)
		}
	}
	return out
}

// quarantined returns the quarantined entries in file order.
func (d *cronJobsDoc) quarantined() []cronQuarantinedJob {
	var out []cronQuarantinedJob
	for _, e := range d.entries {
		if e.reason != "" {
			out = append(out, cronQuarantinedJob{job: e.job, reason: e.reason})
		}
	}
	return out
}

// hasID reports whether any entry (valid or quarantined)
// carries id — a newly minted id must not collide with a
// quarantined one either, or the new job would load as a
// duplicate and be quarantined on the next read.
func (d *cronJobsDoc) hasID(id string) bool {
	for _, e := range d.entries {
		if e.job != nil && e.job.ID == id {
			return true
		}
	}
	return false
}

// append adds a valid job at the end of the file.
func (d *cronJobsDoc) append(job *CronJob) {
	d.entries = append(d.entries, cronJobEntry{job: job})
}

// removeFirstByID removes the first entry (in file order) whose
// id matches, valid or quarantined, and reports whether it
// found one and whether the removed entry was quarantined. A
// quarantined entry is therefore cancellable by id exactly like
// a valid one; when a valid job and a quarantined entry share an
// id, the first in file order goes first. Note a quarantined
// duplicate can promote: removing the earlier twin frees the id,
// so the later entry loads as valid on the next read (it now
// holds the id alone) — a second cancel then removes it as a
// valid job. An entry with no id cannot be addressed this way —
// it stays listed with its reason until the file is fixed by hand.
func (d *cronJobsDoc) removeFirstByID(id string) (wasQuarantined bool, found bool) {
	for i, e := range d.entries {
		if e.job == nil || e.job.ID != id {
			continue
		}
		wasQuarantined = e.reason != ""
		d.entries = append(d.entries[:i], d.entries[i+1:]...)
		return wasQuarantined, true
	}
	return false, false
}

// cronQuarantinedJob is one quarantined entry: the job as stored
// (nil for a null entry) and why it failed validation. It is
// never run and never trusted — only listed and cancellable.
type cronQuarantinedJob struct {
	job    *CronJob
	reason string
}

// id returns the entry's id, or "(no id)" when the entry has
// none (a missing-id entry cannot be cancelled by id).
func (q cronQuarantinedJob) id() string {
	if q.job == nil || q.job.ID == "" {
		return "(no id)"
	}
	return q.job.ID
}

// validateCronJobs applies the load validation rules to each
// entry independently (F-C6): missing or duplicate id, invalid
// expression, empty prompt, unparsable next run, negative
// failure count. A failing entry is quarantined with its reason
// instead of failing the whole file. The first entry carrying an
// id wins it — a later entry with the same id is a duplicate
// even when the first entry was itself quarantined, so ids stay
// unambiguous for cancel.
//
// Hand-edited fields (F-C14) are validated the same way, after
// the original rules so their reasons stay stable: a prompt over
// the 2000-rune creation cap; a chat id that is missing, or does
// not match the bucket the file was loaded from (chatID, 0 when
// the bucket carries none — see cronBucketChatID); a requester
// that is not a Telegram user id (positive, non-zero); a missing
// or unparsable created time; an unparsable last-run time (empty
// means "never ran" and is fine). The scheduler already fires
// with the BUCKET's chat id, never the stored one, so a wrong
// ChatID cannot redirect a run — but the entry is still
// quarantined instead of trusted, because a file that disagrees
// with its bucket about where it belongs is hand-edited evidence
// and its other fields are suspect too. The stored Requester is
// the scheduled turn's approval identity (cmd/oriond
// runScheduledTurn sets the turn's approval context to
// (job.ChatID, job.Requester)), so a hand-edited Requester is an
// impersonation risk: load validation closes the shape of it —
// zero, negative, and non-user values never reach a turn — but
// a well-formed forgery (a real user id, e.g. the owner's) is
// indistinguishable from the truth in the file alone. That
// residual is narrowed at fire time (M-G6): the scheduler
// re-checks the live allowlist for the chat and the stored
// Requester before a due job runs (SetAllowlistCheck, wired in
// oriond), so a requester forged to a non-allowlisted id, or
// de-allowlisted after scheduling, is skipped and logged, never
// run. What remains: a file-write attacker who forges the
// Requester to the owner's id (or any currently-allowlisted user)
// passes both checks and the job fires with that identity — an
// allowlist check cannot distinguish a forged allowlisted id from
// the truth, so cron.json write access remains owner-equivalent
// for scheduled turns.
// The gate itself does not let a
// forged Requester auto-allow anything (unattended turns ignore
// persisted allow rules), so the remaining surface is the
// owner-only cron checks and the question/plan routing inside
// the turn, all of which trust the file's Requester.
func validateCronJobs(raw []*CronJob, chatID int64) *cronJobsDoc {
	doc := &cronJobsDoc{entries: make([]cronJobEntry, 0, len(raw))}
	seen := make(map[string]bool, len(raw))
	seenWatcherPreset := make(map[string]bool)
	for _, j := range raw {
		if j != nil {
			// cronrescap618: bound a stored/hand-edited
			// LastResult at load so list/watch output is
			// capped even before the next outcome save.
			// Truncate, never quarantine (diagnostic only).
			j.LastResult = capCronLastResult(j.LastResult)
		}
		var reason string
		switch {
		case j == nil || j.ID == "":
			reason = "missing job id"
		case cronStoredIDCapError(j.ID) != nil:
			// cronidcap617: over the cancel/enable argument
			// bound, so the job could never be cancelled —
			// quarantine before the duplicate check echoes it.
			reason = cronStoredIDCapError(j.ID).Error()
		case seen[j.ID]:
			reason = fmt.Sprintf("duplicate job id %q", j.ID)
		default:
			if j.OneShot && j.Expression != "" {
				reason = "one-shot job must not carry a cron expression"
			} else if !j.OneShot && j.ClaimedAt != "" {
				reason = "recurring job must not carry a one-shot claim (claimed_at)"
			} else if j.ClaimedAt != "" {
				if _, err := time.Parse(time.RFC3339, j.ClaimedAt); err != nil {
					reason = fmt.Sprintf("unparsable claimed time %q: %v", j.ClaimedAt, err)
				}
			}
			if reason == "" && !j.OneShot {
				if _, err := parseCronExpression(j.Expression); err != nil {
					reason = fmt.Sprintf("invalid expression: %v", err)
				}
			}
			if reason == "" && j.Timezone != "" {
				if _, _, err := parseCronTimezone(j.Timezone); err != nil {
					reason = "invalid timezone: " + err.Error()
				}
			}
			if reason == "" && j.Watcher != nil {
				// M-J3: a watcher is a recurring preset, never a
				// one-shot, and its state must pass the same shape
				// rules /watch enforces — a hand-edited watcher
				// with a bogus preset/budget/quiet window is
				// quarantined, never fired proactively.
				if j.OneShot {
					reason = "watcher job must not be a one-shot"
				} else if seenWatcherPreset[j.Watcher.Preset] {
					// One watcher per preset per chat: a hand-edited
					// second copy would double-send/double-spend.
					reason = fmt.Sprintf("duplicate watcher preset %q", j.Watcher.Preset)
				} else if j.Provider != "" || j.Model != "" {
					// /watch never pins a provider: a hand-edited pin
					// could route proactive turns to a paid provider.
					reason = "watcher job must not pin a provider/model"
				} else if werr := watcherStateError(j.Watcher); werr != "" {
					reason = werr
				} else if werr := watcherExpressionError(j.Watcher.Preset, j.Expression); werr != "" {
					reason = werr
				}
				if reason == "" {
					seenWatcherPreset[j.Watcher.Preset] = true
				}
			}
			if reason != "" {
				// fall through to entry append below
			} else if strings.TrimSpace(j.Prompt) == "" {
				reason = "empty prompt"
			} else if n := utf8.RuneCountInString(j.Prompt); n > cronMaxPromptRunes {
				reason = fmt.Sprintf("prompt is too long (%d runes, max %d)", n, cronMaxPromptRunes)
			} else if err := cronOverrideShapeError(j.Provider, j.Model); err != nil {
				reason = "invalid provider/model override: " + err.Error()
			} else if _, err := j.nextRunTime(); err != nil {
				reason = err.Error()
			} else if j.ConsecutiveFailures < 0 {
				reason = "negative failure count"
			} else if j.ChatID == 0 {
				reason = "missing chat id"
			} else if chatID != 0 && j.ChatID != chatID {
				reason = fmt.Sprintf("chat id %d does not match this chat's bucket (%d)", j.ChatID, chatID)
			} else if j.Requester <= 0 {
				reason = fmt.Sprintf("invalid requester %d (want a Telegram user id)", j.Requester)
			} else if j.CreatedAt == "" {
				reason = "missing created time"
			} else if _, err := time.Parse(time.RFC3339, j.CreatedAt); err != nil {
				reason = fmt.Sprintf("unparsable created time %q: %v", j.CreatedAt, err)
			} else if j.LastRun != "" {
				if _, err := time.Parse(time.RFC3339, j.LastRun); err != nil {
					reason = fmt.Sprintf("unparsable last run %q: %v", j.LastRun, err)
				}
			}
		}
		if j != nil && j.ID != "" {
			seen[j.ID] = true
		}
		doc.entries = append(doc.entries, cronJobEntry{job: j, reason: reason})
	}
	return doc
}

// saveCronJobs persists the doc's entries in file order — valid
// and quarantined alike, so a save never silently drops a
// quarantined job. Call with s.mu held and the cron file lock
// (lockState) already taken — flock first, then mu (F-C27), as
// the schedule/cancel/claim/outcome sites do. For a fully-valid
// file the written bytes are identical to before (same jobs,
// same order).
func saveCronJobs(s *PlanningStore, dir, key string, doc *cronJobsDoc) error {
	jobs := make([]*CronJob, len(doc.entries))
	for i, e := range doc.entries {
		jobs[i] = e.job
	}
	if dir == "" {
		b := s.bucket(key)
		cp := make([]*CronJob, len(jobs))
		for i, j := range jobs {
			if j == nil {
				continue
			}
			c := *j
			cp[i] = &c
		}
		b.cronJobs = cp
		return nil
	}
	if err := ensurePlanningDir(dir, s.dataDir); err != nil {
		return err
	}
	data, err := json.MarshalIndent(struct {
		Jobs []*CronJob `json:"jobs"`
	}{Jobs: jobs}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode cron jobs: %w", err)
	}
	data = append(data, '\n')
	return atomicWriteFile(filepath.Join(dir, cronJobsFile), data, 0o600)
}

// newCronJobID mints a job id: "cron_" plus 16 hex chars of
// crypto randomness. The separator is "_" on purpose, not "-":
// like task ids, the id must not match the secret scanner's
// patterns as tool results pass through Registry.Execute (see
// newTaskID).
func newCronJobID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate cron job id: %w", err)
	}
	return "cron_" + hex.EncodeToString(b[:]), nil
}

// cronBucket is one chat's job bucket for the scheduler's scan:
// dir is the on-disk bucket ("" = in-memory), key the in-memory
// bucket name, chatID the chat the jobs run in. The scheduler
// fires with the BUCKET's chat id, never the job's stored
// ChatID — a hand-edited file with a wrong ChatID can therefore
// never redirect a run into another chat.
type cronBucket struct {
	dir    string
	key    string
	chatID int64
}

// cronChatsEntries lists <dataDir>/chats for the cron bucket
// scan and the global cap count, refusing a symlinked or
// non-directory chats final component (cronchats1328): plain
// os.ReadDir followed a planted chats symlink, so every outside
// numeric <id> subdir became a scheduler bucket (outside
// cron.json jobs could fire) and the cap count read outside
// files. Only the final component is Lstat'ed (Clean first, so
// a trailing-slash/dot spelling cannot make Lstat follow the
// link), so a symlinked dataDir ancestor stays allowed; the
// enumeration itself goes through an os.OpenRoot anchored at
// dataDir so a chats dir swapped for a symlink after the Lstat
// check cannot make the listing escape either — the
// refuseSymlinkReviewChatsDir shape (reviewroots1321). ok is
// false when chats is absent, refused, or unreadable: callers
// keep today's semantics for that case (no disk buckets / cap
// count 0, recorded dirFunc buckets still returned).
// Behaviour change: a legitimately symlinked <dataDir>/chats is
// refused for cron enumeration; point dataDir at the real dir.
func cronChatsEntries(dataDir string) (entries []os.DirEntry, ok bool) {
	chatsDir := filepath.Join(dataDir, "chats")
	info, err := os.Lstat(filepath.Clean(chatsDir))
	if err != nil || !info.IsDir() {
		return nil, false
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, false
	}
	defer root.Close()
	chats, err := root.Open("chats")
	if err != nil {
		return nil, false
	}
	defer chats.Close()
	entries, err = chats.ReadDir(-1)
	if err != nil {
		return nil, false
	}
	return entries, true
}

// cronBuckets lists every chat bucket that may hold jobs: the
// <dataDir>/chats/<id> directories when a data dir is set, the
// in-memory "chat:<id>" buckets otherwise — and, in both cases,
// the dirFunc-resolved buckets resolveBucket recorded (F-C25):
// a job written into a dirFunc dir lives outside <dataDir>/chats
// and outside the in-memory buckets, so without the recorded
// set the scan would never see it and it would never fire. The
// recorded set is exactly the set of buckets the tools resolved
// through dirFunc in this process: a bucket is recorded when a
// tool call resolves it (see recordDirFuncBucket), and a
// dirFunc bucket first resolved in an earlier process lifetime
// is not known until a tool call resolves it again — the store
// keeps no persisted registry of them. Sorted by chat id (ties
// by directory, so a tick's scan order is deterministic). A
// missing chats dir (no chat has ever persisted state) is an
// empty list, not an error — but recorded dirFunc buckets are
// still returned, since they do not depend on the chats dir.
func (s *PlanningStore) cronBuckets() []cronBucket {
	s.mu.Lock()
	dataDir := s.dataDir
	var memKeys []string
	for k := range s.mem {
		memKeys = append(memKeys, k)
	}
	dirFuncBuckets := make(map[string]int64, len(s.dirFuncBuckets))
	for dir, chatID := range s.dirFuncBuckets {
		dirFuncBuckets[dir] = chatID
	}
	s.mu.Unlock()

	var out []cronBucket
	seenDirs := map[string]struct{}{}
	if dataDir != "" {
		entries, ok := cronChatsEntries(dataDir)
		if ok {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				id, err := strconv.ParseInt(e.Name(), 10, 64)
				if err != nil || id == 0 {
					continue
				}
				dir := filepath.Join(dataDir, "chats", e.Name())
				seenDirs[dir] = struct{}{}
				out = append(out, cronBucket{dir: dir, chatID: id})
			}
		}
	} else {
		for _, k := range memKeys {
			if !strings.HasPrefix(k, "chat:") {
				continue
			}
			id, err := strconv.ParseInt(strings.TrimPrefix(k, "chat:"), 10, 64)
			if err != nil || id == 0 {
				continue
			}
			out = append(out, cronBucket{key: k, chatID: id})
		}
	}
	// F-C25: a dirFunc dir is a real bucket even though it is
	// neither under <dataDir>/chats nor an in-memory key. A
	// recorded dir that coincides with a scanned chat dir (a
	// dirFunc returning the default path) is skipped as a
	// duplicate — the scan must cover each bucket once.
	for dir, chatID := range dirFuncBuckets {
		if chatID == 0 {
			continue
		}
		if _, dup := seenDirs[dir]; dup {
			continue
		}
		seenDirs[dir] = struct{}{}
		out = append(out, cronBucket{dir: dir, chatID: chatID})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].chatID != out[j].chatID {
			return out[i].chatID < out[j].chatID
		}
		return out[i].dir < out[j].dir
	})
	return out
}

// cronJobSummary is the wire shape of one job (list/schedule
// replies). Times are UTC; the field documents that.
type cronJobSummary struct {
	ID                  string `json:"id"`
	Expression          string `json:"expression,omitempty"`
	OneShot             bool   `json:"one_shot,omitempty"`
	ClaimedAt           string `json:"claimed_at,omitempty"`
	Timezone            string `json:"timezone,omitempty"`
	NextRunLocal        string `json:"next_run_local,omitempty"`
	Prompt              string `json:"prompt"`
	NextRun             string `json:"next_run_utc"`
	LastRun             string `json:"last_run_utc,omitempty"`
	LastResult          string `json:"last_result,omitempty"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
	Disabled            bool   `json:"disabled"`
	Provider            string `json:"provider,omitempty"`
	Model               string `json:"model,omitempty"`
	// Watcher is the preset name for an M-J3 watcher job
	// (morning/news/price), so cron_list shows it is proactive
	// owner-opt-in work, not an ordinary scheduled prompt.
	Watcher string `json:"watcher,omitempty"`
}

func summarizeCronJob(j *CronJob) cronJobSummary {
	sum := cronJobSummary{
		ID: j.ID, Expression: j.Expression, OneShot: j.OneShot, ClaimedAt: j.ClaimedAt, Prompt: j.Prompt,
		NextRun: j.NextRun, LastRun: j.LastRun, LastResult: j.LastResult,
		ConsecutiveFailures: j.ConsecutiveFailures, Disabled: j.Disabled,
		Provider: j.Provider, Model: j.Model, Timezone: j.Timezone,
	}
	if j.Watcher != nil {
		sum.Watcher = j.Watcher.Preset
	}
	// M-F7: a zoned job also shows its next run as local wall
	// time (with offset), so the owner reads the time they
	// scheduled, not only the UTC instant. A legacy UTC job
	// gains no field — its summary is unchanged.
	if j.Timezone != "" {
		if loc, err := j.jobLocation(); err == nil {
			if next, err := j.nextRunTime(); err == nil {
				sum.NextRunLocal = next.In(loc).Format(time.RFC3339)
			}
		}
	}
	return sum
}

// cronQuarantinedSummary is the wire shape of one quarantined
// (corrupt) job in a cron_list reply: the job as stored, why it
// failed validation, and the explicit corrupt flag, so the owner
// can tell at a glance which jobs are not running and why, and
// remove one with cron_cancel.
type cronQuarantinedSummary struct {
	ID         string `json:"id"`
	Expression string `json:"expression,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Model      string `json:"model,omitempty"`
	Reason     string `json:"reason"`
	Corrupt    bool   `json:"corrupt"`
}

func summarizeCronQuarantinedJob(q cronQuarantinedJob) cronQuarantinedSummary {
	s := cronQuarantinedSummary{Reason: q.reason, Corrupt: true}
	if q.job != nil {
		s.ID = q.job.ID
		s.Expression = q.job.Expression
		s.Timezone = q.job.Timezone
		s.Prompt = q.job.Prompt
		s.Provider = q.job.Provider
		s.Model = q.job.Model
	}
	return s
}

func encodeCronJob(tool string, v any) (string, error) {
	out, err := json.Marshal(v)
	if err != nil {
		return "", &ToolError{Tool: tool, Kind: "execution", Err: fmt.Errorf("encoding result: %w", err)}
	}
	return string(out), nil
}

// ---------------------------------------------------------------- shared guards (F-C9/F-C10/F-C11)

// cronRequireOwner enforces the owner-only rule for
// cron_schedule and cron_cancel in group chats (F-C9). A
// private chat is recognised by chat id == sender id (a
// Telegram DM's chat id IS the user's id; group chat ids are
// negative and never equal a sender's user id), and anyone
// allowlisted may schedule there. In a group, only the owner
// may commit the chat to recurring agent turns or cancel its
// jobs: the owner is the resolved owner, the same
// chat-or-sender rule as messaging.CommandEnv.isOwner, and no
// owner configured (ownerID 0) refuses everyone — fail closed.
// The error names the rule, so the model (and the user reading
// the reply) learns why the call was refused instead of seeing
// a bare denial.
func cronRequireOwner(tool string, ownerID, chatID, senderID int64) error {
	if senderID == chatID {
		return nil // private chat: no group members to protect from.
	}
	if ownerID != 0 && senderID == ownerID {
		return nil
	}
	return fmt.Errorf("%s is owner-only in group chats: only the bot owner can schedule or cancel recurring jobs in this group (private chats are unaffected)", tool)
}

// minGapWithin returns the fastest gap between two consecutive
// runs of the schedule, measured from the first run at or after
// `from` through a full cronMinIntervalScanWindow past it. ok is
// false when the schedule has no second run to measure against
// (a one-shot-like schedule, or a nextAfter failure) — there is
// then no sub-minimum gap to find. Scanning a full window past
// the first run matters: the fastest gap is often the overnight
// one (last run of one day to first run of the next, e.g.
// 23:59 to 00:00), which the gap between just the first two
// runs can miss. The scan is bounded by the window, not by a
// run count (P2-D R3): it walks every run in the window, so the
// minimum it reports is the true minimum over the window. It
// always terminates: nextAfter returns a time strictly after its
// argument, so cur advances at least a minute per iteration and
// must pass the window limit.
func (s *cronSchedule) minGapWithin(from time.Time) (gap time.Duration, ok bool) {
	return s.minGapWithinLoc(from, time.UTC)
}

// minGapWithinLoc is minGapWithin in the job's timezone (M-F7):
// gaps are measured between real instants, so a schedule that
// is 5 minutes apart in wall time across a DST transition is
// judged by the time that actually elapses.
func (s *cronSchedule) minGapWithinLoc(from time.Time, loc *time.Location) (gap time.Duration, ok bool) {
	prev, err := s.nextAfterLoc(from, loc)
	if err != nil {
		return 0, false
	}
	limit := prev.Add(cronMinIntervalScanWindow)
	cur := prev
	var min time.Duration
	seen := false
	for {
		next, err := s.nextAfterLoc(cur, loc)
		if err != nil {
			break
		}
		if g := next.Sub(cur); !seen || g < min {
			min, seen = g, true
		}
		cur = next
		if cur.After(limit) {
			break
		}
	}
	return min, seen
}

// totalCronJobsLocked counts VALID jobs across all chat buckets,
// for the global cap (F-C10). Call with s.mu held. It counts the
// same thing the per-chat cap counts (P2-D R1): a quarantined
// entry never fires, so it must not consume a slot of the 200-job
// cap either — the two caps agree on what a "job" is. A chat
// whose file is unreadable or corrupt is skipped, not fatal: one
// chat's corrupt file must not block every other chat from
// scheduling (that chat's own scheduling still fails loudly
// through loadCronJobs on its own bucket).
func (s *PlanningStore) totalCronJobsLocked() int {
	if s.dataDir != "" {
		entries, ok := cronChatsEntries(s.dataDir)
		if !ok {
			return 0
		}
		total := 0
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			chatID, err := strconv.ParseInt(e.Name(), 10, 64)
			if err != nil {
				continue
			}
			data, err := readStateFile(filepath.Join(s.dataDir, "chats", e.Name(), cronJobsFile))
			if err != nil {
				continue
			}
			var doc struct {
				Jobs []*CronJob `json:"jobs"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				continue
			}
			total += len(validateCronJobs(doc.Jobs, chatID).validJobs())
		}
		return total
	}
	total := 0
	for k, b := range s.mem {
		if !strings.HasPrefix(k, "chat:") || b == nil {
			continue
		}
		total += len(validateCronJobs(b.cronJobs, cronBucketChatID(s, "", k)).validJobs())
	}
	return total
}

// markCronSchedulerPresent records that a CronScheduler was
// constructed over this store in this process (F-C11). Only
// oriond constructs one (cmd/oriond/main.go); `orion daemon`
// and `orion telegram poll` never do — so a store whose flag is
// clear belongs to a process whose scheduled jobs will never
// fire, and cron_schedule warns instead of returning a bare
// success. The flag is set at construction, not at Run: oriond
// constructs the scheduler and starts it immediately, so in
// production a constructed scheduler is a running one; a
// constructed-but-never-run scheduler exists only in tests.
// The flag lives on the store (not a package global) because
// the store is the object the scheduler and the tools already
// share, and each process has its own store — so no process
// can mistake another's scheduler for its own.
func (s *PlanningStore) markCronSchedulerPresent() {
	if s == nil {
		return
	}
	s.schedulerPresent.Store(true)
}

// cronSchedulerPresent reports whether a CronScheduler was
// constructed over this store in this process. A nil store has
// none.
func (s *PlanningStore) cronSchedulerPresent() bool {
	if s == nil {
		return false
	}
	return s.schedulerPresent.Load()
}

// ---------------------------------------------------------------- cron_schedule

type cronScheduleTool struct {
	store *PlanningStore
	// ownerID is the bot owner (resolved owner),
	// installed by InstallTransport (F-C9). 0 means "no owner
	// known": group scheduling then refuses everyone (fail
	// closed); private chats are unaffected (see
	// cronRequireOwner).
	ownerID int64
	// rules, when set (see SetCronScheduleRuleStore), is the
	// permission rule store the tool consults READ-ONLY at
	// schedule time to warn about persisted "always allow"
	// rules for gated tools (F-C3). A nil store means no
	// warning — the job is still created. The daemon wires the
	// live store in when it builds the permission gate; a
	// hand-built registry without a gate simply has none.
	rules *permissions.RuleStore
	// validateOverride, when set (ToolDeps.CronOverrideValidator),
	// validates a requested per-job provider/model override
	// against live config at schedule time (M-E5). Nil means an
	// override request fails closed: never store one unvalidated.
	validateOverride CronOverrideValidator
	// once selects the cron_once surface (M-F4) over
	// cron_schedule: same tool type, same guards and store,
	// different name/schema and a single fire time instead of
	// an expression. One implementation, so the two surfaces
	// can never drift on owner/cap/override/warning rules.
	once bool
}

// setRuleStore installs the rule store consulted for the
// schedule-time warning. It is unexported: callers use
// SetCronScheduleRuleStore, which finds the tool on a registry.
func (t *cronScheduleTool) setRuleStore(r *permissions.RuleStore) {
	t.rules = r
}

// InstallTransport records the owner id for the group-chat
// owner-only check (F-C9). It follows the enter_plan_mode
// pattern: a nil host records nothing, and a repeat call
// re-installs harmlessly. WireTelegram calls it on every
// TransportAware tool in every Telegram process (oriond, orion
// daemon, telegram poll), so the owner is known wherever the
// tool can run.
func (t *cronScheduleTool) InstallTransport(host *ToolHost) error {
	if host == nil {
		return nil
	}
	t.ownerID = host.OwnerID
	return nil
}

// SetCronScheduleRuleStore installs store as the permission rule
// store the registry's cron_schedule tool consults (read-only)
// to warn at schedule time about persisted "always allow" rules
// for gated tools (F-C3). It is a no-op when the registry has no
// cron_schedule tool (e.g. a hand-built registry) or the store is
// nil. The daemon calls it from App.NewPermissionGate, so every
// entrypoint that builds a gate wires the same live store; the
// cron tools never write rules, they only read them for the
// warning.
func SetCronScheduleRuleStore(reg *Registry, store *permissions.RuleStore) {
	if reg == nil || store == nil {
		return
	}
	for _, name := range []string{"cron_schedule", "cron_once"} {
		t, ok := reg.Get(name)
		if !ok {
			continue
		}
		if s, ok := t.(interface{ setRuleStore(*permissions.RuleStore) }); ok {
			s.setRuleStore(store)
		}
	}
}

// unattendedAllowWarning lists the gated (destructive/network)
// tools for which chatID holds an EFFECTIVE persisted "always
// allow" rule: rules that would previously have auto-allowed an
// unattended execution, and that a scheduled turn now ignores
// (F-C3). It returns nil when the store is nil or no such rule
// exists. The caller warns only — it never refuses to schedule.
//
// The warning iterates the rule store's own entries for the chat,
// not KnownTools(): KnownTools lists only the explicitly classified
// built-ins, so it misses MCP tools (which classify by the mcp__
// prefix rule) and unclassified names — yet SetForChat accepts any
// non-empty name, and the gate denies those promptly when
// unattended. A legacy global rule (chat 0) applies to every chat,
// so it warns here too; another chat's rule never does. Deny rules
// never warn. Names are deduplicated (a tool can hold both a
// global and a per-chat allow rule) and sorted, so the warning is
// stable.
//
// Effective-rule filter: a tool warns only when its EFFECTIVE
// rule for this chat — the rule the gate itself would consult —
// is an allow. The store combines deny-wins (F-25,
// permissions.CombineRuleActions): a deny in either scope — a
// per-chat DENY over a legacy global ALLOW, or a global DENY
// over a per-chat ALLOW — means the job is denied via the deny
// rule, not via the ignored allow, so that tool must NOT warn.
// The filter resolves over the List() snapshot rather than
// calling LookupForChat per tool: LookupForChat logs (once per
// tool) when a legacy global rule decides, and this warning
// path is read-only — it must not consume that first-use log or
// mutate the store's warned state. The resolution is identical
// by construction: both call CombineRuleActions, and List()
// entries carry already-normalised tool names.
func (t *cronScheduleTool) unattendedAllowWarning(chatID int64) []string {
	if t.rules == nil {
		return nil
	}
	// Effective rule per tool for this chat: deny-wins combine
	// of the chat's own rule and the legacy global (chat 0)
	// rule, exactly as LookupForChat resolves it.
	type scopes struct {
		perChat, global       permissions.Action
		hasPerChat, hasGlobal bool
	}
	byTool := map[string]*scopes{}
	for _, rule := range t.rules.List() {
		if rule.ChatID != chatID && rule.ChatID != 0 {
			continue
		}
		s := byTool[rule.Tool]
		if s == nil {
			s = &scopes{}
			byTool[rule.Tool] = s
		}
		if rule.ChatID == chatID {
			s.perChat, s.hasPerChat = rule.Action, true
		} else {
			s.global, s.hasGlobal = rule.Action, true
		}
	}
	effective := map[string]permissions.Action{}
	for tool, s := range byTool {
		if action, ok := permissions.CombineRuleActions(s.perChat, s.hasPerChat, s.global, s.hasGlobal); ok {
			effective[tool] = action
		}
	}
	var warned []string
	for tool, action := range effective {
		if action != permissions.ActionAllow {
			continue
		}
		if permissions.Classify(tool) == permissions.ClassSafe {
			continue
		}
		warned = append(warned, tool)
	}
	sort.Strings(warned)
	return warned
}

func (t *cronScheduleTool) Name() string {
	if t.once {
		return "cron_once"
	}
	return "cron_schedule"
}

func (t *cronScheduleTool) Description() string {
	if t.once {
		return "Schedule a ONE-SHOT agent turn: run a prompt once at a future time — either at (RFC3339, e.g. \"2026-12-13T09:00:00Z\" or with an offset like +08:00) or in (a duration from now, e.g. \"2h30m\") — then the job disappears. Times are UTC unless the offset or the optional timezone (IANA name, e.g. \"Asia/Singapore\") says otherwise; with a timezone, at may be a naive local time like \"2026-12-13T09:00:00\". If the daemon is down at the fire time, the job fires late within a 1-hour grace window and expires (never runs, stays listed disabled) after that. The scheduled turn is unattended, so persisted \"always allow\" rules never apply to it and a destructive or network action inside it is denied promptly instead of running. In group chats only the bot owner can schedule. Optional provider/model args pin this job to a configured provider/model (validated now; no fallback if it fails). Returns the job id and the fire time (UTC). Telegram only: needs a chat in the run context."
	}
	return "Schedule a recurring agent turn: run a prompt on a cron expression (5 fields: minute hour day-of-month month day-of-week, UTC). The job runs in this chat until cancelled; the scheduled turn is unattended, so persisted \"always allow\" rules never apply to it and a destructive or network action inside it is denied promptly instead of running. In group chats only the bot owner can schedule. A new job must fire at most every 5 minutes, and the daemon holds at most 200 jobs across all chats (20 per chat). Optional provider/model args pin this job to a configured provider/model (validated now, not at fire time; no fallback to other providers if it fails; the chat's own model is unchanged). Returns the job id and the next run. Times are UTC by default; pass timezone (an IANA name like \"Asia/Singapore\" or \"America/New_York\") to interpret the expression as wall-clock time in that zone, DST-correctly (a spring-forward gap time fires at the first valid instant after the gap; a fall-back overlap time fires once, at its first occurrence). Telegram only: needs a chat in the run context."
}

func (t *cronScheduleTool) Definition() model.ToolDefinition {
	if t.once {
		return model.ToolDefinition{
			Name:        t.Name(),
			Description: t.Description(),
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"at":       map[string]any{"type": "string", "description": "Absolute fire time, RFC3339 with offset, e.g. \"2026-12-13T09:00:00Z\" or \"2026-12-13T17:00:00+08:00\". Must be in the future. Set exactly one of at / in."},
					"in":       map[string]any{"type": "string", "description": "Relative fire time: a duration from now, e.g. \"45m\", \"2h30m\", \"24h\". Must be positive. Set exactly one of at / in."},
					"prompt":   map[string]any{"type": "string", "description": "The prompt the agent runs on the one scheduled turn (max 2000 characters)."},
					"timezone": map[string]any{"type": "string", "description": "Optional IANA timezone (e.g. \"Asia/Singapore\", \"America/New_York\") for a naive at time; stored with the job. Omit for UTC."},
					"provider": map[string]any{"type": "string", "description": "Optional: pin this job to a configured provider. Validated at schedule time; an unknown or unconfigured provider is rejected now. Omit to run on the chat's current provider/model."},
					"model":    map[string]any{"type": "string", "description": "Optional: model for the pinned provider (requires provider). Omit to use that provider's configured model. The job is pinned: if this provider/model fails, the job fails — it never falls back to another provider."},
				},
				"required": []string{"prompt"},
			},
		}
	}
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expression": map[string]any{"type": "string", "description": "5-field cron expression, e.g. \"0 9 * * 1-5\" (weekdays 09:00 in the job timezone, UTC by default). Supports *, lists (1,2), ranges (1-5), steps (*/15, 1-30/5). Month/day names and @-shorthands are not supported. Minimum interval is 5 minutes: a schedule that fires more often (e.g. \"* * * * *\") is rejected."},
				"prompt":     map[string]any{"type": "string", "description": "The prompt the agent runs on each scheduled turn (max 2000 characters)."},
				"timezone":   map[string]any{"type": "string", "description": "Optional IANA timezone (e.g. \"Asia/Singapore\", \"America/New_York\") the expression is wall-clock time in, stored with the job and applied DST-correctly. Omit for UTC."},
				"provider":   map[string]any{"type": "string", "description": "Optional: pin this job to a configured provider (e.g. \"deepseek\", \"openai\", \"ollama\"). Validated at schedule time; an unknown or unconfigured provider is rejected now. Omit to run on the chat's current provider/model."},
				"model":      map[string]any{"type": "string", "description": "Optional: model for the pinned provider (requires provider). Omit to use that provider's configured model. The job is pinned: if this provider/model fails, the job fails and backs off — it never falls back to another provider."},
			},
			"required": []string{"expression", "prompt"},
		},
	}
}

// RiskClass declares the tool ClassNetwork (prompted, Audit 23
// F-A23W2-15): scheduling creates a persistent recurring job — a
// prompt the agent runs as unattended turns in the future — so
// the model must not create one without the user's approval. It
// persists only Orion's own 0600 per-chat job file (cron.json,
// paths derived from config and context — never a user-supplied
// path), never user files, never the shell, never the network;
// the class is about the persistence, not the write. The
// scheduled turn's own actions are gated separately by the turn
// machinery, not by this tool's class. cron_list, cron_cancel
// and cron_enable stay Safe: they only read or stop Orion's own
// jobs.
func (t *cronScheduleTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

type cronScheduleArgs struct {
	Expression string `json:"expression"`
	At         string `json:"at"`
	In         string `json:"in"`
	Prompt     string `json:"prompt"`
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	Timezone   string `json:"timezone"`
}

// parseCronOnceTime resolves a cron_once fire time (M-F4) from
// exactly one of at (absolute RFC3339) / in (relative duration),
// validated strictly in the future and at most 5 years out (the
// same horizon the recurring next-run search uses).
func parseCronOnceTime(at, in string, now time.Time, loc *time.Location) (time.Time, error) {
	at, in = strings.TrimSpace(at), strings.TrimSpace(in)
	if (at == "") == (in == "") {
		return time.Time{}, fmt.Errorf("set exactly one of at (absolute RFC3339 time) or in (duration from now, e.g. \"2h30m\")")
	}
	var fire time.Time
	if at != "" {
		if parsed, err := time.Parse(time.RFC3339, at); err == nil {
			fire = parsed.UTC()
		} else if loc != nil && loc != time.UTC {
			// M-F7: a naive local time in the job's timezone,
			// under the same DST gap/overlap policy as a
			// recurring expression.
			var naive time.Time
			var naiveErr error
			for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04"} {
				if naive, naiveErr = time.Parse(layout, at); naiveErr == nil {
					break
				}
			}
			if naiveErr != nil {
				return time.Time{}, fmt.Errorf("at %q is not an RFC3339 time or a naive local time in timezone %s (want e.g. \"2026-12-13T09:00:00Z\", \"2026-12-13T17:00:00+08:00\", or \"2026-12-13T09:00:00\" with timezone set)", at, loc)
			}
			fire = resolveWallTime(loc, naive).UTC()
		} else {
			return time.Time{}, fmt.Errorf("at %q is not an RFC3339 time (want e.g. \"2026-12-13T09:00:00Z\" or \"2026-12-13T17:00:00+08:00\"; a naive local time needs timezone set): %v", at, err)
		}
	} else {
		d, err := time.ParseDuration(in)
		if err != nil {
			return time.Time{}, fmt.Errorf("in %q is not a duration (want e.g. \"45m\", \"2h30m\", \"24h\"): %v", in, err)
		}
		fire = now.Add(d)
	}
	if !fire.After(now) {
		return time.Time{}, fmt.Errorf("fire time %s must be in the future (now is %s UTC)", fire.Format(time.RFC3339), now.Format(time.RFC3339))
	}
	if fire.After(now.AddDate(cronSearchYears, 0, 0)) {
		return time.Time{}, fmt.Errorf("fire time %s is too far in the future (at most %d years out)", fire.Format(time.RFC3339), cronSearchYears)
	}
	return fire, nil
}

func (t *cronScheduleTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a cronScheduleArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	invalid := func(format string, v ...any) (string, error) {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf(format, v...)}
	}
	now := time.Now().UTC()
	// M-F7: validate the optional IANA timezone at schedule
	// time — an invalid zone fails here, never at fire time.
	loc, storedZone, err := parseCronTimezone(a.Timezone)
	if err != nil {
		return invalid("%v", err)
	}
	expr := strings.TrimSpace(a.Expression)
	var sched *cronSchedule
	var fireAt time.Time
	if t.once {
		// M-F4: cron_once takes a single fire time, never an
		// expression — accepting both would leave which one
		// governs ambiguous.
		if expr != "" {
			return invalid("cron_once does not take an expression: set at (absolute RFC3339) or in (duration from now) for the single fire time, or use cron_schedule for a recurring job")
		}
		parsed, err := parseCronOnceTime(a.At, a.In, now, loc)
		if err != nil {
			return invalid("%v", err)
		}
		fireAt = parsed
	} else {
		if strings.TrimSpace(a.At) != "" || strings.TrimSpace(a.In) != "" {
			return invalid("cron_schedule does not take at/in: use expression for a recurring job, or cron_once for a single fire time")
		}
		if expr == "" {
			return invalid("expression must not be empty")
		}
		parsed, err := parseCronExpression(expr)
		if err != nil {
			return invalid("%v", err)
		}
		sched = parsed
	}
	prompt := strings.TrimSpace(a.Prompt)
	if prompt == "" {
		return invalid("prompt must not be empty")
	}
	if utf8.RuneCountInString(prompt) > cronMaxPromptRunes {
		return invalid("prompt is too long (%d runes, max %d)", utf8.RuneCountInString(prompt), cronMaxPromptRunes)
	}
	chatID, senderID, ok := permissions.ApprovalContextFrom(ctx)
	if !ok || chatID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New(t.Name() + " needs a Telegram chat: this run has no chat in its context (a scheduled turn has nowhere to deliver its reply)")}
	}
	// M-E1: a Discord session id is synthetic — the scheduler
	// delivers through Telegram, which cannot address it, so a
	// job scheduled from Discord would fire into the void.
	// Refuse at schedule time with the reason, never store a
	// job whose reply cannot arrive.
	if permissions.IsDiscordSessionID(chatID) {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New(t.Name() + " is not available from Discord yet: scheduled replies are delivered on Telegram, which cannot address a Discord session — schedule this from Telegram instead")}
	}
	if senderID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New(t.Name() + " needs a sender: this run has no sender in its context")}
	}
	// F-C9: in a group chat only the owner may schedule.
	if err := cronRequireOwner(t.Name(), t.ownerID, chatID, senderID); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	// M-E5: validate the optional per-job provider/model override
	// NOW, at schedule time — shape first (bounded, no whitespace,
	// model requires provider), then against live config through
	// the injected validator, which returns the canonical pair to
	// store (a provider-only request stores the model it resolved
	// to). An invalid override is rejected here and no job is
	// stored; with no validator wired it fails closed rather than
	// storing an unvalidated pin. This runs after the owner check
	// so a non-owner group member cannot probe which providers
	// are configured or keyed.
	overrideProvider, overrideModel := strings.TrimSpace(a.Provider), strings.TrimSpace(a.Model)
	if overrideProvider == "" && overrideModel != "" {
		return invalid("model override requires a provider: set provider (a configured provider name) together with model, or omit both to run on the chat's current provider/model")
	}
	if overrideProvider != "" {
		// Shape-check the requested pair; an empty model is fine
		// here (the validator resolves it), so check a placeholder
		// pair only for the provider half, then the real model.
		if err := cronOverrideShapeError(overrideProvider, "model"); err != nil {
			return invalid("%v", err)
		}
		if overrideModel != "" {
			if err := cronOverrideShapeError(overrideProvider, overrideModel); err != nil {
				return invalid("%v", err)
			}
		}
		if t.validateOverride == nil {
			return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New(t.Name() + ": provider/model override is not available in this process (no config validator wired); schedule without provider/model or run under oriond")}
		}
		p, m, err := t.validateOverride(overrideProvider, overrideModel)
		if err != nil {
			return invalid("invalid provider/model override: %v", err)
		}
		// The stored pair must itself pass the shape check (the
		// validator is trusted, but the record's invariants are
		// this package's to keep — a resolved model over the
		// bound is rejected, not stored).
		if err := cronOverrideShapeError(p, m); err != nil {
			return invalid("invalid provider/model override: %v", err)
		}
		overrideProvider, overrideModel = p, m
	}
	if t.store == nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New(t.Name() + ": no planning store configured")}
	}
	// F-C10: reject a sub-minimum-interval schedule at creation
	// — never silently coarsen it into something the user did
	// not ask for. The floor in the message is formatted from
	// cronMinInterval (P2-D R2), never a literal, so the message
	// cannot lie if the constant ever changes.
	var next time.Time
	if t.once {
		next = fireAt
	} else {
		if gap, ok := sched.minGapWithinLoc(now, loc); ok && gap < cronMinInterval {
			minMinutes := int(cronMinInterval.Minutes())
			return invalid("cron expression %q fires every %s at its fastest, below the minimum interval of %d minutes for new jobs; use an expression that fires at most every %d minutes", expr, gap, minMinutes, minMinutes)
		}
		parsed, err := sched.nextAfterLoc(now, loc)
		if err != nil {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
		}
		next = parsed
	}
	dir, key := t.store.resolveBucket(ctx)
	// F-C27: the file lock is taken BEFORE the store mutex.
	// lockState retries the flock for up to 10s while contended;
	// holding s.mu across that wait blocked every other chat's
	// planning operation for the whole wait. The flock is what
	// serialises writers — across processes, and in-process too
	// (flock is per open-file description, so two lockState
	// calls on the same file conflict even in one process) — so
	// the load-modify-save below, done under mu while the flock
	// is held, is still atomic. The in-memory path (dir == "")
	// has no file lock — lockState is a no-op there — so mu
	// stays the only serialisation and is held for the whole
	// op. The order here (file lock, then mu) is uniform across
	// every cron site — schedule, cancel, enable, processChat's
	// tick load, claimJob, applyOutcomes — so no circular wait
	// exists on the (s.mu, cron-flock) pair: no cron site ever
	// holds mu while waiting for the cron flock. It cannot
	// deadlock against the planning tools (mu, then file lock)
	// either: they lock different lock files, and a
	// planning-flock holder always already holds mu, so no
	// thread can hold a planning flock while waiting for mu;
	// no path ever holds one file's lock while taking another's.
	release, err := t.store.lockState(ctx, dir, cronJobsFile)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	defer release()
	// The mutation runs under mu and returns what the reply
	// needs; the warning computation below runs after both
	// locks are released.
	doc, job, toolErr := func() (*cronJobsDoc, *CronJob, *ToolError) {
		t.store.mu.Lock()
		defer t.store.mu.Unlock()
		doc, err := loadCronJobs(t.store, dir, key)
		if err != nil {
			return nil, nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
		}
		// F-C10: the global cap bounds the tick scan across chats;
		// the per-chat cap below still applies on top of it.
		if total := t.store.totalCronJobsLocked(); total >= cronMaxJobsTotal {
			return nil, nil, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("global job limit reached (%d jobs across all chats); cancel an old job with cron_cancel first", cronMaxJobsTotal)}
		}
		valid := doc.validJobs()
		if len(valid) >= cronMaxJobsPerChat {
			return nil, nil, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job limit reached (%d jobs for this chat); cancel an old job with cron_cancel first", cronMaxJobsPerChat)}
		}
		var id string
		for attempts := 0; attempts < 10; attempts++ {
			cand, err := newCronJobID()
			if err != nil {
				return nil, nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
			}
			// The id must not collide with a quarantined entry
			// either: a new job sharing a quarantined id would
			// load as a duplicate and be quarantined itself.
			if !doc.hasID(cand) {
				id = cand
				break
			}
		}
		if id == "" {
			return nil, nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("could not mint a unique cron job id")}
		}
		job := &CronJob{
			ID: id, ChatID: chatID, Requester: senderID,
			Expression: expr, OneShot: t.once, Prompt: prompt,
			CreatedAt: now.Format(time.RFC3339),
			NextRun:   next.Format(time.RFC3339),
			Provider:  overrideProvider, Model: overrideModel,
			Timezone: storedZone,
		}
		doc.append(job)
		if err := saveCronJobs(t.store, dir, key, doc); err != nil {
			return nil, nil, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
		}
		return doc, job, nil
	}()
	if toolErr != nil {
		return "", toolErr
	}
	// F-C16: state the concrete consequence, not just "UTC": the
	// job's first run in UTC, and how to convert it — an SGT user
	// writing `0 9 * * *` gets a 17:00 local run, and "Times are
	// UTC" alone never says so. With no timezone set on the job
	// (M-F7), the note gives the conversion rule and says how to
	// set one; with one set, it names the zone and both the
	// local and UTC first run instead.
	var note string
	if t.once && storedZone != "" {
		note = fmt.Sprintf("One-shot job: it fires once at %s local (%s, %s UTC) and then disappears from cron_list, whatever the outcome — there is no retry. If the daemon is down at the fire time it fires late within a %s grace window; past that it expires without running and stays listed disabled so you can see it was missed. The scheduled turn is unattended: persisted \"always allow\" rules never apply to it, and a destructive or network action inside it is denied promptly instead of running.", next.In(loc).Format(time.RFC3339), storedZone, next.Format(time.RFC3339), cronOnceGrace)
	} else if t.once {
		note = fmt.Sprintf("One-shot job: it fires once at %s (UTC) and then disappears from cron_list, whatever the outcome — there is no retry. If the daemon is down at the fire time it fires late within a %s grace window; past that it expires without running and stays listed disabled so you can see it was missed. The scheduled turn is unattended: persisted \"always allow\" rules never apply to it, and a destructive or network action inside it is denied promptly instead of running.", next.Format(time.RFC3339), cronOnceGrace)
	} else if storedZone != "" {
		note = fmt.Sprintf("Timezone %s: the expression is wall-clock time in %s and is stored with the job; this job first runs %s local (%s UTC). DST policy: a spring-forward gap time fires at the first valid instant after the gap, and a fall-back overlap time fires once at its first occurrence. The scheduled turn is unattended: persisted \"always allow\" rules never apply to it, and a destructive or network action inside it is denied promptly instead of running.", storedZone, storedZone, next.In(loc).Format(time.RFC3339), next.Format(time.RFC3339))
	} else {
		note = fmt.Sprintf("Times are UTC (no timezone set on this job — pass timezone, an IANA name like \"Asia/Singapore\", to schedule in local time): this job first runs %s. A UTC time is not your local time — add your UTC offset to convert (09:00 UTC is 17:00 at UTC+8, 10:00 at UTC+1, 01:00 at UTC-8). The scheduled turn is unattended: persisted \"always allow\" rules never apply to it, and a destructive or network action inside it is denied promptly instead of running.", next.Format(time.RFC3339))
	}
	if overrideProvider != "" {
		// M-E5: state the pin plainly — validated now, no
		// fallback chain at fire time, chat route unchanged.
		note += fmt.Sprintf(" This job is pinned to provider %q model %q (validated against config now): if that provider/model fails, the job fails — it never falls back to another provider, and this chat's own provider/model is unchanged.", overrideProvider, overrideModel)
	}
	if quarantined := doc.quarantined(); len(quarantined) > 0 {
		// Surface the corruption the schedule just worked
		// around: the new job is fine, but the chat still
		// holds quarantined jobs that never run.
		note += fmt.Sprintf(" Warning: this chat has %d quarantined (corrupt) job(s) that never run — see cron_list for the reason and remove one with cron_cancel.", len(quarantined))
	}
	if !t.store.cronSchedulerPresent() {
		// F-C11: warn, never refuse — the job is saved and
		// will start firing once oriond runs, but a bare
		// success here would silently never deliver. This is
		// the same warn-only pattern as the F-C3 rule warning
		// above: the user must know before the run they
		// expected never happens.
		note += " Warning: no cron scheduler is running in this process (orion daemon and telegram poll do not run one) — this job will not fire until oriond is running; it is saved and will start firing once oriond runs."
	}
	if warned := t.unattendedAllowWarning(chatID); len(warned) > 0 {
		// Warn only, never refuse: the user scheduled the job
		// with these rules standing, and the rules used to
		// auto-allow unattended execution — they must know the
		// job will now be denied instead, before the 3am run
		// surprises them. The rules themselves are untouched:
		// they still apply to interactive turns, and the owner
		// can delete them with the /rules command.
		consequence := "it will be denied every run and the job will back off and be disabled after 5 consecutive failures"
		if t.once {
			consequence = "it will be denied on this job's only run"
		}
		note += fmt.Sprintf(" Warning: this chat has persisted \"always allow\" rules for %s — those rules are ignored in scheduled turns, so if this job needs one of those tools %s.", strings.Join(warned, ", "), consequence)
	}
	effectiveZone := storedZone
	if effectiveZone == "" {
		effectiveZone = "UTC"
	}
	return encodeCronJob(t.Name(), map[string]any{
		"job":      summarizeCronJob(job),
		"timezone": effectiveZone,
		"note":     note,
	})
}

// ---------------------------------------------------------------- cron_list

type cronListTool struct{ store *PlanningStore }

func (t *cronListTool) Name() string { return "cron_list" }

func (t *cronListTool) Description() string {
	return "List this chat's scheduled cron jobs (id, expression, prompt, next run, last outcome, failure count, disabled flag, provider/model when the job is pinned to an override, one_shot:true for a cron_once job, which has no expression and disappears after firing, and timezone + next_run_local for a job with an IANA timezone set). Only this chat's jobs are ever listed. Jobs that failed validation are listed separately under \"quarantined\" as corrupt, with the reason they never run; remove one with cron_cancel. Any allowlisted member may list (read-only); in group chats only the bot owner can schedule or cancel. next_run_utc is always UTC; a zoned job also shows next_run_local. Telegram only: needs a chat in the run context."
}

func (t *cronListTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		},
	}
}

func (t *cronListTool) RiskClass() permissions.Class { return permissions.ClassSafe }

func (t *cronListTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	// F-C17: listing needs a chat in the run context, like
	// scheduling does — a no-chat run used to silently work on
	// the "local" bucket, listing jobs no Telegram chat owns.
	// The scheduler's own scan is unaffected: it loads jobs
	// directly from the store, never through this tool.
	chatID, senderID, ok := permissions.ApprovalContextFrom(ctx)
	if !ok || chatID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_list needs a Telegram chat: this run has no chat in its context")}
	}
	if senderID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_list needs a sender: this run has no sender in its context")}
	}
	if t.store == nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_list: no planning store configured")}
	}
	dir, key := t.store.resolveBucket(ctx)
	t.store.mu.Lock()
	defer t.store.mu.Unlock()
	doc, err := loadCronJobs(t.store, dir, key)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	jobs := doc.validJobs()
	summaries := make([]cronJobSummary, 0, len(jobs))
	for _, j := range jobs {
		summaries = append(summaries, summarizeCronJob(j))
	}
	quarantined := make([]cronQuarantinedSummary, 0, len(doc.entries))
	for _, q := range doc.quarantined() {
		quarantined = append(quarantined, summarizeCronQuarantinedJob(q))
	}
	return encodeCronJob(t.Name(), map[string]any{
		"jobs": summaries, "count": len(summaries), "quarantined": quarantined, "timezone": "UTC",
	})
}

// ---------------------------------------------------------------- cron_cancel

// cronCancelTool removes one job from the chat's cron.json. stopJob,
// when set (SetCronCancelStopJob — the daemon wires the scheduler's
// StopJob), also stops the job's live turn: it is called AFTER the
// job is removed and after both store locks are released, so a turn
// that ends after the cancel finds its job gone and its outcome is
// dropped instead of resurrecting it. The stop runs outside the
// store lock (F-C27); that is safe because StopJob only takes the
// scheduler's running lock and cancels a context — it never takes
// the store lock, and the cancelled turn's outcome apply waits for
// this lock. A nil stopJob means cancel is future-runs-only (a
// hand-built registry with no scheduler, or a process that runs no
// scheduled turns).
type cronCancelTool struct {
	store   *PlanningStore
	stopJob func(jobID string) bool
	// ownerID is the bot owner (resolved owner),
	// installed by InstallTransport (F-C9) — same meaning as
	// on cronScheduleTool.
	ownerID int64
}

// setStopJob installs the live-run stop hook. It is unexported:
// callers use SetCronCancelStopJob, which finds the tool on a registry.
func (t *cronCancelTool) setStopJob(fn func(jobID string) bool) {
	t.stopJob = fn
}

// SetCronCancelStopJob installs fn as the live-run stop the
// registry's cron_cancel tool calls after removing a job: fn is the
// scheduler's StopJob, reporting whether the job's turn was running
// and is now stopped. It is a no-op when the registry has no
// cron_cancel tool or fn is nil. The daemon calls it from run()
// next to the scheduler construction, so the tool and the scheduler
// it stops are the same live pair; a registry without it cancels
// future runs only.
func SetCronCancelStopJob(reg *Registry, fn func(jobID string) bool) {
	if reg == nil || fn == nil {
		return
	}
	t, ok := reg.Get("cron_cancel")
	if !ok {
		return
	}
	if c, ok := t.(interface{ setStopJob(func(string) bool) }); ok {
		c.setStopJob(fn)
	}
}

func (t *cronCancelTool) Name() string { return "cron_cancel" }

// InstallTransport records the owner id for the group-chat
// owner-only check (F-C9); same pattern as cronScheduleTool.
func (t *cronCancelTool) InstallTransport(host *ToolHost) error {
	if host == nil {
		return nil
	}
	t.ownerID = host.OwnerID
	return nil
}

func (t *cronCancelTool) Description() string {
	return "Cancel one scheduled cron job by id (from cron_schedule or cron_list). The job stops firing; if its turn is running now, the turn is stopped too. Its past runs are not undone. Only this chat's jobs can be cancelled, and in group chats only the bot owner can cancel. A quarantined (corrupt) job listed by cron_list can be cancelled by id the same way, so a bad job can be cleaned up without editing cron.json on disk. Telegram only: needs a chat in the run context."
}

func (t *cronCancelTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"job_id": map[string]any{"type": "string", "description": "Job id, e.g. \"cron_...\" from cron_schedule."},
			},
			"required": []string{"job_id"},
		},
	}
}

func (t *cronCancelTool) RiskClass() permissions.Class { return permissions.ClassSafe }

type cronCancelArgs struct {
	JobID string `json:"job_id"`
}

func (t *cronCancelTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a cronCancelArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	id := strings.TrimSpace(a.JobID)
	if id == "" {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job_id must not be empty")}
	}
	if utf8.RuneCountInString(id) > cronMaxJobIDRunes {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job_id is over %d characters", cronMaxJobIDRunes)}
	}
	if t.store == nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_cancel: no planning store configured")}
	}
	// F-C9: cancelling needs a sender to check, and in a group
	// chat only the owner may cancel. (Previously cron_cancel
	// read no approval context at all, so any allowlisted
	// member could cancel the owner's jobs by id.)
	chatID, senderID, ok := permissions.ApprovalContextFrom(ctx)
	if !ok || chatID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_cancel needs a Telegram chat: this run has no chat in its context")}
	}
	if senderID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_cancel needs a sender: this run has no sender in its context")}
	}
	if err := cronRequireOwner(t.Name(), t.ownerID, chatID, senderID); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	dir, key := t.store.resolveBucket(ctx)
	// F-C27: file lock before the store mutex, as in
	// cron_schedule — holding s.mu across the lockState retry
	// loop blocked every other chat's planning operation while
	// contended. The flock serialises writers, so the
	// load-modify-save below (under mu, flock held) is still
	// atomic; the in-memory path holds mu for the whole op
	// (lockState is a no-op there).
	release, err := t.store.lockState(ctx, dir, cronJobsFile)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	defer release()
	wasQuarantined, toolErr := func() (bool, *ToolError) {
		t.store.mu.Lock()
		defer t.store.mu.Unlock()
		doc, err := loadCronJobs(t.store, dir, key)
		if err != nil {
			return false, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
		}
		// First entry in file order with this id, valid or
		// quarantined: a quarantined job is cancellable by id
		// exactly like a valid one (F-C6).
		wasQuarantined, found := doc.removeFirstByID(id)
		if !found {
			return false, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("unknown job %q: use cron_list to see this chat's jobs", id)}
		}
		if err := saveCronJobs(t.store, dir, key, doc); err != nil {
			return false, &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
		}
		return wasQuarantined, nil
	}()
	if toolErr != nil {
		return "", toolErr
	}
	// The job is gone from the store first; only then stop its live
	// turn, if it has one — and only after both locks are released
	// (F-C27): StopJob only takes the scheduler's running lock and
	// cancels a context, so it never needed the store lock, and the
	// cancelled turn's outcome apply waits for it. A stop here can
	// only ever cancel this job's turn: StopJob looks the job id up
	// in the scheduler's running map, so a user turn in the same
	// chat (or any other job's turn) is never cancelled by mistake
	// — and a cancel issued from inside the very turn it would stop
	// is safe, the turn simply ends as stopped.
	stopped := false
	if t.stopJob != nil {
		stopped = t.stopJob(id)
	}
	return encodeCronJob(t.Name(), map[string]any{"cancelled": true, "job_id": id, "stopped_running": stopped, "quarantined": wasQuarantined})
}

// ---------------------------------------------------------------- cron_enable

// cronEnableTool re-enables a disabled job (F-C15). A disabled
// job used to come back only by re-creating it — a new id, and
// the history (created time, last run, failure streak) lost.
// Re-enabling keeps the id and the history: only the disabled
// flag clears, the failure count resets to 0, and the next run
// is recomputed from now, so the job resumes on its schedule
// instead of firing a stale slot. The last result records the
// re-enable, so the list shows why the failure text is gone. A
// job that is not disabled is already enabled (a no-op success,
// not an error). A quarantined (corrupt) job cannot be
// re-enabled — it never ran, so there is nothing to resume; the
// error says so and points at cron_cancel. Owner and chat rules
// match cron_cancel: the same Safe class, the same owner-only
// check in groups, the same chat-context requirement.
type cronEnableTool struct {
	store *PlanningStore
	// ownerID is the bot owner (resolved owner),
	// installed by InstallTransport (F-C9) — same meaning as
	// on cronScheduleTool.
	ownerID int64
	// validateOverride re-validates a disabled job's pinned
	// provider/model against live config before resuming it
	// (M-E5): a provider removed since scheduling must fail
	// here, not at the next fire. Nil (hand-built registry)
	// skips the check — the job was validated when scheduled
	// and fire time still fails explicitly.
	validateOverride CronOverrideValidator
}

// InstallTransport records the owner id for the group-chat
// owner-only check (F-C9); same pattern as cronScheduleTool.
func (t *cronEnableTool) InstallTransport(host *ToolHost) error {
	if host == nil {
		return nil
	}
	t.ownerID = host.OwnerID
	return nil
}

func (t *cronEnableTool) Name() string { return "cron_enable" }

func (t *cronEnableTool) Description() string {
	return "Re-enable a disabled scheduled cron job by id (from cron_list). The job keeps its id and history; its failure count resets to 0 and its next run is recomputed from now, so it resumes on its schedule instead of firing a stale slot. A job that is not disabled is already enabled. A quarantined (corrupt) job cannot be re-enabled — remove it with cron_cancel. In group chats only the bot owner can re-enable. Telegram only: needs a chat in the run context."
}

func (t *cronEnableTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"job_id": map[string]any{"type": "string", "description": "Job id, e.g. \"cron_...\" from cron_schedule or cron_list."},
			},
			"required": []string{"job_id"},
		},
	}
}

func (t *cronEnableTool) RiskClass() permissions.Class { return permissions.ClassSafe }

type cronEnableArgs struct {
	JobID string `json:"job_id"`
}

func (t *cronEnableTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a cronEnableArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	id := strings.TrimSpace(a.JobID)
	if id == "" {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job_id must not be empty")}
	}
	if utf8.RuneCountInString(id) > cronMaxJobIDRunes {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job_id is over %d characters", cronMaxJobIDRunes)}
	}
	if t.store == nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_enable: no planning store configured")}
	}
	// Same context and owner rules as cron_cancel (F-C9/F-C17):
	// re-enabling commits the chat to recurring turns again,
	// so in a group only the owner may do it.
	chatID, senderID, ok := permissions.ApprovalContextFrom(ctx)
	if !ok || chatID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_enable needs a Telegram chat: this run has no chat in its context")}
	}
	if senderID == 0 {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: errors.New("cron_enable needs a sender: this run has no sender in its context")}
	}
	if err := cronRequireOwner(t.Name(), t.ownerID, chatID, senderID); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	now := time.Now().UTC()
	dir, key := t.store.resolveBucket(ctx)
	// F-C27: the file lock is taken BEFORE the store mutex (see
	// cron_schedule): lockState retries the flock for up to 10s
	// while contended, and holding s.mu across that wait blocked
	// every other chat's planning operation.
	release, err := t.store.lockState(ctx, dir, cronJobsFile)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	defer release()
	t.store.mu.Lock()
	defer t.store.mu.Unlock()
	doc, err := loadCronJobs(t.store, dir, key)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	for _, j := range doc.validJobs() {
		if j.ID != id {
			continue
		}
		if j.Watcher != nil {
			// M-J3: proactive watchers are owner-opt-in only.
			// Re-enabling one (e.g. after failure-disable) is an
			// owner decision via /watch, never a model tool call.
			// cron_cancel may still stop one (safe direction).
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job %q is a proactive watcher (%s); re-enable it with /watch %s on — cron_enable cannot restart proactive messages", id, j.Watcher.Preset, j.Watcher.Preset)}
		}
		if j.Disabled && j.OneShot {
			// M-F4: a disabled one-shot expired or was claimed
			// before a crash — its moment has passed, so there
			// is no schedule to resume. A new cron_once is the
			// honest path, never a silent re-fire.
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job %q is a one-shot job that already expired or was claimed; it cannot be re-enabled — schedule a new one with cron_once, or remove it with cron_cancel", id)}
		}
		if !j.Disabled {
			// Already enabled: a no-op success, not an
			// error — the desired end state already holds,
			// and the job is untouched.
			return encodeCronJob(t.Name(), map[string]any{"enabled": true, "job_id": id, "was_disabled": false, "job": summarizeCronJob(j)})
		}
		if j.Provider != "" && t.validateOverride != nil {
			// M-E5: re-validate the pin before resuming — the
			// provider may have been removed from config (or
			// its key revoked) since the job was scheduled or
			// disabled. Failure leaves the job disabled.
			if _, _, err := t.validateOverride(j.Provider, j.Model); err != nil {
				return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job %q is pinned to provider %q model %q, which no longer validates: %v — fix the provider config or cancel and re-schedule the job; it stays disabled", id, j.Provider, j.Model, err)}
			}
		}
		next, err := nextRunAfterTZ(j.Expression, now, j.Timezone)
		if err != nil {
			// Unreachable for a loaded job (load validation
			// quarantines invalid expressions), but a job
			// must never be re-enabled onto a broken
			// schedule.
			return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
		}
		j.Disabled = false
		j.ConsecutiveFailures = 0
		j.NextRun = next.Format(time.RFC3339)
		j.LastResult = "re-enabled by the owner"
		if err := saveCronJobs(t.store, dir, key, doc); err != nil {
			return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
		}
		return encodeCronJob(t.Name(), map[string]any{"enabled": true, "job_id": id, "was_disabled": true, "job": summarizeCronJob(j)})
	}
	// No valid job carries this id: say whether it is a
	// quarantined entry (which cannot be re-enabled) or
	// nothing at all.
	for _, q := range doc.quarantined() {
		if q.id() == id {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("job %q is quarantined (corrupt): %s — remove it with cron_cancel; it cannot be re-enabled", id, q.reason)}
		}
	}
	return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("unknown job %q: use cron_list to see this chat's jobs", id)}
}

func init() {
	RegisterFactory("cron_schedule", func(deps ToolDeps) (Tool, error) {
		store := deps.PlanningStore
		if store == nil {
			store = NewPlanningStore("")
		}
		return &cronScheduleTool{store: store, validateOverride: deps.CronOverrideValidator}, nil
	})
	RegisterFactory("cron_once", func(deps ToolDeps) (Tool, error) {
		store := deps.PlanningStore
		if store == nil {
			store = NewPlanningStore("")
		}
		return &cronScheduleTool{store: store, once: true, validateOverride: deps.CronOverrideValidator}, nil
	})
	RegisterFactory("cron_list", func(deps ToolDeps) (Tool, error) {
		store := deps.PlanningStore
		if store == nil {
			store = NewPlanningStore("")
		}
		return &cronListTool{store: store}, nil
	})
	RegisterFactory("cron_cancel", func(deps ToolDeps) (Tool, error) {
		store := deps.PlanningStore
		if store == nil {
			store = NewPlanningStore("")
		}
		return &cronCancelTool{store: store}, nil
	})
	RegisterFactory("cron_enable", func(deps ToolDeps) (Tool, error) {
		store := deps.PlanningStore
		if store == nil {
			store = NewPlanningStore("")
		}
		return &cronEnableTool{store: store, validateOverride: deps.CronOverrideValidator}, nil
	})
}

// ---------------------------------------------------------------- scheduler

// ErrCronTurnStopped marks a scheduled turn the owner stopped
// deliberately — /stop during the turn, or cron_cancel on the
// running job. The runner returns it (runScheduledTurn translates
// a cancelled turn context into it) and the scheduler records the
// run as stopped: the slot is consumed, but the stop is not a
// failure and does not count toward the job's 5-strike disable.
var ErrCronTurnStopped = errors.New("cron: scheduled turn stopped by the owner")

// cronRunHandle is one job's live turn: the chat it runs in and
// the cancel function for the scheduler's per-turn context.
type cronRunHandle struct {
	chatID int64
	cancel context.CancelFunc
}

// ErrBudgetExceeded is the sentinel a CronRunner returns when the
// turn was refused because the chat's daily token budget is
// exhausted (F-C7). The scheduler recognises it with errors.Is
// and records a distinct budget-exceeded outcome (see runJob) —
// it is NOT a generic turn failure, and it must not be confused
// with the all-denied error (F-C8): a budget refusal can carry
// stats with denied tool calls (a mid-turn abort), and it still
// counts as budget-exceeded, never as all-denied. The runner
// wraps it around the underlying budget error, e.g.
// fmt.Errorf("%w: %v", tools.ErrBudgetExceeded, err).
var ErrBudgetExceeded = errors.New("cron: daily token budget exceeded")

// CronBudgetExceededResult is the last_result prefix the
// scheduler records for a budget-exceeded run (F-C7). The daemon
// reads it back to decide whether the chat was already told
// about this job's budget exhaustion today, so the spelling is
// part of the runner/scheduler contract — change it in both
// places at once.
const CronBudgetExceededResult = "budget-exceeded"

// CronRunner runs one scheduled turn for job (a copy of the
// stored job): it must run a normal agent turn for job.ChatID
// with job.Prompt, marked UNATTENDED (F-C3) — the gate ignores
// persisted "always allow" rules in that turn and denies gated
// tools promptly instead of prompting — and deliver the reply
// to that chat itself. It returns the reply and a nil error when
// the turn ran (even when a gated tool call inside it was denied
// — a denial is a turn outcome, not a runner failure), EXCEPT
// when EVERY tool call in the turn was gate-denied: that turn
// accomplished nothing, so the runner returns an error (after
// delivering the reply) and the scheduler counts it toward the
// job's consecutive failures (F-C8). A turn refused for the
// chat's daily token budget is a third case: the runner sends
// the budget notice itself (at most once per job per day —
// whether one already went out today is read back from the
// job's stored last_result) and returns an error wrapping
// ErrBudgetExceeded, so the scheduler records a distinct
// budget-exceeded outcome instead of "ok" (F-C7). A non-nil
// error otherwise means the turn itself failed, and counts
// toward the job's consecutive failures. The runner runs OUTSIDE
// the store lock, so it may take as long as a turn takes.
type CronRunner func(ctx context.Context, job CronJob) (string, error)

// CronScheduler fires due cron jobs. It scans the store's chat
// buckets on a tick and runs each due job through its runner.
// Construct it with NewCronScheduler, install the runner with
// SetRunner, then run it with Run(ctx) in the daemon.
type CronScheduler struct {
	store *PlanningStore

	mu     sync.Mutex // guards runner, allowlistCheck, watcherAuditHook, budgetLoc, tick, log, turnTimeout, maxWorkers, sem, aliveSem
	runner CronRunner
	// budgetLoc is the budget-day location (F-08) a
	// budget-exceeded job waits for the reset in; nil means UTC.
	budgetLoc *time.Location
	// watcherAuditHook receives M-J3 watcher audit events the
	// scheduler itself decides (quiet-hours skips); run outcomes
	// are audited by the daemon runner. Nil = no audit hook.
	watcherAuditHook func(action, detail string)
	// allowlistCheck is the fire-time allowlist re-check (M-G6):
	// see SetAllowlistCheck. Nil means no re-check.
	allowlistCheck CronAllowlistCheck
	tick           time.Duration
	// tickNotify wakes a running Run when SetTickInterval
	// changes the interval, so the pending tick is rescheduled
	// at the new interval at once (F-C21). Buffered (1) and
	// sent non-blocking: rapid changes coalesce, and a change
	// made before Run starts (or after it stops) is simply
	// dropped — the next Run reads the current interval
	// anyway. A scheduler built without NewCronScheduler has a
	// nil channel; Run then treats it as never notified.
	tickNotify chan struct{}
	log        *log.Logger
	// turnTimeout is the per-turn deadline; 0 = cronTurnTimeout.
	turnTimeout time.Duration
	// maxWorkers is the worker-pool bound; 0 = cronMaxWorkers.
	// It is read when the pool is first created (first tick);
	// changing it after ticks have started does not resize
	// the live pool.
	maxWorkers int
	// sem is the scheduler-level worker pool (F-C2), shared by
	// every ProcessDue call: at most cap(sem) chats run turns
	// at once, even across overlapping ticks. Created lazily
	// by workerPool, under mu, at the then-current bound.
	sem chan struct{}
	// aliveSem is the live-work pool (F29): a slot is taken
	// before a runner goroutine spawns and released only when
	// that goroutine actually returns — not when runJob stops
	// waiting at the turn deadline. A ctx-ignoring runner that
	// outlives its timeout therefore keeps owning its slot, so
	// repeated timeouts cannot accumulate live turns past the
	// worker bound; a due job that finds no live slot is
	// skipped with its schedule advanced instead of spawning
	// past the bound. Same capacity as sem, created lazily by
	// alivePool under mu.
	aliveSem chan struct{}

	claimMu sync.Mutex // guards inFlight
	// inFlight is the per-chat claim (F-C2): chats whose tick
	// work is still in progress. An overlapping tick skips a
	// claimed chat instead of double-firing its jobs — but only
	// that chat, never the whole tick. The claim is held from
	// the scan until that chat's runs and outcome apply finish.
	inFlight map[int64]struct{}

	// saveJobs persists jobs for the scheduler's claim and
	// outcome writes; nil means saveCronJobs. Tests replace it
	// to simulate a persist failure (a failing store) — the
	// tools keep calling saveCronJobs directly, so production
	// behaviour is unchanged.
	saveJobs func(s *PlanningStore, dir, key string, doc *cronJobsDoc) error

	runningMu sync.Mutex // guards running, stopped
	// running is the per-job live-turn table (F-C5): job ids
	// whose turn is currently inside runJob, with the cancel
	// for the scheduler's per-turn context. StopJob cancels
	// exactly that job's turn — never a user turn in the same
	// chat, which runs under a different context.
	running map[string]cronRunHandle
	// stopped marks jobs whose turn was deliberately stopped
	// (StopJob) while it was running, so runJob can tell a
	// deliberate stop from a failure even when the runner
	// reports it only as a context cancellation. Entries are
	// removed when the run unregisters.
	stopped map[string]struct{}
}

// NewCronScheduler builds a scheduler over store. A nil store
// fails ProcessDue loudly instead of silently firing nothing.
// Construction marks the store as scheduler-present (F-C11),
// so cron_schedule can tell a process that runs a scheduler
// (oriond) from one that does not (orion daemon / telegram
// poll) and warn instead of returning a bare success.
func NewCronScheduler(store *PlanningStore) *CronScheduler {
	if store != nil {
		store.markCronSchedulerPresent()
	}
	return &CronScheduler{
		store:      store,
		tick:       cronDefaultTick,
		tickNotify: make(chan struct{}, 1),
		log:        log.New(os.Stderr, "orion/cron: ", log.LstdFlags),
	}
}

// SetRunner installs the turn runner. A nil runner means
// ProcessDue refuses to fire (loudly, every tick) instead of
// silently dropping due jobs.
func (s *CronScheduler) SetRunner(r CronRunner) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runner = r
}

// SetBudgetLocation installs the budget-day location (F-08) the
// budget-exceeded advance waits for midnight in. Nil means UTC
// (the legacy advance, byte-identical). The daemon wires it from
// the app budget location beside SetLogger.
func (s *CronScheduler) SetBudgetLocation(loc *time.Location) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.budgetLoc = loc
}

// budgetLocation returns the effective budget-day location (UTC
// when unset).
func (s *CronScheduler) budgetLocation() *time.Location {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.budgetLoc == nil {
		return time.UTC
	}
	return s.budgetLoc
}

// CronAllowlistCheck reports whether chatID and the job's stored
// requester are still on the live Telegram allowlist at fire time.
type CronAllowlistCheck func(chatID, requesterID int64) bool

// SetAllowlistCheck installs the fire-time allowlist re-check
// (M-G6). Scheduling authorises a job once, but the chat or the
// requester may be removed from the allowlist afterwards — and a
// hand-edited cron.json can carry a well-formed forged Requester
// (the F-C14 residual — narrowed, not closed: a forgery naming a
// currently-allowlisted user still passes; see validateCronJobs).
// Before a due job fires, the scheduler asks
// this check; a false answer skips the run, logs it, and records
// the skip like a missed run (recurring jobs advance to their next
// slot and resume if re-allowlisted; a one-shot is disabled and
// stays listed). It never counts as a failure. The check is
// injected because this package cannot import the messaging
// gateway (messaging imports tools); oriond wires it to the
// gateway's IsChatAllowed + IsSenderAllowed. A nil check disables
// the re-check — only for schedulers built without a gateway
// (tests); the daemon always installs one.
func (s *CronScheduler) SetAllowlistCheck(fn CronAllowlistCheck) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allowlistCheck = fn
}

// SetWatcherAuditHook installs the M-J3 watcher audit sink
// (quiet-hours skips decided by the scheduler). The daemon wires
// it to the HMAC audit log; nil disables it.
func (s *CronScheduler) SetWatcherAuditHook(fn func(action, detail string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watcherAuditHook = fn
}

func (s *CronScheduler) watcherAudit(action, detail string) {
	s.mu.Lock()
	fn := s.watcherAuditHook
	s.mu.Unlock()
	if fn != nil {
		fn(action, detail)
	}
}

func (s *CronScheduler) currentAllowlistCheck() CronAllowlistCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.allowlistCheck
}

// SetTickInterval overrides the scan interval. A non-positive
// value restores the default. The change applies to a running
// scheduler too (F-C21): Run reschedules its pending tick at
// the new interval instead of waiting out the old one — the
// previous fixed ticker silently ignored a change made after
// Run started, so the setter was a no-op in production (it had
// zero callers). The notify is sent after releasing mu and
// never blocks: a change made while Run is not running is
// simply dropped, and the next Run reads the current interval.
func (s *CronScheduler) SetTickInterval(d time.Duration) {
	s.mu.Lock()
	if d <= 0 {
		d = cronDefaultTick
	}
	s.tick = d
	notify := s.tickNotify
	s.mu.Unlock()
	if notify != nil {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
}

// SetTurnTimeout overrides the per-turn deadline — how long one
// scheduled turn may run before the scheduler ends it as a
// failure (F-C2). A non-positive value restores the default
// (cronTurnTimeout).
func (s *CronScheduler) SetTurnTimeout(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d <= 0 {
		d = cronTurnTimeout
	}
	s.turnTimeout = d
}

// SetMaxWorkers overrides how many chats' turns run at once
// (F-C2), across all concurrent ticks. A non-positive value
// restores the default (cronMaxWorkers). The bound is read
// when the worker pool is first created on the first tick;
// changing it after ticks have started does not resize the
// live pool.
func (s *CronScheduler) SetMaxWorkers(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n <= 0 {
		n = cronMaxWorkers
	}
	s.maxWorkers = n
}

func (s *CronScheduler) turnTimeoutDuration() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turnTimeout <= 0 {
		return cronTurnTimeout
	}
	return s.turnTimeout
}

// workerPool returns the scheduler-level worker semaphore,
// created once (lazily, at the then-current maxWorkers bound)
// and shared by every ProcessDue call, so the pool bound holds
// across overlapping ticks, not per tick. A per-call pool
// would let two concurrent ticks run 2×maxWorkers turns.
func (s *CronScheduler) workerPool() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sem == nil {
		s.sem = make(chan struct{}, s.poolBoundLocked())
	}
	return s.sem
}

// poolBoundLocked is the worker/live-work bound: maxWorkers,
// or cronMaxWorkers when unset. Caller holds mu.
func (s *CronScheduler) poolBoundLocked() int {
	if s.maxWorkers <= 0 {
		return cronMaxWorkers
	}
	return s.maxWorkers
}

// alivePool returns the live-work pool (F29, see aliveSem),
// created once at the worker pool's bound: when sem already
// exists its capacity wins, so the two pools can never drift
// apart if SetMaxWorkers is called after ticks started (the
// live pool is not resized, exactly like sem).
func (s *CronScheduler) alivePool() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.aliveSem == nil {
		n := s.poolBoundLocked()
		if s.sem != nil {
			n = cap(s.sem)
		}
		s.aliveSem = make(chan struct{}, n)
	}
	return s.aliveSem
}

// SetLogger replaces the scheduler's diagnostic logger. A nil
// logger is ignored.
func (s *CronScheduler) SetLogger(l *log.Logger) {
	if l == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.log = l
}

func (s *CronScheduler) logf(format string, args ...any) {
	s.mu.Lock()
	l := s.log
	s.mu.Unlock()
	if l != nil {
		l.Printf(format, args...)
	}
}

func (s *CronScheduler) tickInterval() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tick <= 0 {
		return cronDefaultTick
	}
	return s.tick
}

func (s *CronScheduler) currentRunner() CronRunner {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runner
}

// persistJobs is the scheduler's job save: saveCronJobs unless a
// test replaced saveJobs to simulate a persist failure. The whole
// doc is saved, so quarantined entries survive the round trip
// instead of being silently dropped (F-C6).
func (s *CronScheduler) persistJobs(dir, key string, doc *cronJobsDoc) error {
	save := s.saveJobs
	if save == nil {
		save = saveCronJobs
	}
	return save(s.store, dir, key, doc)
}

// registerRun records jobID's turn as live, with the cancel for
// its per-turn context. It is called by runJob before the runner
// is invoked and undone by unregisterRun when the run returns.
func (s *CronScheduler) registerRun(jobID string, chatID int64, cancel context.CancelFunc) {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	if s.running == nil {
		s.running = map[string]cronRunHandle{}
	}
	s.running[jobID] = cronRunHandle{chatID: chatID, cancel: cancel}
}

// unregisterRun drops jobID's live-turn record (and any stopped
// mark for it) when its run returns.
func (s *CronScheduler) unregisterRun(jobID string) {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	delete(s.running, jobID)
	delete(s.stopped, jobID)
}

// wasStopped reports whether jobID's live turn was deliberately
// stopped (StopJob) while it was running.
func (s *CronScheduler) wasStopped(jobID string) bool {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	_, ok := s.stopped[jobID]
	return ok
}

// StopJob cancels the live turn for jobID, if it is running
// (F-C5 — wired to cron_cancel by SetCronCancelStopJob). It
// reports whether a run was running: false when the job is not
// running (already finished, never started, or unknown), so the
// caller knows the cancel was future-runs-only. The cancellation
// is the scheduler's own per-turn context, so it can never cancel
// a user turn in the same chat: a user turn runs under the daemon
// context, not this turn's context — and a runner queued behind
// the per-chat turn lock still ends promptly once the lock frees,
// because its context is already cancelled. The mark is taken
// under the same lock as the register/unregister, and the cancel
// is invoked while holding it, so a run cannot slip from "live"
// to "finished and unregistered" between the check and the
// cancel: context cancellation only closes channels and never
// blocks, so holding the lock across it cannot deadlock.
func (s *CronScheduler) StopJob(jobID string) bool {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	h, ok := s.running[jobID]
	if !ok || h.cancel == nil {
		return false
	}
	if s.stopped == nil {
		s.stopped = map[string]struct{}{}
	}
	s.stopped[jobID] = struct{}{}
	h.cancel()
	return true
}

// Run scans once immediately (so a restart fires or skips
// promptly instead of waiting a full tick) and then on every
// tick until ctx is done. A tick error is logged, never fatal:
// one bad chat must not stop the scheduler for every other chat.
// The pending tick is a timer rebuilt from the current interval
// after every tick (F-C21), so SetTickInterval reschedules it
// at once — a change made while Run is running is honoured
// from the next tick, not silently ignored until a restart.
func (s *CronScheduler) Run(ctx context.Context) {
	s.runTick(ctx, time.Now().UTC(), "initial scan")
	for {
		timer := time.NewTimer(s.tickInterval())
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case t := <-timer.C:
			s.runTick(ctx, t.UTC(), "tick")
		case <-s.tickNotify:
			// The interval changed: drop the pending tick
			// and rebuild the timer at the new interval.
		}
		timer.Stop()
	}
}

// runTick is one Run scan/tick with panic recovery (F29): the
// per-chat goroutines and the runner recover their own panics,
// but the dispatch path itself (bucket scan, claim) runs on
// Run's goroutine — a panic there must log and let the next
// tick retry, never take the daemon down with the scheduler.
func (s *CronScheduler) runTick(ctx context.Context, now time.Time, label string) {
	defer func() {
		if r := recover(); r != nil {
			s.logCronPanic(label, r)
		}
	}()
	if err := s.ProcessDue(ctx, now); err != nil {
		s.logf("%s: %v", label, err)
	}
}

// logCronPanic logs a recovered scheduler panic with a capped,
// secret-redacted stack — the same shape as the agent loop's
// turn-panic log (internal/core), so a panic carrying a
// credential in its value or frames never reaches the log raw.
func (s *CronScheduler) logCronPanic(where string, r any) {
	line := security.RedactSecrets(fmt.Sprintf("cron panic recovered (%s): %v\n%s", where, r, debug.Stack()))
	if len(line) > 8*1024 {
		line = strings.ToValidUTF8(line[:8*1024], "")
	}
	s.logf("%s", line)
}

// cronOutcome is the state update for one job after a tick
// decided it. It is applied ID-scoped against a fresh load, so
// a job cancelled (or re-created) while its turn was running is
// never resurrected or clobbered by a stale outcome.
type cronOutcome struct {
	jobID    string
	nextRun  time.Time
	lastRun  time.Time // zero = not run this tick
	lastRes  string
	failures int
	disabled bool
	// remove deletes the job instead of updating it (M-F4: a
	// fired one-shot disappears whatever the outcome).
	remove bool
	// notRun marks a due job whose turn never started (F29
	// live-work bound reached): a one-shot is then disabled
	// and stays listed instead of being removed as if fired.
	notRun bool
	// watcherGen is the watcher generation the run started
	// under (nil = not a watcher run): if the subject changed
	// mid-run, applyOutcomes skips the stale outcome so it
	// cannot clobber the update's schedule/failure reset.
	watcherGen *int
}

// watcherGenOf stamps an outcome with the watcher generation it
// was decided under (nil for a non-watcher job). Every outcome
// kind carries it — run, missed, quiet, allowlist (fix2 P2) —
// so applyOutcomes drops any outcome a watcher update overtook.
func watcherGenOf(j *CronJob) *int {
	if j.Watcher == nil {
		return nil
	}
	gen := j.Watcher.Generation
	return &gen
}

// ProcessDue fires every job due at `now` (UTC) across all
// chats, and skips missed runs per the header policy. It is safe
// for concurrent use. Chats run in parallel, bounded by the
// worker pool (F-C2): one chat's slow turn never delays another
// chat's scan or run, and ProcessDue returns only once every
// dispatched chat's work is done. A chat whose previous tick's
// work is still in flight is skipped by its per-chat claim,
// never double-fired — but only that chat is skipped, never the
// whole tick. Per-chat failures are logged and do not stop other
// chats; a nil store or a missing runner is a returned error (a
// wiring fault the daemon must hear about) and leaves every job
// untouched. If cancellation interrupts dispatch or a chat's
// scan, return the context error after all workers have joined.
func (s *CronScheduler) ProcessDue(ctx context.Context, now time.Time) error {
	if s.store == nil {
		return errors.New("cron: no planning store configured")
	}
	runner := s.currentRunner()
	if runner == nil {
		return errors.New("cron: no turn runner configured; scheduled jobs will not run")
	}
	now = now.UTC()
	buckets := s.store.cronBuckets()
	if len(buckets) == 0 {
		return nil
	}
	// wallStart anchors the missed-run check: a job is judged
	// against the time it is actually processed (tick time plus
	// the real delay it waited), not the tick start — see
	// processChat.
	wallStart := time.Now()
	// The pool is scheduler-level (see workerPool): one
	// goroutine per chat bucket, but only cap(sem) of them may
	// run turns at once, even across overlapping ticks.
	sem := s.workerPool()
	var wg sync.WaitGroup
	// The last worker may see cancellation after all chats have
	// been dispatched. Only flag interrupted work. A job that
	// completed and saved its outcome during shutdown still counts
	// as handled.
	var interrupted atomic.Bool
	for _, b := range buckets {
		if ctx.Err() != nil {
			interrupted.Store(true)
			break
		}
		if !s.tryClaim(b.chatID) {
			s.logf("chat %d: tick skipped: previous tick still running", b.chatID)
			continue
		}
		wg.Add(1)
		go func(b cronBucket) {
			defer wg.Done()
			defer s.releaseClaim(b.chatID)
			// F29: a panic anywhere in one chat's tick work
			// (classify, claim, outcome apply, an injected
			// hook) must fail that chat's tick only, never
			// crash the daemon. The claim and wg are released
			// by the defers above, so the next tick retries
			// the chat from its persisted state.
			defer func() {
				if r := recover(); r != nil {
					s.logCronPanic(fmt.Sprintf("chat %d tick", b.chatID), r)
				}
			}()
			if err := s.processChat(ctx, b, now, wallStart, sem, runner); err != nil {
				// processChat returns ctx.Err() directly on an interrupted
				// scan. Wrapped errors such as a load-lock timeout belong
				// to this chat alone and follow the logging contract.
				if cause := ctx.Err(); cause != nil && err == cause {
					interrupted.Store(true)
				}
				s.logf("chat %d: %v", b.chatID, err)
			}
		}(b)
	}
	wg.Wait()
	if interrupted.Load() {
		return ctx.Err()
	}
	return nil
}

// tryClaim marks chatID as having a tick's work in progress. It
// returns false when another tick already holds the chat — the
// caller skips the chat instead of double-firing its jobs. The
// claim is per chat, never global: a slow chat blocks only its
// own next tick, never any other chat's.
func (s *CronScheduler) tryClaim(chatID int64) bool {
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	if s.inFlight == nil {
		s.inFlight = map[int64]struct{}{}
	}
	if _, ok := s.inFlight[chatID]; ok {
		return false
	}
	s.inFlight[chatID] = struct{}{}
	return true
}

// releaseClaim drops the per-chat claim taken by tryClaim. It is
// called after the chat's runs and outcome apply finish, so a
// later tick always sees the applied outcome, never a stale
// next run.
func (s *CronScheduler) releaseClaim(chatID int64) {
	s.claimMu.Lock()
	defer s.claimMu.Unlock()
	delete(s.inFlight, chatID)
}

// processChat loads one chat's jobs, decides each due job, runs
// the due ones (outside the store lock, under the tick's worker
// semaphore), and applies the outcomes ID-scoped against a fresh
// load. Jobs in one chat run strictly one after another, so a
// scheduled turn in a chat never overlaps another scheduled turn
// (or, via app.runChatTurn's per-chat lock, a user turn) in that
// same chat.
func (s *CronScheduler) processChat(ctx context.Context, b cronBucket, now time.Time, wallStart time.Time, sem chan struct{}, runner CronRunner) error {
	// The load takes the flock like every writer (F-C26):
	// lockState's contract is "call this before loading", and
	// the tick's decision must be serialised against a
	// concurrent load-modify-save, not taken from a state a
	// writer is mid-rewrite of. The atomic rename already
	// rules out a torn read, so the flock is about ordering,
	// not tearing — and it is held only for the load, never
	// across the turns: the claim and the outcome apply take
	// it again, as before.
	// F-C27: the file lock is taken BEFORE the store mutex, as
	// in cron_schedule — holding s.mu across the lockState
	// retry loop blocked every other chat's planning operation
	// while contended, and inverted the order against the
	// schedule/cancel/claim/outcome sites on the same
	// (s.mu, cron-flock) pair.
	release, lerr := s.store.lockState(ctx, b.dir, cronJobsFile)
	if lerr != nil {
		return fmt.Errorf("load jobs: %w", lerr)
	}
	s.store.mu.Lock()
	doc, err := loadCronJobs(s.store, b.dir, b.key)
	release()
	s.store.mu.Unlock()
	if err != nil {
		return fmt.Errorf("load jobs: %w", err)
	}
	jobs := doc.validJobs()
	// Quarantined entries are skipped, never run — but logged,
	// so a bad job is visible in the daemon log as well as in
	// cron_list, and the tick still runs the valid jobs. (The
	// line repeats once per tick, like the skip logs in
	// classifyCronJob below; the tick itself no longer fails.)
	for _, q := range doc.quarantined() {
		s.logf("chat %d: quarantined corrupt job %q: %s (valid jobs still run; remove it with cron_cancel)", b.chatID, q.id(), q.reason)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Fast filter at processing time: does this chat have
	// anything due? Chats with nothing due never take a worker
	// slot. The authoritative decision is re-made per job
	// below, at the time it is actually processed — this filter
	// only decides whether the chat needs a slot at all. The
	// filter is judged at the same processing time (`at`, tick
	// time plus the load delay) as the no-worker branch below,
	// not at tick time: a job that crossed the missed window
	// during the load is skipped, not silently left for the
	// next tick.
	at := now.Add(time.Since(wallStart))
	needsWorker := false
	for _, j := range jobs {
		if cronDueAt(j, at) {
			needsWorker = true
			break
		}
	}
	if !needsWorker {
		// Nothing can run this tick, but a job already past
		// the missed window still needs its skip outcome
		// recorded, judged at the same processing time `at`
		// (this chat never waited for a worker, so the load
		// delay is its whole wait).
		var outcomes []cronOutcome
		for _, j := range jobs {
			if kind, _, oc := s.classifyCronJob(j, at, b.chatID); kind == cronJobMissed {
				outcomes = append(outcomes, *oc)
			}
		}
		if len(outcomes) == 0 {
			return nil
		}
		// A failed skip-outcome save is retried the same way as
		// a run outcome (the retry leaves a missed skip
		// unchanged — it is not a run, so no failure is
		// counted for it).
		if err := s.applyOutcomes(ctx, b, outcomes); err != nil {
			return s.retryOutcomesAsFailures(ctx, b, outcomes, err)
		}
		return nil
	}
	// A chat with work to run takes a worker slot: at most
	// cap(sem) chats run turns at once, so one chat's
	// long turn delays other chats only up to the pool bound,
	// never indefinitely. A cancelled tick stops waiting for a
	// slot instead of starting work during shutdown.
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	// Authoritative decision, per job, at the time it is
	// actually processed: a job that waited behind the pool —
	// or behind an earlier turn in this same chat — is judged
	// against the time it runs, not the tick start. A job that
	// crossed the missed window while queued is skipped, not
	// run late; a job that became due while queued is run.
	var outcomes []cronOutcome
	var claimErrs []error
	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			// The tick is ending (shutdown): turns that
			// already ran still deserve their outcomes. The
			// claim already advanced their NextRun, so the
			// slot cannot re-fire — but without this
			// best-effort apply their last-run/failure
			// accounting would be lost with the shutdown.
			// WithoutCancel bounds it to one flocked save:
			// the lock still times out after 10s, so a
			// stuck holder cannot hang shutdown on it.
			if len(outcomes) > 0 {
				if aerr := s.applyOutcomes(context.WithoutCancel(ctx), b, outcomes); aerr != nil {
					s.logf("chat %d: outcome save failed on shutdown: %v", b.chatID, aerr)
				}
			}
			return err
		}
		at = now.Add(time.Since(wallStart))
		kind, nextAfter, oc := s.classifyCronJob(j, at, b.chatID)
		switch kind {
		case cronJobMissed:
			outcomes = append(outcomes, *oc)
		case cronJobDue:
			// Claim-before-run (F-C4): persist the advanced
			// NextRun BEFORE the turn runs. A daemon crash
			// mid-turn then finds the slot already consumed
			// on restart instead of re-firing it. A claim
			// that cannot be persisted is a loud skip, never
			// a run: running without the claim would risk
			// the duplicate the claim exists to prevent.
			// A job cancelled between the tick's load and
			// the claim is simply gone — skipping it is
			// correct, not an error.
			if err := s.claimJob(ctx, b, j, at, nextAfter); err != nil {
				if errors.Is(err, errCronJobGone) {
					continue
				}
				s.logf("chat %d: job %q not run: claim failed: %v", b.chatID, j.ID, err)
				claimErrs = append(claimErrs, err)
				continue
			}
			oc := s.runJob(ctx, j, at, nextAfter, runner, b.chatID)
			oc.watcherGen = watcherGenOf(j)
			if j.OneShot && oc.notRun {
				// F29: never fired (live-work bound) — keep
				// it listed and disabled, like an expired
				// one-shot, instead of removing it as fired.
				oc.disabled = true
			} else if j.OneShot {
				// M-F4: fired once — the job disappears
				// whatever the outcome; no retry, no backoff.
				oc.remove = true
			}
			outcomes = append(outcomes, *oc)
		}
	}
	var applyErr error
	if len(outcomes) > 0 {
		// WithoutCancel, like the mid-loop shutdown branch
		// above (R2): the tick may be ending (shutdown) by
		// the time the turns finish, and the outcome apply
		// must not be lost to a cancelled context when the
		// flock is contended — lockState consults ctx only
		// while contended, so a plain ctx works until
		// exactly the shutdown it must survive. The flock
		// still bounds this to one 10s-timed-out save.
		applyCtx := context.WithoutCancel(ctx)
		if err := s.applyOutcomes(applyCtx, b, outcomes); err != nil {
			applyErr = s.retryOutcomesAsFailures(applyCtx, b, outcomes, err)
		}
	}
	return errors.Join(append(claimErrs, applyErr)...)
}

// cronDueAt is the cheap, quiet "is this job due at `at`"
// check: not disabled, next run parses, next run is not in the
// future, and it is not already past the missed window. It never
// logs: the authoritative classifyCronJob below is the one that
// reports a corrupt job, so a bad job is logged once per tick,
// not once per check.
func cronDueAt(j *CronJob, at time.Time) bool {
	if j.Disabled {
		return false
	}
	if j.OneShot && j.ClaimedAt != "" {
		return false // claimed before a crash: never re-fired (M-F4)
	}
	next, err := j.nextRunTime()
	if err != nil {
		return false
	}
	if next.After(at) {
		return false
	}
	if j.OneShot {
		return at.Sub(next) <= cronOnceGrace
	}
	return at.Sub(next) <= cronMissedWindow
}

// cronJobKind is what classifyCronJob decided for one job at one
// moment. A missed job carries its skip outcome; a due job
// carries no outcome yet — its turn still has to run.
type cronJobKind int

const (
	cronJobNotDue cronJobKind = iota
	cronJobMissed
	cronJobDue
)

// classifyCronJob decides one job at `at` without running it.
// It returns the decision, the next cron occurrence after `at`
// (for missed and due jobs), and — for a missed job — the skip
// outcome. The decision is pure: the caller supplies the
// decision time, so a job queued behind a slow chat is judged
// at its real processing time (see processChat), and a missed
// run is skipped without counting a failure, exactly as before.
func (s *CronScheduler) classifyCronJob(j *CronJob, at time.Time, chatID int64) (cronJobKind, time.Time, *cronOutcome) {
	if j.Disabled {
		return cronJobNotDue, time.Time{}, nil
	}
	next, err := j.nextRunTime()
	if err != nil {
		s.logf("chat %d: skipping job %q: %v", chatID, j.ID, err)
		return cronJobNotDue, time.Time{}, nil
	}
	if next.After(at) {
		return cronJobNotDue, time.Time{}, nil
	}
	if j.OneShot {
		// M-F4 one-shot policy (see the header): a claimed job
		// is never re-fired; within the grace window it fires
		// late; past it, it expires disabled and listed.
		if j.ClaimedAt != "" {
			return cronJobMissed, next, &cronOutcome{
				jobID:      j.ID,
				nextRun:    next,
				lastRes:    fmt.Sprintf("not re-fired: one-shot job was claimed at %s but its outcome was never recorded (daemon crash or shutdown mid-turn); disabled to avoid a duplicate run — schedule a new cron_once if it is still needed", j.ClaimedAt),
				failures:   j.ConsecutiveFailures,
				disabled:   true,
				watcherGen: watcherGenOf(j),
			}
		}
		if at.Sub(next) > cronOnceGrace {
			return cronJobMissed, next, &cronOutcome{
				jobID:      j.ID,
				nextRun:    next,
				lastRes:    fmt.Sprintf("expired: one-shot job scheduled for %s was missed by %s, past the %s grace window (daemon was down or busy); it did not run", next.Format(time.RFC3339), at.Sub(next).Round(time.Second), cronOnceGrace),
				failures:   j.ConsecutiveFailures,
				disabled:   true,
				watcherGen: watcherGenOf(j),
			}
		}
		if oc := s.allowlistSkip(j, chatID); oc != nil {
			// A skipped one-shot is disabled and stays listed,
			// like an expired one: the slot is consumed, never
			// re-fired if the chat is re-allowlisted later.
			oc.nextRun = next
			oc.disabled = true
			oc.lastRes += "; disabled without running — schedule a new cron_once if it is still needed"
			return cronJobMissed, next, oc
		}
		return cronJobDue, next, nil
	}
	sched, err := parseCronExpression(j.Expression)
	if err != nil {
		// Unreachable for a loaded job (load validation
		// quarantines invalid jobs), but a job must never
		// crash the tick.
		s.logf("chat %d: skipping job %q: invalid expression: %v", chatID, j.ID, err)
		return cronJobNotDue, time.Time{}, nil
	}
	loc, err := j.jobLocation()
	if err != nil {
		s.logf("chat %d: skipping job %q: %v", chatID, j.ID, err)
		return cronJobNotDue, time.Time{}, nil
	}
	nextAfter, err := sched.nextAfterLoc(at, loc)
	if err != nil {
		s.logf("chat %d: skipping job %q: %v", chatID, j.ID, err)
		return cronJobNotDue, time.Time{}, nil
	}
	if at.Sub(next) > cronMissedWindow {
		// Missed run: skip, do not run late, do not count a
		// failure (downtime is not the job failing).
		return cronJobMissed, nextAfter, &cronOutcome{
			jobID:      j.ID,
			nextRun:    nextAfter,
			lastRes:    fmt.Sprintf("skipped: scheduled run at %s was missed by %s (daemon was down or busy); next run %s (UTC)", next.Format(time.RFC3339), at.Sub(next).Round(time.Second), nextAfter.Format(time.RFC3339)),
			failures:   j.ConsecutiveFailures,
			disabled:   false,
			watcherGen: watcherGenOf(j),
		}
	}
	if oc := s.allowlistSkip(j, chatID); oc != nil {
		// The slot is consumed and the job advances, like a
		// missed run: re-allowlisting resumes future slots, it
		// never replays this one late.
		oc.nextRun = nextAfter
		oc.lastRes += fmt.Sprintf("; next run %s (UTC)", nextAfter.Format(time.RFC3339))
		return cronJobMissed, nextAfter, oc
	}
	if j.Watcher != nil && WatcherInQuietHours(j.Watcher, loc, at) {
		// M-J3 quiet hours: skip WITHOUT running a turn (no
		// tokens, no proactive message at night), consume the
		// slot, keep the failure count — quiet is the owner's
		// setting, not a failure. Audit-logged via the watcher
		// audit hook when the daemon installed one.
		s.watcherAudit("watcher_quiet_skip", fmt.Sprintf("watcher=%s chat=%d job=%s quiet=%s-%s next_run=%s",
			j.Watcher.Preset, chatID, j.ID, j.Watcher.QuietStart, j.Watcher.QuietEnd, nextAfter.Format(time.RFC3339)))
		return cronJobMissed, nextAfter, &cronOutcome{
			jobID:      j.ID,
			nextRun:    nextAfter,
			lastRes:    fmt.Sprintf("quiet hours: watcher skipped its %s run (quiet %s-%s); next run %s (UTC)", next.Format(time.RFC3339), j.Watcher.QuietStart, j.Watcher.QuietEnd, nextAfter.Format(time.RFC3339)),
			failures:   j.ConsecutiveFailures,
			disabled:   false,
			watcherGen: watcherGenOf(j),
		}
	}
	return cronJobDue, nextAfter, nil
}

// allowlistSkip is the fire-time allowlist re-check (M-G6): when a
// check is installed and the job's chat or stored requester is no
// longer allowlisted, it logs the skip and returns the skip outcome
// (the caller fills nextRun/disabled for the job kind). Nil means
// the job may fire — including when no check is installed.
func (s *CronScheduler) allowlistSkip(j *CronJob, chatID int64) *cronOutcome {
	check := s.currentAllowlistCheck()
	if check == nil || check(chatID, j.Requester) {
		return nil
	}
	s.logf("chat %d: skipping job %q: chat/requester %d is no longer allowlisted (fire-time allowlist re-check)", chatID, j.ID, j.Requester)
	return &cronOutcome{
		jobID:      j.ID,
		lastRes:    fmt.Sprintf("skipped: chat %d / requester %d is no longer allowlisted, so the scheduled turn did not run", chatID, j.Requester),
		failures:   j.ConsecutiveFailures,
		watcherGen: watcherGenOf(j),
	}
}

// errCronJobGone marks a claim for a job that is absent from a
// fresh load: it was cancelled between the tick's load and the
// claim, so skipping the run is correct, not an error.
var errCronJobGone = errors.New("cron: job no longer exists")

// claimJob persists the advance of job j's NextRun to nextAfter
// BEFORE its turn runs (F-C4); for a one-shot (M-F4) it persists
// ClaimedAt instead, which is that job's consumed slot. The slot is consumed on disk
// before any token is spent or any reply is sent: a daemon crash
// or restart mid-turn finds NextRun already in the future and
// cannot re-fire the same slot, and the missed window is judged
// from the claimed NextRun on the next tick, not from the stale
// one. The claim loads fresh and updates only this job id, so a
// concurrent cancel (job gone) or another job's claim cannot
// clobber it, and the outcome apply after the run overwrites the
// claimed NextRun with the run's real outcome (same value on
// success, backed off on failure) — the claim never changes what
// a normal run records, it only makes the slot crash-safe.
func (s *CronScheduler) claimJob(ctx context.Context, b cronBucket, j *CronJob, at, nextAfter time.Time) error {
	// F-C27: file lock before the store mutex, as in
	// cron_schedule — a contended claim held s.mu across the
	// lockState retry loop and blocked every other chat's
	// planning operation. The flock serialises writers, so the
	// load-modify-save below (under mu, flock held) is still
	// atomic.
	release, err := s.store.lockState(ctx, b.dir, cronJobsFile)
	if err != nil {
		return fmt.Errorf("claim job %q: lock jobs: %w", j.ID, err)
	}
	defer release()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	doc, err := loadCronJobs(s.store, b.dir, b.key)
	if err != nil {
		return fmt.Errorf("claim job %q: reload jobs: %w", j.ID, err)
	}
	found := false
	for _, jj := range doc.validJobs() {
		if jj.ID == j.ID {
			if (j.Watcher == nil) != (jj.Watcher == nil) ||
				(j.Watcher != nil && jj.Watcher.Generation != j.Watcher.Generation) {
				// Watcher updated since the tick snapshot
				// (fix2 P2): the queued snapshot is stale —
				// running it would send the old subject and
				// advance the update's NextRun. Gone, like a
				// cancel: the update's own schedule stands.
				return errCronJobGone
			}
			if jj.Disabled || (jj.OneShot && jj.ClaimedAt != "") {
				// Cancelled/disabled or already claimed by
				// another tick since the load: running it
				// would double-fire (M-F4 idempotent fire).
				return errCronJobGone
			}
			if jj.OneShot {
				// The claim IS the consumed slot: persisted
				// before the turn, it makes any later tick
				// disable the job instead of re-firing it.
				jj.ClaimedAt = at.Format(time.RFC3339)
			} else {
				jj.NextRun = nextAfter.Format(time.RFC3339)
			}
			found = true
		}
	}
	if !found {
		return errCronJobGone
	}
	if err := s.persistJobs(b.dir, b.key, doc); err != nil {
		return fmt.Errorf("claim job %q: save jobs: %w", j.ID, err)
	}
	return nil
}

// retryOutcomesAsFailures is the F-C4 surfacing for an outcome
// save failure: the turn ran, but its outcome could not be
// persisted, so the first save's error is retried once with the
// failure counted — a persist failure is itself a job failure for
// backoff purposes, so a full disk backs the job off and disables
// it after 5 instead of re-firing the same slot every 30 seconds.
// A missed-run skip is not a run, so it is retried unchanged with
// no failure counted. A job cancelled while its turn was running
// is absent from the fresh load and its outcome is dropped, as in
// applyOutcomes. When the retry also fails, the error is returned
// (and logged loudly by ProcessDue): the claim already advanced
// NextRun past this slot, so the job still cannot re-fire the
// same slot in a tight loop — the accounting is lost, but the
// duplicate is not.
func (s *CronScheduler) retryOutcomesAsFailures(ctx context.Context, b cronBucket, outcomes []cronOutcome, saveErr error) error {
	s.logf("chat %d: outcome save failed for %d job(s): %v — retrying once with the failure counted", b.chatID, len(outcomes), saveErr)
	retry := make([]cronOutcome, 0, len(outcomes))
	for _, oc := range outcomes {
		if oc.lastRun.IsZero() || oc.remove {
			// A missed skip is not a run, and a fired one-shot
			// is removed either way (M-F4): retry unchanged,
			// no failure counted. If the retry also fails the
			// persisted claim still prevents a re-fire.
			retry = append(retry, oc)
			continue
		}
		failures := oc.failures + 1
		disabled := failures >= cronMaxFailures
		lastRes := fmt.Sprintf("error: outcome save failed (%v): %s", saveErr, oc.lastRes)
		if disabled {
			lastRes = fmt.Sprintf("disabled after %d consecutive failures: outcome save failed (%v)", failures, saveErr)
		}
		retry = append(retry, cronOutcome{
			jobID:      oc.jobID,
			nextRun:    backoffNextRun(oc.nextRun, oc.lastRun, failures),
			lastRun:    oc.lastRun,
			lastRes:    lastRes,
			failures:   failures,
			disabled:   disabled,
			watcherGen: oc.watcherGen,
		})
	}
	if err := s.applyOutcomes(ctx, b, retry); err != nil {
		s.logf("chat %d: outcome save retry failed: %v (original save error: %v)", b.chatID, err, saveErr)
		return fmt.Errorf("save jobs: %w (retry also failed: %v)", saveErr, err)
	}
	return nil
}

// runJob runs one due job's turn under the per-turn deadline and
// builds its outcome. nextAfter is the next cron occurrence
// after `at`, from classifyCronJob; `at` is the time the job was
// actually processed, and is the base for lastRun. The failure
// backoff is NOT based on `at`: it is anchored at the time the
// turn finished (doneAt, below), so a turn that runs long and
// then fails — a timeout, or a 9-minute turn that errors —
// gets a next run at least the backoff after its outcome, never
// a next run already in the past that would re-fire on the next
// tick. Anchoring at `at` would do exactly that: a turn that
// times out ends at at+timeout, while failures=1 backs off only
// at+1min, so the backed-off next run would be ~9 minutes stale
// the moment it was applied, still inside the missed window,
// and the job would re-fire after every timeout until it was
// disabled. A fast turn is unaffected: its outcome time is
// `at` plus milliseconds, and the stored next run (second
// precision) is what it was before. The caller (processChat)
// has already claimed the slot: the job's NextRun is advanced
// in the store before runJob is invoked, so a crash mid-turn
// cannot re-fire it (F-C4).
//
// The turn runs in its own goroutine and the scheduler stops
// waiting at the deadline: a runner that ignores its context
// cannot hold the worker (or the tick) forever — the late result
// is discarded and the job is recorded as a timeout failure
// with backoff, never silently dropped and never re-fired
// immediately. A runner that honours its context (the daemon's
// runScheduledTurn does, through the agent) ends promptly on
// cancellation, so no goroutine is left behind in the normal
// case. The goroutine that is left behind is not untracked
// (F29): it keeps owning a live-work slot (aliveSem) until it
// actually returns, so post-timeout work stays bounded by the
// worker pool instead of accumulating, shutdown never waits on
// it, and a panic in it — before or after the deadline — is
// recovered into a failed outcome instead of crashing the
// daemon.
//
// A deliberate stop is not a failure (F-C5): the run is
// registered in the scheduler's live-turn table before the
// runner is invoked, so StopJob (cron_cancel) can cancel exactly
// this job's per-turn context, and the runner returns
// ErrCronTurnStopped (runScheduledTurn translates a cancelled
// turn context into it). Any of the three stop signals — the
// sentinel, a context.Canceled error, or the stopped mark
// StopJob left — records the run as "stopped": the slot is
// consumed and the failure count is untouched. A shutdown
// (F-C19) records "shutdown" instead: the daemon's runner maps
// a shutdown to the same sentinel, so runJob tells the two
// apart from the parent context — a cancelled parent with no
// StopJob mark is a shutdown, not a stop — with the same
// accounting and the next run advanced past the turn's outcome
// time (see outcomeNextRun above). A timeout still
// counts as a failure: the deadline reports DeadlineExceeded,
// never Canceled, and the stopped check runs before the timeout
// override, so a stop racing the deadline is a stop, not a
// timeout failure.
func (s *CronScheduler) runJob(ctx context.Context, j *CronJob, at time.Time, nextAfter time.Time, runner CronRunner, chatID int64) *cronOutcome {
	// Due: run the turn. The copy carries the bucket's chat id
	// (see cronBucket): the stored ChatID is never trusted to
	// redirect a run.
	runJob := *j
	runJob.ChatID = chatID
	// F29 live-work bound: take a live slot before spawning,
	// released only when the runner goroutine actually
	// returns (below) — a runner that ignores its context and
	// outlives the deadline keeps owning the slot, so timed-out
	// work cannot accumulate past the worker bound while the
	// worker slot and per-chat claim move on. The take is
	// non-blocking: queueing here would hold this chat's worker
	// slot and claim behind a zombie and stall shutdown, so a
	// due job that finds the bound reached is skipped instead —
	// no failure strike (the job did nothing wrong), schedule
	// advanced past this slot exactly as a run outcome would
	// advance it, next slot fires once live work drains.
	alive := s.alivePool()
	select {
	case alive <- struct{}{}:
	default:
		nextRun := nextAfter
		if sched, serr := parseCronExpression(j.Expression); serr == nil {
			if loc, lerr := j.jobLocation(); lerr == nil {
				nextRun = sched.nextRunAfterOutcomeLoc(nextAfter, at, loc)
			}
		}
		s.logf("chat %d: job %q skipped: earlier scheduled work is still running past its timeout (live-work bound %d reached); next run %s (UTC)",
			chatID, j.ID, cap(alive), nextRun.Format(time.RFC3339))
		return &cronOutcome{
			jobID:      j.ID,
			nextRun:    nextRun,
			lastRun:    at,
			lastRes:    fmt.Sprintf("skipped: scheduled turn did not run because earlier scheduled work is still running past its timeout (live-work bound reached); next run %s (UTC)", nextRun.Format(time.RFC3339)),
			failures:   j.ConsecutiveFailures,
			disabled:   false,
			notRun:     true,
			watcherGen: watcherGenOf(j),
		}
	}
	timeout := s.turnTimeoutDuration()
	turnCtx, cancel := context.WithTimeout(ctx, timeout)
	s.registerRun(j.ID, chatID, cancel)
	defer s.unregisterRun(j.ID)
	defer cancel()
	type runResult struct {
		err error
	}
	// turnStart anchors the outcome time (below) in real
	// elapsed time: the scheduler's clock is the tick time
	// `at`, which a test (or a delayed tick) may hold ahead of
	// the wall clock, so the outcome time must be `at` plus
	// the real duration of the turn — never time.Now()
	// itself, which would mix the two clocks.
	turnStart := time.Now()
	resCh := make(chan runResult, 1)
	go func() {
		// F29: recover a runner panic into a failed outcome —
		// whenever it lands, including after the deadline,
		// when runJob has already recorded the timeout and
		// this goroutine is the only thing left that can keep
		// the panic from crashing the daemon. The live slot
		// is released before the result is published, so the
		// next job in this chat (or the next tick) never sees
		// a spurious full bound from a runner that finished.
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					s.logCronPanic(fmt.Sprintf("chat %d job %q runner", chatID, j.ID), r)
					err = fmt.Errorf("scheduled turn panicked: %v", r)
				}
			}()
			_, err = runner(turnCtx, runJob)
		}()
		<-alive
		resCh <- runResult{err: err}
	}()
	var runErr error
	graceResult := false
	select {
	case res := <-resCh:
		runErr = res.err
	case <-turnCtx.Done():
		// Deadline race: the runner may have returned at the
		// exact instant the deadline fired, so a result may
		// already be sitting in the buffered channel. A result
		// that is there is the turn's real outcome — use it
		// instead of recording a healthy turn as a timeout.
		select {
		case res := <-resCh:
			runErr = res.err
		default:
			// Fall back to the cancellation cause when no result
			// was immediately available. Except for the bounded
			// shutdown handoff below, late results are discarded.
			runErr = ctx.Err()
			if runErr == nil {
				runErr = turnCtx.Err()
			}
			// Parent cancellation is observable before runner returns
			// and sends to resCh. Preserve a genuine terminal result
			// arriving during a short shutdown handoff, even if the
			// initial nonblocking receive lost the scheduling race.
			// No extra lifetime for a hard deadline or an owner stop.
			if ctx.Err() == context.Canceled && turnCtx.Err() == context.Canceled && !s.wasStopped(j.ID) {
				timer := time.NewTimer(cronShutdownResultGrace)
				select {
				case res := <-resCh:
					runErr = res.err
					graceResult = true
				case <-timer.C:
					// No result was published within the grace: retain
					// the shutdown outcome, never invent success or
					// wait indefinitely for a noncooperative runner.
				}
				timer.Stop()
			}
		}
	}
	// doneAt is the turn's outcome time: the moment the
	// scheduler stopped waiting, whether the runner returned
	// or the deadline fired. It is `at` plus the real time
	// the turn took, so it stays on the tick's clock (see
	// turnStart above) — a wall-clock time.Now() here would
	// mix clocks whenever the tick time runs ahead of real
	// time. The failure backoff is anchored here, not at `at`
	// (see the doc comment above).
	doneAt := at.Add(time.Since(turnStart))
	// outcomeNextRun is the next run for a turn that finished
	// at doneAt (F-C18): the slot computed from the turn's
	// start (nextAfter) when the turn finished before it,
	// otherwise the next cron occurrence after doneAt. A turn
	// that runs longer than the gap to its next slot — a
	// 7-minute turn on a 5-minute job, which the 10-minute
	// turn timeout allows — would otherwise leave a next run
	// already in the past, and the next tick would re-fire
	// it immediately (inside the missed window). The slot is
	// only advanced past slots the turn already outlasted;
	// a turn that finishes before its next slot keeps that
	// slot exactly (see
	// TestCronSchedulerLongSuccessfulTurnKeepsSchedule).
	// The failure backoff already anchors at doneAt, so this
	// is the same rule for the success and stopped outcomes,
	// which otherwise keep the start-anchored slot (the
	// budget outcome anchors its reset at doneAt the same way,
	// via nextBudgetRun below).
	outcomeNextRun := nextAfter
	if sched, serr := parseCronExpression(j.Expression); serr == nil {
		if loc, lerr := j.jobLocation(); lerr == nil {
			outcomeNextRun = sched.nextRunAfterOutcomeLoc(nextAfter, doneAt, loc)
		}
	}
	// A deliberate stop (F-C5) is not a failure: the slot is
	// consumed and the failure count is untouched. The check
	// runs before the timeout override below, so a stop racing
	// the deadline is a stop. The bare context.Canceled case
	// counts as a stop only when the deadline did NOT fire: a
	// runner echoing the deadline returns a context error too,
	// and that is a timeout, not a stop.
	if runErr != nil && (errors.Is(runErr, ErrCronTurnStopped) || s.wasStopped(j.ID) || (errors.Is(runErr, context.Canceled) && turnCtx.Err() != context.DeadlineExceeded)) {
		// F-C19: a shutdown is not an owner stop. When the
		// daemon's own (parent) context was cancelled and
		// nobody stopped this turn, the turn was interrupted
		// by the daemon shutting down — record it as a
		// shutdown, not "stopped by the owner": same
		// accounting (slot consumed, no failure strike),
		// honest wording. The daemon's runner maps both a
		// stop and a shutdown to ErrCronTurnStopped, so the
		// distinction can only be made here, from the parent
		// context — see the comment in runScheduledTurn.
		lastRes := "stopped: scheduled turn stopped by the owner"
		if !s.wasStopped(j.ID) && ctx.Err() == context.Canceled {
			lastRes = "shutdown: scheduled turn interrupted by daemon shutdown"
		}
		return &cronOutcome{
			jobID:      j.ID,
			nextRun:    outcomeNextRun,
			lastRun:    at,
			lastRes:    lastRes,
			failures:   j.ConsecutiveFailures,
			disabled:   false,
			watcherGen: watcherGenOf(j),
		}
	}
	// A genuine error published inside the shutdown grace is
	// preserved in the wording but earns no failure strike:
	// shutdown raced its publication, so it is not counted
	// against the job (success in grace is already kept as ok).
	if graceResult && runErr != nil {
		return &cronOutcome{
			jobID:      j.ID,
			nextRun:    outcomeNextRun,
			lastRun:    at,
			lastRes:    fmt.Sprintf("shutdown: scheduled turn interrupted by daemon shutdown (error: %v)", runErr),
			failures:   j.ConsecutiveFailures,
			disabled:   false,
			watcherGen: watcherGenOf(j),
		}
	}
	// A turn that hit its deadline — and produced no result, or
	// produced only the context error itself — is a timeout
	// failure, with a message that says so. A runner that
	// honours its context returns ctx.Err() when the deadline
	// fires, and that echo of the deadline is not a turn
	// outcome: it is recorded as a timeout, as before. But a
	// result that arrived with the deadline is the turn's real
	// outcome, so a success or a real error is kept as-is and
	// is never rewritten into a timeout.
	if turnCtx.Err() == context.DeadlineExceeded && runErr != nil && (errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled)) {
		runErr = fmt.Errorf("scheduled turn timed out after %s", timeout)
	}
	if runErr != nil {
		if errors.Is(runErr, ErrBudgetExceeded) {
			// F-C7: the chat's daily token budget is exhausted.
			// This is neither a turn failure nor a success: the
			// job did nothing wrong, and the budget resets at
			// budget midnight — so the outcome is distinct, the
			// failure count is left exactly where it was
			// (neither reset to 0, which would erase a real
			// failure streak, nor incremented, which would
			// disable a healthy job after 5 over-budget days),
			// the job is never disabled on this outcome, and
			// the next run waits for the reset instead of the
			// next cron slot (a minutely job would otherwise
			// re-fire every minute until midnight). The reset
			// is anchored at doneAt, not at the turn's start:
			// a turn that runs past midnight must wait for
			// the NEXT reset, not the one it already crossed.
			budgetLoc := s.budgetLocation()
			nextRun := nextBudgetRun(nextAfter, doneAt, budgetLoc)
			return &cronOutcome{
				jobID:    j.ID,
				nextRun:  nextRun,
				lastRun:  at,
				lastRes:  budgetExceededResult(nextRun, budgetLoc),
				failures: j.ConsecutiveFailures,
				disabled: false,
			}
		}
		failures := j.ConsecutiveFailures + 1
		disabled := failures >= cronMaxFailures
		lastRes := fmt.Sprintf("error: %v", runErr)
		if disabled {
			lastRes = fmt.Sprintf("disabled after %d consecutive failures: %v", failures, runErr)
		}
		return &cronOutcome{
			jobID:    j.ID,
			nextRun:  backoffNextRun(nextAfter, doneAt, failures),
			lastRun:  at,
			lastRes:  lastRes,
			failures: failures,
			disabled: disabled,
		}
	}
	return &cronOutcome{
		jobID:    j.ID,
		nextRun:  outcomeNextRun,
		lastRun:  at,
		lastRes:  "ok",
		failures: 0,
		disabled: false,
	}
}

// nextBudgetRun advances the next run past the daily budget
// reset (F-C7): the next cron slot, unless that slot falls
// before the next budget midnight in loc (F-08; nil means UTC) —
// then the reset itself. A minutely job therefore waits until
// midnight instead of firing every minute; a daily job keeps its
// next-day slot, which is already past the reset. The advance
// anchors at now (the turn's doneAt), not at a budget clock, so
// a turn that crossed midnight waits for the next reset.
func nextBudgetRun(nextCron, now time.Time, loc *time.Location) time.Time {
	if reset := nextMidnightInLoc(now, loc); reset.After(nextCron) {
		return reset
	}
	return nextCron
}

// nextMidnightInLoc returns the next midnight in loc after at
// (nil loc means UTC) — the moment the per-chat daily token
// budget resets (internal/budget ResetAt computes the same
// instant from its own clock).
func nextMidnightInLoc(at time.Time, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	t := at.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
}

// budgetExceededResult renders the persisted last_result for a
// budget-exceeded outcome: nextRun formatted in the budget zone
// with the zone name. The UTC zone reproduces the legacy
// "...Z (UTC)" label byte-identically; the
// CronBudgetExceededResult prefix is unchanged (the notice dedup
// HasPrefix depends on it).
func budgetExceededResult(nextRun time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	return fmt.Sprintf("%s: daily token budget reached; next run %s (%s)",
		CronBudgetExceededResult, nextRun.In(loc).Format(time.RFC3339), loc)
}

// nextRunAfterOutcome returns the next run for a turn that
// finished at doneAt (F-C18): nextAfter — the slot computed
// from the turn's start — when the turn finished before it,
// otherwise the next cron occurrence after doneAt. A turn that
// outlasts its next slot must not leave a next run in the
// past: the next tick would re-fire it immediately. Only slots
// the turn already outlasted are skipped, so a turn that
// finishes before its next slot keeps that slot exactly. A
// schedule that cannot fire again within the search window
// keeps nextAfter rather than failing the outcome.
func (s *cronSchedule) nextRunAfterOutcome(nextAfter, doneAt time.Time) time.Time {
	return s.nextRunAfterOutcomeLoc(nextAfter, doneAt, time.UTC)
}

func (s *cronSchedule) nextRunAfterOutcomeLoc(nextAfter, doneAt time.Time, loc *time.Location) time.Time {
	if nextAfter.After(doneAt) {
		return nextAfter
	}
	next, err := s.nextAfterLoc(doneAt, loc)
	if err != nil {
		return nextAfter
	}
	return next
}

// backoffNextRun applies the exponential failure backoff to the
// next cron occurrence: 2^(failures-1) minutes, capped at
// cronMaxBackoff. `now` is the turn's OUTCOME time (when the
// scheduler stopped waiting), not the time the turn started:
// anchoring the backoff at the start would put the next run in
// the past for any turn that ran longer than its backoff (a
// timeout, or any long turn that then fails), and the job would
// re-fire on the next tick. A job whose cron would fire again
// in 30 seconds after a failure waits at least a minute
// instead; a daily job keeps its daily slot (the backoff is far
// shorter than a day), so backoff only delays, never advances,
// the next cron time.
func backoffNextRun(nextCron, now time.Time, failures int) time.Time {
	if failures < 1 {
		return nextCron
	}
	shift := failures - 1
	if shift > 6 {
		shift = 6
	}
	backoff := time.Duration(1<<uint(shift)) * time.Minute
	if backoff > cronMaxBackoff {
		backoff = cronMaxBackoff
	}
	if delayed := now.Add(backoff); delayed.After(nextCron) {
		return delayed
	}
	return nextCron
}

// applyOutcomes applies outcomes ID-scoped against a fresh load:
// a job cancelled while its turn was running is simply absent,
// so its outcome is dropped instead of resurrecting it, and a
// job created mid-tick is untouched. The whole apply is one
// flocked load-modify-save.
func (s *CronScheduler) applyOutcomes(ctx context.Context, b cronBucket, outcomes []cronOutcome) error {
	byID := make(map[string]cronOutcome, len(outcomes))
	for _, oc := range outcomes {
		byID[oc.jobID] = oc
	}
	// F-C27: file lock before the store mutex, as in
	// cron_schedule — a contended outcome apply held s.mu across
	// the lockState retry loop and blocked every other chat's
	// planning operation. The flock serialises writers, so the
	// load-modify-save below (under mu, flock held) is still
	// atomic.
	release, err := s.store.lockState(ctx, b.dir, cronJobsFile)
	if err != nil {
		return fmt.Errorf("lock jobs: %w", err)
	}
	defer release()
	s.store.mu.Lock()
	defer s.store.mu.Unlock()
	doc, err := loadCronJobs(s.store, b.dir, b.key)
	if err != nil {
		return fmt.Errorf("reload jobs: %w", err)
	}
	jobs := doc.validJobs()
	changed := false
	removeIDs := map[string]bool{}
	for _, j := range jobs {
		oc, ok := byID[j.ID]
		if !ok {
			continue
		}
		if oc.watcherGen != nil && (j.Watcher == nil || j.Watcher.Generation != *oc.watcherGen) {
			continue // stale watcher run; the update wins
		}
		if oc.remove {
			removeIDs[j.ID] = true
			changed = true
			continue
		}
		changed = true
		j.NextRun = oc.nextRun.Format(time.RFC3339)
		if !oc.lastRun.IsZero() {
			j.LastRun = oc.lastRun.Format(time.RFC3339)
		}
		// F-C13: the stored LastResult is secret-redacted here,
		// at the single point every outcome is persisted — the
		// same security.RedactSecrets the chat notice gets in
		// runScheduledTurn, so a runner error carrying a secret
		// (a provider error echoing a token, a tool error
		// pasting a credential) never reaches cron.json
		// verbatim for cron_list to return. Redacting at the
		// store, not where each outcome is built, means no
		// outcome kind — error, disabled, budget-exceeded,
		// skipped, stopped, or a future one — can bypass it.
		// cronrescap618: cap after redaction so a huge
		// runner error is never stored/echoed whole.
		j.LastResult = capCronLastResult(security.RedactSecrets(oc.lastRes))
		j.ConsecutiveFailures = oc.failures
		j.Disabled = oc.disabled
	}
	if len(removeIDs) > 0 {
		// M-F4: drop fired one-shots. Only the valid entry is
		// removed; a quarantined entry (which can never share
		// a valid job's id without being the duplicate) stays.
		kept := doc.entries[:0]
		removed := map[string]bool{}
		for _, e := range doc.entries {
			if e.reason == "" && e.job != nil && removeIDs[e.job.ID] && !removed[e.job.ID] {
				removed[e.job.ID] = true
				continue
			}
			kept = append(kept, e)
		}
		doc.entries = kept
	}
	if !changed {
		return nil
	}
	// The doc is saved whole, so quarantined entries survive
	// the outcome apply instead of being silently dropped.
	if err := s.persistJobs(b.dir, b.key, doc); err != nil {
		return fmt.Errorf("save jobs: %w", err)
	}
	return nil
}
