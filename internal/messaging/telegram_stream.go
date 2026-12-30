package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/subagent"
)

// claimRaceTestHook, when non-nil, runs at the top of every
// markInFlight claim attempt, before the claim lock is taken.
// It is a test seam only (nil in production): the claim-race
// regression test uses it to hold a re-fetch's claim attempt
// open while the first handler completes and decides the
// update — the exact interleaving that used to let the same
// update run twice.
var claimRaceTestHook func(id int64)

// PollStream loops on GetUpdates until ctx is cancelled, delivering
// each incoming message with non-empty text to handler and sending the
// handler's reply back to the same chat, with a live Orion Core-style
// terminal card rendered from the handler's progress events.
//
//   - Before the handler runs, a "typing" chat action is sent and
//     re-sent every 4s until the handler returns.
//   - The terminal card is created lazily on the first ToolCallStarted
//     event and edited in place on later events, throttled to at most
//     one edit per second (bursts coalesce; a final edit is always
//     done when the handler returns, if the render changed since the
//     last successful edit). Card sync is async (card_sync.go): emit
//     and the subagent sink never do network I/O, only the final
//     flush before the reply waits. Creation attempts are capped, a
//     failed edit falls back to ONE fresh card message, and further
//     failures stop card updates instead of flooding the chat
//     (card-UX fix). The card render is capped/collapsed (see
//     render.go) and subagent child activity folds into this same
//     card. A turn with no tool calls sends no card at all.
//     Steered leftover turns run through the same card; their
//     replies are sent after the main reply, newest last, with the
//     child sink closed before any final reply.
//   - Reply text streams (P2-3): EventTextDelta events feed a
//     plain-text message edited in place as text arrives
//     (throttled, short replies stay whole — see stream_reply.go).
//     When a terminal card exists the final reply is instead sent
//     LAST as a fresh message after the card's final edit, and the
//     early streamed message is retired to a pointer — an in-place
//     final edit would bury the answer above the card and approval
//     messages that landed after it (card-UX fix). With no card,
//     the final edit is the complete reply exactly as the
//     whole-message path sends it; any streaming failure degrades
//     to that whole-message send.
//   - A handler error is reported to the user as
//     "Sorry, I hit an error: <err>" (redacted, split/capped by
//     SendMessage); polling continues. If a card exists, it gets a
//     final edit first so the card shows the failed state. If reply
//     text already streamed, the streamed message's final state is
//     the partial text plus the error note instead.
//   - When the handler returns stats != nil, the footer from
//     FormatFooter(stats) is appended to the reply; nil stats means
//     no footer. An empty reply sends nothing (unless partial text
//     already streamed, which is then marked stopped).
//   - A transient GetUpdates error backs off (1s, doubling to a 5s max)
//     and polling continues. A fatal one (401/403/409: revoked token,
//     blocked bot, another poller) returns an error instead.
//   - ctx cancellation returns nil cleanly.
//   - A handler panic is reported to the chat like a handler error
//     and polling continues; it never kills the daemon.
//
// Updates are handled concurrently, bounded by maxPollHandlers, with
// best-effort per-chat ordering (striped locks). When ctx is cancelled
// PollStream returns nil promptly; handlers already running are left
// to finish (their reply sends use the cancelled ctx and fail
// best-effort, as before).
//
// Each batch is dispatched in two passes (F-A7-P2-3): all callback
// queries first, then messages. A message earlier in a batch must
// never delay a tap later in that batch behind a turn slot.
// The getUpdates offset advances only as updates complete,
// are dropped, or are skipped — and only past the longest
// contiguous run of decided updates — so a crash mid-turn
// re-delivers the in-flight update instead of confirming and
// losing it (F-A8-2: confirmation happens on handler
// completion, never at spawn).
// isVisionError reports whether err looks like a provider
// rejecting image input (F-A17-10): the model/provider cannot
// take images, and the provider says so with a 400/bad-request
// that mentions images, vision, or multimodal input. Both halves
// must match — a bare 400 (malformed request, over-long context)
// is a different failure and must keep its own error text, and
// an "image" mention without a rejection is not an error at all.
func isVisionError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	mentionsImage := strings.Contains(s, "image") ||
		strings.Contains(s, "vision") ||
		strings.Contains(s, "multimodal") ||
		strings.Contains(s, "picture") ||
		strings.Contains(s, "photo")
	if !mentionsImage {
		return false
	}
	return strings.Contains(s, "400") ||
		strings.Contains(s, "bad request") ||
		strings.Contains(s, "not support") ||
		strings.Contains(s, "unsupported") ||
		strings.Contains(s, "invalid")
}

// userErrorMessage renders a handler error for the chat: a vision
// rejection becomes the honest cannot-see message instead of the
// raw provider "status 400" text (F-A17-10); anything else keeps
// the redacted "Sorry, I hit an error" form.
func userErrorMessage(err error) string {
	if isVisionError(err) {
		return CannotSeeImagesMessage
	}
	// Internal guard/tool dumps (fail loop, external-result
	// wrapper) never reach the user raw: short humanized line.
	es := err.Error()
	if strings.Contains(es, "stopped a fail loop") ||
		strings.Contains(es, "[begin external") ||
		strings.Contains(es, "invalid_args") {
		return "দুঃখিত, কাজটা শেষ করতে পারলাম না — অন্যভাবে বললে আবার চেষ্টা করবো।"
	}
	return RedactDisplayText(fmt.Sprintf("Sorry, I hit an error: %v", err))
}

// visionSupported reports whether the chat's current provider/model
// can see images (model.SupportsVision). No modelInfo installed, or
// an unknown pair, means unsupported — fail closed, never pretend.
func (g *TelegramGateway) visionSupported(chatID int64) bool {
	if g == nil || g.modelInfo == nil {
		return false
	}
	provider, modelName := g.modelInfo(chatID)
	return model.SupportsVision(provider, modelName)
}

// errPhotoTooLarge marks a download refused for exceeding
// MaxPhotoBytes, so handlePhoto can answer with the too-large
// message instead of the generic download-failed one.
var errPhotoTooLarge = errors.New("messaging: telegram photo exceeds MaxPhotoBytes")

// downloadPhoto fetches one Telegram photo by file_id: getFile
// resolves the file path, then the bytes are downloaded from the
// file host ({baseURL}/file/bot<token>/<path>) — the same base URL
// the gateway already uses, so tests can point it at a fake server
// with WithBaseURL. Only the bytes are returned; the MIME type is
// sniffed from them by the caller (never trusted from Telegram).
// The download is capped at MaxPhotoBytes: a larger photo is
// refused with errPhotoTooLarge before its bytes are held in
// memory. The token never appears in a returned error or log line:
// the URL is built with PathEscape like call() does, and errors
// name only the method.
func (g *TelegramGateway) downloadPhoto(ctx context.Context, fileID string) ([]byte, error) {
	data, _, err := g.downloadFile(ctx, fileID, MaxPhotoBytes, errPhotoTooLarge, "photo")
	return data, err
}

// downloadVoice fetches one voice note / audio file by file_id,
// capped at MaxVoiceBytes (errVoiceTooLarge past it). The
// Telegram file_path rides along so the transcription upload
// can carry the real audio extension.
func (g *TelegramGateway) downloadVoice(ctx context.Context, fileID string) ([]byte, string, error) {
	return g.downloadFile(ctx, fileID, MaxVoiceBytes, errVoiceTooLarge, "voice")
}

// downloadFile is the shared getFile + capped download behind
// downloadPhoto and downloadVoice. kind names the attachment in
// errors ("photo"/"voice"); tooLarge is the sentinel returned
// past maxBytes, refused before the bytes are held in memory
// beyond the cap. The token never appears in a returned error:
// the URL is built with PathEscape like call() does, and errors
// name only the method/kind.
func (g *TelegramGateway) downloadFile(ctx context.Context, fileID string, maxBytes int64, tooLarge error, kind string) ([]byte, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result, err := g.call(ctx, "getFile", url.Values{"file_id": {fileID}}, nil)
	if err != nil {
		return nil, "", fmt.Errorf("messaging: telegram getFile: %w", err)
	}
	var file struct {
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal(result, &file); err != nil {
		return nil, "", fmt.Errorf("messaging: telegram getFile: decode response: %w", err)
	}
	if strings.TrimSpace(file.FilePath) == "" {
		return nil, "", errors.New("messaging: telegram getFile: empty file_path")
	}
	endpoint := fmt.Sprintf("%s/file/bot%s/%s", g.baseURL, url.PathEscape(g.token), strings.TrimPrefix(file.FilePath, "/"))
	client := g.client
	if client == nil {
		client = http.DefaultClient
	}
	// The file GET is not a Bot API envelope call, but it can still
	// be flood-controlled: retry a 429 after its Retry-After header
	// (P0 #4) instead of failing the photo/voice download outright.
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			// Safe to log: g.redact returns the token-free wrapper; the
			// raw err embeds the endpoint (and the token) and must never
			// be logged (STT review minor 1 — PollStream logs download
			// errors verbatim).
			return nil, "", g.redact(fmt.Errorf("messaging: telegram download %s: %w", kind, err))
		}
		resp, err := client.Do(req)
		if err != nil {
			// Safe to log: g.redact returns the token-free wrapper. The
			// raw *url.Error embeds the request URL — /file/bot<token>/…
			// — and must never be logged or unwrapped for logging.
			return nil, "", g.redact(fmt.Errorf("messaging: telegram download %s: %w", kind, err))
		}
		if resp.StatusCode == http.StatusTooManyRequests && attempt < telegramMaxRateLimitAttempts-1 {
			apiErr := &apiError{Method: "download", StatusCode: resp.StatusCode}
			apiErr.RetryAfter = retryAfterFromHeader(resp.Header.Get("Retry-After"))
			resp.Body.Close()
			wait := apiErr.rateLimitWait(telegramRateLimitMaxWait)
			g.logf("telegram download %s: rate limited (429), retrying in %s (attempt %d/%d)", kind, wait, attempt+2, telegramMaxRateLimitAttempts)
			if err := g.sleepRateLimit(ctx, wait); err != nil {
				return nil, "", fmt.Errorf("messaging: telegram download %s: waiting out rate limit: %w", kind, err)
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			status := resp.StatusCode
			resp.Body.Close()
			return nil, "", fmt.Errorf("messaging: telegram download %s: HTTP %d", kind, status)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		resp.Body.Close()
		if err != nil {
			return nil, "", fmt.Errorf("messaging: telegram download %s: read response: %w", kind, err)
		}
		if int64(len(data)) > maxBytes {
			return nil, "", tooLarge
		}
		return data, file.FilePath, nil
	}
}

// trackTurn registers one unit of in-flight turn work (a dispatched
// handle, a debounce flush, a detached turn body) and returns its
// completion func. Unlike a sync.WaitGroup, registering is safe
// concurrently with WaitTurns even when the count is zero (oriond
// waits while PollStream may still dispatch), so shutdown can join
// turn tails without a WaitGroup Add/Wait race (pollerlock855).
func (g *TelegramGateway) trackTurn() func() {
	g.turnMu.Lock()
	if g.turnCount == 0 {
		g.turnIdle = make(chan struct{})
	}
	g.turnCount++
	g.turnMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			g.turnMu.Lock()
			g.turnCount--
			if g.turnCount == 0 && g.turnIdle != nil {
				close(g.turnIdle)
				g.turnIdle = nil
			}
			g.turnMu.Unlock()
		})
	}
}

// WaitTurns waits, up to timeout, for all tracked turn work to
// finish — including the handle tail after the turn handler returns
// (reply send, inbox finish, markDecided offset persistence,
// detached turn-job update). It reports true when idle; false means
// the timeout hit with turn work still in flight and the caller
// proceeds anyway. A zero timeout returns at once. PollStream
// itself never waits for turns (prompt return on cancel is its
// contract); the entrypoints call WaitTurns after PollStream/Drain
// so no writer races data-dir teardown or process exit.
func (g *TelegramGateway) WaitTurns(timeout time.Duration) bool {
	if g == nil {
		return true
	}
	g.turnMu.Lock()
	if g.turnCount == 0 {
		g.turnMu.Unlock()
		return true
	}
	idle := g.turnIdle
	g.turnMu.Unlock()
	if timeout <= 0 {
		return false
	}
	select {
	case <-idle:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (g *TelegramGateway) PollStream(ctx context.Context, handler TurnFunc) error {
	if handler == nil {
		return errors.New("messaging: telegram PollStream: handler must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	backoff := time.Second
	const maxBackoff = 5 * time.Second

	// Poll-recovery baseline: the watchdog counts from loop start until
	// the first completed poll (see notePollLoopStarted).
	g.notePollLoopStarted()
	g.recoverTurnJobs(ctx) // S9-5: leftover detached jobs

	// Semaphore bounding concurrent handlers; striped locks serialise
	// handlers for the same chat (best-effort per-chat ordering).
	sem := make(chan struct{}, maxPollHandlers)
	// cbSem bounds concurrent callback handlers SEPARATELY from
	// turns (rc11 W7): a callback query (an inline-keyboard tap) is
	// a millisecond Resolve, but a turn handler holds its sem slot
	// for the whole turn — including a 90s approval wait and
	// multi-minute model runs. When callbacks shared the turn
	// semaphore, all 8 slots held meant the poll loop blocked
	// acquiring a slot for a tap and the callback was never
	// dispatched: zero tap lines, gate timed out, polling stalled
	// for every chat (the live rc10 incident, cards 245 and 253).
	// Callbacks must never wait behind turns.
	cbSem := make(chan struct{}, maxPollHandlers)
	// handlers tracks the spawned reply handlers (callback, photo,
	// media) that log via g.logf (rc25, found by the -race run:
	// TestW4's callback handler logged "context canceled" AFTER
	// PollStream returned, racing TestDaemonDebugEndpointEnabled's
	// capture() swap of the global os.Stderr — g.logf reads that
	// global at call time). PollStream waits for these handlers
	// before returning (defer handlers.Wait()), so no handler logs
	// after return. The turn handler (handle) is NOT in this
	// WaitGroup: waiting for it here would delay PollStream's
	// return for the whole turn. It is tracked separately
	// (trackTurn/WaitTurns, pollerlock855) so the entrypoints can
	// join its state-writing tail with a bound at shutdown —
	// Drain alone unregisters at handler return, before
	// markDecided persists the offset, and that tail raced
	// data-dir teardown (TempDir "directory not empty").
	var handlers sync.WaitGroup
	defer handlers.Wait()
	var chatLocks [64]sync.Mutex
	chatLock := func(chatID int64) *sync.Mutex {
		return &chatLocks[uint64(chatID)%uint64(len(chatLocks))]
	}

	// Offset confirmation tracker (F-A8-2). The offset is a single
	// watermark and advances ONLY when a handler COMPLETES — never
	// at spawn. rc12 confirmed an update the moment its handler
	// goroutine was spawned, so the next getUpdates re-issued with
	// the advanced offset confirmed the in-flight turn
	// server-side; a crash/restart any time during a minutes-long
	// turn then lost the update permanently (never re-delivered,
	// no reply). Four silent VM reboots happened on 2026-11-13,
	// so this was live risk, not theory.
	//
	// Semantics (at-least-once):
	//   - "Decided" means the handler finished (reply sent, or
	//     callback answered, or panic recovered and apology
	//     sent, or photo answered with the cannot-see reply) or
	//     the update was deliberately dropped/skipped
	//     (non-allowlisted sender/chat, empty text with no
	//     photo). An update
	//     whose handler is still running is NOT decided, and the
	//     watermark stays behind it — and behind every later
	//     update too, because the watermark only advances past
	//     the longest contiguous run of decided updates.
	//   - A re-delivered update (after a crash mid-turn Telegram
	//     re-delivers every unconfirmed update for 24h) is
	//     re-dispatched and the turn runs again — but its tools
	//     do NOT re-run blindly (F-A9-1): the handler carries
	//     the update id in its context (see WithUpdateID below)
	//     and the agent loop replays recorded tool results from
	//     the durable tool journal instead of re-executing them
	//     (see core.ToolJournal). Subagent lifecycle tools are
	//     excluded from the journal — their results reference
	//     in-process state that does not survive a restart — so
	//     they re-execute against the live Manager, and the
	//     run-1 child is dead with the old process, so no work
	//     is duplicated. A re-delivered turn may still send a
	//     second reply when the killed run had already replied
	//     but was not yet confirmed (the confirmation window
	//     is microseconds, so this is rare) — the journal
	//     dedups tool execution, not replies. What IS
	//     guaranteed: a turn is never dispatched twice
	//     CONCURRENTLY — inFlight dedupes re-fetched updates
	//     while their handler is still running, and the
	//     per-chat lock serialises a re-run against any turn
	//     for the same chat.
	//   - If a handler blocks forever, the watermark stays
	//     behind it forever: later updates are still fetched
	//     and dispatched (the poll loop does not stall behind
	//     one turn), but they are never confirmed past it. The
	//     loop re-fetches the in-flight update on every poll;
	//     when a fetch makes no progress at all (every update
	//     in it was already in-flight) the loop waits for a
	//     completion signal (up to 1s) instead of spinning a
	//     tight re-fetch loop. This is the at-least-once price,
	//     and it is bounded: at most one extra getUpdates per
	//     second per stuck turn.
	//   - The watermark is persisted on every advance when
	//     WithOffsetPersistence is set (the daemon always sets
	//     it) and reloaded at construction, so on daemon restart
	//     polling resumes past every decided update: completed
	//     turns and commands do not replay, and a /restart update
	//     — confirmed before the restart is triggered, see
	//     ConfirmCurrentUpdate — cannot restart the daemon a
	//     second time (live 2026-12-12, when the offset was
	//     in-memory only and exit-42 raced the confirming poll).
	//     Only undecided (in-flight at exit) updates re-deliver,
	//     per the at-least-once semantics above. Without
	//     persistence (hand-built gateways) the offset starts at
	//     0 and Telegram re-delivers everything unconfirmed
	//     within its 24h window, as before.
	var confirmMu sync.Mutex
	nextConfirm := g.Offset()
	decided := make(map[int64]bool)
	// Seed with the persisted decided-ahead set: updates decided
	// before the last exit but stuck behind an in-flight earlier
	// update (a /restart behind a slow turn) must be recognised
	// as decided when Telegram re-delivers them, never
	// re-dispatched. The watermark passes them once the earlier
	// update decides.
	g.offsetPersistMu.Lock()
	for id := range g.offsetAhead {
		if id >= nextConfirm {
			decided[id] = true
		}
	}
	g.offsetPersistMu.Unlock()
	// The loader accepts a decided-ahead id equal to the watermark,
	// so seeding can leave nextConfirm sitting ON a decided id.
	// Consume the contiguous decided run now: the dispatch skip
	// for a decided update makes no progress and never calls
	// markDecided, so without this a batch containing only those
	// decided updates would re-fetch every second forever.
	if decided[nextConfirm] {
		for decided[nextConfirm] {
			nextConfirm++
		}
		_ = g.advanceOffsetTo(nextConfirm) // persist failure already logged
	}
	inFlight := make(map[int64]bool)
	// logged tracks update ids whose "received update" line was
	// already emitted (F-A23-POLL). The watermark only advances
	// when a handler completes, so while a turn runs every poll
	// re-fetches the in-flight batch — and the old code logged
	// every re-fetch, so one 5-minute turn produced 639 lines
	// for 8 distinct updates (update 181487784 alone 243x).
	// The diagnostic value ("did getUpdates return this
	// update?") is fully carried by the first line; re-logging
	// it adds only noise that buries real signal. Pruned with
	// decided, against the same fetch offset, so it stays
	// bounded. Only the poll loop touches it (see logOnce).
	logged := make(map[int64]bool)
	// completed is signalled (non-blocking, depth 1) on every
	// markDecided, so the poll loop can wake promptly from its
	// no-progress wait when a handler finishes.
	completed := make(chan struct{}, 1)
	notifyCompleted := func() {
		select {
		case completed <- struct{}{}:
		default:
		}
	}
	// markDecided records update id as finished and advances the
	// watermark past the longest contiguous run of decided
	// updates starting at nextConfirm. It is called only from a
	// handler's defer (on completion) or synchronously for a
	// deliberately dropped/skipped update — never at spawn.
	//
	// NOTE: markDecided deliberately does NOT delete decided
	// entries as the watermark passes them. A getUpdates call
	// issued with an older offset can still be in flight (a
	// long poll lasts up to 30s) while handlers complete and
	// the watermark advances; when that stale batch returns,
	// it still contains the already-decided updates, and the
	// dispatch loop must recognise them as decided to skip
	// them instead of running those turns a second time. The
	// entries are pruned only in the poll loop, against the
	// offset the batch being processed was fetched with (see
	// below): an id below that offset can never be returned
	// again, by this batch or any later one.
	markDecided := func(id int64) error {
		confirmMu.Lock()
		decided[id] = true
		delete(inFlight, id)
		for decided[nextConfirm] {
			nextConfirm++
		}
		next := nextConfirm
		// Decided ids the watermark cannot pass yet persist as
		// decided-ahead, so a /restart confirmed behind a slow
		// turn cannot replay after the restart either.
		var ahead []int64
		for d := range decided {
			if d >= next {
				ahead = append(ahead, d)
			}
		}
		confirmMu.Unlock()
		err := g.advanceOffsetToAhead(next, ahead)
		notifyCompleted()
		return err
	}
	// Install markDecided as the gateway's confirm hook for this
	// loop's lifetime, so ConfirmCurrentUpdate (the /restart path)
	// can decide+persist its update before triggering the restart.
	// Cleared on return: a confirm after the loop stops must fail
	// loudly rather than skip undecided earlier updates.
	g.mu.Lock()
	g.pollConfirm = markDecided
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.pollConfirm = nil
		g.mu.Unlock()
	}()
	if g.offsetLoadErr != nil {
		g.logf("%v", g.offsetLoadErr)
	}
	// isDecided reports whether update id already finished (or
	// was deliberately dropped/skipped) but is still waiting
	// behind the watermark for an earlier in-flight update.
	// Such an update is re-fetched on every poll until the
	// watermark passes it — it must be skipped, not dispatched
	// again, or a fast turn behind a slow one would re-run on
	// every poll cycle.
	isDecided := func(id int64) bool {
		confirmMu.Lock()
		defer confirmMu.Unlock()
		return decided[id]
	}
	// markInFlight claims update id for a handler that is about
	// to be spawned; it returns false when a handler for id is
	// already running (a re-fetch of an in-flight update) or id
	// is already decided, in which case the caller must NOT
	// dispatch it again. The decided check lives here, under the
	// same lock acquisition as the claim — not only in the
	// caller's earlier isDecided check — because the first
	// handler can complete between that check and this claim:
	// markDecided sets decided[id] and deletes inFlight[id], so
	// an inFlight-only claim would succeed and run the update a
	// second time (claim TOCTOU, fork audit 80caf146).
	markInFlight := func(id int64) bool {
		if claimRaceTestHook != nil {
			claimRaceTestHook(id)
		}
		confirmMu.Lock()
		defer confirmMu.Unlock()
		if decided[id] || inFlight[id] {
			return false
		}
		inFlight[id] = true
		return true
	}
	// unmarkInFlight releases a claim made by markInFlight when
	// the handler was never spawned (semaphore acquisition lost
	// to ctx cancellation), so the update can be dispatched on
	// the next poll instead of staying claimed forever.
	unmarkInFlight := func(id int64) {
		confirmMu.Lock()
		defer confirmMu.Unlock()
		delete(inFlight, id)
	}
	// logOnce reports whether update id's receipt line still
	// needs emitting, claiming it when it does: the first receipt
	// of an id logs, every re-fetch of the same id (in-flight or
	// decided-but-behind-the-watermark) is silent (F-A23-POLL).
	// Delivery semantics are untouched — this only gates the log
	// line; dispatch, isDecided/markInFlight and the watermark
	// are unchanged.
	logOnce := func(id int64) bool {
		confirmMu.Lock()
		defer confirmMu.Unlock()
		if logged[id] {
			return false
		}
		logged[id] = true
		return true
	}
	// noteBatchStart handles the first update of a fetched batch
	// starting above the watermark (a gap that cannot occur on
	// the real API, where update_ids are contiguous): the run
	// starts at that update instead of stalling forever below
	// it — unless an in-flight update sits below it, in which
	// case the watermark must stay behind that update.
	noteBatchStart := func(firstID int64) {
		confirmMu.Lock()
		jumped := false
		if firstID > nextConfirm {
			jumped = true
			for id := range inFlight {
				if id < firstID {
					jumped = false
					break
				}
			}
			if jumped {
				nextConfirm = firstID
				// The jump can land nextConfirm on a seeded
				// decided id; consume the contiguous decided
				// run for the same liveness reason as at
				// seeding (the dispatch skip makes no
				// progress on its own).
				for decided[nextConfirm] {
					nextConfirm++
				}
			}
		}
		next := nextConfirm
		confirmMu.Unlock()
		// Advancing the offset to nextConfirm is safe: the
		// offset is inclusive (getUpdates returns updates with
		// id >= offset), so pointing it at the lowest undecided
		// update still re-delivers that update — it confirms
		// nothing. It keeps Offset() meaningful (the next
		// unconfirmed update id) while a turn is in-flight,
		// instead of leaving it at its pre-batch value.
		if jumped {
			_ = g.advanceOffsetTo(next) // persist failure already logged
		}
	}

	// handleMedia answers a non-photo media message (F-A18-9):
	// the honest cannot-process reply for its kind, never a turn
	// (the model never received the attachment) and never
	// silence. It mirrors handlePhoto's confirmation discipline
	// (markDecided on completion, never at spawn) and takes the
	// per-chat lock, so a media reply cannot overtake a turn for
	// the same chat. The send is best-effort, like every other
	// reply: a failed send must not kill polling.
	handleMedia := func(upd Update, kind string) {
		// Registered first, so it runs LAST (rc25; see
		// handlePhoto).
		defer handlers.Done()
		defer markDecided(upd.UpdateID)
		defer func() { <-sem }()
		// F15: wait for the dispatch FIFO ticket before the lock,
		// like handleLocation — the lock alone races against the
		// turns before/after this media in receive order.
		if stamp, ok := g.dispatchStampFor(upd.UpdateID); ok {
			g.ticketQueueFor(upd.Message.Chat.ID).wait(stamp.ticket)
			defer g.ticketQueueFor(upd.Message.Chat.ID).release(stamp.ticket)
		}
		lock := chatLock(upd.Message.Chat.ID)
		lock.Lock()
		defer lock.Unlock()
		g.logf("telegram poll: %s from chat %d answered with cannot-process reply (no %s support)", kind, upd.Message.Chat.ID, kind)
		g.sendFinalReply(ctx, upd.Message.Chat.ID, "cannot-process reply", cannotProcessMediaMessage(kind))
	}

	// handleLocation stores a shared location/venue as the chat's
	// consented origin and acks it (telegram_location.go): no
	// turn, no model call, coordinates in no log or history. Same
	// confirmation discipline and per-chat lock as handleMedia, so
	// the ack cannot overtake a turn and a crash mid-ack
	// re-delivers the share instead of confirming and losing it.
	// It also takes the dispatch FIFO ticket (ciflake1352): the
	// per-chat lock alone does not order it against the text
	// update after it in the same batch — both handlers race to
	// the lock in goroutine-scheduling order, and when the text
	// won, its turn injected no origin and answered before the
	// share was stored/acked (the CI -race flake). Waiting for
	// the ticket before the lock, and releasing it after the
	// store+ack, makes share-then-question deterministic.
	handleLocation := func(upd Update) {
		defer handlers.Done()
		defer markDecided(upd.UpdateID)
		defer func() { <-sem }()
		if stamp, ok := g.dispatchStampFor(upd.UpdateID); ok {
			g.ticketQueueFor(upd.Message.Chat.ID).wait(stamp.ticket)
			defer g.ticketQueueFor(upd.Message.Chat.ID).release(stamp.ticket)
		}
		lock := chatLock(upd.Message.Chat.ID)
		lock.Lock()
		defer lock.Unlock()
		g.storeLocationShare(ctx, upd)
	}

	// handleTurn runs one turn for an update: the body shared by the
	// text path (handle) and the photo path (handlePhoto, when the
	// chat's model supports vision). text is the user text — the
	// message text, or a photo's caption (or the default prompt
	// when the photo has no caption) — and images is nil for a
	// text-only turn. It owns the per-chat lock and the panic
	// recovery; the caller owns markDecided and the semaphore slot
	// (see handle / handlePhoto). A photo turn never answers a
	// pending ask_user_question: replyChainTryAnswer reads the
	// message text, which is empty for a photo, so it returns
	// false and the photo runs as a normal turn.
	handleTurnBody := func(upd Update, text string, images []model.ImageContent, voiceOrigin bool, onStarted func(), tracker *finalDelivery, onEscape1343 func()) {
		// F13: the final-delivery tracker keeps the sendable final
		// (text, media refs, sent-parts accounting) durable until
		// delivery is confirmed. The detach wrapper passes one
		// bound to its gate; a foreground turn gets its own here.
		if tracker == nil {
			tracker = newFinalDelivery(g, upd.Message.Chat.ID, upd.UpdateID, text, nil)
		}
		// panicStream is the running turn's reply streamer, set
		// once the turn starts (below): a handler panic after text
		// already streamed must finalise that message with the
		// apology instead of leaving a dangling half reply above
		// a separate apology message (P2-3).
		var panicStream *replyStreamer
		// panicOwner is the turn's single message owner
		// (turnmsg863): a panic apology replaces the progress
		// message in place instead of pointer + fresh.
		var panicOwner *turnMessage863
		// A panic in the handler (the agent loop) must not kill the
		// daemon: report it to the chat like any other handler error
		// and keep polling.
		defer func() {
			if r := recover(); r != nil {
				var msg string
				if rerr, ok := r.(error); ok && isVisionError(rerr) {
					msg = CannotSeeImagesMessage
				} else {
					msg = fmt.Sprintf("Sorry, I hit an error: %v", r)
					// Redact before sending: a handler panic value
					// could carry a provider/config error with a key
					// or a credential header/path — full display
					// redaction, not RedactSecrets alone (fix round 3).
					msg = RedactDisplayText(msg)
				}
				// Best effort: a failed apology must not kill polling.
				// F13: the apology is a final too — kept durably
				// until confirmed, like any other final.
				if panicOwner != nil && panicOwner.claimed() && panicStream != nil {
					text := msg
					if partial := panicStream.partialText(); partial != "" {
						text = partial + "\n\n⚠️ " + msg
					}
					panicStream.stopOnly863()
					tracker.storeFinal(text)
					if handled, res := panicOwner.finalPlainTracked(text, tracker.partConfirmed); handled {
						tracker.finish(res)
					} else {
						tracker.finish(g.sendFinalReplyParts(ctx, upd.Message.Chat.ID, "panic apology", text, tracker.partConfirmed))
					}
				} else if panicStream == nil {
					tracker.storeFinal(msg)
					tracker.finish(g.sendFinalReplyParts(ctx, upd.Message.Chat.ID, "panic apology", msg, tracker.partConfirmed))
				} else if handled, _ := panicStream.finishErrorTracked(msg, tracker); !handled {
					tracker.storeFinal(msg)
					tracker.finish(g.sendFinalReplyParts(ctx, upd.Message.Chat.ID, "panic apology", msg, tracker.partConfirmed))
				}
			}
		}()
		// Dispatch-time stamp (busy state + FIFO ticket), read
		// once and deleted here: the handler reads the stamp
		// instead of looking the state up live (see
		// stampDispatch). Every return path below — a consumed
		// reply-chain answer, a steered message, a normal turn,
		// a panic — releases the ticket, so the queue can never
		// stall behind a handle that left without running a
		// turn. The release runs in its own goroutine: it waits
		// for this ticket's turn in the queue (an early return
		// behind a still-running turn still releases in order),
		// and the handle itself must not block on it — its
		// semaphore slot and its offset confirmation (the defers
		// above) are due at once, not after earlier queued turns
		// finish.
		stamp, stamped := g.dispatchStampFor(upd.UpdateID)
		if stamped {
			defer func() {
				go g.ticketQueueFor(upd.Message.Chat.ID).release(stamp.ticket)
			}()
		}
		// A text message that answers a pending ask_user_question
		// in this chat is consumed as the answer (no turn, no
		// lock): the turn that asked is blocked waiting for it and
		// holds the chat's lock, so routing the reply through a
		// turn would deadlock until the question timed out. The
		// defers above (markDecided, semaphore release) still run
		// on this early return, so the update is confirmed.
		if g.replyChainTryAnswer(upd) {
			return
		}
		chatID := upd.Message.Chat.ID

		// S2: /steer <text> — the explicit "join the running turn"
		// override (design §3.1). Commands normally bypass the busy
		// path and simply wait behind the run — useless for a steer
		// — so it is handled here: no running turn → an honest
		// reply; a running turn that accepts → the steer ack and no
		// turn of its own.
		if name, arg, _, ok := parseCommandToken(upd.Message.Text); ok && name == "steer" {
			if strings.TrimSpace(arg) == "" {
				if err := g.SendMessage(ctx, chatID, "Usage: /steer <text> — join the text into this chat's running turn."); err != nil {
					g.logf("telegram poll: /steer usage reply to chat %d failed: %v", chatID, err)
				}
				return
			}
			if st, live := g.busyFor(chatID); live && st != nil {
				if g.steerFor(chatID, arg, upd.UpdateID) {
					g.sendBusyAck(ctx, chatID, st, BusyModeSteer, false)
					return
				}
				if err := g.SendMessage(ctx, chatID, "⚠️ /steer: the running turn could not take it (it may be finishing) — send the text as a normal message."); err != nil {
					g.logf("telegram poll: /steer refused reply to chat %d failed: %v", chatID, err)
				}
				return
			}
			if err := g.SendMessage(ctx, chatID, "ℹ️ /steer: no turn is running in this chat — send the text as a normal message."); err != nil {
				g.logf("telegram poll: /steer idle reply to chat %d failed: %v", chatID, err)
			}
			return
		}

		// S9-3 fast-path: /status and /stop must answer while a
		// turn runs, not queue behind its lock. Only intercepted
		// when a turn is live; idle chats keep the full command
		// handlers. /steer above is the redirect path.
		if name, _, _, ok := parseCommandToken(upd.Message.Text); ok && (name == "status" || name == "stop") {
			if st, live := g.busyFor(chatID); live && st != nil {
				var msg string
				if name == "status" {
					msg = st.statusText()
				} else if st.cancelRun() {
					msg = "⏹ Stopped the running turn."
				} else {
					msg = "Nothing is running for this chat."
				}
				if err := g.SendMessage(ctx, chatID, msg); err != nil {
					g.logf("telegram poll: /%s fast-path reply to chat %d failed: %v", name, chatID, err)
				}
				return
			}
		}

		// /access fast-path: the card answers before the per-chat
		// lock, even mid-turn (owner order 2026-12-16).
		if name, _, _, ok := parseCommandToken(upd.Message.Text); ok && (name == "access" || name == "access-mode") {
			if hook := g.accessCardFor(); hook != nil {
				var senderID int64
				if upd.Message.From != nil {
					senderID = upd.Message.From.ID
				}
				if err := hook(ctx, chatID, senderID); err != nil {
					g.logf("telegram poll: /access card to chat %d failed: %v", chatID, err)
				}
				return
			}
		}

		// Busy-input handling (before the per-chat lock): a new
		// message arriving while this chat's turn runs gets an
		// immediate ack and its mode's action (see busy.go).
		// Commands never trigger it — they flow to the lock wait
		// as before, so /stop and /busy sent mid-turn are not
		// mistaken for new input.
		//
		// The check reads the spawn-time stamp, not a live
		// lookup: the poll loop dispatches in batch order, but
		// this handler goroutine can start late — after the run
		// it arrived during ended and the next turn registered
		// — and a live lookup would then ack against the fresh
		// state. The stamp pins the arrival-time run; the ack is
		// still coalesced per state (see sendBusyAck).
		if !isBusyExemptCommand(upd.Message.Text) {
			if st := stamp.busy; st != nil {
				if g.handleBusyArrival(ctx, chatID, st, upd, text, len(images) > 0) {
					return
				}
			}
		}
		// FIFO ticket (see ticketQueue): wait for this update's
		// turn in the queue before taking the per-chat lock, so
		// queued messages run in dispatch (arrival) order. The
		// lock alone cannot guarantee that — two handles spawned
		// in the same batch race to it in goroutine-scheduling
		// order. The wait sits after the busy check on purpose:
		// a reply-chain answer and a steered message never wait
		// (they return above), and an interrupt cancels the
		// running turn first, so the chain unblocks.
		if stamped {
			g.ticketQueueFor(chatID).wait(stamp.ticket)
		}
		lock := chatLock(chatID)
		lock.Lock()
		defer lock.Unlock()
		// S9-1: the turn has really started (it holds the chat's lock) —
		// the detach wrapper arms its window from here, so a queued
		// message that is still waiting behind another turn never gets
		// a "started" ack.
		if onStarted != nil {
			onStarted()
		}

		// S2: a queued message's inbox row is running from the moment
		// its turn holds the per-chat lock until the turn returns
		// (done + prune). An idle turn has no row, so this is a
		// create-free no-op (no inbox file is written).
		if g.inboxDir != "" && upd.UpdateID != 0 {
			g.beginInboxRow(chatID, upd.UpdateID)
			defer g.finishInboxRow(chatID, upd.UpdateID)
		}

		// --- terminal card state (this turn only) ---
		// Reply streaming state (P2-3): mainStream carries the
		// main turn's progressive reply edits; curStream is the
		// streamer emit currently feeds — a steered leftover turn
		// swaps in its own streamer for its handler call so its
		// deltas never mix into the main turn's message, then
		// restores mainStream for the main reply's finalisation.
		// turnmsg863: ONE owner message for this turn — card
		// progress and streamed text edit the same message, the
		// first final replaces it (owner order 2026-12-16).
		turnOwner := newTurnMessage863(g, ctx, chatID)
		panicOwner = turnOwner
		mainStream := newReplyStreamer(g, ctx, chatID)
		mainStream.owner863 = turnOwner
		curStream := mainStream
		panicStream = mainStream
		// busySt is this turn's busy-input state, registered
		// just before the handler runs (below). emit reads it
		// for the ack detail; it is nil until registration.
		var busySt *busyState
		// F14: durable step/tool checkpoint for this turn. It
		// only lands once the turn detaches and its job record
		// exists (seeded from busySt at detach); before that the
		// coalescer just tracks the latest state at bounded
		// write rate. Stopped with the turn — no timer or late
		// write outlives it.
		var checkpoint *turnJobCheckpoint
		if g.inboxDir != "" && upd.UpdateID != 0 {
			checkpoint = newTurnJobCheckpoint(turnJobCheckpointInterval, func(step int, tool string) bool {
				return g.checkpointTurnJob(chatID, upd.UpdateID, step, tool)
			})
			defer checkpoint.stop()
		}
		// Terminal card sync is async (card-UX fix round 1):
		// emit and the child sink only fold events into the
		// syncer (brief mutex, non-blocking wake); a dedicated
		// worker goroutine performs the Telegram create/edit
		// with no lock held, so a slow Bot API call can no
		// longer stall the parent, a child, or the final reply.
		// Only the final Flush (stopTyping, after the sink
		// closes) waits on card network I/O.
		cardSync := newCardSyncer(
			turnOwner.sendHTML,
			turnOwner.editHTML,
			cardEditThrottle,
		)
		cardCreated := cardSync.Created
		emit := func(ev core.ProgressEvent) {
			// detachack1343: a direct turn escaping to the
			// tool lane arms the detach window (handleTurn).
			// Non-blocking by construction (once-close).
			if ev.Kind == core.EventDirectEscape1343 && onEscape1343 != nil {
				onEscape1343()
			}
			// Streamed reply text (P2-3) goes to the current
			// turn's reply streamer; step boundaries reset its
			// per-step buffer. Neither touches the card.
			if ev.Kind == core.EventTextDelta || ev.Kind == core.EventStepStarted {
				curStream.onEvent(ev)
			}
			// The busy ack's live detail (current tool, step)
			// comes from the same events: a later arrival's ack
			// names what the run is doing right now.
			if busySt != nil {
				busySt.noteEvent(ev)
			}
			// F14: same events feed the durable checkpoint
			// (coalesced to a bounded write rate; child
			// events ignored inside).
			checkpoint.noteEvent(ev)
			// Tool-call and compaction events fold into the
			// card. A compaction event alone creates the card:
			// a turn that auto-compacts (or warns) with no tool
			// calls still shows the user what happened, via the
			// final Flush at the latest. Add never blocks on
			// the network and drops events after Close.
			if ev.Kind == core.EventToolCallStarted || ev.Kind == core.EventToolCallFinished ||
				ev.Kind == core.EventCompactionWarning || ev.Kind == core.EventAutoCompacted {
				cardSync.Add(ev)
			}
		}

		// "typing" while the turn runs, re-sent every 4s: Telegram
		// shows a chat action for only a few seconds.
		//
		// stopTyping closes typingDone and does the final card
		// edit. It is a sync.OnceFunc registered as a defer
		// (F-A9-P2-7): the old code closed typingDone on the
		// normal return path only, so a handler panic unwound
		// past it to the recover defer and the typing goroutine
		// leaked — one goroutine plus one Telegram POST every
		// 4s per panicked turn, until daemon restart. The
		// explicit stopTyping() call after the handler returns
		// runs it on the normal path (before the reply, as
		// before); the defer runs it on the panic path, and
		// the Once makes the second call a no-op.
		typingDone := make(chan struct{})
		stopTyping := sync.OnceFunc(func() {
			close(typingDone)
			// Final card edit: close ingestion first (a late
			// child event drops instead of creating/editing a
			// card after the final reply), then Flush waits
			// for the forced final sync showing the finished
			// state even if the last event was inside the
			// throttle window. Flush is a no-op sync when the
			// card was never created or nothing changed.
			cardSync.Close()
			cardSync.Flush()
		})
		defer stopTyping()
		go func() {
			ticker := time.NewTicker(typingResendInterval)
			defer ticker.Stop()
			for {
				select {
				case <-typingDone:
					return
				case <-ticker.C:
					_ = g.SendChatAction(ctx, chatID, "typing") // best-effort indicator; a failure is cosmetic and the next tick retries
				}
			}
		}()
		_ = g.SendChatAction(ctx, chatID, "typing") // best-effort indicator; a failure is cosmetic and the next tick retries

		// The handler runs with the sender in its context (P1-O4):
		// the turn handler reads it for the owner tier and the
		// permission gate's approval context. A nil From cannot
		// reach here — the sender check above drops it.
		senderID := int64(0)
		if upd.Message.From != nil {
			senderID = upd.Message.From.ID
		}
		handlerCtx := WithSurface(WithSenderID(ctx, senderID), SurfaceTelegram)
		// Consented location (telegram_location.go): the sender's
		// live share rides the turn ctx, with a coordinate-free
		// note on non-command text so the model can spend it via
		// origin:"shared". No share, no note — the model asks.
		handlerCtx, text = injectOrigin(handlerCtx, g.OriginStore(), SurfaceTelegram, chatID, senderID, g.ownerID, text)
		// The task identity travels with the turn (F-A9-1,
		// taskid859): the agent loop reads it from the context
		// and replays recorded tool results from the durable
		// tool journal instead of re-executing them, so a turn
		// killed mid-execution and re-delivered after a restart
		// runs each tool exactly once — scoped to THIS task
		// (surface+chat+update), never a bare update id another
		// task could share. Callbacks carry no turn and get no
		// identity.
		handlerCtx = core.WithTaskIdentity(handlerCtx, core.TaskIdentity{
			Surface: SurfaceTelegram, ChatID: chatID, SenderID: senderID, UpdateID: upd.UpdateID,
		})
		// Subagent progress sink (card-UX fix): a spawn during
		// this turn picks the sink up from ctx (tools/subagent.go)
		// and the child forwards its tool activity here, folding
		// into THIS turn's one card as Child events — never a
		// per-child card. The sink is lifetime-guarded: closeSink
		// runs after the leftover loop, before the card's final
		// edit and the final reply, and the mutex makes the close
		// atomic against an in-flight child event — a child still
		// running after the parent answered can never post after
		// (or bury) the final reply. The deferred close covers
		// the panic path.
		var sinkMu sync.Mutex
		sinkClosed := false
		closeSink := func() {
			sinkMu.Lock()
			sinkClosed = true
			sinkMu.Unlock()
			// Also close card ingestion: an event that passed
			// the sink check just before close must not create
			// or edit the card after finalisation begins.
			cardSync.Close()
		}
		defer closeSink()
		handlerCtx = subagent.WithProgress(handlerCtx, func(ev subagent.ProgressEvent) {
			// Brief check only — never hold the sink lock
			// across emit (card-UX fix round 1: synchronous
			// network I/O under the read lock stalled
			// closeSink and the final reply). emit itself is
			// non-blocking now, and cardSync.Add drops events
			// after Close, so the check-then-emit race is safe.
			sinkMu.Lock()
			closed := sinkClosed
			sinkMu.Unlock()
			if closed {
				return
			}
			kind := core.EventToolCallStarted
			var evErr error
			if ev.Finished {
				kind = core.EventToolCallFinished
				if ev.Failed {
					evErr = errors.New("subagent tool call failed")
				}
			}
			emit(core.ProgressEvent{
				Kind:      kind,
				ToolName:  ev.ToolName,
				Arguments: ev.Arguments,
				Err:       evErr,
				Child:     true,
			})
		})
		// The turn runs on its own cancellable context: a later
		// arrival in interrupt mode cancels exactly this turn
		// (the provider call aborts via the step ctx), and the
		// daemon's turn handler suppresses the cancelled turn's
		// reply, so the old turn sends nothing. The busy state
		// is registered here — after the lock, just before the
		// handler runs — and unregistered by defer when the
		// handler finishes (LIFO: unregister runs before the
		// lock is released, so the next turn never sees a stale
		// state, and a new arrival in the microsecond teardown
		// window sees no busy run and simply waits on the lock).
		turnCtx, turnCancel := context.WithCancel(handlerCtx)
		defer turnCancel()
		busySt = g.registerBusy(chatID, turnCtx, turnCancel, text)
		busySt.noteSeenID(upd.Message.MessageID)
		defer g.unregisterBusy(chatID, busySt)
		// S2: the streamed reply message is the turn's own message —
		// a reply to it is a follow-up (steer), not a new task. The
		// activity card is likewise the turn's own message; the
		// async cardSyncer reports each card id it produces
		// (creation and fresh fallback) through the hook
		// (merge-reconcile: main noted ids in its synchronous
		// syncCard, card-UX moved card I/O to the worker).
		mainStream.onMessageID = busySt.noteMessageID
		turnOwner.onID = busySt.noteMessageID
		// ciflake1352: bracket creation sends so a queue-mode
		// reply arriving while the card/streamed message is
		// being created waits for its id to be noted instead
		// of being misread as unrelated and queued.
		turnOwner.onSendStart = busySt.beginTurnMessageSend
		turnOwner.onSendEnd = func() { busySt.endTurnMessageSend(0) }
		cardSync.setOnMessageID(busySt.noteMessageID)
		reply, stats, herr := handler(turnCtx, chatID, text, images, emit)
		// NOTE: stopTyping is deliberately NOT called here. It
		// does the card's final edit, and steered leftover turns
		// below still run tools through the same card — the final
		// edit (and the typing indicator) must cover them too.
		// stopTyping runs after the leftover loop, immediately
		// before the main reply is sent last; the deferred
		// stopTyping covers the panic path.

		// sendTurnResult is the reply tail shared by the main
		// turn and every leftover turn below: an error becomes
		// the apology (a vision rejection renders as the honest
		// cannot-see message, not the raw provider 400 —
		// F-A17-10), an empty reply sends nothing, otherwise
		// media delivery runs on the model reply BEFORE the
		// footer is appended, so the footer can never contain a
		// MEDIA tag and the tag strip can never eat footer text.
		// The delivery report is appended AFTER the footer, so
		// it is the last thing the user reads. The error path
		// never gets media treatment: an apology must not
		// trigger a file send. Best effort throughout: a failed
		// send never fails the turn or polling.
		// sendTurnResult returns whether MEDIA actually
		// delivered audio with this reply (P2-2): the
		// voice-reply guard keys on delivery, not tag presence.
		//
		// forceFresh makes every final land as a fresh message
		// even without a card. It is set after the leftover
		// loop when leftover results exist (card-UX fix round
		// 2, P2-A): fresh-last used to be gated on cardCreated
		// alone, so without a card the finals edited streamed
		// messages in place — and edits do not move a message.
		// A leftover that streamed past the first-flush gate
		// while the main turn did not left its final ABOVE the
		// main final sent fresh after it: send order right,
		// visual order wrong. With leftovers, main and
		// leftover finals all go fresh, in order.
		forceFresh := false
		// deliverFinal863 lands one final: the first final
		// replaces the owner progress message in place (only
		// the response remains); later leftover finals and
		// no-owner/failed-edit finals go fresh in order.
		// deliverFinal863 lands one final with F13 accounting:
		// the sendable text is stored durably before the first
		// send attempt, confirmed parts are accounted before
		// the next part, and the record is kept until the
		// delivery outcome is confirmed. It returns the
		// delivered/partial/failed/unknown result.
		deliverFinal863 := func(stream *replyStreamer, text, label string, tracker *finalDelivery) deliveryResult {
			stream.stopOnly863()
			tracker.storeFinal(text)
			if handled, res := turnOwner.finalPlainTracked(text, tracker.partConfirmed); handled {
				tracker.finish(res)
				return res
			}
			res := g.sendFinalReplyParts(ctx, chatID, label, text, tracker.partConfirmed)
			tracker.finish(res)
			return res
		}
		sendTurnResult := func(reply string, stats *core.TurnStats, herr error, stream *replyStreamer, tracker *finalDelivery) bool {
			if herr != nil {
				// Max-steps wrap-up (card-UX fix): deliver the
				// partial findings as the last fresh message
				// instead of a bare "max steps exceeded" that
				// throws the turn's work away. The error itself
				// already reached the turn log/stats upstream —
				// outcome honesty is unchanged, only the user
				// message carries the findings.
				var ceilErr *core.TurnCeilingError
				if errors.As(herr, &ceilErr) {
					text := "⏱ Token ceiling শেষ — partial findings:"
					if summary := ceilErr.PartialSummary(); summary != "" {
						text += "\n\n" + summary
					}
					text += fmt.Sprintf("\n\n⚠️ Turn stopped at the per-turn token ceiling (%d used, ceiling %d) before further spend. 'continue' বললে নতুন turn-এ আবার শুরু করব।", ceilErr.Used, ceilErr.Ceiling)
					if stats != nil {
						text += "\n\n" + FormatFooter(stats)
					}
					deliverFinal863(stream, text, "token-ceiling partial findings", tracker)
					return false
				}
				var provErr *core.ProviderStepError
				if errors.As(herr, &provErr) {
					if summary := provErr.PartialSummary(); summary != "" {
						text := "⚠️ Provider error — partial findings:\n\n" + summary +
							"\n\n⚠️ The model provider failed on the final step; the findings above are what the tools already gathered. 'continue' বললে আবার চেষ্টা করব।"
						if stats != nil {
							text += "\n\n" + FormatFooter(stats)
						}
						deliverFinal863(stream, text, "provider-error partial findings", tracker)
						return false
					}
				}
				var maxErr *core.MaxStepsError
				if errors.As(herr, &maxErr) {
					if summary := maxErr.PartialSummary(); summary != "" {
						text := "⏱ Step budget শেষ — partial findings:\n\n" + summary +
							"\n\n⚠️ Turn stopped at max steps. 'continue' বললে এখান থেকে আবার শুরু করব।"
						if stats != nil {
							text += "\n\n" + FormatFooter(stats)
						}
						deliverFinal863(stream, text, "max-steps partial findings", tracker)
						return false
					}
				}
				msg := userErrorMessage(herr)
				// turnmsg863: partial + note replaces the owner
				// progress message in place (first final), or
				// goes fresh when no owner message exists / a
				// leftover final follows the main final.
				text := msg
				if partial := stream.partialText(); partial != "" {
					text = partial + "\n\n⚠️ " + msg
				}
				deliverFinal863(stream, text, "error reply", tracker)
				return false
			}
			if reply == "" {
				// Suppressed reply (owner cancel): mark any
				// already-visible partial stopped; nothing
				// shown means nothing sent, as before. With a
				// card, the stopped note lands fresh-last
				// after the card (card-UX fix round 1), not as
				// an in-place edit buried above it. forceFresh
				// alone (leftovers exist, no card, no partial)
				// must not conjure a stopped note for a turn
				// that showed nothing (fix round 3, P3).
				partial := stream.partialText()
				if cardCreated() || turnOwner.claimed() && !turnOwner.isFinalised() || (forceFresh && strings.TrimSpace(partial) != "") {
					text := "⏹ (stopped)"
					if partial != "" {
						text = partial + "\n\n" + text
					}
					deliverFinal863(stream, text, "stopped reply", tracker)
					return false
				}
				stream.finishStoppedTracked(tracker)
				return false
			}
			footer := ""
			if stats != nil {
				footer = FormatFooter(stats)
			}
			reply, report, audioDelivered := g.deliverMediaTracked(ctx, chatID, reply, tracker, footer)
			if footer != "" {
				reply += "\n\n" + footer
			}
			if report != "" {
				reply += "\n\n" + report
			}
			// turnmsg863: first final replaces the owner
			// progress message — only the response remains.
			// No owner message (short/fast turn) or a later
			// leftover final goes fresh whole, as before.
			deliverFinal863(stream, reply, "final reply", tracker)
			return audioDelivered
		}

		// Steered leftovers: messages the run did not consume
		// (they arrived during the final provider call, or after
		// the step budget ran out) run here as fresh turns
		// through the same handler, card and emit — before the
		// main reply is sent and before stopTyping, so the
		// typing indicator and card stay live for them.
		// Re-drain after each leftover turn: steers can land
		// during one. Each leftover carries its own update id
		// in ctx (tool-journal identity) and runs on the
		// PollStream ctx, not the turn ctx: an interrupt has
		// already cancelled the turn ctx by the time leftovers
		// run, and a leftover must not die with the run it
		// outlived. Each leftover runs on its own cancellable
		// ctx, whose cancel is registered in the busy state
		// (F-A23W3-12): an interrupt arriving during a leftover
		// must cancel the leftover that is actually running,
		// not the finished main turn's dead ctx — and the
		// redirect ack is only honest when that cancel lands.
		// The hook drains (returns and clears), so a
		// well-behaved hook can never make this loop spin.
		//
		// Leftover results are COLLECTED, not sent inside the
		// loop (card-UX fix round 1, P2-3): sending a leftover
		// final here buried it under the main reply sent after,
		// and the still-open child sink could create/edit the
		// card after that leftover final. Instead: run every
		// leftover, close the sink, flush the card's final edit,
		// send the MAIN reply, then the leftover replies in
		// order — newest last, nothing after the last final.
		type leftoverResult struct {
			reply    string
			stats    *core.TurnStats
			err      error
			stream   *replyStreamer
			text     string
			updateID int64
		}
		var leftoverResults []leftoverResult
		for {
			leftovers := g.steerLeftoversFor(chatID)
			if len(leftovers) == 0 {
				break
			}
			for _, lf := range leftovers {
				// A leftover is a new task (taskid859): rebind
				// the identity to its update id, sender unknown
				// — never the main turn's journal namespace.
				lfID, _ := core.TaskIdentityFromContext(handlerCtx)
				if !lfID.Valid() {
					lfID = core.TaskIdentity{Surface: SurfaceTelegram, ChatID: chatID}
				}
				lfCtx, lfCancel := context.WithCancel(core.WithTaskIdentity(handlerCtx, lfID.RebindUpdate(lf.UpdateID)))
				// Leftover steers are text-only by construction
				// (core.SteeredMessage carries Text + UpdateID,
				// no images — photos never enter the steer path),
				// so the images argument is nil.
				busySt.setCancel(lfCtx, lfCancel)
				// The leftover streams into its own message
				// (P2-3): swap the emit target for its handler
				// call, finalise it, then restore the main
				// turn's streamer.
				lfStream := newReplyStreamer(g, ctx, chatID)
				lfStream.owner863 = turnOwner
				lfStream.onMessageID = busySt.noteMessageID
				curStream = lfStream
				panicStream = lfStream
				// A panic inside a leftover handler becomes
				// that leftover's error result (card-UX fix
				// round 2): unwinding to handleTurn's recover
				// lost the main reply and every earlier
				// leftover reply — only the apology went out —
				// and left the main streamer's ticker running.
				// Collected results still deliver in order,
				// this leftover's apology last among them, and
				// sendTurnResult finalises every streamer.
				lreply, lstats, lerr := func() (lr string, ls *core.TurnStats, le error) {
					defer lfCancel()
					defer func() {
						if r := recover(); r != nil {
							g.logf("telegram poll: leftover handler panic for chat %d: %v", chatID, r)
							lr, ls = "", nil
							if rerr, ok := r.(error); ok {
								le = rerr
							} else {
								le = fmt.Errorf("%v", r)
							}
						}
					}()
					return handler(lfCtx, chatID, lf.Text, nil, emit)
				}()
				curStream = mainStream
				panicStream = mainStream
				leftoverResults = append(leftoverResults, leftoverResult{reply: lreply, stats: lstats, err: lerr, stream: lfStream, text: lf.Text, updateID: lf.UpdateID})
			}
		}
		// Close the child sink before the card's final edit and
		// ANY final reply: nothing a still-running child does
		// from here can create/edit the card after an answer
		// (card-UX fix round 1).
		closeSink()
		stopTyping()
		forceFresh = len(leftoverResults) > 0
		audioDelivered := sendTurnResult(reply, stats, herr, mainStream, tracker)
		// Voice-origin turn (M-J2): with /voice on for this chat
		// and a synthesizer wired, the reply is also spoken
		// after its text. sendVoiceReply re-checks every gate
		// and never loses the text on failure. It runs under
		// turnCtx so a busy interrupt cancels synthesis too,
		// and under the per-chat lock so the audio cannot be
		// overtaken by the next turn's reply. It goes before
		// the leftover finals so the newest text stays last.
		if voiceOrigin && herr == nil && reply != "" {
			g.sendVoiceReply(turnCtx, chatID, reply, audioDelivered)
		}
		for _, lr := range leftoverResults {
			// Each leftover final is kept until confirmed under
			// its own update id, like the main final.
			sendTurnResult(lr.reply, lr.stats, lr.err, lr.stream,
				newFinalDelivery(g, chatID, lr.updateID, lr.text, nil))
		}
	}

	// S9-1 (Orion Core): main-turn detach. The body above runs in its
	// own goroutine; the handler returns as soon as the turn is either
	// done or past the detach window. On the window the owner gets ONE
	// short ack (what is running, /status, /stop) and the poll handler
	// slot is freed — the chat is free for new messages, commands and
	// other chats. The turn keeps its FIFO ticket and per-chat lock
	// (both live inside the body) and delivers its result from
	// sendTurnResult to the same chat when it finishes — one goroutine,
	// one reply, so exactly once.
	handleTurn := func(upd Update, text string, images []model.ImageContent, voiceOrigin bool) {
		if g.detachAfter <= 0 {
			handleTurnBody(upd, text, images, voiceOrigin, nil, nil, nil)
			return
		}
		// greet1341 + detachack1343: a trivial single-token
		// turn starts direct — a slow provider greeting must
		// not ack "Started in the background"; it runs
		// foreground and the one reply edits the single
		// message. But shape alone cannot decide detach:
		// core may escape the direct lane to tools
		// (EventDirectEscape1343), and escaped slow work is
		// background work that must get exactly one ack.
		// So a direct turn still runs in this wrapper, with
		// the detach window armed only on escape: no escape
		// -> no ack however slow; escape + fast finish ->
		// no ack; escape + still running past the window ->
		// one ack (claimDetachAck dedupes, one select path
		// fires it, so never two).
		direct1343 := len(images) == 0 && core.DirectTurnText1341(text)
		started := make(chan struct{})
		done := make(chan struct{})
		escaped := make(chan struct{})
		chatID := upd.Message.Chat.ID
		// F12: one coordinated transition for the detach timer
		// vs worker completion (see detachTransition) — no
		// unlocked flag either side can race past.
		gate := &detachTransition{}
		// F13: the tracker stores the sendable final through the
		// gate, so it can never interleave with the timer's
		// persist, and the cleanup leg below keeps the record
		// when delivery is not confirmed.
		tracker := newFinalDelivery(g, chatID, upd.UpdateID, text, gate)
		turnDone := g.trackTurn()
		go func() {
			defer turnDone()
			defer close(done)
			var once, escapeOnce sync.Once
			handleTurnBody(upd, text, images, voiceOrigin, func() { once.Do(func() { close(started) }) }, tracker, func() { escapeOnce.Do(func() { close(escaped) }) })
			if tracker.keepRecord() {
				// Final delivery partial/failed/unknown: the
				// record (sendable text, media refs, sent-parts
				// accounting) stays for recovery after restart.
				gate.workerKeepDelivery()
			} else if err := gate.workerCleanup(func() error {
				return g.updateTurnJob(chatID, upd.UpdateID, func(*turnJob) bool { return false })
			}); err != nil {
				g.logf("telegram poll: turnjob cleanup chat %d update %d failed: %v", chatID, upd.UpdateID, err)
			}
		}()
		select {
		case <-done:
			// Inside the window: unchanged synchronous behaviour.
			return
		case <-started:
		}
		if direct1343 {
			// No timer until the escape decision: a direct
			// answer, however slow, never acks.
			select {
			case <-done:
				return
			case <-escaped:
			}
		}
		select {
		case <-done:
		case <-time.After(g.detachAfter):
			// F14: seed the durable record with the turn's
			// current step/tool (the per-chat lock means the
			// registered busy state is this turn), so a restart
			// before the next progress event still reports where
			// the turn actually was, not step 0. Snapshot before
			// the gate so no busy lock nests inside it.
			seedStep, seedTool := 0, ""
			if st, live := g.busyFor(chatID); live {
				seedStep, seedTool = st.snapshot()
				seedTool = boundCheckpointTool(seedTool)
			}
			// F12/S9-5: persist (file+dir synced) BEFORE the
			// detached mark, the ack, and the handler return
			// that advances the offset — one transition, so a
			// worker finishing just before/after the timer
			// cannot leave a fake interrupted job.
			detached, err := gate.tryDetach(func() error {
				return g.recordTurnJob(turnJob{UpdateID: upd.UpdateID, ChatID: chatID, Text: text, StartedAt: time.Now(), Step: seedStep, Tool: seedTool})
			})
			if err != nil {
				// Write failure: no ack, no offset advance —
				// stay foreground until the worker finishes
				// and delivers normally.
				g.logf("telegram poll: turnjob record chat %d update %d failed, staying foreground: %v", chatID, upd.UpdateID, err)
				<-done
				return
			}
			if !detached {
				// Worker finished just before the timer won
				// the select: no record, no ack; wait out its
				// delivery like a synchronous turn.
				<-done
				return
			}
			if g.claimDetachAck(chatID, upd.UpdateID) {
				if err := g.SendMessage(ctx, chatID, detachAckText(text)); err != nil {
					g.releaseDetachAckNotice(chatID)
					g.logf("telegram poll: detach ack to chat %d failed: %v", chatID, err)
				}
			}
		}
	}

	// handle runs one plain-text turn: the text path into
	// handleTurn. It owns the confirmation discipline (markDecided
	// on completion, never at spawn — F-A8-2) and the semaphore
	// slot; handleTurn owns the lock, the card and the recovery.
	handle := func(upd Update, turnDone func()) {
		// Registered first, so it runs LAST (LIFO): after
		// markDecided persists the offset, the turn-work tracker
		// (registered before spawn, pollerlock855) completes.
		defer turnDone()
		// markDecided runs after the
		// reply/apology is sent, after the panic recovery, and
		// after the semaphore slot is released. The update is
		// confirmed only once this handler has fully completed
		// (F-A8-2) — never at spawn.
		defer markDecided(upd.UpdateID)
		defer func() { <-sem }()
		handleTurn(upd, upd.Message.Text, nil, false)
	}

	// Debounce coalescing (owner order 2026-12-14, see
	// debounce.go): rapid plain-text parts from one
	// (chat,sender) buffer over a quiet window and run as ONE
	// merged turn. flushDebounced is the debouncer's onFlush:
	// it stamps dispatch (busy snapshot + FIFO ticket) at flush
	// time — serialised by the debouncer, so a command/media
	// flush stamps ahead of the command/media dispatch that
	// triggered it and ordering holds — then spawns the merged
	// turn on one semaphore slot. Every part stays undecided
	// until the merged turn completes (markDecided per part in
	// the spawn's defer), so a crash inside the window or the
	// turn re-delivers all parts. On ctx cancellation while
	// waiting for a slot, the ticket is released and the parts
	// stay undecided for redelivery. The typing callback shows
	// "typing" during the window (first part, then at most
	// every typingResendInterval), best-effort in a tracked
	// goroutine so the dispatch loop never blocks on it.
	typing := newTypingGate(typingResendInterval)
	deb := newDebouncer(g.debounceWindow, func(key debounceKey, parts []Update) {
		merged := mergeDebouncedUpdates(parts)
		g.stampDispatch(merged.UpdateID, key.chatID)
		turnDone := g.trackTurn()
		go func() {
			defer turnDone()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				if stamp, ok := g.dispatchStampFor(merged.UpdateID); ok {
					g.ticketQueueFor(key.chatID).release(stamp.ticket)
				}
				return
			}
			defer func() { <-sem }()
			defer func() {
				for _, p := range parts {
					markDecided(p.UpdateID)
				}
			}()
			handleTurn(merged, merged.Message.Text, nil, false)
		}()
	}, func(key debounceKey, first bool) {
		if !typing.due(key, first, time.Now()) {
			return
		}
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			_ = g.SendChatAction(ctx, key.chatID, "typing") // best-effort indicator during the window
		}()
	})
	defer deb.close()

	// handlePhoto answers a photo message (F-A17-9). Two paths:
	//   - The chat's provider/model supports vision: the largest
	//     size is downloaded and the photo runs as a real turn
	//     (handleTurn) with the caption as the text — or the
	//     default Bengali "describe this photo" prompt when there
	//     is no caption — and the image bytes attached. Never a
	//     turn on the caption alone (the model would answer about
	//     an image it never saw: confabulation).
	//   - Anything else (non-vision model, or no modelInfo
	//     installed): the honest Bengali cannot-see reply, which
	//     names the fix (DeepSeek deepseek-flash). Never silence.
	// A download that fails, or a photo over MaxPhotoBytes, gets
	// its own honest Bengali reply instead of a turn. It mirrors
	// handle's confirmation discipline (markDecided on completion,
	// never at spawn). The download runs outside the per-chat lock
	// (it can take seconds); handleTurn takes the lock for the
	// turn, and the fallback sends take it for the reply, so a
	// photo reply still cannot overtake a turn for the same chat.
	// Every send is best-effort, like every other reply: a failed
	// send must not kill polling.
	handlePhoto := func(upd Update) {
		// Registered first, so it runs LAST: the handler is
		// fully done (reply sent, update confirmed, slot
		// released) before PollStream's wait returns (rc25).
		defer handlers.Done()
		defer markDecided(upd.UpdateID)
		defer func() { <-sem }()
		chatID := upd.Message.Chat.ID
		// replyHonest sends an honest reply in dispatch order
		// (F15, mirroring handleDocument): the photo was stamped
		// at dispatch, so consuming the stamp and waiting for its
		// FIFO ticket orders the reply behind earlier same-chat
		// updates and ahead of later ones; the ticket is released
		// after the send. On the vision-turn path the stamp is
		// left for handleTurn to consume.
		replyHonest := func(label, msg string) {
			if stamp, ok := g.dispatchStampFor(upd.UpdateID); ok {
				g.ticketQueueFor(chatID).wait(stamp.ticket)
				defer g.ticketQueueFor(chatID).release(stamp.ticket)
			}
			lock := chatLock(chatID)
			lock.Lock()
			defer lock.Unlock()
			g.sendFinalReply(ctx, chatID, label, msg)
		}
		if !g.visionSupported(chatID) {
			g.logf("telegram poll: photo from chat %d answered with cannot-see reply (model has no vision support)", chatID)
			replyHonest("cannot-see reply", CannotSeeImagesMessage)
			return
		}
		// Telegram sends the largest size last.
		sizes := upd.Message.Photo
		largest := sizes[len(sizes)-1]
		data, err := g.downloadPhoto(ctx, largest.FileID)
		if err != nil {
			msg := PhotoDownloadFailedMessage
			if errors.Is(err, errPhotoTooLarge) {
				msg = PhotoTooLargeMessage
			}
			g.logf("telegram poll: photo from chat %d could not be downloaded: %v", chatID, err)
			replyHonest("photo reply", msg)
			return
		}
		mime := model.SniffImageMIME(data)
		if mime == "" {
			// Telegram said "photo" but the bytes are none of
			// the formats a vision model accepts: say so
			// honestly instead of sending unusable bytes.
			g.logf("telegram poll: photo from chat %d has an unrecognised image format, not sent to the model", chatID)
			replyHonest("photo reply", PhotoDownloadFailedMessage)
			return
		}
		text := strings.TrimSpace(upd.Message.Caption)
		if text == "" {
			text = PhotoDefaultPrompt
		}
		g.logf("telegram poll: photo from chat %d (%d bytes, %s) running as a vision turn", chatID, len(data), mime)
		handleTurn(upd, text, []model.ImageContent{{Data: data, MIMEType: mime}}, false)
	}

	// handleVoice answers a voice note / audio file when
	// speech_to_text is enabled (owner order 2026-12-11): the
	// audio is downloaded (capped), transcribed by Groq Whisper,
	// and the transcript runs as a real turn (handleTurn) marked
	// as a voice transcript. Every failure — oversized,
	// download, auth/endpoint, empty transcript — gets its own
	// honest Bengali reply, never silence and never a turn on
	// guessed words. It mirrors handlePhoto's confirmation
	// discipline (markDecided on completion, never at spawn);
	// the download + transcription run outside the per-chat lock
	// (seconds), handleTurn takes it for the turn, and the
	// fallback sends take it for the reply. The transcript text
	// is never logged — length and language only.
	handleVoice := func(upd Update, kind string) {
		defer handlers.Done()
		defer markDecided(upd.UpdateID)
		defer func() { <-sem }()
		chatID := upd.Message.Chat.ID
		var fileID, mimeType string
		var duration int
		var fileSize int64
		if kind == "voice" && upd.Message.Voice != nil {
			fileID, mimeType = upd.Message.Voice.FileID, upd.Message.Voice.MimeType
			duration, fileSize = upd.Message.Voice.Duration, upd.Message.Voice.FileSize
		} else if upd.Message.Audio != nil {
			fileID, mimeType = upd.Message.Audio.FileID, upd.Message.Audio.MimeType
			duration, fileSize = upd.Message.Audio.Duration, upd.Message.Audio.FileSize
		}
		// replyHonest sends in dispatch order (F15, mirroring
		// handleDocument/handlePhoto): consume the dispatch stamp,
		// wait for the FIFO ticket, release after the send. On the
		// transcript-turn path the stamp is left for handleTurn.
		replyHonest := func(msg string) {
			if stamp, ok := g.dispatchStampFor(upd.UpdateID); ok {
				g.ticketQueueFor(chatID).wait(stamp.ticket)
				defer g.ticketQueueFor(chatID).release(stamp.ticket)
			}
			lock := chatLock(chatID)
			lock.Lock()
			defer lock.Unlock()
			g.sendFinalReply(ctx, chatID, "voice reply", msg)
		}
		// Refuse oversized audio on Telegram's own metadata,
		// before any download or paid upload.
		if duration > MaxVoiceDurationSeconds || fileSize > MaxVoiceBytes {
			g.logf("telegram poll: %s from chat %d refused as too large (duration %ds, size %d bytes)", kind, chatID, duration, fileSize)
			replyHonest(VoiceTooLargeMessage)
			return
		}
		voiceStart := time.Now()
		data, filePath, err := g.downloadVoice(ctx, fileID)
		if err != nil {
			if errors.Is(err, errVoiceTooLarge) {
				g.logf("telegram poll: %s from chat %d exceeds MaxVoiceBytes, refused", kind, chatID)
				replyHonest(VoiceTooLargeMessage)
				return
			}
			g.logf("telegram poll: %s from chat %d could not be downloaded: %v", kind, chatID, err)
			replyHonest(VoiceTranscriptionFailedMessage)
			return
		}
		transcript, err := g.transcribe(ctx, data, voiceFilename(filePath, kind, mimeType))
		if err != nil {
			if errors.Is(err, errEmptyTranscript) {
				g.logf("telegram poll: %s from chat %d transcribed empty (%d bytes, %ds)", kind, chatID, len(data), duration)
				replyHonest(VoiceEmptyTranscriptMessage)
				return
			}
			g.logf("telegram poll: %s from chat %d transcription failed: %v", kind, chatID, err)
			replyHonest(VoiceTranscriptionFailedMessage)
			return
		}
		g.logf("telegram poll: %s from chat %d (%d bytes, %ds) transcribed to %d chars (language %s) in %dms, running as a turn",
			kind, chatID, len(data), duration, len([]rune(transcript)), g.sttCfg.Language, time.Since(voiceStart).Milliseconds())
		handleTurn(upd, voiceTurnText(transcript, upd.Message.Caption), nil, true)
	}

	// handleDocument answers a document message (owner order
	// 2026-12-14): a plain-text document (.md/.txt/.json/.csv/.log)
	// is downloaded (capped at MaxDocumentBytes, in memory only)
	// and its extracted text runs as one turn with the caption —
	// caption + document = one turn, content delimited as
	// untrusted data (see document.go, the surface-agnostic core).
	// Unsupported types (PDF included), oversize, empty/binary
	// content and download failures each get their own honest
	// reply naming the type/limit, never silence and never a turn
	// on content the model never received. Type and size are
	// refused on Telegram's metadata BEFORE any download, so an
	// unsupported file costs zero requests. It mirrors
	// handleVoice's confirmation discipline (markDecided on
	// completion, never at spawn); the download runs outside the
	// per-chat lock, handleTurn takes it for the turn, and the
	// fallback sends take it for the reply. Document content and
	// filename are never logged — type and byte count only.
	handleDocument := func(upd Update) {
		defer handlers.Done()
		defer markDecided(upd.UpdateID)
		defer func() { <-sem }()
		chatID := upd.Message.Chat.ID
		doc := upd.Message.Document
		// replyHonest sends the honest reply in dispatch order:
		// the document was stamped at dispatch (fix round 1
		// P2-1), so consuming the stamp here and waiting for
		// its FIFO ticket orders the reply behind any text
		// flushed ahead of the document — the chat lock alone
		// could not, since the flushed turn's goroutine might
		// not have taken it yet. The ticket is released after
		// the send so later turns are never stalled behind a
		// reply that ran no turn. On the success path the stamp
		// is left for handleTurn to consume (busy snapshot +
		// ticket wait there).
		replied := false
		replyHonest := func(msg string) {
			replied = true
			stamp, stamped := g.dispatchStampFor(upd.UpdateID)
			if stamped {
				g.ticketQueueFor(chatID).wait(stamp.ticket)
				defer g.ticketQueueFor(chatID).release(stamp.ticket)
			}
			lock := chatLock(chatID)
			lock.Lock()
			defer lock.Unlock()
			g.sendFinalReply(ctx, chatID, "document reply", msg)
		}
		// Defence in depth (fix round 1 P1): a panic anywhere in
		// download/extraction must not kill the daemon and
		// crash-loop on redelivery — handleTurn's recover only
		// covers the turn itself, which starts after extraction.
		// The update is still marked decided by the defers
		// above, so a poison document is answered once, honestly,
		// and never re-delivered into the same panic.
		defer func() {
			if r := recover(); r != nil {
				g.logf("telegram poll: document handler panicked: %v", security.RedactSecrets(fmt.Sprint(r)))
				if !replied {
					replyHonest(DocumentDownloadFailedMessage)
				}
			}
		}()
		if doc == nil {
			replyHonest(DocumentUnsupportedMessage("", ""))
			return
		}
		if !DocumentSupported(doc.FileName, doc.MimeType) {
			g.logf("telegram poll: document from chat %d refused as unsupported type %s (no download)", chatID, documentTypeLabel(doc.FileName, doc.MimeType))
			replyHonest(DocumentUnsupportedMessage(doc.FileName, doc.MimeType))
			return
		}
		if doc.FileSize > MaxDocumentBytes {
			g.logf("telegram poll: document from chat %d refused as too large (%d bytes, cap %d)", chatID, doc.FileSize, MaxDocumentBytes)
			replyHonest(DocumentTooLargeMessage)
			return
		}
		data, _, err := g.downloadFile(ctx, doc.FileID, MaxDocumentBytes, errDocumentTooLargeDownload, "document")
		if err != nil {
			if errors.Is(err, ErrDocumentTooLarge) {
				g.logf("telegram poll: document from chat %d exceeds MaxDocumentBytes, refused", chatID)
				replyHonest(DocumentTooLargeMessage)
				return
			}
			g.logf("telegram poll: document from chat %d could not be downloaded: %v", chatID, err)
			replyHonest(DocumentDownloadFailedMessage)
			return
		}
		text, err := DocumentTurnText(doc.FileName, doc.MimeType, data, upd.Message.Caption)
		if err != nil {
			g.logf("telegram poll: document from chat %d (%d bytes, %s) not extracted: %v", chatID, len(data), documentTypeLabel(doc.FileName, doc.MimeType), err)
			switch {
			case errors.Is(err, ErrDocumentTooLarge):
				replyHonest(DocumentTooLargeMessage)
			case errors.Is(err, ErrDocumentEmpty):
				replyHonest(DocumentEmptyMessage)
			case errors.Is(err, ErrDocumentNotText):
				replyHonest(DocumentNotTextMessage)
			default:
				replyHonest(DocumentUnsupportedMessage(doc.FileName, doc.MimeType))
			}
			return
		}
		g.logf("telegram poll: document from chat %d (%d bytes, %s) extracted to %d chars, running as a turn",
			chatID, len(data), documentTypeLabel(doc.FileName, doc.MimeType), len([]rune(text)))
		handleTurn(upd, text, nil, false)
	}

	// handleCallback answers one callback query (an inline-keyboard
	// tap). It runs OUTSIDE the per-chat lock on purpose: a tap
	// resolves a pending approval while the turn that requested it
	// is still blocked waiting for the answer, and that turn holds
	// the chat's lock — handling the tap under the same lock would
	// deadlock the approval round-trip. A handler panic or error is
	// logged and polling continues; the query is always answered
	// (even when no handler is installed) so the button's spinner
	// clears instead of hanging.
	handleCallback := func(q TGCallbackQuery, updateID int64) {
		// handlers.Done is registered first, so it runs LAST:
		// the handler is fully done (query answered, update
		// confirmed, slot released) before PollStream's wait
		// returns (rc25).
		defer handlers.Done()
		// markDecided runs second-to-last (LIFO): after the
		// query is answered (or the tap failed and was logged),
		// after the panic recovery, and after the cbSem slot is
		// released. The update is confirmed only once this
		// handler has fully completed (F-A8-2) — never at spawn.
		defer markDecided(updateID)
		defer func() { <-cbSem }()
		defer func() {
			if r := recover(); r != nil {
				g.logf("telegram poll: callback handler panicked: %v", r)
				_ = g.AnswerCallbackQuery(ctx, q.ID, "Sorry, that tap failed.") // best-effort toast; the failure itself is logged above
			}
		}()
		senderID := int64(0)
		if q.From != nil {
			senderID = q.From.ID
		}
		cbCtx := WithSenderID(ctx, senderID)
		h := g.callbackHandlerFor()
		if h == nil {
			_ = g.AnswerCallbackQuery(ctx, q.ID, "This button is not handled right now.") // best-effort toast/spinner-clear
			return
		}
		if err := h(cbCtx, q); err != nil {
			g.logf("telegram poll: callback handler error: %v", err)
			_ = g.AnswerCallbackQuery(ctx, q.ID, "Sorry, that tap failed.") // best-effort toast; the failure itself is logged above
		}
	}

	// consecutiveFailures counts back-to-back transient getUpdates
	// failures, so the recovery log can say how long polling was
	// down. It is only ever read by this loop.
	consecutiveFailures := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}

		// Outer watchdog (backstop for the N=3 trigger below): if a
		// full watchdog interval has passed with no completed poll,
		// force the same transport rebuild even if the
		// consecutive-timeout count did not trip — e.g. attempts
		// failing fast. The rebuild resets the watchdog baseline,
		// so it cannot fire again until another full interval
		// passes without a completed poll.
		if g.pollWatchdogDue(time.Now()) {
			g.rebuildPollTransport("watchdog: no completed poll")
		}

		// Fetch WITHOUT advancing the offset (F-A7-P2-3, F-A8-2):
		// the offset advances only as updates complete below
		// (see markDecided), so a crash mid-batch or mid-turn
		// cannot confirm updates this loop never finished.
		// fetchMu is held only
		// for the fetch itself: the dispatch loop below can block
		// on the turn semaphore, and holding the fetch lock across
		// it would stall any concurrent GetUpdates caller for the
		// same time. Production has a single poller, so no second
		// fetcher can observe the un-advanced offset mid-batch;
		// GetUpdates callers keep their own atomic
		// fetch-and-advance (see GetUpdates).
		// fetchOffset is the offset this batch was requested
		// with (fetchUpdatesLocked reads the same offset
		// immediately after, so the request's offset is >=
		// this value). It bounds the decided-set pruning
		// below: any decided id below it can never be
		// returned again, by this batch or any later one,
		// because the offset only ever moves forward.
		fetchOffset := g.Offset()
		g.fetchMu.Lock()
		updates, err := g.fetchUpdatesLocked(ctx)
		g.fetchMu.Unlock()
		// Prune decided entries that can never be re-fetched
		// (F-A8-2 stale-batch hole): a getUpdates issued with
		// an older offset can return after the watermark has
		// already advanced past some of its updates, so those
		// updates must stay recognisable as decided until a
		// batch fetched with a newer offset is processed —
		// pruning against this batch's own fetch offset is
		// exactly that point. Pruning earlier (e.g. in
		// markDecided as the watermark passed them) let a
		// stale batch re-dispatch already-finished turns.
		confirmMu.Lock()
		for id := range decided {
			if id < fetchOffset {
				delete(decided, id)
			}
		}
		for id := range logged {
			if id < fetchOffset {
				delete(logged, id)
			}
		}
		confirmMu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			// A revoked token, a blocked bot, or a second poller
			// holding the connection (401/403/409) can never heal
			// by retrying: fail loudly so the daemon exits (and
			// systemd / the operator notices) instead of looking
			// alive while polling a dead token every few seconds.
			var apiErr *apiError
			if errors.As(err, &apiErr) && apiErr.isFatalForPoll() {
				return fmt.Errorf("messaging: telegram poll: unrecoverable Bot API error: %w", apiErr)
			}
			// Transient failure: log it (when a logger is set) and
			// back off. Without this line a network outage is
			// completely silent in the daemon log — the process
			// looks alive while polling is down. The error is
			// safe to log: call() redacts the token.
			//
			// Flood control (429, P0 #4) waits Telegram's
			// retry_after instead of the generic backoff: retrying
			// inside the flood wait only earns another 429. The
			// single wait is capped (telegramPollRateLimitMaxWait);
			// a longer flood wait is honoured across loop
			// iterations, each re-waiting the capped chunk, so
			// PollHealth keeps reporting InBackoff and shutdown
			// stays prompt. The offset never moved, so no update
			// is lost across the wait.
			wait := backoff
			if errors.As(err, &apiErr) && apiErr.isRateLimited() {
				if rlWait := apiErr.rateLimitWait(telegramPollRateLimitMaxWait); rlWait > wait {
					wait = rlWait
				}
			}
			consecutiveFailures++
			g.logf("telegram poll: transient getUpdates error (attempt %d, retry in %s): %v", consecutiveFailures, wait, err)
			// Deterministic recovery from a black-holed pooled
			// connection (live incident 2026-11-15): on the 3rd
			// CONSECUTIVE getUpdates TIMEOUT — timeout-class error
			// only (see isTimeoutError), never 429/5xx — rebuild
			// the poll transport with a fresh dialer between
			// attempts (under fetchMu) and reset the streak. A
			// non-timeout transient error proves the connection
			// answered, so it breaks the streak instead.
			if isTimeoutError(err) {
				if timeouts := g.notePollTimeout(); timeouts >= pollRebuildAfterTimeouts {
					g.rebuildPollTransport(fmt.Sprintf("%d consecutive getUpdates timeouts", timeouts))
				}
			} else {
				g.resetPollTimeouts()
			}
			g.setPollBackoff(true)
			sleepErr := g.sleepRateLimit(ctx, wait)
			g.setPollBackoff(false)
			if sleepErr != nil {
				return nil
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}
		if consecutiveFailures > 0 {
			g.logf("telegram poll: recovered after %d failed getUpdates attempt(s)", consecutiveFailures)
			consecutiveFailures = 0
		}
		backoff = time.Second

		// Every received update is logged first, in arrival order
		// (id + kind + sender / chat ids only — never message text
		// or callback data): the rc10 incident was undiagnosable
		// precisely because nothing recorded whether getUpdates
		// ever RETURNED the tap. With this line the next incident
		// reads either "received update N callback_query" (the
		// loss is downstream of the poll) or nothing at all (the
		// loss is upstream: another poller confirmed it, or
		// Telegram never delivered it). Each id logs ONCE, at
		// first receipt (F-A23-POLL, see logOnce): while a turn
		// runs, every poll re-fetches the in-flight batch, and
		// logging each re-fetch buried real signal under
		// hundreds of duplicate lines.
		for _, upd := range updates {
			if logOnce(upd.UpdateID) {
				g.logReceivedUpdate(upd)
			}
		}

		// Confirmation state (F-A8-2, see the tracker above
		// handle): markDecided runs only when a handler
		// COMPLETES, never at spawn. The old comment here
		// claimed the safe direction held generally — "a turn
		// killed mid-flight by the crash runs again" — but the
		// probe in Audit 8 falsified that: the offset was
		// confirmed at dispatch, so a turn killed mid-flight
		// was NEVER re-delivered. What is true now: a decided
		// update is one whose handler finished, or one this
		// loop dropped or skipped on purpose; an in-flight
		// update is undecided and is re-fetched on the next
		// poll (deduped, not re-dispatched — see
		// markInFlight). A DECIDED update behind the watermark
		// is re-fetched too, and is likewise skipped, not
		// re-dispatched (see isDecided): without that, a fast
		// turn behind a slow one would re-run on every poll.
		// The offset is a single watermark, so
		// it may only pass an update once every earlier update
		// is decided too: a callback later in the batch may
		// complete while an earlier message's turn is still
		// running, but the watermark stays behind that message
		// — a crash now re-delivers the suffix instead of
		// losing it. Telegram delivers update_ids
		// contiguously, so the run always reaches the batch
		// end once every update is decided.
		if len(updates) > 0 {
			noteBatchStart(updates[0].UpdateID)
		}
		// progress counts updates this batch newly decided or
		// newly dispatched. Zero progress with a non-empty batch
		// means every update in it was already in-flight: the
		// loop waits for a completion (below) instead of
		// re-fetching the same in-flight updates in a tight
		// loop.
		progress := 0

		// Pass 1 — callbacks first (F-A7-P2-3, in-batch ordering).
		// Callback queries (inline-keyboard taps) are handled on
		// their own path, outside the per-chat lock (see
		// handleCallback): a tap must be able to resolve a pending
		// approval while the turn that requested it holds the
		// chat's lock. The sender is checked the same way as for
		// messages — a tap from a non-allowlisted user can never
		// approve anything. The callback slot comes from cbSem,
		// NOT the turn semaphore (see above): a tap is dispatched
		// even when every turn slot is held.
		//
		// The passes exist because the loop used to iterate a
		// batch sequentially: a message earlier in the same batch
		// blocked the loop on sem before a callback later in that
		// batch was reached, so a tap could still wait behind a
		// message dispatch while all turn slots were held (up to
		// the 90s approval window — a same-batch tap could still
		// expire). Dispatching every callback before any message
		// closes that ordering hole; the message pass below can
		// block on sem without delaying a tap.
		dispatchCallback := func(upd Update) bool {
			q := upd.CallbackQuery
			// Already finished but still behind the watermark:
			// re-fetched, not new — skip without re-answering.
			if isDecided(upd.UpdateID) {
				return true
			}
			if !g.IsSenderAllowed(q.From) {
				if q.From != nil {
					g.logf("telegram poll: dropped callback query from non-allowlisted user %d", q.From.ID)
				} else {
					g.logf("telegram poll: dropped callback query with no sender")
				}
				markDecided(upd.UpdateID)
				progress++
				return true
			}
			if ctx.Err() != nil {
				return false
			}
			// In-flight dedup (F-A8-2): the offset stays behind
			// a running callback handler, so the next fetch
			// re-delivers it — skip it instead of answering
			// the same tap twice. Not progress: the loop must
			// still wait for this handler to finish.
			if !markInFlight(upd.UpdateID) {
				return true
			}
			select {
			case cbSem <- struct{}{}:
			case <-ctx.Done():
				unmarkInFlight(upd.UpdateID)
				return false
			}
			handlers.Add(1)
			go handleCallback(*q, upd.UpdateID)
			// No markDecided here: the update is confirmed
			// only when handleCallback completes (its defer).
			progress++
			return true
		}

		// Pass 2 — messages, in batch order. A message with no
		// text and no photo is skipped (decided: there is nothing
		// to deliver); a message WITH a photo is answered
		// with the honest cannot-see reply (F-A17-9, see
		// handlePhoto), never silently dropped and never run as a
		// turn on its caption. Anything else needs a turn slot,
		// so this pass is the one that blocks when all slots are
		// held. Blocking here is safe now: every callback in the
		// batch is already dispatched, and the offset still sits
		// behind any undispatched or in-flight message (see
		// markDecided), so a crash or a shutdown mid-pass
		// re-delivers the rest.
		dispatchMessage := func(upd Update) bool {
			// Already finished but still behind the watermark:
			// re-fetched, not new — skip without re-running the
			// turn (a fast turn behind a slow one would
			// otherwise re-run on every poll cycle).
			if isDecided(upd.UpdateID) {
				return true
			}
			if upd.Message == nil {
				markDecided(upd.UpdateID)
				progress++
				return true
			}
			// A photo takes precedence over the text turn: a
			// photo message's caption lives in "caption", not
			// "text", so Text is empty for a captioned photo —
			// and a photo WITH text still shows an image the
			// model may not see, so answering the text while
			// ignoring the photo would mislead. handlePhoto
			// decides: a vision-capable model gets the photo
			// (caption as the text), anything else gets the
			// honest Bengali cannot-see reply. Non-photo media
			// (F-A18-9) is the same: a voice note, video,
			// document or sticker the model never received must
			// be answered honestly, never run as a turn on its
			// (empty) text and never dropped silently; a shared
			// location/venue is stored as consented origin and
			// acked instead. Both branches below run after the
			// allowlist/sender checks, so a stranger's media
			// gets no reply.
			hasPhoto := upd.Message.HasPhoto()
			mediaKind := upd.Message.MediaKind()
			if strings.TrimSpace(upd.Message.Text) == "" && !hasPhoto && mediaKind == "" {
				markDecided(upd.UpdateID)
				progress++
				return true
			}
			// Sender authorisation: drop messages from chats outside
			// the allowlist before the handler (and the agent, and
			// its tools) ever sees them. The drop is logged (when a
			// logger is set) with the chat ID, so an operator who
			// has not allowlisted themselves yet can find their
			// chat ID in the daemon log and add it to
			// telegram_allowed_chats. The text is never logged.
			if !g.IsChatAllowed(upd.Message.Chat.ID) {
				g.logf("telegram poll: dropped message from non-allowlisted chat %d (add it to telegram_allowed_chats to allow it)", upd.Message.Chat.ID)
				markDecided(upd.UpdateID)
				progress++
				return true
			}
			// Sender check (P1-O4): the chat being allowlisted is
			// not enough — the SENDER must be allowlisted too. In
			// a group chat this stops non-allowlisted members
			// driving the bot through the group's allowlisting;
			// a message with no sender is dropped outright.
			if !g.IsSenderAllowed(upd.Message.From) {
				if upd.Message.From != nil {
					g.logf("telegram poll: dropped message from non-allowlisted user %d in chat %d", upd.Message.From.ID, upd.Message.Chat.ID)
				} else {
					g.logf("telegram poll: dropped message with no sender in chat %d", upd.Message.Chat.ID)
				}
				markDecided(upd.UpdateID)
				progress++
				return true
			}
			// Debounce (owner order 2026-12-14, debounce.go): a
			// photo, any media, or a command flushes this
			// (chat,sender)'s pending text first, so the pending
			// turn is stamped ahead of it and nothing is dropped
			// or reordered; the photo/media/command itself is
			// never merged into the text buffer. Plain text
			// buffers below, after the media branches.
			debKey := debounceKey{chatID: upd.Message.Chat.ID, senderID: upd.Message.From.ID}
			if hasPhoto || mediaKind != "" || isBusyExemptCommand(upd.Message.Text) {
				deb.flushKey(debKey)
			}
			// Photo (F-A17-9): handlePhoto decides — a vision
			// turn when the chat's model can see images, the
			// honest Bengali cannot-see reply otherwise. The
			// sender is already authorised (above); the reply
			// goes through the same in-flight/sem discipline as
			// a turn, so a crash mid-reply re-delivers the photo
			// instead of confirming and losing it.
			if hasPhoto {
				if !markInFlight(upd.UpdateID) {
					return true
				}
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					unmarkInFlight(upd.UpdateID)
					return false
				}
				handlers.Add(1)
				// F15: stamp like a text dispatch (busy snapshot +
				// FIFO ticket, after the debounce flush above and
				// the semaphore slot): the photo turn/reply queues
				// in receive order, so a following text cannot
				// overtake it while the download runs and a
				// preceding location is stored before its turn
				// injects the origin.
				g.stampDispatch(upd.UpdateID, upd.Message.Chat.ID)
				go handlePhoto(upd)
				progress++
				return true
			}
			// Non-photo media (F-A18-9): answer honestly instead
			// of running a turn. The sender is already
			// authorised (above); the reply goes through the same
			// in-flight/sem discipline as a turn, so a crash
			// mid-reply re-delivers the media instead of
			// confirming and losing it. A media message WITH
			// text still takes this branch — answering the text
			// while ignoring the attachment would mislead, as
			// with a photo.
			if mediaKind != "" {
				if !markInFlight(upd.UpdateID) {
					return true
				}
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					unmarkInFlight(upd.UpdateID)
					return false
				}
				handlers.Add(1)
				// F15: stamp every media kind like a text dispatch
				// (busy snapshot + FIFO ticket, after the debounce
				// flush above and the semaphore slot, as location
				// ciflake1352 and document P2-1 already did): the
				// store+ack / transcript turn / honest reply queues
				// in receive order against same-chat text and
				// photo, and a following text cannot overtake a
				// voice note while it transcribes.
				g.stampDispatch(upd.UpdateID, upd.Message.Chat.ID)
				// Voice/audio with speech_to_text enabled
				// (owner order 2026-12-11) transcribes into a
				// turn; a document (owner order 2026-12-14)
				// extracts into a turn or an honest
				// unsupported-type reply; every other kind —
				// and voice/audio while the toggle is off —
				// keeps the honest cannot-process reply with
				// zero requests.
				if mediaKind == "location" || mediaKind == "venue" {
					// A shared location is consent, not content:
					// stored per (chat, sender) with expiry and acked, never
					// a turn (telegram_location.go). The FIFO
					// ticket (stamped above, ciflake1352) orders
					// the store+ack ahead of the following text
					// turn, whose origin injection must see the
					// share.
					go handleLocation(upd)
				} else if (mediaKind == "voice" || mediaKind == "audio") && g.speechToTextEnabled() {
					go handleVoice(upd, mediaKind)
				} else if mediaKind == "document" {
					// Stamped above (fix round 1 P2-1): the
					// document turn (or its honest reply) can
					// neither overtake the flushed text nor ack
					// against a newer turn's busy state.
					go handleDocument(upd)
				} else {
					go handleMedia(upd, mediaKind)
				}
				progress++
				return true
			}
			if ctx.Err() != nil {
				return false
			}
			// Debounce buffer (owner order 2026-12-14): plain
			// text coalesces over the quiet window into one
			// turn. Commands already flushed + bypass above; a
			// typed answer to a pending question bypasses too
			// (merging would corrupt the answer). The part is
			// claimed in-flight before buffering, so re-fetches
			// during the window dedupe instead of double-
			// buffering, and it stays undecided until the merged
			// turn completes. No semaphore slot is held while
			// buffering — the flush takes one for the merged
			// turn. A refused add (disabled/closed) falls
			// through to immediate dispatch below.
			if deb.enabled() && !isBusyExemptCommand(upd.Message.Text) && !g.questionPendingFor(upd.Message.Chat.ID) {
				if !markInFlight(upd.UpdateID) {
					return true
				}
				if deb.add(debKey, upd) {
					progress++
					return true
				}
				unmarkInFlight(upd.UpdateID)
			}
			// In-flight dedup (F-A8-2): the offset stays behind
			// a running turn, so the next fetch re-delivers it
			// — skip it instead of running the same turn twice
			// concurrently. Not progress: the loop must still
			// wait for this handler to finish.
			if !markInFlight(upd.UpdateID) {
				return true
			}
			// Acquire a handler slot (or stop if cancelled) before
			// dispatching, so the number of in-flight handlers is
			// bounded even under an update flood.
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				unmarkInFlight(upd.UpdateID)
				return false
			}
			// Busy-input snapshot + FIFO ticket (see
			// stampDispatch): record which run, if any, this
			// update arrived during, and the ticket that orders
			// its turn behind earlier updates from this chat.
			// The handler reads the stamp instead of looking
			// the state up live, so a late-starting handler
			// cannot ack against a newer turn's fresh state or
			// take the lock ahead of an earlier update. Taken
			// HERE, after the in-flight claim and the semaphore
			// acquisition — a re-fetched in-flight update (or a
			// dispatch aborted at the semaphore by ctx
			// cancellation) never spawns a handle, and a ticket
			// taken for it would never be released, stalling
			// the queue behind a handle that does not exist.
			g.stampDispatch(upd.UpdateID, upd.Message.Chat.ID)
			go handle(upd, g.trackTurn())
			// No markDecided here: the update is confirmed only
			// when handle completes (its defer, F-A8-2).
			progress++
			return true
		}

		for _, upd := range updates {
			if upd.CallbackQuery == nil {
				continue
			}
			if !dispatchCallback(upd) {
				return nil
			}
		}
		for _, upd := range updates {
			if upd.CallbackQuery != nil {
				continue
			}
			if !dispatchMessage(upd) {
				return nil
			}
		}

		// No-progress wait (F-A8-2): every update in this batch
		// was already in-flight, so the next fetch would return
		// the same updates immediately and the loop would spin.
		// Wait for a handler to complete (waking promptly on
		// the completion signal) or up to 1s, whichever comes
		// first, before polling again. A handler that blocks
		// forever holds the watermark behind it — that is the
		// at-least-once semantics — but it costs at most one
		// extra getUpdates per second, and later updates are
		// still fetched and dispatched on each cycle.
		if len(updates) > 0 && progress == 0 {
			select {
			case <-completed:
			case <-time.After(time.Second):
			case <-ctx.Done():
				return nil
			}
		}
	}
}

// Poll loops on GetUpdates until ctx is cancelled, delivering each
// incoming message with non-empty text to handler and sending the
// handler's reply back to the same chat. A photo message from a
// chat whose model has no vision support is answered with the
// cannot-see reply, a non-photo media message (sticker, voice,
// video, document) with its cannot-process reply, and a shared
// location/venue stored as the chat's consented origin with an
// ack, inside PollStream; none reaches the handler. But a photo from a
// vision-capable chat DOES reach PollStream's handler with its
// image — and Poll's handler is text-only, so Poll FAILS CLOSED on
// it: the turn is rejected with CannotSeeImagesMessage and the
// handler is never called, rather than running a caption-only turn
// (F-V1: the model would answer about an image it never saw).
// Poll is therefore a text-only API — use PollStream + TurnFunc
// for image turns. It is a thin wrapper over PollStream: the
// handler receives no progress events and no footer is appended
// (stats nil). All PollStream semantics apply — backoff on
// transient GetUpdates errors, fatal 401/403/409, allowlist,
// per-chat ordering, panic recovery, and nil on ctx cancellation.
func (g *TelegramGateway) Poll(ctx context.Context, handler func(ctx context.Context, chatID int64, text string) (string, error)) error {
	if handler == nil {
		return errors.New("messaging: telegram Poll: handler must not be nil")
	}
	return g.PollStream(ctx, func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		if len(images) > 0 {
			// F-V1: Poll's handler cannot receive images, so
			// never run a caption-only turn. Reaching here
			// with images means vision IS supported (a
			// non-vision photo is answered inside
			// PollStream before the handler is reached), so
			// this reply is about Poll's limitation, not the
			// model's — but it is the one honest reply for a
			// photo the caller cannot see, and the guard is
			// unreachable for callers that use PollStream.
			return CannotSeeImagesMessage, nil, nil
		}
		reply, err := handler(ctx, chatID, text)
		return reply, nil, err
	})
}
