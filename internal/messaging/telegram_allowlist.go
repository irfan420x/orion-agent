package messaging

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// WithAllowedChats restricts Poll to messages from the given chat IDs
// (private chats are positive, groups negative). With no (or only zero)
// IDs the allowlist stays empty and IsChatAllowed fails closed (P0 #9):
// only the owner and the explicit allow-all opt-in pass. Use
// config.TelegramAllowedChats to drive this.
func WithAllowedChats(ids ...int64) GatewayOption {
	return func(g *TelegramGateway) {
		if len(ids) == 0 {
			return
		}
		if g.allowedChats == nil {
			g.allowedChats = map[int64]bool{}
		}
		for _, id := range ids {
			if id != 0 {
				g.allowedChats[id] = true
			}
		}
	}
}

// WithOwnerID records the resolved owner user ID on the gateway
// (see ResolveOwnerID). The owner passes IsChatAllowed and
// IsSenderAllowed even when the allowlist is empty or does not list
// them, so an explicit telegram_owner_id alone is a complete,
// fail-closed configuration: owner in, everyone else out. A
// non-positive ID is ignored (no owner): a group chat ID can never
// be the owner.
func WithOwnerID(id int64) GatewayOption {
	return func(g *TelegramGateway) {
		if id > 0 {
			g.ownerID = id
		}
	}
}

// DefaultAllowAllWindow is the allow-all opt-in window when the
// caller passes no (or a non-positive) window to WithAllowAll: 10
// minutes from gateway creation. It mirrors
// config.DefaultAllowAllTelegramWindowMinutes; keep the two in sync.
const DefaultAllowAllWindow = 10 * time.Minute

// WithAllowAll marks the gateway as running under the explicit
// allow-all opt-in (P2-O5): with no allowlist, IsChatAllowed allows
// every chat — but only for window from gateway creation (daemon
// start). Once the window elapses IsChatAllowed refuses every chat
// until the daemon restarts with a real allowlist. A non-positive
// window means DefaultAllowAllWindow. When an allowlist is also set
// (WithAllowedChats), the allowlist wins: only listed chats pass,
// and the window is irrelevant. The window is measured from
// creation, not from first use, so an idle daemon still closes.
//
// Prefer WithAllowAllPersisted for the daemon: it records the window
// deadline in the data dir, so a restart resumes the same window
// instead of opening a fresh one (F-A17-4). This in-memory form
// stays for tests and hand-built gateways.
func WithAllowAll(window time.Duration) GatewayOption {
	return func(g *TelegramGateway) {
		if window <= 0 {
			window = DefaultAllowAllWindow
		}
		g.allowAll = true
		g.allowAllSince = time.Now()
		g.allowAllWindow = window
	}
}

// AllowAllStateFileName is the file in the data dir that records the
// allow-all opt-in window's deadline (F-A17-4). One line, the
// deadline in RFC3339Nano, written atomically (0600) when the window
// first opens. The file is the window's memory across restarts: a
// daemon that restarts resumes the recorded deadline instead of
// opening a fresh window.
const AllowAllStateFileName = "allow-all-until"

// maxAllowAllStateBytes caps the gateway's allow-all deadline
// read (statecap14 r262), matching the cmd/oriond restore twin:
// the legitimate file is one RFC3339Nano line. The read reuses
// the package bounded helper (statecap12): plain os.ReadFile
// blocked forever on a FIFO at this path and loaded an
// arbitrarily large file; over-cap/non-regular now maps onto
// the existing unreadable leg below (fail closed).
const maxAllowAllStateBytes = 4 << 10

// WithAllowAllPersisted is WithAllowAll with the window deadline
// persisted in the data dir (F-A17-4). The first start with the
// opt-in opens a fresh window and writes its deadline to
// <dataDir>/allow-all-until before polling starts; every later
// start reads that file back:
//
//   - deadline still in the future: the window resumes with the
//     recorded deadline — a restart neither extends it nor reopens
//     it. The recorded deadline wins over a later change to the
//     configured window length; delete the file to start a fresh
//     window.
//   - deadline already past: the window stays shut. The file is
//     NOT rewritten, so a restart, a crash-loop, or a reboot can
//     never reopen the bot to every chat — the F-A17-4 bug, where
//     each restart silently granted a fresh 10 minutes.
//   - file missing: first start, fresh window (as above).
//   - data dir is a symlink or not a directory: fail closed
//     (gatewayload1282) — the load must not resolve through a
//     planted link into its target; point the config at the
//     real directory. An absent data dir is still first start.
//   - file unreadable or corrupt, or unreadable for any other
//     reason: fail closed — the window stays shut and the log names
//     the file, so the operator can delete it to start over.
//     A torn write cannot produce this: the write is atomic (temp
//     file + fsync + rename), so a corrupt file means tampering or
//     disk trouble, never a half-written deadline.
//
// With an empty dataDir this behaves exactly like WithAllowAll
// (in-memory window only), for hand-built gateways and tests. When
// an allowlist is also set, the allowlist wins and the window is
// irrelevant, exactly as with WithAllowAll.
func WithAllowAllPersisted(window time.Duration, dataDir string) GatewayOption {
	return func(g *TelegramGateway) {
		if window <= 0 {
			window = DefaultAllowAllWindow
		}
		g.allowAll = true
		g.allowAllWindow = window
		if strings.TrimSpace(dataDir) == "" {
			g.allowAllSince = time.Now()
			return
		}
		path := filepath.Join(dataDir, AllowAllStateFileName)
		g.allowAllStatePath = path
		now := time.Now()
		// gatewayload1282: the bounded read below guards only
		// the final file, so a planted symlink at dataDir
		// resolved the load into its target — a future
		// deadline planted there resumed the allow-all
		// window, and no file there opened a fresh window
		// and persisted through the link. Refuse a symlinked
		// or non-directory data dir fail-closed (like the
		// corrupt/unreadable legs), never as missing-file
		// fresh. Clean strips a trailing slash, which would
		// make Lstat follow the link. An absent data dir
		// keeps the fresh-window leg (persist creates it); a
		// symlinked ancestor above a plain final dir is
		// unchanged. A legitimately symlinked data dir now
		// fails closed until config points at the real dir.
		if info, err := os.Lstat(filepath.Clean(dataDir)); err == nil {
			if !info.IsDir() {
				g.logf("telegram allow-all state dir %q is not a directory; refusing all chats until telegram_allowed_chats is set (point the data dir at a real directory to start a fresh window)", dataDir)
				g.allowAllSince = now.Add(-window)
				return
			}
		} else if !os.IsNotExist(err) {
			g.logf("telegram allow-all state dir %q could not be checked (%v); refusing all chats until telegram_allowed_chats is set", dataDir, err)
			g.allowAllSince = now.Add(-window)
			return
		}
		raw, err := readSessionsFileBounded(path, maxAllowAllStateBytes)
		switch {
		case err == nil:
			deadline, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(raw)))
			if perr != nil {
				// Corrupt state: fail closed (since is set
				// already past the window) instead of silently
				// opening a fresh one.
				g.logf("telegram allow-all state %q is unreadable (%v); refusing all chats until telegram_allowed_chats is set (delete the file to start a fresh window)", path, perr)
				g.allowAllSince = now.Add(-window)
				return
			}
			// Resume the recorded window: the deadline is
			// absolute, so a restart neither extends it nor
			// reopens it once it has passed.
			g.allowAllSince = deadline.Add(-window)
		case os.IsNotExist(err):
			// First start with the opt-in: open a fresh window
			// and persist its deadline before polling starts.
			g.allowAllSince = now
			if err := persistAllowAllDeadline(path, now.Add(window)); err != nil {
				// Best effort: a failed persist must not stop
				// the daemon, but it is logged loudly — without
				// the file the window WILL reopen on restart,
				// which is exactly the F-A17-4 bug.
				g.logf("telegram allow-all window could not be persisted (%v); it will reopen on restart", err)
			}
		default:
			// The file exists but cannot be read: fail closed,
			// like the corrupt case.
			g.logf("telegram allow-all state %q could not be read (%v); refusing all chats until telegram_allowed_chats is set", path, err)
			g.allowAllSince = now.Add(-window)
		}
	}
}

// persistAllowAllDeadline atomically writes the allow-all deadline
// (RFC3339Nano, one line, 0600): the same temp-file + fsync +
// rename + dir-sync idiom as the session and permission stores, so
// a crash mid-write can never leave a torn file behind.
func persistAllowAllDeadline(path string, deadline time.Time) error {
	dir := filepath.Dir(path)
	// allowallsave1271: a planted symlink at the data dir made
	// MkdirAll no-op and CreateTemp+rename land allow-all-until
	// in the resolved target, outside the intended dir (same
	// class as sidesave1268). Refuse a symlinked or
	// non-directory data dir with an error — the caller logs it
	// loudly and opens the window in-memory, so persistence
	// stays best-effort, never a gate (a legitimately symlinked
	// data dir stops persisting; the load side is unchanged).
	// Then write through os.OpenRoot so a post-check swap
	// cannot escape either. Rename replaces a symlinked target
	// file itself, never follows it.
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("messaging: allow-all state dir %q is not a directory; refusing to persist", dir)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("messaging: create allow-all state dir %q: %w", dir, err)
	} else if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("messaging: allow-all state dir %q is not a directory; refusing to persist", dir)
	}
	data := []byte(deadline.Format(time.RFC3339Nano) + "\n")
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("messaging: open allow-all state dir %q: %w", dir, err)
	}
	defer root.Close()
	var tmp *os.File
	var tmpName string
	for i := 0; i < 8; i++ {
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return fmt.Errorf("messaging: temp allow-all state suffix: %w", err)
		}
		tmpName = ".allow-all-" + hex.EncodeToString(suffix[:]) + ".tmp"
		tmp, err = root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			break
		}
		if !os.IsExist(err) {
			return fmt.Errorf("messaging: create temp allow-all state file: %w", err)
		}
	}
	if tmp == nil {
		return errors.New("messaging: temp allow-all state file: too many collisions")
	}
	defer root.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("messaging: chmod temp allow-all state file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("messaging: write temp allow-all state file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("messaging: sync temp allow-all state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("messaging: close temp allow-all state file: %w", err)
	}
	if err := root.Rename(tmpName, filepath.Base(path)); err != nil {
		return fmt.Errorf("messaging: rename temp allow-all state file: %w", err)
	}
	if err := syncSessionDir(dir); err != nil {
		return fmt.Errorf("messaging: sync allow-all state dir %q: %w", dir, err)
	}
	return nil
}

// IsChatAllowed reports whether chatID may drive the agent through this
// gateway. FAIL-CLOSED (P0 #9): a chat passes only when it is
// allowlisted, or it is the owner's private chat (chat ID == owner
// user ID), or the explicit allow-all opt-in window is open. An
// empty/missing allowlist with no owner and no opt-in refuses EVERY
// chat — the daemon entry points also refuse to start polling in
// that state (see CheckTelegramAllowlist), but enforcement here must
// not depend on every caller remembering that guard. Chat ID 0 is
// never a real chat and is always refused.
//
// TIME-BOX (P2-O5): the allow-all opt-in (WithAllowAll) is enforced
// here and nowhere else. Inside the window every chat passes; once
// it elapses every non-allowlisted, non-owner chat is refused,
// including chats that were allowed a moment earlier. The expiry is
// logged once (via the gateway logger, when set) so the daemon log
// shows why the bot went silent instead of failing silently. When
// an allowlist is set it wins over the opt-in: a non-listed,
// non-owner chat is refused even inside the window.
func (g *TelegramGateway) IsChatAllowed(chatID int64) bool {
	if chatID == 0 {
		return false
	}
	if g.ownerID != 0 && chatID == g.ownerID {
		return true
	}
	if len(g.allowedChats) > 0 {
		return g.allowedChats[chatID]
	}
	if !g.allowAll {
		return false
	}
	if g.allowAllSince.IsZero() {
		// No window start recorded: there is no window to
		// measure, so fail closed rather than open forever.
		// Gateways built by NewTelegramGateway always set the
		// start time through WithAllowAll/WithAllowAllPersisted.
		return false
	}
	window := g.allowAllWindow
	if window <= 0 {
		window = DefaultAllowAllWindow
	}
	if time.Since(g.allowAllSince) < window {
		return true
	}
	g.mu.Lock()
	logged := g.allowAllExpiredLogged
	g.allowAllExpiredLogged = true
	g.mu.Unlock()
	if !logged {
		g.logf("telegram allow-all opt-in expired after %s: refusing all chats until telegram_allowed_chats is set (a restart does not reopen the window)", window)
	}
	return false
}

// IsSenderAllowed reports whether the Telegram USER who sent a
// message may drive the agent (P1-O4). The check is on the sender,
// not the chat: the allowlist holds user IDs (in a private chat the
// user ID equals the chat ID, so existing configs are unaffected),
// and a group chat's allowlisting must never authorise every member
// of the group. A nil sender (channel posts, anonymous admins) is
// never allowed — there is nobody to authorise. The owner always
// passes (so the owner can drive the bot from an allowlisted group
// even when not personally listed). Otherwise IsChatAllowed's rule
// decides, which fails closed when no allowlist is set (P0 #9) and
// applies the allow-all window when opted in.
func (g *TelegramGateway) IsSenderAllowed(from *TGUser) bool {
	if from == nil || from.ID == 0 {
		return false
	}
	if g.ownerID != 0 && from.ID == g.ownerID {
		return true
	}
	if len(g.allowedChats) > 0 {
		return g.allowedChats[from.ID]
	}
	// No allowlist: mirror the chat decision (allow-all window
	// included, fail-closed otherwise) so the two checks can
	// never disagree about an open gateway.
	return g.IsChatAllowed(from.ID)
}

// OwnerIDFromAllowlist derives the owner user ID from the Telegram
// allowlist for configs with no explicit telegram_owner_id: the
// FIRST POSITIVE entry is the owner (backward compatibility — the
// live setup lists the owner first). Zero entries and negative
// group chat IDs are skipped: the owner is a user, and a group
// "owner" would silently leave owner-only operations unreachable
// (they compare sender IDs). An allowlist with no positive entry
// has no owner (0): owner-only operations are then refused for
// everyone. Prefer ResolveOwnerID, which honours an explicit
// telegram_owner_id so reordering the allowlist can never silently
// transfer ownership.
func OwnerIDFromAllowlist(allowedChats []int64) int64 {
	for _, id := range allowedChats {
		if id > 0 {
			return id
		}
	}
	return 0
}

// ResolveOwnerID resolves the owner user ID from config: an explicit
// telegram_owner_id (positive) always wins, so ownership is a named
// fact, not a list-position convention. When it is unset (0) the
// owner falls back to OwnerIDFromAllowlist — but only from an
// explicitly configured, non-empty allowlist; an empty allowlist
// with no explicit owner has no owner (0) and owner-only operations
// are refused for everyone. A negative explicit ID is invalid
// (config validation rejects it); here it fails closed to no owner
// rather than falling back to a guess.
func ResolveOwnerID(explicitOwnerID int64, allowedChats []int64) int64 {
	if explicitOwnerID > 0 {
		return explicitOwnerID
	}
	if explicitOwnerID < 0 {
		return 0
	}
	return OwnerIDFromAllowlist(allowedChats)
}

// senderIDKey is the context key for the Telegram sender user ID of
// the update being handled.
type senderIDKey struct{}

// WithSenderID returns ctx carrying the Telegram sender user ID
// for the update being handled. PollStream sets it before invoking
// the turn handler, so the turn (and the permission gate, via the
// approval context) knows who asked, not just which chat.
func WithSenderID(ctx context.Context, senderID int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, senderIDKey{}, senderID)
}

// SenderIDFromContext reads the sender user ID carried by ctx. ok
// is false when ctx carries none.
func SenderIDFromContext(ctx context.Context) (int64, bool) {
	if ctx == nil {
		return 0, false
	}
	id, ok := ctx.Value(senderIDKey{}).(int64)
	return id, ok
}

// CheckTelegramAllowlist enforces the daemon startup rule for the
// Telegram allowlist: polling may start only when at least one chat
// is allowlisted, an explicit owner is configured (owner-only,
// fail-closed for everyone else), or allowAll was explicitly opted
// into. An empty allowlist with no owner and allowAll false is an
// error, because any Telegram chat could otherwise drive the agent
// (including shell_exec). Zero entries do not count as an allowlist
// (0 is never a real chat). The error tells the operator how to
// find their chat ID and how to fix the config; every polling entry
// point (oriond, `orion telegram poll`, `orion daemon`) reports it
// and exits non-zero. IsChatAllowed enforces the same rule at the
// gateway, so this guard is defense in depth, not the only line.
func CheckTelegramAllowlist(allowedChats []int64, ownerID int64, allowAll bool) error {
	if ownerID > 0 || allowAll {
		return nil
	}
	for _, id := range allowedChats {
		if id != 0 {
			return nil
		}
	}
	return errors.New("refusing to start Telegram polling: telegram_allowed_chats is empty and no telegram_owner_id is set, so ANY Telegram chat could drive the agent (including shell_exec); set telegram_allowed_chats in config.json to your chat ID(s) (and telegram_owner_id to your user ID), or set allow_all_telegram_chats=true only if you really mean to allow every chat — to find your chat ID, start the daemon once with allow_all_telegram_chats=true and send /whoami to the bot, or check the daemon log for the dropped-chat ID logged when a non-allowlisted chat messages the bot while it is polling")
}
