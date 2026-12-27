// Package messaging — Discord channel adapter (M-E1, P2-13).
//
// Discord is Orion's second remote channel, opt-in and OFF by
// default (config discord.enabled). Telegram remains primary;
// there is still deliberately no WhatsApp/Baileys support.
//
// Safety shape, deliberately narrower than a general Discord bot:
//
//   - Fail-closed allowlist: only discord.allowed_user_ids may
//     drive the agent. An empty allowlist means nobody (and
//     config validation refuses to enable Discord with one).
//     allowed_channel_ids, when set, further restricts channels.
//   - Bot authors and the bot itself are always ignored, so two
//     bots can never loop each other.
//   - Guild messages require an @mention of the bot; DMs do not.
//     The mention is stripped before the turn.
//   - Every (channel, user) pair is its own session
//     (permissions.DiscordSessionID), so session isolation, the
//     per-chat daily budget, persisted approval rules and the
//     approval gate itself are the identical path Telegram uses:
//     the adapter calls the same TurnFunc oriond builds for
//     Telegram. Approval cards for Discord-origin turns are
//     routed to the owner on Telegram (ApprovalPrompterRouted) —
//     gated tools are never auto-approved because the request
//     came from Discord, and with no Telegram owner they deny.
//   - Replies pass RedactDisplayText plus an exact-token scrub,
//     MEDIA: tags are stripped with a note (file delivery is
//     Telegram-only in v1), and allowed_mentions parsing is
//     disabled on every send so model output can never ping
//     @everyone or a role.
//   - The token is never logged: every log line and error passes
//     through the same redaction discipline as the Telegram
//     gateway, and config show masks it.
//
// Protocol: stdlib only. REST for sends/typing/gateway discovery,
// a hand-rolled WebSocket client (discord_ws.go) for the gateway:
// Hello/heartbeat with ACK tracking, Identify, Resume with
// sequence replay protection (message-id dedupe), reconnect with
// capped exponential backoff, and fatal close codes (bad token,
// disallowed intents) stop the loop instead of hammering Discord.
//
// Intents are the minimum: GUILD_MESSAGES + DIRECT_MESSAGES +
// MESSAGE_CONTENT. MESSAGE_CONTENT is privileged — the owner must
// enable it in the Developer Portal (Bot → Privileged Gateway
// Intents) or guild message content arrives empty. No guild
// member/presence intents are requested.
package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/origin"
	"github.com/irfan/orion/internal/permissions"
)

// DiscordMaxMessageLength is Discord's per-message content limit
// (characters). Longer replies split at this bound.
const DiscordMaxMessageLength = 2000

// Discord gateway intents (bit positions per Discord docs):
// GUILD_MESSAGES 1<<9, DIRECT_MESSAGES 1<<12, and the privileged
// MESSAGE_CONTENT 1<<15. Nothing else — in particular no
// GUILD_MEMBERS or GUILD_PRESENCES (also privileged, not needed).
const DiscordIntents = (1 << 9) | (1 << 12) | (1 << 15)

// DefaultDiscordRESTBaseURL is Discord's REST API v10 base.
const DefaultDiscordRESTBaseURL = "https://discord.com/api/v10"

// discordMaxSendAttempts bounds REST send retries on 429/5xx.
const discordMaxSendAttempts = 4

// discordMaxConcurrentTurns bounds simultaneous Discord turns,
// matching Telegram's maxPollHandlers.
const discordMaxConcurrentTurns = 8

// discordMaxQueuedTurnsPerSession bounds turns waiting behind
// the running turn of one session. Queued turns hold no global
// slot (F26); beyond this bound new turns are refused with a
// busy reply instead of queueing without limit.
const discordMaxQueuedTurnsPerSession = 16

// DiscordConfig is the adapter's configuration, resolved from
// config.DiscordSettings by the caller (messaging does not read
// config files; config.DiscordConfig is the on-disk shape).
type DiscordConfig struct {
	Token             string
	AllowedUserIDs    []string
	AllowedChannelIDs []string
}

// DiscordGateway is the Discord channel adapter. Construct with
// NewDiscordGateway, then Run with the same TurnFunc Telegram
// uses. Safe for concurrent use; Run must be called once.
type DiscordGateway struct {
	token           string
	allowedUsers    map[string]bool
	allowedChannels map[string]bool

	restBaseURL string
	gatewayURL  string // override; "" = discover via /gateway/bot
	httpClient  *http.Client
	logger      func(format string, args ...any)

	// sleep and backoffBase are test seams (same package tests
	// record backoff instead of waiting it out).
	sleep       func(ctx context.Context, d time.Duration) error
	backoffBase time.Duration

	mu        sync.Mutex
	sessionID string
	resumeURL string
	botUserID string
	seq       int64
	hasSeq    bool
	seenIDs   map[string]bool
	seenOrder []string
	queues    map[int64]*discordSessionQueue
	turnsWG   sync.WaitGroup
	sem       chan struct{}
	// origins is the shared consented-location store: Discord has
	// no native location share, so /location <place> manual entry
	// is its consent path (telegram_location.go). Nil = no manual
	// origin injection.
	origins *origin.Store
}

// DiscordOption configures a DiscordGateway.
type DiscordOption func(*DiscordGateway)

// WithDiscordRESTBaseURL overrides the REST base (tests point it
// at a fake Discord; production leaves the default).
func WithDiscordRESTBaseURL(baseURL string) DiscordOption {
	return func(g *DiscordGateway) {
		if strings.TrimSpace(baseURL) != "" {
			g.restBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
		}
	}
}

// WithDiscordGatewayURL overrides gateway discovery and the
// resume URL (tests/staging). Production leaves it unset: the
// URL comes from Discord's /gateway/bot and Ready payloads.
func WithDiscordGatewayURL(url string) DiscordOption {
	return func(g *DiscordGateway) { g.gatewayURL = strings.TrimSpace(url) }
}

// WithDiscordLogger sets the lifecycle logger. It only ever
// receives token-redacted lines.
// WithDiscordOriginStore installs the shared consented-location
// store so a /location <place> manual origin rides Discord turns
// (surface-scoped: never a Telegram chat's share).
func WithDiscordOriginStore(store *origin.Store) DiscordOption {
	return func(g *DiscordGateway) {
		if store != nil {
			g.origins = store
		}
	}
}

func WithDiscordLogger(logf func(format string, args ...any)) DiscordOption {
	return func(g *DiscordGateway) { g.logger = logf }
}

// WithDiscordHTTPClient overrides the REST client.
func WithDiscordHTTPClient(client *http.Client) DiscordOption {
	return func(g *DiscordGateway) {
		if client != nil {
			g.httpClient = client
		}
	}
}

// NewDiscordGateway builds the adapter. A token is required. An
// empty AllowedUserIDs is accepted here and means nobody is
// answered (fail-closed); config validation refuses to enable
// Discord in that state, so reaching Run with one is a wiring
// bug the log calls out loudly.
func NewDiscordGateway(cfg DiscordConfig, opts ...DiscordOption) (*DiscordGateway, error) {
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		return nil, errors.New("messaging: discord token is empty")
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("messaging: discord token must not contain whitespace")
	}
	g := &DiscordGateway{
		token:           token,
		allowedUsers:    make(map[string]bool, len(cfg.AllowedUserIDs)),
		allowedChannels: make(map[string]bool, len(cfg.AllowedChannelIDs)),
		restBaseURL:     DefaultDiscordRESTBaseURL,
		httpClient:      &http.Client{Timeout: 30 * time.Second},
		backoffBase:     time.Second,
		seenIDs:         make(map[string]bool),
		queues:          make(map[int64]*discordSessionQueue),
		sem:             make(chan struct{}, discordMaxConcurrentTurns),
	}
	for _, id := range cfg.AllowedUserIDs {
		if id = strings.TrimSpace(id); id != "" {
			g.allowedUsers[id] = true
		}
	}
	for _, id := range cfg.AllowedChannelIDs {
		if id = strings.TrimSpace(id); id != "" {
			g.allowedChannels[id] = true
		}
	}
	g.sleep = func(ctx context.Context, d time.Duration) error {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	for _, opt := range opts {
		opt(g)
	}
	if err := validateDiscordRESTBaseURL(g.restBaseURL); err != nil {
		return nil, err
	}
	return g, nil
}

// validateDiscordRESTBaseURL refuses REST base shapes that would
// send the bot token (Authorization header, path concatenated onto
// the base in restJSON) somewhere unnamed or in cleartext: a
// non-http(s) scheme, an empty hostname (`https://:443/...` dials
// localhost), userinfo (host spoofing; the secret could ride a
// wrapped parse/dial error into the log), a query or fragment
// (either swallows the appended API path), an out-of-range port,
// or plain http to a non-loopback host. Loopback http stays legal
// for tests/staging fakes. The error echoes no part of the URL.
func validateDiscordRESTBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		return errors.New("messaging: discord REST base URL must be an http(s) URL with a named host and no userinfo, query or fragment (check ORION_DISCORD_API_BASE_URL)")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return errors.New("messaging: discord REST base URL port must be 1-65535 (check ORION_DISCORD_API_BASE_URL)")
		}
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return errors.New("messaging: discord REST base URL must use https for a non-loopback host (the bot token must not travel in cleartext)")
		}
	}
	return nil
}

// logf logs one redacted lifecycle line.
func (g *DiscordGateway) logf(format string, args ...any) {
	if g.logger == nil {
		return
	}
	g.logger("%s", g.redactText(fmt.Sprintf(format, args...)))
}

// redactText scrubs the exact bot token from text bound for logs
// or chat. (Display redaction for replies is RedactDisplayText;
// this is the token-specific belt on top.)
func (g *DiscordGateway) redactText(s string) string {
	if g.token == "" {
		return s
	}
	return strings.ReplaceAll(s, g.token, "[redacted]")
}

// sendFinalReply is the Discord twin of the Telegram helper: a
// user-visible final reply whose failure is logged with the
// channel id and the (token-redacted) error, never the content.
// SendMessage already retries 429/5xx internally, so no extra
// retry here — a blind re-send could duplicate landed chunks.
func (g *DiscordGateway) sendFinalReply(ctx context.Context, channelID, what, text string) {
	if err := g.SendMessage(ctx, channelID, text); err != nil {
		g.logf("discord: %s to channel %s failed: %v", what, channelID, g.redactErr(err))
	}
}

func (g *DiscordGateway) redactErr(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(g.redactText(err.Error()))
}

// Run connects to the Discord gateway and serves turns until ctx
// is cancelled (returns nil) or a fatal condition stops it (bad
// token / disallowed intents: returns the error, no reconnect
// loop). Transient drops reconnect with capped exponential
// backoff and Resume the session when Discord allows it.
func (g *DiscordGateway) Run(ctx context.Context, handler TurnFunc) error {
	if handler == nil {
		return errors.New("messaging: discord Run needs a turn handler")
	}
	if len(g.allowedUsers) == 0 {
		g.logf("discord: WARNING allowed_user_ids is empty — nobody will be answered (fail-closed)")
	}
	backoff := g.backoffBase
	for {
		ready, fatal, err := g.runSession(ctx, handler)
		if ctx.Err() != nil {
			g.waitTurns()
			return nil
		}
		if fatal {
			return g.redactErr(err)
		}
		if ready {
			backoff = g.backoffBase
		}
		g.logf("discord: gateway session ended (%v); reconnecting in %s", g.redactErr(err), backoff)
		if serr := g.sleep(ctx, backoff); serr != nil {
			g.waitTurns()
			return nil
		}
		backoff *= 2
		if backoff > 60*time.Second {
			backoff = 60 * time.Second
		}
	}
}

// waitTurns bounds shutdown drain: turn contexts derive from the
// Run ctx, so they are already cancelled; this only waits for
// them to wind down, never forever.
func (g *DiscordGateway) waitTurns() {
	done := make(chan struct{})
	go func() {
		g.turnsWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		g.logf("discord: in-flight turns had not wound down after 30s; exiting anyway")
	}
}

// discordFatalClose reports whether a gateway close code must
// stop the reconnect loop: 4004 authentication failed, 4010
// invalid shard, 4011 sharding required, 4012 invalid API
// version, 4013 invalid intents, 4014 disallowed intents. None
// of these heal by retrying; all need the owner to fix config or
// the Developer Portal.
func discordFatalClose(code int) bool {
	switch code {
	case 4004, 4010, 4011, 4012, 4013, 4014:
		return true
	}
	return false
}

// runSession is one gateway connection: discover, dial, Hello,
// Identify/Resume, then dispatch until the connection drops.
// ready reports whether Ready/Resumed was reached (backoff
// reset); fatal reports a stop-the-loop condition.
func (g *DiscordGateway) runSession(ctx context.Context, handler TurnFunc) (ready, fatal bool, err error) {
	wsURL, err := g.gatewayEndpoint(ctx)
	if err != nil {
		var httpErr *discordHTTPError
		if errors.As(err, &httpErr) && httpErr.status == http.StatusUnauthorized {
			return false, true, fmt.Errorf("discord: gateway discovery rejected the token (401) — check discord.token")
		}
		return false, false, err
	}
	ws, err := dialDiscordWebSocket(ctx, wsURL)
	if err != nil {
		return false, false, err
	}
	// Shutdown closes the socket so the blocking read returns.
	stopWatch := context.AfterFunc(ctx, func() { ws.close(1000) })
	defer stopWatch()
	defer ws.close(4000) // resumable unless shutdown already closed it

	// Hello must be the first payload.
	raw, err := ws.readMessage()
	if err != nil {
		return false, false, err
	}
	var hello struct {
		Op int `json:"op"`
		D  struct {
			HeartbeatInterval int `json:"heartbeat_interval"`
		} `json:"d"`
	}
	if err := json.Unmarshal(raw, &hello); err != nil || hello.Op != 10 || hello.D.HeartbeatInterval <= 0 {
		return false, false, fmt.Errorf("discord: expected gateway Hello, got op %d", hello.Op)
	}
	interval := clampDiscordHeartbeatInterval(hello.D.HeartbeatInterval)

	// Identify fresh or Resume the stored session.
	g.mu.Lock()
	sessionID, seq, hasSeq := g.sessionID, g.seq, g.hasSeq
	g.mu.Unlock()
	if sessionID != "" && hasSeq {
		payload, _ := json.Marshal(map[string]any{
			"op": 6,
			"d":  map[string]any{"token": g.token, "session_id": sessionID, "seq": seq},
		})
		if err := ws.writeText(payload); err != nil {
			return false, false, err
		}
		g.logf("discord: resuming gateway session")
	} else {
		payload, _ := json.Marshal(map[string]any{
			"op": 2,
			"d": map[string]any{
				"token":   g.token,
				"intents": DiscordIntents,
				"properties": map[string]string{
					"os": runtime.GOOS, "browser": "orion", "device": "orion",
				},
			},
		})
		if err := ws.writeText(payload); err != nil {
			return false, false, err
		}
	}

	// Heartbeat goroutine: first beat after interval*jitter
	// (Discord's anti-thundering-herd rule), then every interval.
	// A missed ACK means a zombie connection: close resumable and
	// let the reconnect loop Resume.
	hbDone := make(chan struct{})
	defer close(hbDone)
	// Per-session ACK state: a heartbeat goroutine from a dead
	// session must never poison the next session's ACK tracking.
	ackPending := &atomic.Bool{}
	go g.heartbeatLoop(ws, interval, hbDone, ackPending)

	for {
		raw, err := ws.readMessage()
		if err != nil {
			var ce *discordCloseError
			if errors.As(err, &ce) {
				if discordFatalClose(ce.code) {
					return ready, true, fmt.Errorf("discord: gateway closed fatally (code %d) — check discord.token and the MESSAGE_CONTENT privileged intent in the Developer Portal", ce.code)
				}
				if ce.code == 4007 || ce.code == 4009 {
					// Invalid seq / session timed out: the
					// stored session cannot resume.
					g.clearSession()
				}
			}
			return ready, false, err
		}
		var ev struct {
			Op int             `json:"op"`
			S  *int64          `json:"s"`
			T  string          `json:"t"`
			D  json.RawMessage `json:"d"`
		}
		if err := json.Unmarshal(raw, &ev); err != nil {
			continue
		}
		if ev.S != nil {
			g.mu.Lock()
			g.seq, g.hasSeq = *ev.S, true
			g.mu.Unlock()
		}
		switch ev.Op {
		case 11: // heartbeat ACK
			ackPending.Store(false)
		case 1: // server requests an immediate heartbeat
			g.sendHeartbeat(ws, ackPending)
		case 7: // reconnect requested: close resumable
			return ready, false, errors.New("discord: gateway requested reconnect")
		case 9: // invalid session; d says whether resume is allowed
			var resumable bool
			_ = json.Unmarshal(ev.D, &resumable)
			if !resumable {
				g.clearSession()
			}
			return ready, false, errors.New("discord: gateway invalidated the session")
		case 0: // dispatch
			switch ev.T {
			case "READY":
				var d struct {
					SessionID        string `json:"session_id"`
					ResumeGatewayURL string `json:"resume_gateway_url"`
					User             struct {
						ID       string `json:"id"`
						Username string `json:"username"`
					} `json:"user"`
				}
				if err := json.Unmarshal(ev.D, &d); err == nil {
					g.mu.Lock()
					g.sessionID = d.SessionID
					g.resumeURL = d.ResumeGatewayURL
					g.botUserID = d.User.ID
					g.mu.Unlock()
					ready = true
					g.logf("discord: connected as %s (id %s)", d.User.Username, d.User.ID)
				}
			case "RESUMED":
				ready = true
				g.logf("discord: gateway session resumed")
			case "MESSAGE_CREATE":
				var msg discordMessage
				if err := json.Unmarshal(ev.D, &msg); err == nil {
					g.maybeHandle(ctx, handler, msg)
				}
			}
		}
	}
}

func (g *DiscordGateway) clearSession() {
	g.mu.Lock()
	g.sessionID, g.resumeURL, g.hasSeq = "", "", false
	g.mu.Unlock()
}

// gatewayEndpoint resolves the WebSocket URL: explicit override,
// else the resume URL of the stored session, else REST
// discovery. ?v=10&encoding=json pins API v10 JSON (no ETF, no
// compression — stdlib only).
func (g *DiscordGateway) gatewayEndpoint(ctx context.Context) (string, error) {
	base := g.gatewayURL
	if base == "" {
		g.mu.Lock()
		base = g.resumeURL
		hasSession := g.sessionID != ""
		g.mu.Unlock()
		if base == "" || !hasSession {
			var resp struct {
				URL string `json:"url"`
			}
			if err := g.restJSON(ctx, http.MethodGet, "/gateway/bot", nil, &resp); err != nil {
				return "", err
			}
			base = resp.URL
		}
	}
	if base == "" {
		return "", errors.New("discord: gateway discovery returned no URL")
	}
	if strings.Contains(base, "?") {
		return base, nil
	}
	return base + "?v=10&encoding=json", nil
}

// Discord heartbeat interval bounds (discordhb634). The Hello
// heartbeat_interval is server-controlled (~41.25s in practice);
// clamp it in milliseconds BEFORE converting to a Duration so a
// huge value cannot overflow int64 nanoseconds and wrap negative
// (timer fires immediately, the ACK check closes the gateway, and
// the reconnect loop churns), a tiny value cannot hammer
// heartbeats, and a huge in-range value cannot disable zombie
// detection. Pure and platform-independent; the caller still
// rejects a non-positive interval as a malformed Hello.
const (
	minDiscordHeartbeatIntervalMs = 1000
	maxDiscordHeartbeatIntervalMs = 120000
)

func clampDiscordHeartbeatInterval(ms int) time.Duration {
	if ms < minDiscordHeartbeatIntervalMs {
		ms = minDiscordHeartbeatIntervalMs
	}
	if ms > maxDiscordHeartbeatIntervalMs {
		ms = maxDiscordHeartbeatIntervalMs
	}
	return time.Duration(ms) * time.Millisecond
}

func (g *DiscordGateway) heartbeatLoop(ws *discordWSConn, interval time.Duration, done chan struct{}, ackPending *atomic.Bool) {
	// First heartbeat after interval * jitter (Discord docs).
	first := time.Duration(float64(interval) * rand.Float64())
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-done:
			return
		case <-timer.C:
		}
		if ackPending.Load() {
			g.logf("discord: heartbeat ACK missed; closing gateway to resume")
			ws.close(4000)
			return
		}
		g.sendHeartbeat(ws, ackPending)
		timer.Reset(interval)
	}
}

func (g *DiscordGateway) sendHeartbeat(ws *discordWSConn, ackPending *atomic.Bool) {
	g.mu.Lock()
	seq, hasSeq := g.seq, g.hasSeq
	g.mu.Unlock()
	var d any
	if hasSeq {
		d = seq
	}
	payload, _ := json.Marshal(map[string]any{"op": 1, "d": d})
	ackPending.Store(true)
	if err := ws.writeText(payload); err != nil {
		g.logf("discord: heartbeat write failed: %v", g.redactErr(err))
	}
}

// discordMessage is the MESSAGE_CREATE subset Orion consumes.
type discordMessage struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	GuildID   string `json:"guild_id"`
	Content   string `json:"content"`
	Author    struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Bot      bool   `json:"bot"`
	} `json:"author"`
	Mentions []struct {
		ID string `json:"id"`
	} `json:"mentions"`
	Attachments []struct {
		ID string `json:"id"`
	} `json:"attachments"`
}

// maybeHandle applies the fail-closed surface checks, then
// dispatches the turn on its own goroutine (per-session
// serialised, globally bounded).
func (g *DiscordGateway) maybeHandle(ctx context.Context, handler TurnFunc, msg discordMessage) {
	g.mu.Lock()
	botID := g.botUserID
	g.mu.Unlock()
	if msg.Author.Bot || msg.Author.ID == "" || (botID != "" && msg.Author.ID == botID) {
		return // bots (including self) never drive the agent
	}
	if !g.allowedUsers[msg.Author.ID] {
		g.logf("discord: dropped message from unlisted user %s", msg.Author.ID)
		return
	}
	if len(g.allowedChannels) > 0 && !g.allowedChannels[msg.ChannelID] {
		g.logf("discord: dropped message in unlisted channel %s", msg.ChannelID)
		return
	}
	guild := msg.GuildID != ""
	mentioned := false
	for _, m := range msg.Mentions {
		if botID != "" && m.ID == botID {
			mentioned = true
		}
	}
	if guild && !mentioned {
		return // guild chatter not addressed to the bot
	}
	if !g.markSeen(msg.ID) {
		return // resume replay of an already-handled message
	}
	text := strings.TrimSpace(stripDiscordMentions(msg.Content, botID))
	if text == "" {
		// Mention-only or attachment-only: honest note, no turn.
		note := ""
		switch {
		case len(msg.Attachments) > 0:
			note = "📎 I can't process attachments on Discord yet — describe it in text, or send it on Telegram."
		case guild:
			note = "👋 Mention me with a question and I'll answer."
		}
		if note != "" {
			g.turnsWG.Add(1)
			go func() {
				defer g.turnsWG.Done()
				g.sendFinalReply(ctx, msg.ChannelID, "note reply", note)
			}()
		}
		return
	}

	sessionID := permissions.DiscordSessionID(msg.ChannelID, msg.Author.ID)
	senderID := permissions.DiscordSenderID(msg.Author.ID)
	job := &discordTurnJob{
		ctx: ctx, handler: handler, msg: msg,
		sessionID: sessionID, senderID: senderID, text: text,
	}
	g.turnsWG.Add(1)
	if !g.enqueueDiscordTurn(job) {
		g.turnsWG.Done()
		g.logf("discord: session queue full (%d queued), refusing turn in channel %s",
			discordMaxQueuedTurnsPerSession, msg.ChannelID)
		g.turnsWG.Add(1)
		go func() {
			defer g.turnsWG.Done()
			g.sendFinalReply(ctx, msg.ChannelID, "busy reply",
				"⏳ I'm still working through earlier messages in this chat — please resend that in a moment.")
		}()
	}
}

// discordTurnJob is one queued Discord turn.
type discordTurnJob struct {
	ctx       context.Context
	handler   TurnFunc
	msg       discordMessage
	sessionID int64
	senderID  int64
	text      string
}

// discordSessionQueue is one session's FIFO turn queue, guarded
// by DiscordGateway.mu. Exactly one worker drains it while
// running is true, so same-session turns keep arrival order.
type discordSessionQueue struct {
	pending []*discordTurnJob
	running bool
}

// enqueueDiscordTurn queues job on its session's FIFO queue and
// starts the session worker if none is running. Queued jobs
// hold no global slot: only the worker, when it reaches the
// head job, waits for one — so one busy session cannot starve
// others (F26). Returns false when the queue is full; the
// caller owns turnsWG accounting for a refused job. Cancelled
// queued jobs are pruned (and accounted) here so they do not
// consume queue bound.
func (g *DiscordGateway) enqueueDiscordTurn(job *discordTurnJob) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	q, ok := g.queues[job.sessionID]
	if !ok {
		q = &discordSessionQueue{}
		g.queues[job.sessionID] = q
	}
	kept := q.pending[:0]
	for _, pending := range q.pending {
		if pending.ctx.Err() != nil {
			g.turnsWG.Done()
			continue
		}
		kept = append(kept, pending)
	}
	// Clear pruned tail references before reslicing.
	for i := len(kept); i < len(q.pending); i++ {
		q.pending[i] = nil
	}
	q.pending = kept
	if q.running && len(q.pending) >= discordMaxQueuedTurnsPerSession {
		return false
	}
	q.pending = append(q.pending, job)
	if !q.running {
		q.running = true
		go g.runDiscordSessionQueue(job.sessionID, q)
	}
	return true
}

// runDiscordSessionQueue drains one session's queue in FIFO
// order, one turn at a time, then retires the queue.
func (g *DiscordGateway) runDiscordSessionQueue(sessionID int64, q *discordSessionQueue) {
	for {
		g.mu.Lock()
		if len(q.pending) == 0 {
			q.running = false
			if g.queues[sessionID] == q {
				delete(g.queues, sessionID)
			}
			g.mu.Unlock()
			return
		}
		job := q.pending[0]
		q.pending[0] = nil
		q.pending = q.pending[1:]
		g.mu.Unlock()
		g.runDiscordTurn(job)
	}
}

// runDiscordTurn runs the head job of a session queue. It is
// the only place a global slot is taken, and only for work
// that is ready to run; waiting is ctx-aware both in the queue
// (checked here and pruned on enqueue) and for the slot.
func (g *DiscordGateway) runDiscordTurn(job *discordTurnJob) {
	ctx, handler, msg := job.ctx, job.handler, job.msg
	sessionID, senderID, text := job.sessionID, job.senderID, job.text
	defer g.turnsWG.Done()
	defer func() {
		if r := recover(); r != nil {
			g.logf("discord: turn panic recovered: %v", r)
			g.sendFinalReply(ctx, msg.ChannelID, "panic apology", "Sorry, I hit an error.")
		}
	}()
	if ctx.Err() != nil {
		return // cancelled while queued
	}
	select {
	case g.sem <- struct{}{}:
		defer func() { <-g.sem }()
	case <-ctx.Done():
		return
	}
	if ctx.Err() != nil {
		return // cancelled while taking the slot
	}

	_ = g.sendTyping(ctx, msg.ChannelID) // best-effort indicator; a failure is cosmetic
	turnCtx := WithSurface(WithSenderID(ctx, senderID), SurfaceDiscord)
	turnCtx, text = injectOrigin(turnCtx, g.origins, SurfaceDiscord, sessionID, senderID, 0, text) // ownerID 0: the control-UI grant never falls back to Discord
	// The Discord message snowflake is the turn's update id
	// for the durable tool journal, the same exactly-once
	// discipline Telegram update ids get: a turn redelivered
	// after a restart replays recorded tool results instead
	// of re-executing them. The full task identity
	// (taskid859) scopes that replay to this surface and
	// session — no reliance on snowflake magnitude to avoid
	// colliding with Telegram counters.
	if uid, err := strconv.ParseInt(msg.ID, 10, 64); err == nil && uid != 0 {
		turnCtx = core.WithTaskIdentity(turnCtx, core.TaskIdentity{
			Surface: SurfaceDiscord, ChatID: sessionID, SenderID: senderID, UpdateID: uid,
		})
	}
	reply, stats, err := handler(turnCtx, sessionID, text, nil, func(core.ProgressEvent) {})
	if err != nil {
		g.sendFinalReply(ctx, msg.ChannelID, "error reply", g.redactText(userErrorMessage(err)))
		return
	}
	if strings.TrimSpace(reply) == "" {
		return
	}
	reply, mediaReqs, mediaExcess := extractMediaTags(reply, 0)
	if len(mediaReqs)+len(mediaExcess) > 0 {
		reply = strings.TrimSpace(reply) +
			"\n\n📎 (A file was prepared, but file delivery is not available on Discord yet — ask on Telegram to receive it.)"
	}
	if stats != nil {
		reply += "\n\n" + FormatFooter(stats)
	}
	reply = g.redactText(RedactDisplayText(reply))
	if err := g.SendMessage(ctx, msg.ChannelID, reply); err != nil {
		g.logf("discord: reply send failed for channel %s: %v", msg.ChannelID, g.redactErr(err))
	}
}

// markSeen records a message id for resume-replay dedupe,
// keeping the last 512. Returns false for a duplicate.
func (g *DiscordGateway) markSeen(id string) bool {
	if id == "" {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.seenIDs[id] {
		return false
	}
	g.seenIDs[id] = true
	g.seenOrder = append(g.seenOrder, id)
	if len(g.seenOrder) > 512 {
		delete(g.seenIDs, g.seenOrder[0])
		g.seenOrder = g.seenOrder[1:]
	}
	return true
}

// stripDiscordMentions removes <@botID> / <@!botID> tokens.
func stripDiscordMentions(content, botID string) string {
	if botID == "" {
		return content
	}
	content = strings.ReplaceAll(content, "<@"+botID+">", "")
	content = strings.ReplaceAll(content, "<@!"+botID+">", "")
	return content
}

// splitDiscordMessage splits text at Discord's 2000-rune limit,
// preferring a newline break in the back half of the window so
// paragraphs stay intact; no characters are lost either way.
func splitDiscordMessage(text string) []string {
	runes := []rune(text)
	if len(runes) <= DiscordMaxMessageLength {
		return []string{text}
	}
	var chunks []string
	for len(runes) > DiscordMaxMessageLength {
		window := runes[:DiscordMaxMessageLength]
		cut := DiscordMaxMessageLength
		for i := len(window) - 1; i > DiscordMaxMessageLength/2; i-- {
			if window[i] == '\n' {
				cut = i
				break
			}
		}
		chunks = append(chunks, string(runes[:cut]))
		rest := runes[cut:]
		if len(rest) > 0 && rest[0] == '\n' {
			rest = rest[1:] // the break newline itself is consumed
		}
		runes = rest
	}
	if len(runes) > 0 {
		chunks = append(chunks, string(runes))
	}
	return chunks
}

// SendMessage sends text to a Discord channel, split at the
// 2000-rune limit, with mention parsing disabled. 429 and 5xx
// retry with the server-provided retry_after / backoff; other
// 4xx fail immediately.
func (g *DiscordGateway) SendMessage(ctx context.Context, channelID, text string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	for i, chunk := range splitDiscordMessage(text) {
		body := map[string]any{
			"content":          chunk,
			"allowed_mentions": map[string]any{"parse": []string{}},
		}
		if err := g.restWithRetry(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/messages", body); err != nil {
			return fmt.Errorf("messaging: discord send chunk %d: %w", i, g.redactErr(err))
		}
	}
	return nil
}

// sendTyping is best-effort: a failed typing indicator never
// fails the turn.
func (g *DiscordGateway) sendTyping(ctx context.Context, channelID string) error {
	return g.restJSON(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/typing", nil, nil)
}

// discordHTTPError is a non-2xx REST response.
type discordHTTPError struct {
	status     int
	retryAfter time.Duration
	body       string
}

func (e *discordHTTPError) Error() string {
	return fmt.Sprintf("discord REST status %d: %s", e.status, e.body)
}

// restWithRetry retries 429 (after retry_after) and 5xx (capped
// backoff) up to discordMaxSendAttempts total attempts.
func (g *DiscordGateway) restWithRetry(ctx context.Context, method, path string, body any) error {
	var lastErr error
	for attempt := 0; attempt < discordMaxSendAttempts; attempt++ {
		err := g.restJSON(ctx, method, path, body, nil)
		if err == nil {
			return nil
		}
		lastErr = err
		var httpErr *discordHTTPError
		if !errors.As(err, &httpErr) {
			return err // transport error: caller decides
		}
		if httpErr.status != http.StatusTooManyRequests && httpErr.status < 500 {
			return err
		}
		if attempt == discordMaxSendAttempts-1 {
			break
		}
		wait := httpErr.retryAfter
		if wait <= 0 {
			wait = g.backoffBase << attempt
		}
		if wait > 60*time.Second {
			wait = 60 * time.Second
		}
		g.logf("discord: REST %s %s status %d; retrying in %s", method, path, httpErr.status, wait)
		if err := g.sleep(ctx, wait); err != nil {
			return err
		}
	}
	return lastErr
}

// restJSON performs one REST call with Bot auth. The token rides
// only in the Authorization header — never in the URL, body or
// any error (error bodies are truncated and token-scrubbed).
func (g *DiscordGateway) restJSON(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.restBaseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+g.token)
	req.Header.Set("User-Agent", "DiscordBot (orion, 1.0)")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.httpClient.Do(req)
	if err != nil {
		return g.redactErr(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		httpErr := &discordHTTPError{status: resp.StatusCode, body: g.redactText(truncateErrorDescription(string(raw)))}
		if resp.StatusCode == http.StatusTooManyRequests {
			var rl struct {
				RetryAfter float64 `json:"retry_after"`
			}
			if json.Unmarshal(raw, &rl) == nil && rl.RetryAfter > 0 {
				httpErr.retryAfter = discordRetryAfter(rl.RetryAfter)
			} else if hdr := resp.Header.Get("Retry-After"); hdr != "" {
				if secs, err := strconv.ParseFloat(hdr, 64); err == nil && secs > 0 {
					httpErr.retryAfter = discordRetryAfter(secs)
				}
			}
		}
		return httpErr
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("discord: decode REST response: %w", err)
		}
	}
	return nil
}

// discordRetryAfterCap bounds a server-directed 429 wait.
const discordRetryAfterCap = 60 * time.Second

// discordRetryAfter converts a server-provided retry_after in
// seconds to a Duration, clamping BEFORE converting: for
// secs > ~9.22e9 the float->Duration conversion overflows int64
// nanoseconds and wraps negative, which the consumer would treat
// as absent and fall back to the short backoff — retrying far
// sooner than directed against a rate-limiting endpoint. +Inf
// (a Retry-After header can carry it) clamps to the cap; NaN and
// non-positive values mean no server-directed wait.
func discordRetryAfter(secs float64) time.Duration {
	if secs != secs || secs <= 0 { // NaN or non-positive
		return 0
	}
	if secs >= float64(discordRetryAfterCap/time.Second) {
		return discordRetryAfterCap
	}
	return time.Duration(secs * float64(time.Second))
}
