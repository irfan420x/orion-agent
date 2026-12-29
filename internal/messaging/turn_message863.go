package messaging

// Single Telegram message owner for one turn (turnmsg863, owner
// order 2026-12-16): one task = ONE message edited in place
// showing progress; the final state is ONLY the response; extra
// messages only as many as a long final needs (splitMessage
// chunks past the first).
//
// Before this, the terminal card (HTML, own msgID) and the reply
// streamer (plain, own msgID) created separate messages, and a
// card turn retired the streamed message to a pointer and sent
// the final fresh — up to 3 messages, progress left standing.
// Now both progress surfaces edit the first claimed message id,
// and the first final replaces it in place. Later finals (steered
// leftovers, each its own task) go fresh in order, so visual
// order is preserved and no final overwrites an earlier one.
// A failed final edit degrades to the fresh whole-message send.
//
// Residual separate messages (named, not hidden): approval and
// question cards, the detach ack, media files, and the one
// capped edit-failure fallback card (final replaces the newest;
// the stale progress message remains only on that failure path).

import (
	"context"
	"errors"
	"sync"
)

var errTurnMessageFinalised863 = errors.New("messaging: turn message already finalised")

type turnMessage863 struct {
	g      *TelegramGateway
	ctx    context.Context
	chatID int64

	// mu serialises claim/progress/final network calls so a
	// progress edit can never land after the final edit.
	mu        sync.Mutex
	msgID     int64 // 0 until first progress message claimed
	finalised bool  // first final claimed the message (or failed trying)
	// htmlEditFailed: last card edit failed, so the next card
	// "send" (cardSyncer's one capped fallback) creates a fresh
	// message and reclaims ownership instead of re-editing a
	// dead message.
	htmlEditFailed bool
	onID           func(int64)
	// onSendStart/onSendEnd bracket a creation send (first
	// progress message, or the fresh fallback after an edit
	// failure) so the busy state knows a turn message is being
	// created whose id is not noted yet (ciflake1352): a reply
	// to it can arrive before the send response is processed,
	// and the queue-mode steer decision waits for the bracket
	// to close. onID fires inside the bracket, before
	// onSendEnd, so waiters wake with the id already noted.
	onSendStart func()
	onSendEnd   func()
}

func newTurnMessage863(g *TelegramGateway, ctx context.Context, chatID int64) *turnMessage863 {
	return &turnMessage863{g: g, ctx: ctx, chatID: chatID}
}

func (o *turnMessage863) claimed() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.msgID != 0
}

func (o *turnMessage863) isFinalised() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.finalised
}

// sendHTML is the cardSyncer send seam: first progress creates
// the owner message; later card renders edit it in place.
func (o *turnMessage863) sendHTML(text string) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finalised {
		return 0, errTurnMessageFinalised863
	}
	if o.msgID != 0 && !o.htmlEditFailed {
		if err := o.g.EditMessageText(o.ctx, o.chatID, o.msgID, text); err != nil {
			o.htmlEditFailed = true
			return 0, err
		}
		return o.msgID, nil
	}
	if o.onSendStart != nil {
		o.onSendStart()
	}
	if o.onSendEnd != nil {
		// Deferred so a panic in the send (or onID) still
		// closes the pending bracket (hungsend1354); onID
		// fires before return, so waiters still wake with
		// the id noted.
		defer o.onSendEnd()
	}
	id, err := o.g.SendMessageHTML(o.ctx, o.chatID, text)
	if err == nil {
		o.msgID = id
		o.htmlEditFailed = false
		if o.onID != nil {
			o.onID(id)
		}
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

// editHTML is the cardSyncer edit seam: always the owner message.
func (o *turnMessage863) editHTML(_ int64, text string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finalised {
		return errTurnMessageFinalised863
	}
	if o.msgID == 0 {
		return errTurnMessageFinalised863
	}
	err := o.g.EditMessageText(o.ctx, o.chatID, o.msgID, text)
	o.htmlEditFailed = err != nil
	return err
}

// sendPlain is the reply-streamer creation seam: streamed text
// edits the owner message when the card claimed it first.
func (o *turnMessage863) sendPlain(text string) (int64, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finalised {
		return 0, errTurnMessageFinalised863
	}
	if o.msgID != 0 {
		if err := o.g.EditMessageTextPlain(o.ctx, o.chatID, o.msgID, text); err != nil {
			return 0, err
		}
		return o.msgID, nil
	}
	if o.onSendStart != nil {
		o.onSendStart()
	}
	if o.onSendEnd != nil {
		defer o.onSendEnd() // panic-safe bracket close (hungsend1354)
	}
	id, err := o.g.SendMessageReturningID(o.ctx, o.chatID, text)
	if err == nil {
		o.msgID = id
		if o.onID != nil {
			o.onID(id)
		}
	}
	if err != nil {
		return 0, err
	}
	return id, nil
}

// editPlain is the reply-streamer edit seam: always the owner.
func (o *turnMessage863) editPlain(_ int64, text string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finalised {
		return errTurnMessageFinalised863
	}
	if o.msgID == 0 {
		return errTurnMessageFinalised863
	}
	return o.g.EditMessageTextPlain(o.ctx, o.chatID, o.msgID, text)
}

// finalPlain delivers the first final as the owner message's
// final state; see finalPlainTracked. It returns false when the
// caller must send the final fresh.
func (o *turnMessage863) finalPlain(text string) bool {
	handled, _ := o.finalPlainTracked(text, nil)
	return handled
}

// finalPlainTracked is finalPlain with the F13 delivery outcome:
// chunk 1 replaces all progress text in place, further
// splitMessage chunks go as new messages (the long-final
// allowance), each confirmed part accounted via onConfirmed
// before the next is sent. It returns handled=false when there
// is no owner message, the owner was already finalised by an
// earlier final, or the final edit definitely failed (the
// server replied and did not accept it) — the caller then sends
// the final fresh, exactly the pre-owner degradation. An edit
// whose outcome is unknown (no reply: it may have landed) is
// handled=true with an unknown result: a fresh whole-message
// resend could duplicate the answer, so the kept record's
// recovery warns before resending instead. The first call
// finalises the owner even on failure, so a later leftover
// final can never edit stale progress above an already-sent
// fresh final.
func (o *turnMessage863) finalPlainTracked(text string, onConfirmed func(sent int) error) (bool, deliveryResult) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.finalised || text == "" {
		// An empty final delivers nothing; it must not burn the
		// owner message (Vega turnmsg863 probe residual).
		return false, deliveryResult{}
	}
	o.finalised = true
	if o.msgID == 0 {
		return false, deliveryResult{}
	}
	chunks := splitMessage(text)
	total := len(chunks)
	if err := o.g.EditMessageText(o.ctx, o.chatID, o.msgID, MarkdownToTelegramHTML(chunks[0])); err != nil {
		if classifyDeliveryError(err) == deliveryUnknown {
			return true, deliveryResult{Outcome: deliveryUnknown, SentParts: 0, TotalParts: total, Err: err}
		}
		return false, deliveryResult{}
	}
	sent := 1
	if onConfirmed != nil {
		if err := onConfirmed(sent); err != nil {
			return true, deliveryResult{Outcome: deliveryUnknown, SentParts: 0, TotalParts: total, Err: err}
		}
	}
	for _, chunk := range chunks[1:] {
		if _, err := o.g.SendMessageHTML(o.ctx, o.chatID, MarkdownToTelegramHTML(chunk)); err != nil {
			outcome := classifyDeliveryError(err)
			if outcome == deliveryFailed {
				outcome = deliveryPartial
			}
			o.g.logf("telegram turnmsg863: follow-up chunk send to chat %d %s: %v", o.chatID, outcome, err)
			return true, deliveryResult{Outcome: outcome, SentParts: sent, TotalParts: total, Err: err}
		}
		if onConfirmed != nil {
			if err := onConfirmed(sent + 1); err != nil {
				return true, deliveryResult{Outcome: deliveryUnknown, SentParts: sent, TotalParts: total, Err: err}
			}
		}
		sent++
	}
	return true, deliveryResult{Outcome: deliveryDelivered, SentParts: sent, TotalParts: total}
}
