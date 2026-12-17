// Package messaging — the Telegram /access card (owner order
// 2026-12-16): /access shows the current shared access mode with
// Default / Full buttons; one tap switches. Owner-only: a
// non-owner never sees the buttons and a non-owner tap is refused
// before anything is persisted. Switching persists access_mode to
// config, then uses the existing daemon restart mechanism (drain
// + supervisor/re-exec, the /restart path) because the tools
// registry reads the mode at build time — no live half-apply, no
// kill hack. Atlas reviews/promotes; Nova owns the mode itself.
package messaging

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/tools"
)

const accessCardCallbackPrefix = "acc:"

// AccessCardDeps is the app-side surface the card needs.
type AccessCardDeps struct {
	// Current returns the EFFECTIVE access mode (the mode the
	// running registry/gate enforce, until a restart applies a
	// saved switch).
	Current func() accessmode.Mode
	// Set persists the mode to config (access_mode).
	Set func(mode accessmode.Mode) error
	// Restart triggers the existing safe daemon restart.
	Restart func()
}

// AccessCard is the /access button card. It tracks the PENDING
// mode (saved to config, restart not yet applied) separately from
// the EFFECTIVE mode Current reports (P0-9, r216): status must
// never show the new mode as in force before the restart that
// rebuilds the registry/gate from config. pending is guarded by
// mu; Show and HandleCallback run on gateway goroutines.
type AccessCard struct {
	deps    AccessCardDeps
	ownerID int64
	mu      sync.Mutex
	pending accessmode.Mode
}

func (c *AccessCard) pendingMode() accessmode.Mode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pending
}

func (c *AccessCard) setPending(m accessmode.Mode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending = m
}

func NewAccessCard(deps AccessCardDeps, ownerID int64) *AccessCard {
	return &AccessCard{deps: deps, ownerID: ownerID}
}

func (c *AccessCard) CallbackPrefix() string { return accessCardCallbackPrefix }

func (c *AccessCard) isOwner(senderID, chatID int64) bool {
	return c != nil && c.ownerID != 0 && (senderID == c.ownerID || chatID == c.ownerID)
}

// accessCardText renders effective (●) plus pending when a switch
// is saved but the restart has not applied it yet. The Full line
// names the exceptions that remain in full mode (P0-9, verified in
// code at r216): fresh approval for critical actions, catastrophic
// hard-block, sensitive-window and credential-page refusals,
// embedded-credential refusal, env scrub for headless browser/
// desktop/hooks/MCP (shell/code + launched apps verbatim in
// full, r305/r314), desktop budget caps, cron gated-denied.
func accessCardText(current, pending accessmode.Mode) string {
	mark := func(m accessmode.Mode) string {
		if current.Normalize() == m {
			return " ●"
		}
		return ""
	}
	pendingLine := ""
	if pending != "" && pending.Normalize() != current.Normalize() {
		pendingLine = fmt.Sprintf("\n⏳ saved: %s — restart pending; still running %s.", pending.Normalize(), current.Normalize())
	}
	return fmt.Sprintf("🔐 Access mode: %s%s\n\n🛡 Default%s — strong security, sensitive paths blocked/gated.\n🔓 Full%s — main-user access, with named exceptions:\n• critical actions: fresh approval every time (never always-allow); catastrophic commands (rm -rf /, disk wipe, fork bomb) hard-blocked\n• sensitive window (bank / password-manager / OTP) capture refused; browser click/type on password/OTP/payment pages refused; embedded-credential URLs refused\n• env scrub stays for headless browser/desktop/hooks/MCP (shell/code and apps launched in full get your env)\n• desktop budget caps (15/turn, 120/hour); cron turns: gated tools denied\n\nTap to switch. Orion restarts to apply; until then the ● mode stays in force.", current.Normalize(), pendingLine, mark(accessmode.Default), mark(accessmode.Full))
}

func accessCardKeyboard() tools.InlineKeyboard {
	return tools.InlineKeyboard{Rows: [][]tools.InlineButton{{
		{Text: "🛡 Default", CallbackData: accessCardCallbackPrefix + "default"},
		{Text: "🔓 Full", CallbackData: accessCardCallbackPrefix + "full"},
	}}}
}

// Show sends the card to chatID. Non-owners get a plain refusal,
// never the buttons.
func (c *AccessCard) Show(ctx context.Context, gw tools.CallbackGateway, chatID, senderID int64) error {
	if c == nil || gw == nil {
		return fmt.Errorf("messaging: access card: not wired")
	}
	if !c.isOwner(senderID, chatID) {
		_, err := gw.SendText(ctx, chatID, "🔐 /access is owner-only.")
		return err
	}
	if c.deps.Current == nil {
		return fmt.Errorf("messaging: access card: Current is not wired")
	}
	_, err := gw.SendKeyboard(ctx, chatID, accessCardText(c.deps.Current(), c.pendingMode()), accessCardKeyboard())
	return err
}

// HandleCallback resolves one tap: owner-only, persist, restart.
func (c *AccessCard) HandleCallback(ctx context.Context, gw tools.CallbackGateway, q tools.CallbackQuery) error {
	if c == nil || gw == nil {
		return fmt.Errorf("messaging: access card: not wired")
	}
	if !c.isOwner(q.SenderID(), q.MessageChatID()) {
		return gw.AnswerCallback(ctx, q.CallbackID(), "Owner-only.")
	}
	mode, err := accessmode.Parse(strings.TrimPrefix(q.CallbackData(), accessCardCallbackPrefix))
	if err != nil || !strings.HasPrefix(q.CallbackData(), accessCardCallbackPrefix) {
		return gw.AnswerCallback(ctx, q.CallbackID(), "Unknown button.")
	}
	current := accessmode.Default
	if c.deps.Current != nil {
		current = c.deps.Current().Normalize()
	}
	if pending := c.pendingMode(); pending != "" && pending.Normalize() == mode && mode != current {
		return gw.AnswerCallback(ctx, q.CallbackID(), "Already saved: "+mode.String()+" — restart pending.")
	}
	if pending := c.pendingMode(); current == mode && (pending == "" || pending.Normalize() == mode) {
		return gw.AnswerCallback(ctx, q.CallbackID(), "Already "+mode.String()+".")
	}
	if c.deps.Set == nil {
		return gw.AnswerCallback(ctx, q.CallbackID(), "Access switch is not wired.")
	}
	if err := c.deps.Set(mode); err != nil {
		return gw.AnswerCallback(ctx, q.CallbackID(), "Could not save: "+err.Error())
	}
	c.setPending(mode)
	if q.HasMessage() {
		_ = gw.EditTextRemoveKeyboard(ctx, q.MessageChatID(), q.MessageID(),
			"🔐 Access mode: <b>"+mode.String()+"</b> saved. Restarting Orion to apply…")
	}
	if err := gw.AnswerCallback(ctx, q.CallbackID(), "Access mode: "+mode.String()); err != nil {
		return err
	}
	if c.deps.Restart != nil {
		c.deps.Restart()
	}
	return nil
}

// SetAccessCardFor installs the /access fast-path hook (before the
// per-chat turn lock, so the card answers mid-turn). Nil = the
// command falls through to the registry handler.
func (g *TelegramGateway) SetAccessCardFor(fn func(ctx context.Context, chatID, senderID int64) error) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.accessCardHook = fn
}

func (g *TelegramGateway) accessCardFor() func(ctx context.Context, chatID, senderID int64) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.accessCardHook
}
