package messaging

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/core"
)

// RebuildPollTransport is the health supervisor's (M-G3) handle on
// the same rebuild the poll loop's watchdog performs: swap the poll
// transport for a fresh one. It serialises against any in-flight
// getUpdates via fetchMu, so calling it from another goroutine is
// safe — it waits for the current attempt (bounded by the poll
// deadline) and the next attempt dials fresh.
func (g *TelegramGateway) RebuildPollTransport(reason string) {
	g.rebuildPollTransport(reason)
}

// Offset returns the next update_id GetUpdates will request. It is
// max(seen update_id) + 1, or 0 before any updates have been seen.
func (g *TelegramGateway) Offset() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.offset
}

// OffsetStateFileName is the file in the data dir that records the
// decided getUpdates watermark (the next update_id to request, the
// first decimal line, 0600; any following lines are decided-ahead
// update ids the watermark cannot pass yet), written atomically on
// every advance when
// WithOffsetPersistence is set. It is the offset's memory across
// restarts: without it the offset starts at 0 and Telegram
// re-delivers every update it never saw confirmed — including a
// /restart update whose process exited before the confirming poll
// (the 2026-12-12 double-restart).
const OffsetStateFileName = "telegram-offset"

// Loader caps for the offset state file: a legitimate file is one
// watermark line plus the decided-ahead ids stuck behind an
// in-flight update — small. Anything past these caps is tampered
// or torn beyond trust and loads as corrupt (offset 0, replay-safe)
// instead of being read into memory unbounded.
const (
	maxOffsetStateBytes = 256 << 10
	maxOffsetAhead      = 16384
)

var errOffsetStateTooLarge = errors.New("messaging: telegram offset state file too large")

// readOffsetStateFile reads the offset state file with a hard size
// cap (see maxOffsetStateBytes). Bounded open (statecap18 r266):
// plain os.Open blocked forever on a FIFO at the offset path,
// wedging gateway construction; O_NONBLOCK + regular-only refuses
// it into the existing corrupt leg. Symlink-to-regular preserved.
func readOffsetStateFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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
	raw, err := io.ReadAll(io.LimitReader(f, maxOffsetStateBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxOffsetStateBytes {
		return nil, errOffsetStateTooLarge
	}
	return raw, nil
}

// truncateOffsetStateEcho bounds the raw file content echoed in a
// corrupt-state log line, so a tampered file cannot flood the log.
func truncateOffsetStateEcho(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 128 {
		return s[:128] + "…"
	}
	return s
}

// WithOffsetPersistence persists the decided watermark in the data
// dir (see OffsetStateFileName) and reloads it at construction:
//
//   - file present and valid: polling resumes at the recorded
//     watermark. The first getUpdates carries it, confirming every
//     decided update server-side; none of them replays. Updates
//     that were in flight (undecided) at exit sit at or above the
//     watermark and are re-delivered — at-least-once for normal
//     turns is preserved, because the watermark only ever passes
//     the longest contiguous run of decided updates (F-A8-2).
//   - file missing: first start, offset 0; the file is created on
//     the first advance.
//   - file corrupt or unreadable: offset 0 (replay-safe — updates
//     may repeat, none is skipped) and PollStream logs the file
//     name at start. A torn write cannot produce this: writes are
//     atomic (temp file + fsync + rename + dir sync).
//
// With an empty dataDir this is a no-op (in-memory offset only),
// for hand-built gateways and tests. The daemon wires it in both
// Telegram entrypoints; the single-instance flock means only one
// poller ever writes the file.
func WithOffsetPersistence(dataDir string) GatewayOption {
	return func(g *TelegramGateway) {
		if strings.TrimSpace(dataDir) == "" {
			return
		}
		path := filepath.Join(dataDir, OffsetStateFileName)
		g.offsetPath = path
		raw, err := readOffsetStateFile(path)
		switch {
		case err == nil:
			lines := strings.Fields(string(raw))
			if len(lines) == 0 {
				g.offsetLoadErr = fmt.Errorf("messaging: telegram offset state %q is corrupt (empty); starting at offset 0, decided updates may replay once (delete the file if this repeats)", path)
				return
			}
			v, perr := strconv.ParseInt(lines[0], 10, 64)
			if perr != nil || v < 0 {
				g.offsetLoadErr = fmt.Errorf("messaging: telegram offset state %q is corrupt (%q); starting at offset 0, decided updates may replay once (delete the file if this repeats)", path, truncateOffsetStateEcho(raw))
				return
			}
			if len(lines)-1 > maxOffsetAhead {
				g.offsetLoadErr = fmt.Errorf("messaging: telegram offset state %q is corrupt (%d decided-ahead ids, cap %d); starting at offset 0, decided updates may replay once (delete the file if this repeats)", path, len(lines)-1, maxOffsetAhead)
				return
			}
			ahead := map[int64]bool{}
			for _, line := range lines[1:] {
				id, perr := strconv.ParseInt(line, 10, 64)
				if perr != nil || id < v {
					g.offsetLoadErr = fmt.Errorf("messaging: telegram offset state %q is corrupt (%q); starting at offset 0, decided updates may replay once (delete the file if this repeats)", path, truncateOffsetStateEcho(raw))
					return
				}
				ahead[id] = true
			}
			g.offset = v
			g.offsetPersisted = v
			g.offsetAhead = ahead
		case os.IsNotExist(err):
			// First start: offset 0, file created on first advance.
		case errors.Is(err, errOffsetStateTooLarge):
			g.offsetLoadErr = fmt.Errorf("messaging: telegram offset state %q is corrupt (over %d bytes); starting at offset 0, decided updates may replay once (delete the file if this repeats)", path, maxOffsetStateBytes)
		default:
			g.offsetLoadErr = fmt.Errorf("messaging: telegram offset state %q could not be read (%v); starting at offset 0, decided updates may replay once", path, err)
		}
	}
}

// persistOffset atomically writes the watermark (one decimal line,
// 0600): the same temp-file + fsync + rename + dir-sync idiom as
// the allow-all and session stores, so a crash mid-write can never
// leave a torn file behind.
func persistOffset(path string, offset int64, ahead []int64) error {
	dir := filepath.Dir(path)
	// pollsave1272: a planted symlink at the data dir made
	// MkdirAll no-op and CreateTemp+rename land telegram-offset
	// in the resolved target, outside the intended dir (same
	// class as sidesave1268/allowallsave1271). Refuse a symlinked
	// or non-directory data dir with an error — the caller logs
	// it loudly and keeps the offset in-memory, so persistence
	// stays best-effort and replay-safe, never a gate (a
	// legitimately symlinked data dir stops persisting; the load
	// side is unchanged). Then write through os.OpenRoot so a
	// post-check swap cannot escape either. Rename replaces a
	// symlinked target file itself, never follows it.
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("messaging: telegram offset state dir %q is not a directory; refusing to persist", dir)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("messaging: create telegram offset state dir %q: %w", dir, err)
	} else if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("messaging: telegram offset state dir %q is not a directory; refusing to persist", dir)
	}
	var b strings.Builder
	b.WriteString(strconv.FormatInt(offset, 10) + "\n")
	for _, id := range ahead {
		b.WriteString(strconv.FormatInt(id, 10) + "\n")
	}
	data := []byte(b.String())
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("messaging: open telegram offset state dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("messaging: temp telegram offset state suffix: %w", err)
		}
		tmpName = ".telegram-offset-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return fmt.Errorf("messaging: create temp telegram offset state file: %w", err)
		}
	}
	if tmp == nil {
		return errors.New("messaging: temp telegram offset state file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("messaging: chmod temp telegram offset state file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("messaging: write temp telegram offset state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("messaging: sync temp telegram offset state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("messaging: close temp telegram offset state file: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(path)); err != nil {
		return fmt.Errorf("messaging: rename temp telegram offset state file: %w", err)
	}
	if err := syncSessionDir(dir); err != nil {
		return fmt.Errorf("messaging: sync telegram offset state dir %q: %w", dir, err)
	}
	return nil
}

// ConfirmCurrentUpdate marks the Telegram update carried by ctx
// (see core.WithUpdateID) decided and persists the watermark past
// it, synchronously. It exists for /restart: the command confirms
// its own update BEFORE triggering the restart, so the exit-42
// path can no longer race markDecided/the confirming poll and
// Telegram never re-delivers the /restart update to the new
// process (exactly-once effect; the 2026-12-12 double-restart).
// The contiguous-run rule still applies to the watermark: if an
// earlier update is still in flight it stays behind that update,
// and this update persists in the decided-ahead set instead (see
// offsetAhead), seeding the next PollStream's decided set — so
// even behind a slow turn the /restart update is never
// re-dispatched after the restart, while the slow turn itself
// replays at-least-once.
//
// A ctx carrying no update id (Discord, CLI, tests) is a no-op:
// there is no Telegram update to confirm. An update id with no
// PollStream running is an error — confirming blind could skip
// undecided earlier updates. A persistence failure is returned so
// the caller can refuse the restart rather than risk a replay.
func (g *TelegramGateway) ConfirmCurrentUpdate(ctx context.Context) error {
	id := core.UpdateIDFromContext(ctx)
	if id == 0 {
		return nil
	}
	g.mu.Lock()
	confirm := g.pollConfirm
	g.mu.Unlock()
	if confirm == nil {
		return fmt.Errorf("messaging: cannot confirm telegram update %d: no poller is running", id)
	}
	return confirm(id)
}

// --- getUpdates poll recovery (live incident 2026-11-15 01:28–01:36) ---
//
// The incident: 26 failed getUpdates attempts ("context deadline
// exceeded", bytes stuck in the socket send queue), then self-recovery
// on a fresh dial — ~15 minutes of black hole on one pooled connection
// the transport kept reusing. The pieces below make that recovery
// deterministic instead of accidental. Provenance (open-source research,
// fixbatch-research/OPEN-SOURCE-RESEARCH.md §2, workers/W2): split
// clients + HTTP/1.1 pin from spool (commit cf1c03e, issue #559: 164
// timeouts x 70s into the same dead connection); per-attempt deadline
// window+grace from talon (commit f6f4d3a: 30s + 15s = 45s, 312 bytes
// unacked) and OpenClaw's 45s guard; the 120s watchdog from OpenClaw.
// The N=3 rebuild threshold is a NOVEL COMPOSITION of those parts —
// see pollRebuildAfterTimeouts — not a shipped upstream behaviour.
// newPollTransport clones the default transport and pins it to HTTP/1.1
// only. Over HTTP/2 all calls multiplex onto one shared connection that
// stays pooled after a timeout; over HTTP/1.1 a timed-out call closes
// its connection, so the next attempt dials fresh. Everything else
// (dial timeout, keep-alive, idle pool, TLS) is the default
// transport's: only the protocol set changes.
//
// The pin needs TWO mechanisms, because ForceAttemptHTTP2 = false alone
// does NOT pin anything (regression 2026-11-15, three live deploys of
// b6aaa62: every getUpdates failed with `malformed HTTP response
// "\x00\x00\x12\x04…"`):
//
//   - TLSClientConfig.NextProtos = ["http/1.1"]: Transport.Clone()
//     copies the source's TLSClientConfig — whose NextProtos is
//     ["h2", "http/1.1"] once the default transport's lazy HTTP/2
//     setup has fired — but does NOT copy its TLSNextProto["h2"]
//     handler. A clone with only ForceAttemptHTTP2 = false therefore
//     still OFFERS h2 in ALPN while having no HTTP/2 implementation;
//     a server that selects h2 sends HTTP/2 SETTINGS frames that the
//     HTTP/1.1 reader rejects as a malformed response
//     (golang/go#39302). The config is cloned before editing so the
//     shared http.DefaultTransport config is never mutated.
//   - TLSNextProto = non-nil empty map: the stdlib's documented way
//     to disable HTTP/2 on a Transport (protocols() only enables h2
//     when TLSNextProto["h2"] is set), so the clone can never
//     re-acquire an h2 implementation on first use either.
//
// Do NOT "simplify" this to Protocols.SetHTTP1(true): that was
// measured to fail (it leaves the ALPN offer at ["h2", "http/1.1"]).
func newPollTransport() *http.Transport {
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		tr := dt.Clone()
		tr.ForceAttemptHTTP2 = false
		// HTTP/2 off at the implementation level: a non-nil (empty)
		// TLSNextProto map stops the transport ever configuring h2.
		tr.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		// HTTP/2 off at the negotiation level: stop offering h2 in
		// ALPN. Clone the config before editing it, so the shared
		// default transport's config is never mutated — Clone()
		// copies it in this Go version, but the re-clone keeps the
		// pin correct even if a future Clone() ever shares it.
		if tr.TLSClientConfig != nil {
			cfg := tr.TLSClientConfig.Clone()
			cfg.NextProtos = []string{"http/1.1"}
			tr.TLSClientConfig = cfg
		}
		// (If TLSClientConfig is nil there is no ALPN offer to
		// restrict — the transport is already HTTP/1.1-only.)
		return tr
	}
	// Unreachable with the stdlib default transport, but a fresh
	// transport pinned the same way (HTTP/1.1 only, both
	// mechanisms) is safer than a nil one. ForceAttemptHTTP2 =
	// false alone does NOT pin anything: with all dialers/config
	// nil, the stdlib enables h2 by default (protocols()), so a
	// bare literal would still offer h2 in ALPN and negotiate
	// HTTP/2.0 against an h2 server.
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
		TLSClientConfig:       &tls.Config{NextProtos: []string{"http/1.1"}},
	}
	return tr
}

// newPollHTTPClient builds the dedicated getUpdates client: its own
// HTTP/1.1-only transport, whole-call deadline pollHTTPTimeout.
func newPollHTTPClient() *http.Client {
	return &http.Client{Timeout: pollHTTPTimeout, Transport: newPollTransport()}
}

// isTimeoutError reports whether err is a timeout-class failure: a
// context deadline, or a net.Error with Timeout() true. Detection is by
// error inspection only — NEVER by matching error strings. No prior art
// distinguishes "stuck" from "normal" timeout by string (research §6
// item 10): detection is always elapsed-time based (window + grace, or
// time since last success), and Orion sees "context deadline exceeded",
// cc-connect saw "unexpected EOF", talon saw nothing at all until its
// own deadline fired. A 429/5xx apiError is NOT a timeout, so it never
// triggers a rebuild — only backoff.
func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// notePollLoopStarted records PollStream's start as the watchdog
// baseline before any poll has completed.
func (g *TelegramGateway) notePollLoopStarted() {
	g.pollStateMu.Lock()
	defer g.pollStateMu.Unlock()
	if g.pollLoopStartedAt.IsZero() {
		g.pollLoopStartedAt = time.Now()
	}
}

// notePollCompleted records a successful getUpdates fetch: the
// watchdog baseline moves to now and the consecutive-timeout streak
// resets. Called from fetchUpdatesLocked, the single fetch funnel, so
// both PollStream and one-shot GetUpdates report completions.
func (g *TelegramGateway) notePollCompleted() {
	g.pollStateMu.Lock()
	defer g.pollStateMu.Unlock()
	g.lastPollCompletedAt = time.Now()
	g.pollConsecutiveTimeouts = 0
}

// notePollTimeout counts one more consecutive getUpdates timeout and
// returns the new streak length.
func (g *TelegramGateway) notePollTimeout() int {
	g.pollStateMu.Lock()
	defer g.pollStateMu.Unlock()
	g.pollConsecutiveTimeouts++
	return g.pollConsecutiveTimeouts
}

// resetPollTimeouts clears the consecutive-timeout streak. A non-timeout
// transient error (429, 5xx, DNS, refused) proves the connection
// answered at that moment, so the streak of *consecutive* timeouts is
// broken even though polling as a whole has not recovered.
func (g *TelegramGateway) resetPollTimeouts() {
	g.pollStateMu.Lock()
	defer g.pollStateMu.Unlock()
	g.pollConsecutiveTimeouts = 0
}

// setPollBackoff records whether PollStream is sleeping between attempts
// after a transient failure. It feeds PollHealth only.
func (g *TelegramGateway) setPollBackoff(inBackoff bool) {
	g.pollStateMu.Lock()
	defer g.pollStateMu.Unlock()
	g.pollInBackoff = inBackoff
}

// pollWatchdogDueLocked reports whether the watchdog has tripped, given
// pollStateMu is already held. The baseline is the latest of loop start,
// last completed poll, and last rebuild: a rebuild is the recovery
// action, so the watchdog must not fire again immediately after one.
func (g *TelegramGateway) pollWatchdogDueLocked(now time.Time) bool {
	baseline := g.pollLoopStartedAt
	if g.lastPollCompletedAt.After(baseline) {
		baseline = g.lastPollCompletedAt
	}
	if g.lastPollRebuildAt.After(baseline) {
		baseline = g.lastPollRebuildAt
	}
	if baseline.IsZero() {
		return false
	}
	return now.Sub(baseline) >= g.pollWatchdogInterval
}

// pollWatchdogDue reports whether the watchdog has tripped.
func (g *TelegramGateway) pollWatchdogDue(now time.Time) bool {
	g.pollStateMu.Lock()
	defer g.pollStateMu.Unlock()
	return g.pollWatchdogDueLocked(now)
}

// rebuildPollTransport swaps the poll client's transport for a fresh one
// built with a fresh dialer, and resets the consecutive-timeout streak.
// It MUST run between attempts, never while a poll is in flight: it
// takes fetchMu, which serialises it against any in-flight getUpdates
// (PollStream holds fetchMu only for the fetch itself; GetUpdates holds
// it across fetch-and-advance). CloseIdleConnections on the OLD transport
// is hygiene only — it closes idle pooled connections and CANNOT touch
// the in-flight dead one; the rebuild itself is the fix, because the new
// transport starts with an empty pool and the next attempt dials fresh.
// The swap is safe while other goroutines use the client: http.Client
// is safe for concurrent use and the Transport field is only ever
// written here, under fetchMu.
func (g *TelegramGateway) rebuildPollTransport(reason string) {
	g.fetchMu.Lock()
	defer g.fetchMu.Unlock()
	g.pollStateMu.Lock()
	g.pollRebuilding = true
	g.pollStateMu.Unlock()
	defer func() {
		g.pollStateMu.Lock()
		g.pollRebuilding = false
		g.pollStateMu.Unlock()
	}()
	if g.pollClient == nil {
		g.pollClient = newPollHTTPClient()
	} else {
		old := g.pollClient.Transport
		g.pollClient.Transport = newPollTransport()
		if old != nil {
			if tr, ok := old.(*http.Transport); ok {
				tr.CloseIdleConnections()
			}
		}
	}
	g.pollStateMu.Lock()
	g.pollRebuilds++
	rebuilds := g.pollRebuilds
	timeouts := g.pollConsecutiveTimeouts
	g.pollConsecutiveTimeouts = 0
	g.lastPollRebuildAt = time.Now()
	g.pollStateMu.Unlock()
	g.logf("telegram poll: rebuilt poll transport (%s; %d consecutive timeout(s); rebuild #%d)", reason, timeouts, rebuilds)
}

// PollHealth is a snapshot of the getUpdates poller's state for the
// daemon's health/debug surface. Healthy is false whenever the poller is
// in backoff or rebuilding, has any consecutive timeouts outstanding, has
// never started, or has gone a full watchdog interval without a completed
// poll — a poller in rebuild/backoff must NOT report healthy.
type PollHealth struct {
	Healthy             bool
	Reason              string
	ConsecutiveTimeouts int
	LastCompletedAt     time.Time
	LastRebuildAt       time.Time
	Rebuilds            int
	InBackoff           bool
	Rebuilding          bool
}

// String renders the snapshot as one log/debug line. It carries counts
// and timestamps only — no token, no message content.
func (h PollHealth) String() string {
	return fmt.Sprintf("healthy=%v reason=%q consecutive_timeouts=%d rebuilds=%d last_completed=%s last_rebuild=%s in_backoff=%v rebuilding=%v",
		h.Healthy, h.Reason, h.ConsecutiveTimeouts, h.Rebuilds,
		h.LastCompletedAt.Format(time.RFC3339), h.LastRebuildAt.Format(time.RFC3339),
		h.InBackoff, h.Rebuilding)
}

// PollHealth returns the current poller snapshot.
func (g *TelegramGateway) PollHealth() PollHealth {
	g.pollStateMu.Lock()
	defer g.pollStateMu.Unlock()
	h := PollHealth{
		ConsecutiveTimeouts: g.pollConsecutiveTimeouts,
		LastCompletedAt:     g.lastPollCompletedAt,
		LastRebuildAt:       g.lastPollRebuildAt,
		Rebuilds:            g.pollRebuilds,
		InBackoff:           g.pollInBackoff,
		Rebuilding:          g.pollRebuilding,
	}
	switch {
	case g.pollLoopStartedAt.IsZero():
		h.Reason = "polling not started"
	case h.Rebuilding:
		h.Reason = "rebuilding poll transport"
	case h.InBackoff:
		h.Reason = "backing off after transient poll error"
	case h.ConsecutiveTimeouts > 0:
		h.Reason = fmt.Sprintf("%d consecutive poll timeout(s)", h.ConsecutiveTimeouts)
	case g.pollWatchdogDueLocked(time.Now()):
		h.Reason = fmt.Sprintf("no completed poll for >= %s", g.pollWatchdogInterval)
	default:
		h.Healthy = true
	}
	return h
}

// fetchUpdatesLocked long-polls for new updates (timeout=30s on the
// server side, 45s client deadline: window + 15s grace) and returns
// them WITHOUT advancing the offset. The caller holds fetchMu and must advance
// the offset for every update it has decided (completed, dropped,
// or skipped — F-A8-2: completion, not dispatch) — see
// advanceOffsetTo and PollStream's contiguous confirmation. It
// honours ctx cancellation.
//
// The first SUCCESSFUL fetch also carries allowed_updates
// (F-A16-2): Telegram persists that filter server-side, so sending
// it once resets a stale filter left by an earlier run (the rc8
// incident: a persisted ["message"] filter meant callback_query
// was never delivered and approval buttons silently died). The
// filter rides on the ordinary long poll rather than a separate
// pre-loop call: no extra round-trip, no update is consumed by a
// throwaway call (the offset is not advanced by this call either
// way, so a discarded batch would be re-fetched — but there is no
// reason to waste the round-trip), and a failed first fetch simply
// retries the filter on the next fetch, because
// updatesFilterSent is set only on success. A failed filter can
// therefore never fail startup or stop polling: the fetch's own
// error handling (transient backoff in PollStream) already covers
// it, and polling continues with the filter unset until a fetch
// gets through.
//
// Splitting the fetch from the advance is what closes the
// crash-window loss (F-A7-P2-3): GetUpdates used to advance the
// offset the moment updates arrived, before any of them was
// dispatched, so a daemon dying mid-batch confirmed
// fetched-but-undispatched updates server-side and they were lost.
// A caller that never advances re-fetches the same updates on the
// next poll instead — at-least-once, never lost.
func (g *TelegramGateway) fetchUpdatesLocked(ctx context.Context) ([]Update, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Bound the long poll even if the caller supplied a client without a
	// timeout. WithTimeout never extends a shorter caller deadline: the
	// earliest deadline wins. The bound is the per-attempt deadline
	// (window + grace, 45s by default) — not the 30s window, so a
	// slow-but-healthy response arriving just after the window is not
	// killed and misread as a dead connection. A zero pollTimeout (a
	// Gateway built without the constructor) falls back to the default
	// instead of an instant deadline.
	pollTimeout := g.pollTimeout
	if pollTimeout <= 0 {
		pollTimeout = pollHTTPTimeout
	}
	pollCtx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()

	g.mu.Lock()
	offset := g.offset
	g.mu.Unlock()

	query := url.Values{}
	query.Set("offset", strconv.FormatInt(offset, 10))
	query.Set("timeout", strconv.Itoa(getUpdatesTimeout))
	// F-A16-2: subscribe to message + callback_query updates on
	// the first fetch (see the method comment). Only while the
	// filter has not yet been sent successfully; every later
	// fetch is a plain long poll.
	sendFilter := !g.updatesFilterSent
	if sendFilter {
		allowed, err := json.Marshal(allowedUpdates)
		if err != nil {
			// Unreachable in practice (a []string always
			// marshals); if it ever happened, poll without
			// the filter rather than failing the fetch.
			g.logf("telegram poll: allowed_updates filter could not be encoded (%v); polling without it", err)
			sendFilter = false
		} else {
			query.Set("allowed_updates", string(allowed))
		}
	}

	result, err := g.call(pollCtx, "getUpdates", query, nil)
	if err != nil {
		return nil, err
	}
	var updates []Update
	if err := json.Unmarshal(result, &updates); err != nil {
		return nil, fmt.Errorf("messaging: telegram getUpdates: decode result: %w", err)
	}
	if updates == nil {
		updates = []Update{}
	}
	if sendFilter {
		// The filter landed: this fetch succeeded, so Telegram
		// has the subscription. Never send it again on this
		// gateway (once per startup).
		g.updatesFilterSent = true
		g.logf("telegram poll: allowed_updates filter set to [message callback_query]")
	}
	// A completed poll — empty counts — moves the watchdog baseline
	// and clears the consecutive-timeout streak.
	g.notePollCompleted()
	return updates, nil
}

// advanceOffsetTo moves the offset to next when next is ahead of it.
// The offset only ever moves forward: a stale or duplicate advance
// is a no-op. It is the single place the offset changes. When
// offset persistence is configured (WithOffsetPersistence) the new
// watermark is written durably before this returns — synchronously,
// so a caller that must not replay (the /restart confirm) can rely
// on it — and a write failure is returned (and logged once per
// outage). The in-memory offset still advances on a write failure:
// polling must not stall on a broken disk, and the next advance
// retries the persist with the newer value. Concurrent advances
// serialise on offsetPersistMu and a value at or below the last
// durable one is skipped, so the file never moves backwards.
func (g *TelegramGateway) advanceOffsetTo(next int64) error {
	return g.advanceOffsetToAhead(next, nil)
}

// advanceOffsetToAhead is advanceOffsetTo plus decided-ahead ids
// (decided updates the watermark cannot pass yet, from
// PollStream's markDecided): they merge into the persisted
// decided-ahead set — union, never replace, so a concurrent
// snapshot cannot drop another handler's decided id — and leave
// the set only when the watermark passes them.
func (g *TelegramGateway) advanceOffsetToAhead(next int64, ahead []int64) error {
	g.mu.Lock()
	if next > g.offset {
		g.offset = next
	} else {
		next = g.offset
	}
	path := g.offsetPath
	g.mu.Unlock()
	if path == "" {
		return nil
	}
	g.offsetPersistMu.Lock()
	defer g.offsetPersistMu.Unlock()
	// Re-lift next now that the persist lock is held: the lift
	// above raced every concurrent advance, so a stale caller can
	// arrive here with next below a watermark another advance has
	// already confirmed and persisted (102) — and the ahead-merge
	// or the dirty-retry flag below would still mark the write
	// changed and persist the stale lower value over it, reopening
	// the /restart replay. next must therefore be re-lifted to
	// max(next, g.offset, g.offsetPersisted) inside the lock, and
	// the ahead merge/prune below uses the re-lifted value.
	// Lock order offsetPersistMu -> mu: no path takes mu and then
	// offsetPersistMu (ConfirmCurrentUpdate drops mu before calling
	// the confirm hook; markDecided drops confirmMu before calling
	// here), so this cannot deadlock.
	g.mu.Lock()
	if g.offset > next {
		next = g.offset
	}
	g.mu.Unlock()
	if g.offsetPersisted > next {
		next = g.offsetPersisted
	}
	if g.offsetAhead == nil {
		g.offsetAhead = map[int64]bool{}
	}
	changed := next > g.offsetPersisted || g.offsetPersistDirty
	for _, id := range ahead {
		if id >= next && !g.offsetAhead[id] {
			g.offsetAhead[id] = true
			changed = true
		}
	}
	for id := range g.offsetAhead {
		if id < next {
			delete(g.offsetAhead, id)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	ids := make([]int64, 0, len(g.offsetAhead))
	for id := range g.offsetAhead {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if err := persistOffset(path, next, ids); err != nil {
		g.offsetPersistDirty = true
		if !g.offsetPersistFailed {
			g.offsetPersistFailed = true
			g.logf("telegram offset could not be persisted (%v); decided updates may replay after a restart until this is fixed", err)
		}
		return err
	}
	g.offsetPersisted = next
	g.offsetPersistFailed = false
	g.offsetPersistDirty = false
	return nil
}

// advanceOffset moves the offset past every update in updates (to
// max(update_id) + 1), so the next call only returns newer updates.
// It is GetUpdates' whole-batch confirmation: every fetched update
// is decided by the caller at once, so all of them are confirmed
// together.
func (g *TelegramGateway) advanceOffset(updates []Update) {
	if len(updates) == 0 {
		return
	}
	var maxID int64 = updates[0].UpdateID
	for _, u := range updates[1:] {
		if u.UpdateID > maxID {
			maxID = u.UpdateID
		}
	}
	_ = g.advanceOffsetTo(maxID + 1) // persist failure already logged; GetUpdates stays best-effort
}

// GetUpdates long-polls for new updates (timeout=30s on the server side,
// 45s client deadline). After a successful call the internal offset is
// advanced to max(update_id) + 1, so the next call only returns newer
// updates. It honours ctx cancellation.
//
// Serialise whole polls (see fetchMu): the offset read, the
// request, and the offset advance are one atomic step, so two
// concurrent callers can never fetch the same offset and deliver
// the same updates twice. A second caller waits here for the
// in-flight long poll (up to ~45s) instead of duplicating it.
// PollStream does NOT use this method: it fetches with
// fetchUpdatesLocked and confirms per dispatched update instead,
// so a crash mid-batch cannot confirm updates it never dispatched.
func (g *TelegramGateway) GetUpdates(ctx context.Context) ([]Update, error) {
	// Serialise whole polls (see fetchMu): the offset read, the
	// request, and the offset advance are one atomic step, so two
	// concurrent callers can never fetch the same offset and deliver
	// the same updates twice. A second caller waits here for the
	// in-flight long poll (up to ~35s) instead of duplicating it.
	g.fetchMu.Lock()
	defer g.fetchMu.Unlock()

	updates, err := g.fetchUpdatesLocked(ctx)
	if err != nil {
		return nil, err
	}
	g.advanceOffset(updates)
	return updates, nil
}

// maxPollHandlers bounds how many update handlers run at once. One
// slow handler (an agent run can take minutes) must not stall polling
// for other chats, but unbounded goroutines would let an update flood
// exhaust memory; 8 in flight with per-chat ordering (below) is the
// balance.
const maxPollHandlers = 8

// cardEditThrottle is the minimum interval between in-place edits of
// the terminal card: Telegram rate-limits edits, so bursts of tool
// events are coalesced and only the latest render is sent.
const cardEditThrottle = time.Second

// typingResendInterval re-sends the "typing" chat action this often
// while a turn runs: Telegram shows it for only a few seconds.
const typingResendInterval = 4 * time.Second
