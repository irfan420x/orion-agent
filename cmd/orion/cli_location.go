//go:build !windows

package main

// CLI location consent adapter (owner order 2026-12-15). A
// terminal has no location sensor to prompt, so explicit manual
// entry IS the native consent: --origin <place|lat,lon> on
// run/chat, /location inside the REPL. Nothing is read silently;
// declining means naming a place in the prompt, which the model
// uses as near=<place>. The origin lives in the App's shared
// store under the cli surface key, memory only, 30-minute expiry
// — the same contract as Telegram and the control UI.

import (
	"context"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/origin"
)

// cliOriginKey is the CLI session's store key. One REPL/run at a
// time owns it; concurrent CLI processes have separate stores.
func cliOriginKey() string {
	return origin.Key(messaging.SurfaceCLI, "local")
}

// setCLIOrigin parses and stores a manual origin (--origin flag).
func setCLIOrigin(store *origin.Store, text string) error {
	o, err := origin.ParseManual(text)
	if err != nil {
		return err
	}
	return store.Put(cliOriginKey(), o, 0)
}

// handleCLILocation intercepts /location lines in the REPL. It
// returns handled=false for ordinary chat text.
func handleCLILocation(store *origin.Store, input string) (string, bool) {
	trimmed := strings.TrimSpace(input)
	if trimmed != "/location" && !strings.HasPrefix(trimmed, "/location ") {
		return "", false
	}
	args := strings.TrimSpace(strings.TrimPrefix(trimmed, "/location"))
	switch strings.ToLower(args) {
	case "":
		return "📍 টার্মিনালে লোকেশন সেন্সর নেই — এলাকার নাম দিন: /location <place> (যেমন /location Kaki Bukit Singapore) অথবা /location <lat,lon>। " +
			"৩০ মিনিট মনে থাকবে, শুধু কাছের জায়গা/রুট খুঁজতে। /location status, /location clear।", true
	case "clear", "off", "forget":
		// Cover a control-UI grant in the same store too, so
		// "forgotten now" is never a lie. (In practice the CLI is
		// a separate process from the daemon's control UI, so the
		// grant normally lives in the daemon's store and is
		// cleared from Telegram — the UI text says so.)
		cleared := store.Clear(cliOriginKey())
		cleared = store.Clear(origin.ControlUIOwnerKey()) || cleared
		if cleared {
			return "📍 Location cleared — forgotten now.", true
		}
		return "📍 No location was held — nothing to clear.", true
	case "status":
		o, ok := store.Get(cliOriginKey())
		grant, grantOK := store.Get(origin.ControlUIOwnerKey())
		switch {
		case ok && grantOK:
			return fmt.Sprintf("📍 Holding %s for nearby searches, expiring %s (plus a control-UI location grant expiring %s). /location clear forgets both.",
				o.Describe(), o.ExpiresAt.Format("15:04"), grant.ExpiresAt.Format("15:04")), true
		case ok:
			return fmt.Sprintf("📍 Holding %s for nearby searches, expiring %s. /location clear forgets it.",
				o.Describe(), o.ExpiresAt.Format("15:04")), true
		case grantOK:
			return fmt.Sprintf("📍 Holding %s from the control UI for nearby searches, expiring %s. /location clear forgets it.",
				grant.Describe(), grant.ExpiresAt.Format("15:04")), true
		default:
			return "📍 No location set. /location <place> sets one for 30 minutes.", true
		}
	default:
		o, err := origin.ParseManual(args)
		if err != nil {
			return fmt.Sprintf("❌ %v\nUsage: /location <place name or lat,lon>, /location status, /location clear.", err), true
		}
		if err := store.Put(cliOriginKey(), o, 0); err != nil {
			return fmt.Sprintf("❌ %v", err), true
		}
		return fmt.Sprintf("📍 ঠিক আছে — %s ধরে কাছের জায়গা খুঁজব (৩০ মিনিট)। এবার জিজ্ঞেস করুন, যেমন \"কাছে মসজিদ কোথায়?\"", o.Describe()), true
	}
}

// injectCLIOrigin puts the CLI session's live origin (if any)
// into the turn ctx with the coordinate-free turn note.
func injectCLIOrigin(ctx context.Context, store *origin.Store, text string) (context.Context, string) {
	if store == nil {
		return ctx, text
	}
	o, ok := store.Get(cliOriginKey())
	if !ok {
		return ctx, text
	}
	return origin.WithOrigin(ctx, o), origin.TurnNote(o) + "\n" + text
}
