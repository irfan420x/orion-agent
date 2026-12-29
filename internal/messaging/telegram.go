// Package messaging provides Orion's messaging channels.
//
// Telegram is the primary remote messaging channel; Discord is an
// opt-in second channel (M-E1, off by default — see discord.go).
// There is deliberately no WhatsApp / Baileys support in this
// package.
//
// The Telegram gateway talks to the Bot API over plain HTTP with no
// external dependencies, so it can be tested against an httptest server
// by overriding the base URL (see WithBaseURL / SetDefaultBaseURL).
package messaging

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/inbox"
	"github.com/irfan/orion/internal/origin"
)

// DefaultBaseURL is the Telegram Bot API endpoint. It is read by
// NewTelegramGateway and may be changed with SetDefaultBaseURL —
// typically by tests pointing gateways at a fake server, or embedders
// that need a proxy. The value lives in an atomic.Value so a
// concurrent SetDefaultBaseURL and NewTelegramGateway can never race;
// production code should leave it alone.
var defaultBaseURL atomic.Value // string

func init() {
	defaultBaseURL.Store("https://api.telegram.org")
}

// DefaultBaseURLValue returns the current default Bot API base URL.
func DefaultBaseURLValue() string {
	if v, ok := defaultBaseURL.Load().(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimRight(strings.TrimSpace(v), "/")
	}
	return "https://api.telegram.org"
}

// SetDefaultBaseURL changes the default Bot API base URL used by
// gateways created without an explicit WithBaseURL option. It is safe
// for concurrent use with NewTelegramGateway. An empty value resets
// the default to https://api.telegram.org.
func SetDefaultBaseURL(baseURL string) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.telegram.org"
	}
	defaultBaseURL.Store(baseURL)
}

// MaxMessageLength is Telegram's per-message text limit. Longer texts are
// split into multiple messages by SendMessage.
const MaxMessageLength = 4096

// defaultHTTPTimeout bounds a single non-poll Bot API request (sendMessage,
// getMe, ...). Telegram answers those in ~1s, so 35s is generous; it is
// NOT the poll deadline — getUpdates has its own client and deadline
// below, because the two wait on different clocks.
const defaultHTTPTimeout = 35 * time.Second

// pollHTTPTimeout bounds one getUpdates long poll: the 30s server window
// plus 15s of grace (talon: 30s window + 15s grace; OpenClaw ships the
// same 45s getUpdates guard, arrived at independently). The old 35s
// deadline left only 5s of slack — the cc-connect flush-timeout trap in
// miniature: a slow-but-healthy response arriving at 31–35s was killed
// by the client and misread as a dead connection. The deadline, not the
// window, is the detection instrument: the window stays at 30s.
const pollHTTPTimeout = 45 * time.Second

// pollRebuildAfterTimeouts is the number of CONSECUTIVE getUpdates
// timeouts after which the poll transport is rebuilt with a fresh dialer.
// NOVEL COMPOSITION — no upstream project ships this N: it is reasoned,
// not upstream-validated. The live incident (2026-11-15 01:28–01:36) ran
// 26 failed attempts at ~35s each before self-recovering on a fresh dial;
// N=3 cuts that black hole by an order of magnitude, and talon's
// auto-retry uses 3 attempts. Three 45s attempts is ~135s of continuous
// failure, far past any transient blip.
const pollRebuildAfterTimeouts = 3

// pollWatchdogInterval is the backstop: if this long passes with no
// completed poll (success or empty result), the poll transport is rebuilt
// even if the consecutive-timeout count did not trip — e.g. attempts
// failing fast. 120s is OpenClaw's shipped watchdog number (default
// 120,000ms); it is 4x the 30s window. Note the ordering with N=3: with
// a 45s per-attempt deadline the N=3 path takes ~135s + backoff
// (~138s), while the watchdog is only checked at the top of the poll
// loop, so its first due opportunity is ~142s — N=3 fires FIRST in a
// pure slow-timeout black hole (live-measured 2m18.2s, reason "3
// consecutive getUpdates timeouts"). The watchdog is the backstop for
// NON-consecutive-timeout stalls: polls that neither complete nor time
// out three times in a row. The rebuild is the same either way, and
// N=3 is what bounds fast-timeout storms (failures that return in
// milliseconds, where 120s of wall clock could hold dozens of
// attempts).
const pollWatchdogInterval = 120 * time.Second

// getUpdatesTimeout is the long-poll timeout requested from Telegram.
const getUpdatesTimeout = 30

// allowedUpdates is the update-type filter Orion subscribes to
// (F-A16-2). Telegram persists allowed_updates server-side per bot:
// the rc8 incident was a stale persisted filter of ["message"],
// which meant Telegram never delivered callback_query and every
// approval button silently died. Sending this filter on the first
// successful getUpdates resets any such stale filter, so the bot
// both receives taps and keeps receiving them. Only "message" and
// "callback_query" are needed — Orion handles nothing else.
var allowedUpdates = []string{"message", "callback_query"}

// TelegramGateway is a client for the Telegram Bot API.
//
// It is safe for concurrent use: the getUpdates offset is guarded by a
// mutex. A gateway is created with NewTelegramGateway; the token is never
// logged.
//
// Sender authorisation: Poll drops messages from any chat that is
// neither allowlisted (WithAllowedChats) nor the owner's private
// chat (WithOwnerID) before the handler runs — and with no allowlist
// and no owner it drops every chat (fail-closed, P0 #9; the only
// exception is the explicit time-boxed allow-all opt-in). Anyone who
// discovers the bot username could otherwise drive the OS agent,
// including its shell tool.
//
// The allowlist is ALSO the sender allowlist (P1-O4): a message is
// accepted only when its SENDER's user ID is allowlisted, not merely
// when its chat is. In a private chat the chat ID equals the user
// ID, so existing single-user configs behave exactly as before. In
// a group chat, only allowlisted members may drive the bot — other
// members' messages are dropped even though the group itself is
// allowlisted. A message with no sender (channel posts, anonymous
// admins) is dropped: there is nobody to authorise. See
// IsSenderAllowed; IsChatAllowed runs first.
type TelegramGateway struct {
	token   string
	baseURL string
	client  *http.Client
	// pollClient is getUpdates' OWN http.Client, separate from the
	// send/message client (spool, PTB): the poll waits 30s by design
	// while every other call should answer in ~1s, so sharing one
	// pool lets a dead poll connection poison sends and vice versa.
	// Its transport is pinned to HTTP/1.1 (see newPollTransport):
	// over HTTP/2 every call multiplexes onto one shared connection
	// that stays pooled after a timeout, while over HTTP/1.1 a
	// timed-out call closes its connection and the next attempt
	// dials fresh. Only call() routes getUpdates here; every other
	// method uses client.
	pollClient *http.Client
	// pollTimeout is the per-attempt getUpdates deadline (default
	// pollHTTPTimeout). A field, not a constant read, so tests can
	// shrink it without waiting out a real 45s deadline.
	pollTimeout time.Duration
	// rateLimitSleep waits out a 429 retry_after. Nil means a real
	// context-cancellable timer; tests substitute a recorder so a
	// 45s flood wait can be asserted without sleeping it. It guards
	// both the send-path retry in call and the poll loop's backoff
	// wait, so both waits share one seam and one cancellation rule.
	rateLimitSleep func(ctx context.Context, d time.Duration) error
	// pollWatchdogInterval is this gateway's watchdog (default
	// pollWatchdogInterval). A field so tests can shrink it.
	pollWatchdogInterval time.Duration
	// pollStateMu guards the poll-health fields below. Lock order:
	// fetchMu (outer) -> pollStateMu (inner); never the reverse.
	// PollHealth takes only pollStateMu.
	pollStateMu sync.Mutex
	// lastPollCompletedAt is when a getUpdates fetch last succeeded
	// (empty result counts). Zero until the first success.
	lastPollCompletedAt time.Time
	// pollLoopStartedAt is when PollStream started (zero when it
	// never ran). It is the watchdog baseline before the first
	// completed poll.
	pollLoopStartedAt time.Time
	// lastPollRebuildAt is when the poll transport was last rebuilt.
	// It also resets the watchdog baseline: a rebuild is the
	// recovery action, so the watchdog must not fire again
	// immediately after one.
	lastPollRebuildAt time.Time
	// pollRebuilds counts transport rebuilds over this gateway's life.
	pollRebuilds int
	// pollConsecutiveTimeouts counts back-to-back getUpdates
	// TIMEOUT-class failures (see isTimeoutError). Any success — or
	// any non-timeout transient error, which proves the connection
	// answered — resets it. It is the N in pollRebuildAfterTimeouts.
	pollConsecutiveTimeouts int
	// pollInBackoff is true while PollStream sleeps between attempts
	// after a transient failure. pollRebuilding is true while a
	// rebuild is swapping the transport. Both feed PollHealth: a
	// poller in either state must NOT report healthy.
	pollInBackoff  bool
	pollRebuilding bool
	offset         int64
	mu             sync.Mutex
	// offsetPath, when set by WithOffsetPersistence, is the
	// data-dir file the decided watermark is persisted to on
	// every advance and reloaded from at construction, so a
	// restart resumes past decided updates instead of replaying
	// them (the /restart double-restart, live 2026-12-12: the
	// offset was in-memory only, exit-42 raced the confirming
	// getUpdates, Telegram re-delivered the /restart update to
	// the new process, and it restarted again). offsetPersistMu
	// serialises the file writes; offsetPersisted is the last
	// value known durable, so a stale concurrent advance can
	// never write the file backwards. offsetPersistFailed makes
	// the persist-failure log fire once per outage, not per
	// advance. offsetLoadErr records a corrupt/unreadable state
	// file at construction (offset starts at 0, replay-safe);
	// PollStream logs it at start, when a logger is installed.
	offsetPath          string
	offsetPersistMu     sync.Mutex
	offsetPersisted     int64
	offsetPersistFailed bool
	// offsetPersistDirty records that the last persist failed, so
	// the next advance retries even when neither the watermark
	// nor the decided-ahead set changed since.
	offsetPersistDirty bool
	offsetLoadErr      error
	// inboxDir, when set by WithInboxPersistence, is the data dir
	// the owner-message inbox (multitask S2) lives under:
	// <data_dir>/chats/<chat>/inbox.json (internal/inbox). Empty
	// disables queue persistence — the queue still runs through the
	// per-chat lock, but nothing survives a crash.
	inboxDir string
	// detachAfter, when >0 (WithDetachAfter), is the S9-1 detach
	// window: a main turn still running after this is acknowledged
	// as background work and the surface handler returns at once;
	// the turn keeps its per-chat lock and delivers its result to
	// the same chat when it finishes (see detach.go).
	detachAfter time.Duration
	// detachAcked dedupes the detach ack per (chat, update) so a
	// redelivered update can never ack twice. Bounded (F14):
	// confirmed keys are evicted, hard cap as backstop — see
	// detachAckSet in detach.go.
	detachAcked detachAckSet
	// bgNoticeSeen: chats that already got the background
	// notice this session (Irfan 2026-12-29: once at session
	// start, not every message).
	bgNoticeMu   sync.Mutex
	bgNoticeSeen map[int64]bool
	// turnJobsRecovered guards S9-5 recovery to once per process.
	turnJobsRecovered atomic.Bool
	// turnMu guards turnCount/turnIdle: the in-flight turn-work
	// tracker WaitTurns joins at shutdown (pollerlock855). Turn
	// handlers are deliberately NOT joined by PollStream itself
	// (prompt return on cancel), but their tails write state
	// (offset/inbox/turn-job persistence) after the app-level
	// Drain unregisters the turn, so shutdown needs a bounded
	// join of the whole handle, not just the handler.
	turnMu    sync.Mutex
	turnCount int
	turnIdle  chan struct{}
	// debounceWindow, when >0 (WithMessageDebounce; production
	// wirings pass MessageDebounceFromEnv(), default 2s), is the
	// quiet window rapid plain-text messages from one
	// (chat,sender) coalesce over into a single turn (see
	// debounce.go). Zero disables: immediate dispatch, as
	// before. Set at construction; never mutated while polling.
	debounceWindow time.Duration
	// offsetAhead is the persisted decided-ahead set: update ids
	// already decided but still behind an earlier in-flight
	// update, so the watermark cannot pass them yet. It persists
	// alongside the watermark (lines after the first in
	// OffsetStateFileName) and seeds PollStream's decided set on
	// the next start, so a /restart confirmed behind a slow turn
	// still cannot replay. Entries leave only when the watermark
	// passes them. Guarded by offsetPersistMu.
	offsetAhead map[int64]bool
	// pollConfirm is the running PollStream's markDecided,
	// installed for the loop's lifetime so ConfirmCurrentUpdate
	// (the /restart path) can decide+persist its own update
	// before triggering the restart. Guarded by mu.
	pollConfirm func(id int64) error
	// updatesFilterSent records whether a getUpdates call has
	// already carried allowedUpdates (F-A16-2). It is set only
	// after a fetch SUCCEEDS: a failed fetch may never have
	// reached Telegram, so the next fetch retries the filter
	// instead of assuming it landed. It is read and written only
	// inside fetchUpdatesLocked, whose callers all hold fetchMu,
	// so no separate lock is needed. One gateway sends the filter
	// once per lifetime — a gateway is built once per daemon
	// start, so that is once per startup.
	updatesFilterSent bool
	// fetchMu serialises getUpdates fetches. The offset alone is not
	// enough: two concurrent fetches could both read the same
	// offset before either advanced it, and Telegram would return
	// the same updates to both. One poller at a time also matches
	// the Bot API's own rule (409 Conflict when a second
	// getUpdates is in flight). GetUpdates holds it across the
	// fetch and the offset advance (one atomic step); PollStream
	// holds it only for the fetch and confirms per dispatched
	// update afterwards (F-A7-P2-3) — production runs a single
	// poller, so no second fetcher can observe the un-advanced
	// offset mid-batch.
	fetchMu sync.Mutex
	// allowedChats is nil/empty when no allowlist is set. That is
	// FAIL-CLOSED (P0 #9): only the owner (ownerID, when set) and
	// the explicit time-boxed allow-all opt-in pass; every other
	// chat is refused. An empty allowlist must never silently mean
	// "everyone" at the enforcement point, even if a caller forgets
	// the startup CheckTelegramAllowlist guard.
	allowedChats map[int64]bool
	// ownerID is the resolved owner user ID (WithOwnerID; see
	// ResolveOwnerID): explicit telegram_owner_id when configured,
	// else the first positive telegram_allowed_chats entry. 0 means
	// no owner. The owner always passes IsChatAllowed (their
	// private chat ID equals their user ID) and IsSenderAllowed,
	// even when the allowlist is empty or does not list them.
	ownerID int64
	// allowAll is set by WithAllowAll when the operator explicitly
	// opted into allowing every chat (P2-O5). With no allowlist the
	// opt-in allows all chats — but only inside allowAllWindow from
	// allowAllSince (daemon start); IsChatAllowed is the only
	// enforcement point. allowAllExpiredLogged makes the expiry log
	// line fire once, not on every dropped message.
	// allowAllStatePath, when set by WithAllowAllPersisted, is the
	// data-dir file holding the window's deadline (F-A17-4): the
	// deadline survives restarts, so a restart resumes the recorded
	// window instead of opening a fresh one.
	allowAll              bool
	allowAllSince         time.Time
	allowAllWindow        time.Duration
	allowAllExpiredLogged bool
	allowAllStatePath     string
	// callbackHandler, when set via SetCallbackHandler, receives
	// callback-query updates (inline-keyboard taps). It is invoked
	// outside any per-chat lock (see CallbackHandler).
	callbackHandler CallbackHandler
	// modelInfo, when set via WithModelInfo, reports the chat's
	// current (provider, model) for vision decisions: a photo is
	// downloaded and run as a turn only when SupportsVision says
	// that pair can see images. Nil (the default, e.g. in tests
	// that never set it) means "unknown": vision is treated as
	// unsupported and the photo gets the honest Bengali
	// cannot-see reply — fail closed, never pretend.
	modelInfo func(chatID int64) (provider, model string)
	// router, when installed via InstallCallbackRouter, dispatches
	// taps by callback_data prefix to the tool that owns the
	// prefix (framework-registered tools) and falls back to the
	// approval handler for anything else. It is the installed
	// callbackHandler's implementation; created on demand.
	router *callbackRouter
	// callbackRouterInstalled records that InstallCallbackRouter
	// installed the router dispatch (F-A20-6): a second install
	// is a no-op instead of a silent replacement, and a
	// pre-installed different handler fails loudly.
	callbackRouterInstalled bool
	// replyChain holds the typed-reply interceptors PollStream
	// consults before the per-chat lock (a reply that answers a
	// pending question must not wait on the lock the asking turn
	// holds). Created on demand.
	replyChain *replyChain
	// questions is the pending-question registry installed by
	// SetQuestionRegistry (nil when none): the busy-input
	// interrupt path cancels a pending question through it, so
	// an interrupted run never leaves a live-looking question
	// card behind. Guarded by mu, like the other installed
	// hooks below.
	questions *QuestionRegistry
	// busyModeHook, when set via SetBusyModeFor, reads a chat's
	// busy-input mode (nil = interrupt for every chat).
	// planPendingHook, when set via SetPlanPendingFor, reports
	// whether a plan decision is pending for a chat (nil =
	// never pending). steerHook, when set via SetSteerFor,
	// offers a message to a chat's running turn (nil = never
	// accepted). steerLeftoversHook, when set via
	// SetSteerLeftoversFor, collects a chat's unconsumed
	// steered messages after a turn returns (nil = none).
	// All four are installed before PollStream starts and never
	// race polling; each accessor copies the hook under mu and
	// calls it without holding mu. Guarded by mu.
	busyModeHook       func(chatID int64) BusyMode
	accessCardHook     func(ctx context.Context, chatID, senderID int64) error
	planPendingHook    func(chatID int64) bool
	steerHook          func(chatID int64, text string, updateID int64) (accepted bool)
	steerLeftoversHook func(chatID int64) []core.SteeredMessage
	// inboxHook, when set via SetInboxFor, maps a chat to its
	// persisted owner-message inbox (S2 queue). nil (or a nil
	// return) disables persistence. Guarded by mu.
	inboxHook func(chatID int64) *inbox.Store
	// busy tracks the running turn's busy state per chat (see
	// busy.go): registered after the per-chat lock, removed
	// when the turn's handler finishes. Guarded by busyMu.
	busyMu sync.Mutex
	busy   map[int64]*busyState
	// busyStamps snapshots, at dispatch time, which busy state
	// an update arrived during and which FIFO ticket orders its
	// turn (see stampDispatch): the poll loop dispatches in
	// batch order, but a handler goroutine can start late —
	// after the run it arrived during ended and the next turn
	// registered — and a lookup at handler time would then ack
	// against the wrong (fresh) state, producing a spurious
	// second ack, or take the per-chat lock ahead of an earlier
	// update. The stamp pins the arrival-time state and the
	// dispatch order; the ack is still coalesced per state (see
	// sendBusyAck). Keyed by update id (never reused); entries
	// are deleted when the handler reads them, and a dispatch
	// that never spawns a handler (ctx cancelled at the
	// semaphore) leaves at most one stale entry behind.
	// Guarded by stampMu.
	stampMu    sync.Mutex
	busyStamps map[int64]dispatchStamp
	// tickets holds one FIFO ticket queue per chat (see
	// ticketQueue in busy.go): queued text turns run in
	// dispatch order, not in goroutine-scheduling order.
	// Guarded by ticketMu.
	ticketMu sync.Mutex
	tickets  map[int64]*ticketQueue
	// logger, when set via WithLogger, receives polling-health notes:
	// transient getUpdates failures and the recovery after them. It is
	// nil by default (silent). Only redacted errors are ever passed
	// to it — call() wraps every token-bearing error — so the token
	// can never appear in a log line. Fatal poll errors are NOT
	// logged here; PollStream returns them to the caller.
	logger func(format string, args ...any)
	// sttCfg holds the resolved speech_to_text config (see
	// WithSpeechToText in speech_to_text.go). Disabled — the
	// default, including when no option was ever passed — keeps
	// voice notes on the cannot-process path with zero
	// transcription requests. sttClient, when set, overrides
	// the transcription HTTP client (tests).
	sttCfg    config.STTSettings
	sttClient *http.Client
	// voiceReplyHook / voiceSynthHook (M-J2, see voice_reply.go):
	// the per-chat /voice preference and the synthesizer a
	// voice-origin turn's reply is spoken through. Both nil —
	// the default, and the cmd/orion turn-only entrypoint —
	// means text replies only. Installed before PollStream
	// starts; guarded by mu like the busy hooks.
	voiceReplyHook        func(chatID int64) bool
	voiceSynthHook        VoiceSynthesizer
	voiceSynthEnabledHook func() bool
	// mediaCfg holds the resolved media-delivery config (see
	// WithMediaDelivery in media.go). When Enabled is false —
	// including when no option was ever passed — deliverMedia is a
	// no-op and MEDIA: tags stay as visible text.
	mediaCfg config.MediaDeliveryConfig
	// mediaAllow holds the resolved allowlist directories (see
	// resolveMediaAllowDirs). Empty means no explicit allowlist:
	// confinement is then mode-shaped (default: file-tool roots;
	// full: anywhere). A non-empty list restricts delivery to
	// exactly those dirs in both modes.
	mediaAllow []string
	// mediaMode is the owner's access mode for MEDIA: delivery
	// (WithMediaDelivery). Zero value is default (fail-closed).
	mediaMode accessmode.Mode
	// origins is the consented-location store (see
	// telegram_location.go): shared locations per chat, memory
	// only, expiring. WithOriginStore installs the App's shared
	// store; nil means the gateway-local default is created on
	// first use. Guarded by mu.
	origins *origin.Store
}

// Gateway is an alias for TelegramGateway.
type Gateway = TelegramGateway

// GatewayOption configures a TelegramGateway at construction time.
type GatewayOption func(*TelegramGateway)

// TelegramGatewayOption is an alias for GatewayOption.
type TelegramGatewayOption = GatewayOption

// WithBaseURL overrides the Bot API base URL (default
// https://api.telegram.org). Primarily for tests pointing at a fake
// Telegram server. A trailing slash is stripped.
func WithBaseURL(baseURL string) GatewayOption {
	return func(g *TelegramGateway) {
		if strings.TrimSpace(baseURL) != "" {
			g.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
		}
	}
}

// WithHTTPClient overrides the HTTP client used for non-poll Bot API
// requests (sendMessage, getMe, ...). If nil, the option is ignored and
// the default client is kept. It does NOT touch the getUpdates poll
// client: the poll has its own client with its own HTTP/1.1-only
// transport and 45s deadline (see pollClient), and sharing one client
// for both is exactly the pooled-connection failure this split fixes.
func WithHTTPClient(client *http.Client) GatewayOption {
	return func(g *TelegramGateway) {
		if client != nil {
			g.client = client
		}
	}
}

// WithLogger sets the polling-health logger: transient getUpdates
// failures (with the backoff about to be waited) and the recovery
// once polling succeeds again. A nil logger is ignored and the
// gateway stays silent. The logger must never receive an unredacted
// error; PollStream only passes it errors that call() already
// redacted, so the bot token can never leak into a log line.
func WithLogger(logf func(format string, args ...any)) GatewayOption {
	return func(g *TelegramGateway) {
		if logf != nil {
			g.logger = logf
		}
	}
}

// WithModelInfo installs the per-chat (provider, model) lookup the
// gateway uses for vision decisions (see modelInfo): a photo is
// downloaded and run as a turn only when SupportsVision says that
// pair can see images. The daemon wires this to
// App.ModelInfoForChat, so a /model switch in one chat decides
// vision for that chat only. A nil lookup is ignored and the
// gateway keeps treating vision as unsupported.
func WithModelInfo(fn func(chatID int64) (provider, model string)) GatewayOption {
	return func(g *TelegramGateway) {
		if fn != nil {
			g.modelInfo = fn
		}
	}
}

// WithPollWatchdogInterval overrides the poll watchdog interval
// (default pollWatchdogInterval, 120s): how long without a completed
// getUpdates before the poll transport is rebuilt. The daemon wires
// ORION_POLL_WATCHDOG_MS here for operator tuning and live stall
// proofs; a non-positive value keeps the default.
func WithPollWatchdogInterval(d time.Duration) GatewayOption {
	return func(g *TelegramGateway) {
		if d > 0 {
			g.pollWatchdogInterval = d
		}
	}
}

// logf reports a polling-health note when a logger is set; it is a
// no-op otherwise.
func (g *TelegramGateway) logf(format string, args ...any) {
	if g == nil || g.logger == nil {
		return
	}
	g.logger(format, args...)
}

// sendFinalReply sends a user-visible final reply (the turn's
// answer, an apology, or an honest cannot-process note) and
// returns its delivery outcome (F13: delivered / partial /
// failed / unknown with sent-parts accounting), logging any
// unconfirmed outcome with the chat id — never the message
// content. There is deliberately no retry here: SendMessage has
// no idempotency key and splits long text into chunks, so a
// blind re-send could duplicate chunks that already landed;
// rate-limit handling belongs in the send path itself, and an
// unconfirmed final is kept durably by the caller's
// finalDelivery tracker for recovery. A failed send still never
// fails the turn or polling.
func (g *TelegramGateway) sendFinalReply(ctx context.Context, chatID int64, what, text string) deliveryResult {
	return g.sendFinalReplyParts(ctx, chatID, what, text, nil)
}

// sendFinalReplyParts is sendFinalReply with a sent-parts
// accounting hook, run after each confirmed chunk.
func (g *TelegramGateway) sendFinalReplyParts(ctx context.Context, chatID int64, what, text string, onConfirmed func(sent int) error) deliveryResult {
	res := g.sendTextPartsMode(ctx, chatID, text, 0, onConfirmed, true)
	if !res.confirmed() {
		g.logf("telegram poll: %s to chat %d %s (%d/%d parts confirmed): %v",
			what, chatID, res.Outcome, res.SentParts, res.TotalParts, res.Err)
	}
	return res
}

// logReceivedUpdate records one update GetUpdates returned: its id,
// its kind, and the sender/chat ids. Message text and callback data
// are NEVER logged (the text is user/model content; the data holds a
// pending-request id). The line exists so a lost tap is
// diagnosable: if getUpdates returned the callback query, this line
// is in the log and the loss is downstream of the poll; if it is
// absent, the update never reached this poller at all (another
// getUpdates consumer confirmed it server-side, or Telegram never
// delivered it) — no code downstream can fix that, and guessing
// otherwise wastes the next incident.
func (g *TelegramGateway) logReceivedUpdate(upd Update) {
	switch {
	case upd.CallbackQuery != nil:
		from := int64(0)
		if upd.CallbackQuery.From != nil {
			from = upd.CallbackQuery.From.ID
		}
		g.logf("telegram poll: received update %d callback_query id=%s from=%d", upd.UpdateID, upd.CallbackQuery.ID, from)
	case upd.Message != nil:
		from := int64(0)
		if upd.Message.From != nil {
			from = upd.Message.From.ID
		}
		g.logf("telegram poll: received update %d message chat=%d from=%d", upd.UpdateID, upd.Message.Chat.ID, from)
	default:
		g.logf("telegram poll: received update %d (other type, skipped)", upd.UpdateID)
	}
}

// SetCallbackHandler installs the handler for callback-query
// updates (inline-keyboard taps). A nil handler removes it (taps
// are then answered with "not handled" and dropped). Replacing an
// installed handler is a loud error (F-A20-6): a second installer
// would silently re-route every tap. Safe for concurrent use with
// PollStream.
func (g *TelegramGateway) SetCallbackHandler(h CallbackHandler) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if h != nil && g.callbackHandler != nil {
		return fmt.Errorf("messaging: SetCallbackHandler: a callback handler is already installed: refusing to replace it")
	}
	g.callbackHandler = h
	return nil
}

// SetQuestionRegistry installs the pending-question registry the
// gateway consults for ask_user_question: the reply chain's
// question interceptor answers a pending question from a typed
// reply before the per-chat lock, and the callback router routes
// ask: taps through it. A nil registry means "no questions" (the
// interceptor is removed). Call before PollStream starts; it must
// not race polling.
func (g *TelegramGateway) SetQuestionRegistry(q *QuestionRegistry) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.questions = q
	// The registry edits cards through the gateway (see
	// QuestionRegistry.CancelForChat): give it the pointer here,
	// at the same install point, so the two can never drift.
	if q != nil {
		q.mu.Lock()
		q.gw = g
		q.mu.Unlock()
	}
	chain := g.replyChainForLocked()
	if q == nil {
		chain.setQuestion(nil)
		return
	}
	chain.setQuestion(&questionReplyInterceptor{gw: g, questions: q})
}

// callbackHandlerFor returns the installed callback handler, or nil.
func (g *TelegramGateway) callbackHandlerFor() CallbackHandler {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.callbackHandler
}

// NewTelegramGateway creates a TelegramGateway for the given bot token.
// An empty (or whitespace-only) token is an error.
func NewTelegramGateway(token string, opts ...GatewayOption) (*TelegramGateway, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("messaging: telegram token must not be empty")
	}
	baseURL := DefaultBaseURLValue()
	g := &TelegramGateway{
		token:                token,
		baseURL:              baseURL,
		client:               &http.Client{Timeout: defaultHTTPTimeout},
		pollClient:           newPollHTTPClient(),
		pollTimeout:          pollHTTPTimeout,
		pollWatchdogInterval: pollWatchdogInterval,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	if g.client == nil {
		g.client = &http.Client{Timeout: defaultHTTPTimeout}
	}
	if g.pollClient == nil {
		g.pollClient = newPollHTTPClient()
	}
	if g.pollTimeout <= 0 {
		g.pollTimeout = pollHTTPTimeout
	}
	if g.pollWatchdogInterval <= 0 {
		g.pollWatchdogInterval = pollWatchdogInterval
	}
	if g.baseURL == "" {
		g.baseURL = "https://api.telegram.org"
	}
	if err := validateTelegramBaseURL(g.baseURL); err != nil {
		return nil, err
	}
	return g, nil
}

// validateTelegramBaseURL refuses Bot API base shapes that would
// swallow, misdirect or expose the bot token. Every consumer joins
// the endpoint by concatenation (base + "/bot<token>/<method>":
// callOnce, the media upload, the file download), so a query puts
// the token in the query string (logged by proxies; overwritten
// when callOnce sets its own params, leaving a request to "/") and
// a fragment swallows token and method entirely (never sent, the
// bot polls "/" and looks merely deaf). Userinfo spoofs the named
// host (https://api.telegram.org@evil sends the token to evil) and
// its password echoes in *url.Error, which g.redact does not scrub
// (it replaces only the token). An empty hostname (https://:443)
// dials localhost with the token. Plain http to a non-loopback
// host sends the token in the path in cleartext; loopback http
// stays legal for httptest fakes and a local self-hosted Bot API
// server, and a path prefix stays legal for reverse proxies.
// Whitespace, a non-http(s) scheme and an out-of-range port fail
// only opaquely mid-poll today. The errors echo no part of the URL
// (it can carry a secret; baseecho1244). Mirrors
// validateDiscordRESTBaseURL (discordrest1261). tgbase1262.
func validateTelegramBaseURL(raw string) error {
	if strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return errors.New("messaging: telegram base URL must not contain whitespace (check ORION_TELEGRAM_BASE_URL)")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return errors.New("messaging: telegram base URL must be an http(s) URL with a named host and no userinfo, query or fragment (check ORION_TELEGRAM_BASE_URL)")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errors.New("messaging: telegram base URL port must be 1-65535 (check ORION_TELEGRAM_BASE_URL)")
		}
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return errors.New("messaging: telegram base URL must use https for a non-loopback host (the bot token must not travel in cleartext)")
		}
	}
	return nil
}
