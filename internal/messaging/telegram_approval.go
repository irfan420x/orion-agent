package messaging

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/permissions"
)

// Permission callback data format: "perm:<decision>:<requestID>",
// where decision is approve, deny, always or never. The request ID
// is the gate's opaque pending-request ID (16 hex chars).
const permissionCallbackPrefix = "perm:"

// approvalNoLongerPendingNotice is the toast for a tap on an
// approval card whose request is no longer pending (F-A20-9).
// Pending cards persist across a restart until expiry (M-F9), so
// a restart alone no longer voids a live card — but one that
// expired while the daemon was down is gone; a settled card has
// its keyboard removed, so nobody can tap it; and a double-tap's
// second tap races the first tap's resolve. The handler
// therefore cannot tell WHICH of the three happened — already
// answered, expired, or lost to a restart — and says so honestly instead of
// picking one (a bare "expired" blamed the user for being slow
// when the bot had restarted, and "ask again" would be wrong
// for a double-tap whose request was already approved). One
// deterministic toast covers all three, so the outcome never
// depends on the tap/resolve interleave.
const approvalNoLongerPendingNotice = "This approval request is no longer pending — it may have been answered, expired, or lost when the bot restarted."

// ApprovalKeyboard builds the inline keyboard for an approval
// prompt: Approve once / Deny on the first row, Always allow /
// Never allow on the second. "Always"/"Never" persist a standing
// rule for the tool, so the user is not asked again.
func ApprovalKeyboard(requestID string) InlineKeyboardMarkup {
	return InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{
		{
			{Text: "✅ Approve once", CallbackData: permissionCallbackPrefix + "approve:" + requestID},
			{Text: "❌ Deny", CallbackData: permissionCallbackPrefix + "deny:" + requestID},
		},
		{
			{Text: "✅ Always allow", CallbackData: permissionCallbackPrefix + "always:" + requestID},
			{Text: "⛔ Never allow", CallbackData: permissionCallbackPrefix + "never:" + requestID},
		},
	}}
}

// ParsePermissionCallback parses callback data from an approval
// keyboard button. It returns the decision ("approve", "deny",
// "always" or "never") and the pending-request ID. ok is false for
// any other callback data (other buttons, other features).
func ParsePermissionCallback(data string) (decision, requestID string, ok bool) {
	if !strings.HasPrefix(data, permissionCallbackPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(data, permissionCallbackPrefix)
	decision, requestID, found := strings.Cut(rest, ":")
	if !found || requestID == "" {
		return "", "", false
	}
	switch decision {
	case "approve", "deny", "always", "never":
		return decision, requestID, true
	default:
		return "", "", false
	}
}

// --- Shared permission-gate Telegram wiring (F-A7-P2-2) -------------
//
// Before rc12 the approval wiring existed twice — once in cmd/orion
// (wireGate) and once in cmd/oriond (buildApprovalGate) — as two
// near-identical copies of the prompter text, the expiry hook, the
// card tracker and the tap resolver, plus two separate gate
// constructions (oriond called permissions.NewGate directly while
// cmd/orion called app.NewPermissionGate). The security property
// held on both paths, but the copies could drift apart again, and
// the wireGate comment claiming oriond used the shared constructor
// was false. The wiring below is the single implementation both
// binaries use: each binary still builds its gate through the
// shared constructor (app.NewPermissionGate) and passes the
// prompter from ApprovalPrompter, then installs the expiry hook
// and the callback handler from here. The only per-binary
// difference is the log prefix ("orion" vs "oriond"), passed in so
// log lines keep naming the binary that emitted them. Gate
// behaviour is unchanged: same prompt text, same expiry edit,
// same requester-or-owner tap rule.
// ApprovalCards tracks live approval-card message IDs by pending
// request ID. Note records a card when the prompter sends it;
// Take removes and returns it when the request expires (so the
// expiry edit runs once); Forget removes it when the request is
// answered (so a resolved card is never expired later). All
// methods are nil-safe: a nil *ApprovalCards means "no tracking"
// (tests that call HandleApprovalCallback directly pass nil).
type ApprovalCards struct {
	mu sync.Mutex
	m  map[string]int64
	// pending holds request ids whose card send has started but
	// whose message id is not yet known (F-A20-11): the prompter
	// Notes the id BEFORE sending, so a card is never observable
	// (in the Telegram outbox) before it is tracked. Take only
	// ever returns a real card (msgID != 0); Peek reports the
	// tracked message id without removing it.
	pending map[string]bool
	// onNote, when set, records the sent card's message ID in the
	// pending-card store (M-F9).
	onNote func(id string, msgID int64)
}

// SetOnNote installs the card-message recorder (WireTelegram wires
// it to the gate's pending-card store).
func (c *ApprovalCards) SetOnNote(fn func(id string, msgID int64)) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onNote = fn
}

// NewApprovalCards returns an empty card tracker.
func NewApprovalCards() *ApprovalCards {
	return &ApprovalCards{m: map[string]int64{}, pending: map[string]bool{}}
}

// NotePending records id as "card send in flight" BEFORE the
// prompter sends it (F-A20-11). A test (or the expiry hook) that
// observes the card in the outbox can then know the tracker
// already knows the request — the old race was that the card was
// observable before Note ran, so a Take in between returned
// (0, false) for a card that really existed.
func (c *ApprovalCards) NotePending(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]int64{}
	}
	if c.pending == nil {
		c.pending = map[string]bool{}
	}
	if _, ok := c.m[id]; !ok {
		c.pending[id] = true
	}
}

// Note records msgID as the live card for pending request id.
func (c *ApprovalCards) Note(id string, msgID int64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]int64{}
	}
	c.m[id] = msgID
	delete(c.pending, id)
	onNote := c.onNote
	c.mu.Unlock()
	if onNote != nil {
		onNote(id, msgID)
	}
	c.mu.Lock()
}

// Peek returns the tracked message id for id without removing it:
// (msgID, true) once the card has been sent and Noted, (0, false)
// while the send is still in flight or the id is unknown.
func (c *ApprovalCards) Peek(id string) (int64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	msgID, ok := c.m[id]
	if !ok || msgID == 0 {
		return 0, false
	}
	return msgID, true
}

// Take removes and returns the card for id, reporting whether one
// was tracked. A send still in flight (NotePending, no Note yet)
// is NOT a card: Take returns (0, false) and leaves the pending
// mark in place, so the Note that follows still lands.
func (c *ApprovalCards) Take(id string) (int64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	msgID, ok := c.m[id]
	if !ok || msgID == 0 {
		return 0, false
	}
	delete(c.m, id)
	return msgID, ok
}

// Forget removes any tracked card for id without returning it.
func (c *ApprovalCards) Forget(id string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, id)
	delete(c.pending, id)
}

// ApprovalPromptText renders the approval-card text for req: what
// is being asked, which chat it is for, and who requested it, plus
// the button instructions. Shared by both binaries so the card a
// user sees never depends on which entrypoint is running.
func ApprovalPromptText(req permissions.ApprovalRequest) string {
	return fmt.Sprintf("⚠️ Approval needed\n\n%s\n\nChat: %d\nRequested by user: %d\n\nTap ✅ to run it once, ❌ to refuse it, or use Always/Never to remember the choice for this tool in this chat only.", req.Summary(), req.ChatID, req.SenderID)
}

// ApprovalPrompter builds the gate prompter for gw: it sends the
// Telegram inline-keyboard approval card (recording its message ID
// in cards so the expiry hook can edit it in place) and logs the
// prompt. A send failure is returned so the gate can treat the
// prompt as undelivered.
func ApprovalPrompter(gw *TelegramGateway, cards *ApprovalCards, logPrefix string) permissions.Prompter {
	return ApprovalPrompterRouted(gw, cards, 0, logPrefix)
}

// ApprovalPrompterRouted is ApprovalPrompter plus Discord-origin
// routing (M-E1): a gated tool in a Discord turn carries a
// synthetic Discord chat id (permissions.IsDiscordSessionID),
// which Telegram cannot address. The card goes to the OWNER's
// Telegram chat instead — the identical gate, the identical card,
// an approver who is unambiguously the operator — and the card
// text names the Discord origin. With no owner configured the
// prompter fails, so the gate denies: Discord can never become an
// approval-free path around the gate. Telegram-origin requests
// are unchanged.
func ApprovalPrompterRouted(gw *TelegramGateway, cards *ApprovalCards, ownerID int64, logPrefix string) permissions.Prompter {
	// Capture stderr once, here: the prompter runs on turn
	// goroutines, and reading the os.Stderr global on every
	// prompt races with any test (or embedder) that swaps it
	// while the daemon runs (data race found by -race in
	// TestW3DaemonAndTelegramPollGatePrompts, pre-existing on
	// rc12). The captured writer is the same destination in
	// production; only the read moves to setup time.
	return approvalPrompterRouted(gw, cards, ownerID, logPrefix, os.Stderr)
}

// approvalPrompterRouted is ApprovalPrompterRouted with an injected
// log writer, so tests never swap the os.Stderr global (the swap
// itself raced with concurrent readers under full-package -race,
// CI run 740).
func approvalPrompterRouted(gw *TelegramGateway, cards *ApprovalCards, ownerID int64, logPrefix string, stderr io.Writer) permissions.Prompter {
	return func(ctx context.Context, req permissions.ApprovalRequest) error {
		targetChat := req.ChatID
		text := ApprovalPromptText(req)
		if permissions.IsDiscordSessionID(req.ChatID) {
			if ownerID == 0 {
				return fmt.Errorf("approval requested from Discord but no Telegram owner is configured to approve it")
			}
			targetChat = ownerID
			text += "\n\nOrigin: Discord (approve here on Telegram; the Discord user cannot approve their own gated tool calls)."
		}
		// Note BEFORE sending (F-A20-11): the request is tracked
		// from the moment its send starts, so a card is never
		// observable in the outbox before the tracker knows it.
		// The old order (send, then Note) let a fast observer
		// Take the card before Note ran and see (0, false) for
		// a card that really existed.
		cards.NotePending(req.ID)
		msgID, err := gw.SendMessageWithKeyboard(ctx, targetChat, text, ApprovalKeyboard(req.ID))
		if err == nil {
			cards.Note(req.ID, msgID)
			fmt.Fprintf(stderr, "%s: approval prompt: tool %q request %s chat %d card %d\n", logPrefix, req.Tool, req.ID, req.ChatID, msgID)
		} else {
			// The send failed: drop the pending mark, so a
			// later request with this id is never confused
			// with a card that was never delivered.
			cards.Forget(req.ID)
		}
		return err
	}
}

// InstallApprovalExpiry installs gate's expiry hook: when a
// request dies unanswered, its card is edited in place — text
// replaced and keyboard REMOVED, so nobody can tap a dead button.
// The edit runs in a goroutine (the hook must return promptly)
// with a background context — the turn's context may already be
// cancelled, which is exactly why the request expired.
// Best-effort: a failed edit is logged, never fatal.
func InstallApprovalExpiry(gate *permissions.Gate, gw *TelegramGateway, cards *ApprovalCards, logPrefix string) {
	InstallApprovalExpiryRouted(gate, gw, cards, 0, logPrefix)
}

// InstallApprovalExpiryRouted is InstallApprovalExpiry plus the
// Discord-origin routing of ApprovalPrompterRouted: a Discord
// request's card lives on the owner's Telegram chat, so the
// expiry edit must address that chat, not the synthetic Discord
// session id.
func InstallApprovalExpiryRouted(gate *permissions.Gate, gw *TelegramGateway, cards *ApprovalCards, ownerID int64, logPrefix string) {
	// Capture stderr once, here: the hook and its edit goroutine
	// run on background goroutines, and reading the os.Stderr
	// global there races with any test (or embedder) that swaps
	// it while the daemon runs (data race found by -race in
	// TestW3DaemonAndTelegramPollGatePrompts, pre-existing on
	// rc12: the expiry goroutine's Fprintf read os.Stderr while
	// the test's capture helper restored it). The captured
	// writer is the same destination in production.
	installApprovalExpiryRouted(gate, gw, cards, ownerID, logPrefix, os.Stderr)
}

// installApprovalExpiryRouted is InstallApprovalExpiryRouted with
// an injected log writer (see approvalPrompterRouted).
func installApprovalExpiryRouted(gate *permissions.Gate, gw *TelegramGateway, cards *ApprovalCards, ownerID int64, logPrefix string, stderr io.Writer) {
	gate.SetOnExpire(func(req permissions.ApprovalRequest) {
		msgID, ok := cards.Take(req.ID)
		if !ok {
			return
		}
		fmt.Fprintf(stderr, "%s: approval expired: request %s chat %d card %d\n", logPrefix, req.ID, req.ChatID, msgID)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// Log an edit failure: a failed expiry edit (e.g.
			// message deleted) must leave a trace instead of
			// being swallowed.
			targetChat := req.ChatID
			if permissions.IsDiscordSessionID(req.ChatID) && ownerID != 0 {
				targetChat = ownerID
			}
			if err := gw.EditMessageTextMarkup(ctx, targetChat, msgID, "⚠️ Approval request: ⏰ Expired — no answer within the approval window. Send the request again to retry.", InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{}}); err != nil {
				fmt.Fprintf(stderr, "%s: approval expired: request %s card %d edit failed: %v\n", logPrefix, req.ID, msgID, err)
			}
		}()
	})
}

// HandleApprovalCallback resolves one permission-gate approval tap
// (P1-O2): the decision comes from the button's callback data
// (perm:<decision>:<requestID>); the pending request is looked up
// in the gate, and only the user whose turn requested the tool call
// — or the owner — may answer it. A tap from anyone else is refused
// without touching the pending request, so a stranger can neither
// approve nor deny someone else's tool call. The approval message
// is edited in place to show the outcome, and the query is answered
// to clear the button spinner. A tap on an expired request is told
// so. Every tap is logged (decision, request ID, sender, outcome):
// a tap that never arrives and a tap on a dead card must be
// distinguishable in the log.
func HandleApprovalCallback(ctx context.Context, gw *TelegramGateway, gate *permissions.Gate, ownerID int64, q TGCallbackQuery, cards *ApprovalCards, logPrefix string) error {
	// Capture stderr once, here: this runs on callback-handler
	// goroutines, and reading the os.Stderr global on every tap
	// races with any test (or embedder) that swaps it while the
	// daemon runs (same class as the InstallApprovalExpiry race
	// found by -race in TestW3DaemonAndTelegramPollGatePrompts).
	// The capture is race-free for this flow: no new handler
	// starts after the poll loop exits, so the entry read can
	// never overlap the swap-back that follows it.
	stderr := os.Stderr
	decision, id, ok := ParsePermissionCallback(q.Data)
	if !ok {
		// Log the unparseable tap: without this a tap the
		// handler cannot understand is silent, and a malformed
		// button looks exactly like a dead one. The data is a
		// short callback payload (perm:<decision>:<id>), never
		// free user text, so logging it is safe.
		fmt.Fprintf(stderr, "%s: approval tap: unparseable callback data %q (query %s)\n", logPrefix, q.Data, q.ID)
		return gw.AnswerCallbackQuery(ctx, q.ID, "Unknown button.")
	}
	senderID := int64(0)
	if q.From != nil {
		senderID = q.From.ID
	}
	fmt.Fprintf(stderr, "%s: approval tap: %s request %s from %d\n", logPrefix, decision, id, senderID)
	req, found := gate.Pending(id)
	if !found {
		// The request is not pending: already answered, expired,
		// or lost to a restart (F-A20-9) — the handler cannot
		// tell which, so the toast says so (see
		// approvalNoLongerPendingNotice).
		fmt.Fprintf(stderr, "%s: approval tap: request %s no longer pending (answered, expired, or lost to a restart)\n", logPrefix, id)
		return gw.AnswerCallbackQuery(ctx, q.ID, approvalNoLongerPendingNotice)
	}
	if senderID != req.SenderID && senderID != ownerID {
		fmt.Fprintf(stderr, "%s: approval tap: request %s refused for sender %d (requester %d, owner %d)\n", logPrefix, id, senderID, req.SenderID, ownerID)
		return gw.AnswerCallbackQuery(ctx, q.ID, "Only the person who asked can approve this.")
	}
	var persist *permissions.Action
	approved := false
	outcome := ""
	switch decision {
	case "approve":
		approved, outcome = true, "✅ Approved — running it now."
	case "deny":
		approved, outcome = false, "❌ Denied."
	case "always":
		allow := permissions.ActionAllow
		persist, approved, outcome = &allow, true, "✅ Approved — I won't ask again for this tool in this chat."
	case "never":
		deny := permissions.ActionDeny
		persist, approved, outcome = &deny, false, "⛔ Denied — I won't ask again for this tool in this chat."
	}
	if req.Restored {
		// M-F9: the waiting turn died with the old process —
		// resolving records the decision (and any Always/Never
		// rule); nothing runs now.
		switch decision {
		case "approve":
			outcome = "✅ Approved — recorded. The bot restarted since this was asked, so nothing ran; send the request again to run it."
		case "always":
			outcome = "✅ Approved — recorded, and I won't ask again for this tool in this chat. The bot restarted since this was asked, so nothing ran; send the request again to run it."
		}
	}
	if !gate.Resolve(id, approved, persist) {
		// Same toast as the not-pending branch: the resolve
		// lost the race to another tap or the timeout, and the
		// handler cannot tell which — one deterministic toast
		// for both, so the outcome never depends on the
		// tap/resolve interleave (F-A20-9; the precise
		// "already approved" toast is the open P3 F-A20-23).
		fmt.Fprintf(stderr, "%s: approval tap: request %s no longer pending during resolve (answered by another tap, or expired)\n", logPrefix, id)
		return gw.AnswerCallbackQuery(ctx, q.ID, approvalNoLongerPendingNotice)
	}
	fmt.Fprintf(stderr, "%s: approval tap: request %s resolved approved=%v\n", logPrefix, id, approved)
	cards.Forget(id)
	// Delete the resolved card: it was sent after the turn's status
	// message, so editing it into an outcome line leaves it below
	// the final response and buries it (live report 2027-01-01:
	// three "Approved" cards under the answer). The outcome reaches
	// the tapper as the callback toast below. If the delete fails,
	// fall back to the outcome edit with an EMPTY keyboard so no
	// live Approve/Deny buttons remain. Failures are logged, never
	// swallowed.
	if q.Message != nil {
		if err := gw.DeleteMessage(ctx, q.Message.Chat.ID, q.Message.MessageID); err != nil {
			fmt.Fprintf(stderr, "%s: approval tap: request %s card delete failed: %v\n", logPrefix, id, err)
			if err := gw.EditMessageTextMarkup(ctx, q.Message.Chat.ID, q.Message.MessageID, "⚠️ Approval request: "+outcome, InlineKeyboardMarkup{InlineKeyboard: [][]InlineKeyboardButton{}}); err != nil {
				fmt.Fprintf(stderr, "%s: approval tap: request %s outcome edit failed: %v\n", logPrefix, id, err)
			}
		}
	}
	return gw.AnswerCallbackQuery(ctx, q.ID, outcome)
}

// InstallApprovalCallbackHandler installs the gateway callback
// handler that resolves approval taps through gate: only the
// requester or the owner may answer (see
// HandleApprovalCallback). Callers must install this (or an
// equivalent) or approvals can never be answered — the gate
// prompts, but no tap reaches it.
//
// It is implemented on the callback router: the approval handler
// is the router's fallback (perm: taps and unparseable data
// alike), and the question handler is registered under "ask:"
// (a nil questions registry means "no questions": ask: taps are
// then answered as expired, exactly as before). One installed
// handler serves both the approval gate and the question asker —
// the gateway holds a single callback handler, and a second
// installer fails loudly instead of overwriting the first
// (F-A20-5/F-A20-6). Approval behaviour is unchanged: anything
// that is not an ask: tap goes to HandleApprovalCallback exactly
// as before.
//
// This is the compatibility installer for the test harnesses and
// for callers that wire approvals directly; the binaries use the
// framework's WireTelegram, which installs the same router.
func InstallApprovalCallbackHandler(gw *TelegramGateway, gate *permissions.Gate, ownerID int64, cards *ApprovalCards, questions *QuestionRegistry, logPrefix string) error {
	if err := gw.SetApprovalFallback(gate, ownerID, cards, logPrefix); err != nil {
		return fmt.Errorf("messaging: InstallApprovalCallbackHandler: %w", err)
	}
	// A duplicate "ask:" registration (the framework already
	// installed one) is a loud error (F-A20-5): silently
	// ignoring it hid a double-wiring bug. The handler is
	// registered even for a nil registry — an ask: tap with no
	// questions is answered as expired, never silently dropped.
	if err := gw.RegisterCallbackHandler(questionCallbackPrefix, questionCallbackHandler{questions: questions, logPrefix: logPrefix}); err != nil {
		return fmt.Errorf("messaging: InstallApprovalCallbackHandler: %w", err)
	}
	if err := gw.InstallCallbackRouter(); err != nil {
		return fmt.Errorf("messaging: InstallApprovalCallbackHandler: %w", err)
	}
	return nil
}
