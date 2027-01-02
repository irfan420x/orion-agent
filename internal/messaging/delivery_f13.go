package messaging

// F13 (stability 2026-12-26): final answer delivery.
//
// Before this, the final send discarded its outcome: sendFinalReply
// only logged, finalPlain reported a bare bool (and a failed owner
// edit — including a transport drop where the edit may have landed —
// degraded to a fresh whole-message resend), SendMessage lost how
// many chunks were confirmed, and the detached worker cleanup
// deleted the turnjob record unconditionally after the body. A
// network drop during the final send therefore lost the answer
// even though a durable record existed; a foreground turn had no
// durable copy at all once the offset advanced. Recovery resent
// the whole stored result, duplicating confirmed chunks, and an
// unknown outcome (server gave no reply, message may have landed)
// was indistinguishable from a definite failure.
//
// Now every final delivery returns a deliveryResult — delivered,
// partial, failed, or unknown — and the sendable final text, media
// references, and sent-parts accounting are kept in the turnjob
// record until delivery is confirmed:
//
//   - the final text (post-media, with footer/report) is stored
//     BEFORE the first send attempt, media refs before the first
//     upload, and each confirmed part is accounted durably before
//     the next part is sent;
//   - the record is deleted only after confirmed delivery (marked
//     delivered first, so a crash between mark and delete does not
//     resend); partial/failed/unknown keeps the record;
//   - recovery after a restart sends only the unconfirmed parts
//     and never reruns the turn/tool; an unknown part is resent
//     only after an explicit may-be-a-duplicate warning.
//
// No guarantee against duplicates when the server gives no reply:
// an unknown part may already have arrived, and resending it (with
// the warning) can duplicate it. That is stated, not hidden.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// deliveryOutcome is the confirmed state of one final delivery.
type deliveryOutcome int

const (
	// deliveryDelivered: every part confirmed by the server.
	deliveryDelivered deliveryOutcome = iota
	// deliveryPartial: some parts confirmed, the rest definitely
	// not accepted (the server replied with an error).
	deliveryPartial
	// deliveryFailed: no part confirmed and the server definitely
	// did not accept the send (it replied with an error).
	deliveryFailed
	// deliveryUnknown: the server gave no reply for a part (transport
	// drop, timeout, undecodable response): it may or may not have
	// landed. SentParts still counts the parts confirmed before it.
	deliveryUnknown
)

func (o deliveryOutcome) String() string {
	switch o {
	case deliveryDelivered:
		return "delivered"
	case deliveryPartial:
		return "partial"
	case deliveryFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// deliveryPending is the stored state of a final that is stored
// durably but whose send has not concluded yet.
const deliveryPending = "pending"

// deliveryResult is what a final send returns: the outcome plus
// the sent-parts accounting (confirmed parts out of total parts).
type deliveryResult struct {
	Outcome    deliveryOutcome
	SentParts  int
	TotalParts int
	Err        error
}

func (r deliveryResult) confirmed() bool { return r.Outcome == deliveryDelivered }

// classifyDeliveryError separates a definite rejection from an
// unknown outcome. An apiError means the server replied and did
// not accept the message — resending cannot duplicate it. Anything
// else (transport error, timeout, context cancel, undecodable
// response) means no reply was received: the message may have
// landed, so the outcome is unknown and a resend may duplicate.
func classifyDeliveryError(err error) deliveryOutcome {
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		return deliveryFailed
	}
	return deliveryUnknown
}

// sendTextParts sends text as splitMessage chunks starting at part
// start (parts before start are already confirmed and are never
// resent). After each confirmed chunk, onConfirmed(sent) durably
// accounts it before the next chunk is sent; an accounting failure
// stops the send as unknown — that chunk is confirmed by the
// server but not in the durable accounting, so a restart may
// resend it and must say so.
func (g *TelegramGateway) sendTextParts(ctx context.Context, chatID int64, text string, start int, onConfirmed func(sent int) error) deliveryResult {
	return g.sendTextPartsMode(ctx, chatID, text, start, onConfirmed, false)
}

// sendTextPartsMode with html=true renders each chunk's markdown
// as Telegram HTML (plain fallback inside SendMessageHTML).
func (g *TelegramGateway) sendTextPartsMode(ctx context.Context, chatID int64, text string, start int, onConfirmed func(sent int) error, html bool) deliveryResult {
	var chunks []string
	if html {
		chunks = telegramMarkdownParts(text)
	} else {
		chunks = splitMessage(text)
	}
	if text == "" {
		chunks = nil
	}
	total := len(chunks)
	sent := start
	if sent < 0 {
		sent = 0
	}
	if sent >= total {
		return deliveryResult{Outcome: deliveryDelivered, SentParts: total, TotalParts: total}
	}
	for i := sent; i < total; i++ {
		var err error
		if html {
			_, err = g.SendMessageHTML(ctx, chatID, chunks[i])
		} else {
			err = g.sendMessageOnce(ctx, chatID, chunks[i])
		}
		if err != nil {
			outcome := classifyDeliveryError(err)
			if outcome == deliveryFailed && sent > 0 {
				outcome = deliveryPartial
			}
			return deliveryResult{
				Outcome: outcome, SentParts: sent, TotalParts: total,
				Err: fmt.Errorf("messaging: telegram sendMessage chunk %d: %w", i, err),
			}
		}
		if onConfirmed != nil {
			if err := onConfirmed(sent + 1); err != nil {
				return deliveryResult{
					Outcome: deliveryUnknown, SentParts: sent, TotalParts: total,
					Err: fmt.Errorf("messaging: telegram sendMessage chunk %d confirmed but accounting failed: %w", i, err),
				}
			}
		}
		sent++
	}
	return deliveryResult{Outcome: deliveryDelivered, SentParts: sent, TotalParts: total}
}

// finalDelivery tracks one turn's final answer from store-before-
// send to confirmed delivery. It is inactive (delivery still
// returns its outcome, nothing is kept) when inbox persistence is
// off or the update has no id — the same opt-in boundary as the
// F12 detach record.
type finalDelivery struct {
	g        *TelegramGateway
	chatID   int64
	updateID int64
	baseText string // the user's request, for a created record
	gate     *detachTransition

	stored    bool // a durable record holds the final
	finished  bool // finish() ran
	confirmed bool // delivery confirmed, record may be removed
	result    deliveryResult
	lastText  string
	mediaRefs []turnJobMedia
	mediaUnk  bool // a media upload outcome is unknown
}

func newFinalDelivery(g *TelegramGateway, chatID, updateID int64, baseText string, gate *detachTransition) *finalDelivery {
	return &finalDelivery{g: g, chatID: chatID, updateID: updateID, baseText: baseText, gate: gate}
}

func (d *finalDelivery) active() bool {
	return d != nil && d.g != nil && d.g.inboxDir != "" && d.updateID != 0
}

// store upserts the record through the detach gate when there is
// one, so storing the final can never interleave with the timer
// persisting the running job over it (F12 transition).
func (d *finalDelivery) store(what string, fn func(*turnJob)) error {
	if !d.active() {
		return nil
	}
	do := func() error {
		return d.g.upsertTurnJob(d.chatID, d.updateID, turnJob{
			UpdateID: d.updateID, ChatID: d.chatID, Text: d.baseText, StartedAt: time.Now(),
		}, fn)
	}
	var err error
	if d.gate != nil {
		err = d.gate.workerFinal(do)
	} else {
		err = do()
	}
	if err != nil {
		d.g.logf("telegram poll: turnjob %s store chat %d update %d failed: %v", what, d.chatID, d.updateID, err)
		return err
	}
	d.stored = true
	return nil
}

// storeMediaPlan keeps the media references and a sendable text
// (cleaned reply + footer) before the first upload, so a crash
// mid-media recovers the remaining files and the answer instead
// of losing both or resending confirmed files.
func (d *finalDelivery) storeMediaPlan(planText string, refs []turnJobMedia) {
	if d == nil || len(refs) == 0 {
		return
	}
	d.mediaRefs = append([]turnJobMedia(nil), refs...)
	d.lastText = planText
	_ = d.store("media plan", func(j *turnJob) {
		j.Done = true
		j.Result = planText
		j.TotalParts = len(splitMessage(planText))
		j.SentParts = 0
		j.Delivery = deliveryPending
		j.Media = append([]turnJobMedia(nil), refs...)
	})
}

// mediaOutcome accounts one upload's outcome durably before the
// next file is sent. Unknown is explicit: the file may have
// arrived, and recovery warns before resending it.
func (d *finalDelivery) mediaOutcome(idx int, state string) {
	if d == nil {
		return
	}
	if state == mediaStateUnknown {
		d.mediaUnk = true
	}
	if idx >= 0 && idx < len(d.mediaRefs) {
		d.mediaRefs[idx].State = state
	}
	if !d.active() || !d.stored {
		return
	}
	refs := append([]turnJobMedia(nil), d.mediaRefs...)
	_ = d.store("media accounting", func(j *turnJob) { j.Media = refs })
}

// storeFinal keeps the exact sendable final text before the first
// send attempt. A store failure does not block delivery — the
// answer still goes out — but finish() retries the store if the
// delivery then fails, and logs if the answer cannot be kept.
func (d *finalDelivery) storeFinal(text string) {
	if d == nil || text == "" {
		return
	}
	if d.finished && !d.confirmed {
		// An unconfirmed final is already kept; a later text
		// (panic apology after a partial final) must not
		// overwrite its accounting.
		d.g.logf("telegram poll: final for chat %d update %d already kept unconfirmed (%s %d/%d parts); not overwriting",
			d.chatID, d.updateID, d.result.Outcome, d.result.SentParts, d.result.TotalParts)
		return
	}
	d.lastText = text
	refs := d.mediaRefs
	_ = d.store("final", func(j *turnJob) {
		j.Done = true
		j.Result = text
		j.TotalParts = len(splitMessage(text))
		j.SentParts = 0
		j.Delivery = deliveryPending
		if len(refs) > 0 {
			j.Media = append([]turnJobMedia(nil), refs...)
		}
	})
}

// partConfirmed durably accounts confirmed text parts. The final
// part needs no separate write: finish() marks delivered.
func (d *finalDelivery) partConfirmed(sent int) error {
	if !d.active() || !d.stored {
		return nil
	}
	if d.lastText != "" && sent >= len(splitMessage(d.lastText)) {
		return nil
	}
	return d.store("sent-parts accounting", func(j *turnJob) {
		j.SentParts = sent
		j.Delivery = deliveryPartial.String()
	})
}

// finish records the delivery outcome: confirmed delivery marks
// the record delivered and removes it; anything else keeps the
// record with its outcome and accounting for recovery. A text
// delivery confirmed while a media outcome is unknown still
// keeps the record — the file is unconfirmed.
func (d *finalDelivery) finish(res deliveryResult) {
	if d == nil || d.finished {
		return
	}
	d.finished = true
	d.result = res
	if !d.active() {
		d.confirmed = res.confirmed() && !d.mediaUnk
		return
	}
	if res.confirmed() && !d.mediaUnk {
		d.confirmed = true
		if d.stored {
			// Mark delivered before removing: a crash between
			// the two leaves a delivered record recovery
			// cleans up without resending.
			_ = d.store("delivered mark", func(j *turnJob) {
				j.Delivery = deliveryDelivered.String()
				j.SentParts = j.TotalParts
			})
			if err := d.g.updateTurnJob(d.chatID, d.updateID, func(*turnJob) bool { return false }); err != nil {
				d.g.logf("telegram poll: turnjob cleanup chat %d update %d failed: %v", d.chatID, d.updateID, err)
			}
		}
		return
	}
	outcome := res.Outcome
	if res.confirmed() && d.mediaUnk {
		outcome = deliveryUnknown
	}
	d.g.logf("telegram poll: final delivery chat %d update %d %s (%d/%d parts confirmed); keeping the record for recovery: %v",
		d.chatID, d.updateID, outcome, res.SentParts, res.TotalParts, res.Err)
	text, refs := d.lastText, d.mediaRefs
	_ = d.store("unconfirmed final", func(j *turnJob) {
		j.Done = true
		if text != "" {
			j.Result = text
			j.TotalParts = res.TotalParts
		}
		j.SentParts = res.SentParts
		j.Delivery = outcome.String()
		if len(refs) > 0 {
			j.Media = append([]turnJobMedia(nil), refs...)
		}
	})
	if !d.stored {
		d.g.logf("telegram poll: final for chat %d update %d could not be kept durably; it may be lost", d.chatID, d.updateID)
	}
}

// keepRecord reports whether the durable record must survive the
// worker cleanup leg: a stored final that is not confirmed.
func (d *finalDelivery) keepRecord() bool {
	return d != nil && d.stored && !d.confirmed
}

const unknownDeliveryWarning = "⚠️ The previous answer may already have arrived — the connection dropped before Telegram confirmed it. Sending the remaining part again; it may be a duplicate."

// deliverRecoveredJob delivers a stored final after a restart:
// remaining media first (confirmed files are never resent, an
// unknown file is resent only after an explicit warning), then
// the unconfirmed text parts. The record is removed only when
// everything is confirmed; otherwise its outcome and accounting
// are updated and it stays for the next restart. The turn/tool
// never reruns — only the stored sendable final is sent.
func (g *TelegramGateway) deliverRecoveredJob(ctx context.Context, j turnJob) {
	chatID := j.ChatID
	var notes []string
	for i, ref := range j.Media {
		if ref.State == mediaStateSent || ref.State == mediaStateFailed {
			continue
		}
		if ref.State == mediaStateUnknown {
			warn := fmt.Sprintf("⚠️ A file from the previous answer (%s) may already have arrived — the connection dropped before Telegram confirmed it. Sending it again; it may be a duplicate.", filepath.Base(ref.Path))
			if res := g.sendTextParts(ctx, chatID, warn, 0, nil); !res.confirmed() {
				g.logf("telegram poll: turnjob recovery warning chat %d update %d %s: %v", chatID, j.UpdateID, res.Outcome, res.Err)
				return
			}
		}
		path, method := ref.Path, ref.Method
		if g.mediaCfg.Enabled {
			resolved, _, reason := validateMediaPathMode(ref.Path, g.mediaAllow, g.mediaCfg.MaxBytes, g.mediaMode)
			if reason != "" {
				j.Media[i].State = mediaStateFailed
				notes = append(notes, "⛔ Could not send "+filepath.Base(ref.Path)+": "+reason)
				g.persistRecoveredJob(j)
				continue
			}
			path = resolved
			method = routeMedia(filepath.Ext(resolved))
		}
		if err := g.uploadMedia(ctx, chatID, method, path); err != nil {
			if classifyDeliveryError(err) == deliveryUnknown {
				j.Media[i].State = mediaStateUnknown
				j.Delivery = deliveryUnknown.String()
				g.persistRecoveredJob(j)
				g.logf("telegram poll: turnjob recovery media chat %d update %d unknown (may have arrived): %v", chatID, j.UpdateID, err)
				return
			}
			j.Media[i].State = mediaStateFailed
			notes = append(notes, "⛔ Could not send "+filepath.Base(ref.Path)+": "+shortUploadError(err))
			g.persistRecoveredJob(j)
			continue
		}
		j.Media[i].State = mediaStateSent
		g.persistRecoveredJob(j)
	}

	total := j.TotalParts
	if total <= 0 && j.Result != "" {
		total = len(splitMessage(j.Result))
	}
	sent := j.SentParts
	if sent < 0 {
		sent = 0
	}
	if sent > total {
		sent = total
	}
	if j.Delivery == deliveryUnknown.String() && sent < total {
		if res := g.sendTextParts(ctx, chatID, unknownDeliveryWarning, 0, nil); !res.confirmed() {
			g.logf("telegram poll: turnjob recovery warning chat %d update %d %s: %v", chatID, j.UpdateID, res.Outcome, res.Err)
			return
		}
	}
	res := g.sendTextParts(ctx, chatID, j.Result, sent, func(confirmed int) error {
		j.SentParts = confirmed
		j.Delivery = deliveryPartial.String()
		return g.persistRecoveredJobE(j)
	})
	if !res.confirmed() {
		j.SentParts = res.SentParts
		j.TotalParts = res.TotalParts
		j.Delivery = res.Outcome.String()
		g.persistRecoveredJob(j)
		g.logf("telegram poll: turnjob recovery chat %d update %d %s (%d/%d parts confirmed); keeping the record: %v",
			chatID, j.UpdateID, res.Outcome, res.SentParts, res.TotalParts, res.Err)
		return
	}
	if len(notes) > 0 {
		if nres := g.sendTextParts(ctx, chatID, strings.Join(notes, "\n"), 0, nil); !nres.confirmed() {
			g.logf("telegram poll: turnjob recovery note chat %d update %d %s: %v", chatID, j.UpdateID, nres.Outcome, nres.Err)
		}
	}
	j.Delivery = deliveryDelivered.String()
	j.SentParts = total
	j.TotalParts = total
	g.persistRecoveredJob(j)
	if err := g.updateTurnJob(chatID, j.UpdateID, func(*turnJob) bool { return false }); err != nil {
		g.logf("telegram poll: turnjob recovery cleanup chat %d update %d failed: %v", chatID, j.UpdateID, err)
	}
}

// persistRecoveredJobE writes the recovery accounting back into
// the record (upsert: the record is the one being recovered).
func (g *TelegramGateway) persistRecoveredJobE(j turnJob) error {
	return g.upsertTurnJob(j.ChatID, j.UpdateID, j, func(dst *turnJob) { *dst = j })
}

func (g *TelegramGateway) persistRecoveredJob(j turnJob) {
	if err := g.persistRecoveredJobE(j); err != nil {
		g.logf("telegram poll: turnjob recovery accounting chat %d update %d failed: %v", j.ChatID, j.UpdateID, err)
	}
}
