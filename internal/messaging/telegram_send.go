package messaging

import (
	"context"
	"strings"
)

// SendChatAction sends a chat action (e.g. "typing") to chatID, so the
// user sees the bot working while a turn runs.
func (g *TelegramGateway) SendChatAction(ctx context.Context, chatID int64, action string) error {
	_, err := g.call(ctx, "sendChatAction", nil, struct {
		ChatID int64  `json:"chat_id"`
		Action string `json:"action"`
	}{ChatID: chatID, Action: action})
	return err
}

// EditMessageText edits messageID in chatID in place with new HTML
// text. Telegram's "message is not modified" error (the new text is
// identical to the current text) is treated as success: it must not
// fail the turn. A 400 "can't parse entities" rejection is retried
// exactly once as plain text (see SendMessageHTML); no other error
// is retried.
func (g *TelegramGateway) EditMessageText(ctx context.Context, chatID, messageID int64, htmlText string) error {
	_, err := g.call(ctx, "editMessageText", nil, struct {
		ChatID    int64  `json:"chat_id"`
		MessageID int64  `json:"message_id"`
		Text      string `json:"text"`
		ParseMode string `json:"parse_mode"`
	}{ChatID: chatID, MessageID: messageID, Text: htmlText, ParseMode: "HTML"})
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	if err != nil && isParseEntitiesError(err) {
		logParseFallback("editMessageText", err)
		return g.EditMessageTextPlain(ctx, chatID, messageID, htmlText)
	}
	return err
}

// EditMessageTextMarkup edits messageID in chatID in place with new
// HTML text AND a replacement inline keyboard. It is EditMessageText
// with a reply_markup: pass an empty InlineKeyboardMarkup to REMOVE
// the keyboard. That is what an expired approval card needs —
// without it the dead card keeps live-looking Approve/Deny buttons,
// and a tap on them (answered only with a transient "expired"
// toast) looks exactly like a broken button (the rc8 incident:
// the user tapped Approve on a card whose request had already
// timed out). The "message is not modified" tolerance and the
// one-shot plain-text parse fallback apply exactly as in
// EditMessageText.
func (g *TelegramGateway) EditMessageTextMarkup(ctx context.Context, chatID, messageID int64, htmlText string, markup InlineKeyboardMarkup) error {
	_, err := g.call(ctx, "editMessageText", nil, struct {
		ChatID      int64                `json:"chat_id"`
		MessageID   int64                `json:"message_id"`
		Text        string               `json:"text"`
		ParseMode   string               `json:"parse_mode"`
		ReplyMarkup InlineKeyboardMarkup `json:"reply_markup"`
	}{ChatID: chatID, MessageID: messageID, Text: htmlText, ParseMode: "HTML", ReplyMarkup: markup})
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	if err != nil && isParseEntitiesError(err) {
		// Plain-text retry, exactly once, markup preserved: dropping
		// the reply_markup would leave the old keyboard in place.
		logParseFallback("editMessageText", err)
		_, err = g.call(ctx, "editMessageText", nil, struct {
			ChatID      int64                `json:"chat_id"`
			MessageID   int64                `json:"message_id"`
			Text        string               `json:"text"`
			ReplyMarkup InlineKeyboardMarkup `json:"reply_markup"`
		}{ChatID: chatID, MessageID: messageID, Text: htmlText, ReplyMarkup: markup})
		if err != nil && strings.Contains(err.Error(), "message is not modified") {
			return nil
		}
	}
	return err
}

// DeleteMessage removes messageID from chatID. A resolved approval
// card is deleted rather than edited into an outcome line: the card
// was sent after the turn's status message, so an edited outcome
// stays below the final response and buries it (live report
// 2027-01-01). The outcome still reaches the tapper as the callback
// toast.
func (g *TelegramGateway) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	_, err := g.call(ctx, "deleteMessage", nil, struct {
		ChatID    int64 `json:"chat_id"`
		MessageID int64 `json:"message_id"`
	}{ChatID: chatID, MessageID: messageID})
	return err
}

// EditMessageTextPlain edits messageID in chatID in place with new
// PLAIN text (no parse_mode): the streamed-reply counterpart of
// EditMessageText. Model reply text is plain on the whole-message
// path (SendMessage sends no parse_mode), so its progressive edits
// are plain too — partial markup in an intermediate edit can never
// fail with a parse error, and the final edit is byte-identical to
// what SendMessage would have sent. The "message is not modified"
// tolerance matches EditMessageText.
func (g *TelegramGateway) EditMessageTextPlain(ctx context.Context, chatID, messageID int64, text string) error {
	_, err := g.call(ctx, "editMessageText", nil, struct {
		ChatID    int64  `json:"chat_id"`
		MessageID int64  `json:"message_id"`
		Text      string `json:"text"`
	}{ChatID: chatID, MessageID: messageID, Text: text})
	if err != nil && strings.Contains(err.Error(), "message is not modified") {
		return nil
	}
	return err
}

// BotCommand is one entry of the bot's /commands menu.
type BotCommand struct {
	Name        string `json:"command"`
	Description string `json:"description"`
}

// SetMyCommands replaces the bot's command menu (the list shown when
// the user types "/" in Telegram).
func (g *TelegramGateway) SetMyCommands(ctx context.Context, cmds []BotCommand) error {
	if cmds == nil {
		cmds = []BotCommand{}
	}
	type scope struct {
		Type string `json:"type"`
	}
	type payload struct {
		Commands []BotCommand `json:"commands"`
		Scope    *scope       `json:"scope,omitempty"`
	}
	if _, err := g.call(ctx, "setMyCommands", nil, payload{Commands: cmds}); err != nil {
		return err
	}
	// A stale all_private_chats scoped list shadows the default
	// scope in private chats (owner saw /access missing from the
	// menu button list), so publish the same list there too.
	_, err := g.call(ctx, "setMyCommands", nil, payload{Commands: cmds, Scope: &scope{Type: "all_private_chats"}})
	return err
}

// telegramUTF16Units counts s in UTF-16 code units, the unit
// Telegram's MaxMessageLength limit is measured in (Bot API
// entity offsets/lengths are UTF-16): BMP runes (ASCII, Bengali)
// count 1, astral-plane runes (most emoji) count 2. Capping by
// rune count alone lets an emoji-heavy reply pass locally and be
// rejected MESSAGE_TOO_LONG by Telegram (utf16split638). Pure
// rune logic, no OS dependency.
func telegramUTF16Units(runes []rune) int {
	n := 0
	for _, r := range runes {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// telegramPrefixRunes returns how many leading runes fit in
// maxUnits UTF-16 code units (never splitting a surrogate pair:
// an astral rune that would straddle the budget is left out).
func telegramPrefixRunes(runes []rune, maxUnits int) int {
	units := 0
	for i, r := range runes {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > maxUnits {
			return i
		}
		units += w
	}
	return len(runes)
}

// splitMessage splits text into chunks of at most MaxMessageLength
// UTF-16 code units (Telegram's limit unit; see
// telegramUTF16Units), so multi-byte characters are never split
// mid-rune and astral runes never push a chunk over the limit. A
// chunk break lands on a paragraph break when one sits in the
// last splitBoundaryWindow units before the cap, else on a word
// boundary there, else hard at the cap (one huge token) — a long
// reply reads as ordered paragraphs, not mid-word fragments
// (M-J5). Chunks reassemble byte-for-byte: the boundary character
// stays at the end of its chunk. The whole-message and streamed
// paths share this splitter, so both deliver the same chunks in
// the same order. BMP-only text chunks exactly as the old rune
// cap did (1 unit per rune).
const splitBoundaryWindow = 512

func splitMessage(text string) []string {
	runes := []rune(text)
	if telegramUTF16Units(runes) <= MaxMessageLength {
		return []string{text}
	}
	chunks := make([]string, 0, len(runes)/MaxMessageLength+1)
	for telegramUTF16Units(runes) > MaxMessageLength {
		cut := telegramPrefixRunes(runes, MaxMessageLength)
		windowStart := telegramPrefixRunes(runes, MaxMessageLength-splitBoundaryWindow)
		// Prefer the last paragraph break in the window, then
		// the last space; the cut is just after the boundary.
		for _, boundary := range []rune{'\n', ' '} {
			found := -1
			for i := cut - 1; i >= windowStart; i-- {
				if runes[i] == boundary {
					found = i
					break
				}
			}
			if found >= 0 {
				cut = found + 1
				break
			}
		}
		chunks = append(chunks, string(runes[:cut]))
		runes = runes[cut:]
	}
	if len(runes) > 0 {
		chunks = append(chunks, string(runes))
	}
	return chunks
}

// SendMessage sends text to chatID. Text longer than 4096 characters is
// split into multiple messages, in order. An empty text is a no-op
// returning nil. The first failing chunk aborts the send and its error
// is returned wrapped with the chunk index. Callers that need the
// delivered/partial/failed/unknown outcome and sent-parts
// accounting (final answers, F13) use sendTextParts directly.
func (g *TelegramGateway) SendMessage(ctx context.Context, chatID int64, text string) error {
	return g.sendTextParts(ctx, chatID, text, 0, nil).Err
}
