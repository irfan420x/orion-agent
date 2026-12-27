package messaging

// Telegram file delivery (MEDIA: tags).
//
// When the agent's reply contains a MEDIA:<path> line, the gateway
// uploads the file to the chat and strips the tag from the visible
// reply. Only explicit MEDIA: tags are extracted — bare paths
// mentioned in prose are never sent. Every extracted tag is either
// delivered or replaced by a visible refusal/failure note: no MEDIA:
// line ever reaches the chat.
//
// The hook is deliverMedia, called from PollStream's handleMessage
// on the model reply BEFORE the footer is appended (see telegram.go).
// Media delivery is not a tool: it has no Register/Classify/gate
// entry, so its reach is bounded directly by validateMediaPathMode
// mirroring the file tools per access mode (round 212, Vega P1-1):
// default mode denies the full 14-entry tier-1 list and confines to
// the file-tool roots (cwd+temp) or an explicit media_allow_dirs;
// full mode is the main user — anywhere, tier-1 enters — with the
// MEDIA absolute extras (/etc, /proc, /sys, /dev, credential
// basenames) denied in both modes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/tools"
)

// mediaRoute maps a lower-cased extension (with the dot) to the Bot
// API method. It is the ONLY place that decides how a file is sent;
// the upload functions take the method as a parameter and never
// re-derive it. Unknown extensions are NOT in this table — they fall
// through to sendDocument in routeMedia.
var mediaRoute = map[string]string{
	".png": "sendPhoto", ".jpg": "sendPhoto", ".jpeg": "sendPhoto", ".gif": "sendPhoto", ".webp": "sendPhoto",
	".mp4": "sendVideo", ".mov": "sendVideo", ".mkv": "sendVideo", ".webm": "sendVideo", ".avi": "sendVideo",
	".ogg": "sendVoice", ".opus": "sendVoice",
	".mp3": "sendAudio", ".m4a": "sendAudio", ".wav": "sendAudio", ".flac": "sendAudio",
}

// routeMedia returns the Bot API method for a file extension. The
// lookup is case-insensitive; any extension not in mediaRoute —
// including .py, .log, a made-up .zzz, or no extension at all —
// falls through to sendDocument. There is no unroutable extension:
// this is the fix for the Orion Core bug where an unknown extension
// left the raw MEDIA: tag visible in the chat and the file unsent.
func routeMedia(ext string) string {
	if m, ok := mediaRoute[strings.ToLower(ext)]; ok {
		return m
	}
	return "sendDocument"
}

// mediaFieldName returns the multipart file-field name for a Bot API
// method: sendDocument -> document, sendPhoto -> photo, and so on.
func mediaFieldName(method string) string {
	return strings.ToLower(strings.TrimPrefix(method, "send"))
}

// mediaTagRe matches one MEDIA: tag line. Line-anchored, one tag per
// line: a MEDIA: in the middle of a sentence is not a tag. The path
// is a single whitespace-free token; paths with spaces are not
// supported in v1 (the system prompt says so), and a spaced path
// matches only its first token — validation then refuses the
// (nonexistent) truncated path with a visible note, loud not silent.
var mediaTagRe = regexp.MustCompile(`^[ \t]*MEDIA:[ \t]*(\S+)[ \t]*$`)

// mediaRequest is one extracted MEDIA: tag: the path exactly as
// written in the reply, unexpanded (expansion happens in validation,
// so the refusal note can name the path the model wrote).
type mediaRequest struct {
	path string
}

// extractMediaTags splits reply into the cleaned text (every tag
// line removed, everything else byte-identical), the first maxFiles
// tag requests in order, and the paths of any tags beyond maxFiles
// (stripped from the text too, and reported as refused by the
// caller — the user must never see a raw MEDIA: line). A tag with
// no path, or a MEDIA: mid-sentence, is not a tag and stays as text.
// maxFiles <= 0 means the default.
func extractMediaTags(reply string, maxFiles int) (cleaned string, reqs []mediaRequest, excess []string) {
	if maxFiles <= 0 {
		maxFiles = config.DefaultMediaMaxFiles
	}
	lines := strings.Split(reply, "\n")
	kept := make([]string, 0, len(lines))
	// Identical raw tags dedupe here (the model sometimes repeats a
	// tag); a repeated tag is dropped silently — the file is still
	// sent once and reported once. Different spellings of one file
	// (a symlink alias, /tmp/./x.csv) dedupe later in deliverMedia
	// on the resolved path.
	seenRaw := make(map[string]bool)
	for _, line := range lines {
		m := mediaTagRe.FindStringSubmatch(line)
		if m == nil {
			kept = append(kept, line)
			continue
		}
		if seenRaw[m[1]] {
			continue
		}
		seenRaw[m[1]] = true
		if len(reqs) < maxFiles {
			reqs = append(reqs, mediaRequest{path: m[1]})
		} else {
			excess = append(excess, m[1])
		}
	}
	return strings.Join(kept, "\n"), reqs, excess
}

// expandMediaPath expands a leading ~/ (or a bare ~) to the daemon
// user's home directory. No environment-variable expansion ($HOME,
// ${X}): that is an injection surface.
func expandMediaPath(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

// mediaWithin reports whether path is dir itself or inside it. It
// is the same check as within() in internal/tools/files.go,
// duplicated because that helper is unexported.
func mediaWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

// mediaDenylistDirs returns the default-mode denylist;
// mediaDenylistDirsMode is the mode-aware form.
func mediaDenylistDirs() []string { return mediaDenylistDirsMode(accessmode.Default) }

// mediaDenylistDirsMode returns the directories no media file may
// come from under mode, checked on the RESOLVED path. Default mode:
// the full 14-entry tier-1 list, shared with the file tools via
// tools.SensitivePaths() (one canonical table; resolved-symlink
// variants included), plus /etc and the virtual filesystems /proc,
// /sys and /dev — whose files can expose live process state (F-M1:
// /proc/self/environ carries the daemon's environment, including
// any secret passed via env vars, and proc files report size 0 so
// the size cap never binds). Full mode is the main user: tier-1
// enters, exactly as in the file tools, and only the MEDIA
// absolute extras (/etc, /proc, /sys, /dev, plus the credential
// basename patterns in mediaBasenameDenied) stay denied.
func mediaDenylistDirsMode(mode accessmode.Mode) []string {
	dirs := []string{"/etc", "/proc", "/sys", "/dev"}
	if mode.Full() {
		return dirs
	}
	return append(tools.SensitivePaths(), dirs...)
}

// mediaBasenameDenied reports whether one path component matches a
// denied basename pattern: credential files (*.env, *.env.*),
// private keys/certificates (*.pem, *.key), private keys that live
// outside ~/.ssh (id_*), and anything with "credentials" in the
// name (which catches .git-credentials even if it is ever moved
// out of ~/.orion).
func mediaBasenameDenied(component string) bool {
	lower := strings.ToLower(component)
	switch {
	case strings.HasSuffix(lower, ".env"):
		return true
	case strings.Contains(lower, ".env."):
		return true
	case strings.HasSuffix(lower, ".pem"), strings.HasSuffix(lower, ".key"):
		return true
	case strings.HasPrefix(lower, "id_"):
		return true
	case strings.Contains(lower, "credentials"):
		return true
	}
	return false
}

// mediaPathDenied is mediaPathDeniedMode in default mode.
func mediaPathDenied(resolved string) bool {
	return mediaPathDeniedMode(resolved, accessmode.Default)
}

// mediaPathDeniedMode reports whether the resolved path is
// denylisted under mode: under a denylist dir, or with any path
// component matching a denied basename pattern (both modes).
// Checked only on the resolved path — a symlink inside an allowed
// dir that points at a denied file is caught here because
// validation resolves symlinks first.
func mediaPathDeniedMode(resolved string, mode accessmode.Mode) bool {
	for _, d := range mediaDenylistDirsMode(mode) {
		if mediaWithin(resolved, d) {
			return true
		}
	}
	for _, comp := range strings.Split(resolved, string(filepath.Separator)) {
		if mediaBasenameDenied(comp) {
			return true
		}
	}
	return false
}

// displayMediaDir renders an allowlist dir for the refusal note:
// a dir under the user's home shows with a ~ prefix, so an
// explicitly configured list reads "(~/Downloads, /tmp)".
func displayMediaDir(dir string) string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		if dir == home {
			return "~"
		}
		if strings.HasPrefix(dir, home+string(filepath.Separator)) {
			return "~" + dir[len(home):]
		}
	}
	return dir
}

// mediaAllowlistReason is the refusal reason for a file outside the
// allowlist: it names the file's allowed homes and how to allow
// another directory.
func mediaAllowlistReason(allowDirs []string) string {
	names := make([]string, 0, len(allowDirs))
	for _, d := range allowDirs {
		names = append(names, displayMediaDir(d))
	}
	return fmt.Sprintf("outside the media allowlist (%s). Add the directory to media_allow_dirs in ~/.orion/config.json, or move the file into one of those directories and ask again", strings.Join(names, ", "))
}

// resolveMediaDir resolves one allowlist dir: ~ expansion, then
// EvalSymlinks where the dir exists, else the cleaned absolute
// path. A dir that does not exist yet is still a valid allowlist
// entry — files under it become sendable once it exists.
func resolveMediaDir(dir string) string {
	if expanded, err := expandMediaPath(dir); err == nil {
		dir = expanded
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	return abs
}

// resolveMediaAllowDirs resolves the allowlist dirs for a gateway.
// An explicitly set list RESTRICTS delivery to exactly those dirs
// in both access modes (the owner's own configured restriction).
// With no explicit list, confinement is mode-shaped in
// validateMediaPathRoots: default mode confines to the file-tool
// roots (cwd+temp — the daemon's cwd is home in production, so
// Downloads/Documents keep working), full mode sends from anywhere
// on the laptop (owner order 2026-11-15 09:35, preserved as the
// full-mode main-user behaviour). A list of only blank entries
// counts as no list.
func resolveMediaAllowDirs(dirs []string) []string {
	if len(dirs) == 0 {
		return nil
	}
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		out = append(out, resolveMediaDir(d))
	}
	return out
}

// validateMediaPath is validateMediaPathMode in default mode
// (fail-closed: a caller that never wired a mode gets default).
func validateMediaPath(path string, allowDirs []string, maxBytes int64) (resolved string, size int64, reason string) {
	return validateMediaPathMode(path, allowDirs, maxBytes, accessmode.Default)
}

// validateMediaPathMode is validateMediaPathRoots with the
// file-tool default roots (cwd+temp) as the default-mode
// confinement.
func validateMediaPathMode(path string, allowDirs []string, maxBytes int64, mode accessmode.Mode) (resolved string, size int64, reason string) {
	return validateMediaPathRoots(path, allowDirs, tools.DefaultFileRoots(), maxBytes, mode)
}

// validateMediaPathRoots checks one tag path against the media
// policy under mode and returns the resolved absolute path to
// upload and its size, or "" plus a user-facing refusal reason.
// Order matters (design §4):
//
//  1. expand ~, require an absolute path
//  2. resolve symlinks on the FULL path (the file must exist;
//     a missing file is refused as "not found")
//  3. regular-file check on the resolved path (no dirs, devices,
//     sockets or FIFOs)
//  4. hard-link check: a regular file with more than one hard link
//     is refused outright (F-A23W2-6) — a hard link inside an
//     allowed dir can point at a denied file, and EvalSymlinks
//     cannot see it. Same rule as file_read (files.go, F-A5-P2-30).
//  5. denylist on the resolved path, mode-shaped: default denies
//     the 14 tier-1 entries; both modes deny /etc, /proc, /sys,
//     /dev and credential basenames.
//  6. size against maxBytes (clamped to the 50 MiB Bot API limit)
//  7. confinement: an explicit media_allow_dirs restricts delivery
//     to exactly those dirs in both modes. With no explicit list,
//     full mode may send from anywhere; default mode confines to
//     roots (the file-tool roots) and refuses outside them with a
//     plain full-access/media_allow_dirs fallback reason.
//
// The first failing step wins and its reason is the one shown to
// the user. Symlink resolution before the denylist is the whole
// point: a symlink inside an allowed dir that points at
// ~/.kube/config must be caught by the denylist in default mode.
func validateMediaPathRoots(path string, allowDirs, roots []string, maxBytes int64, mode accessmode.Mode) (resolved string, size int64, reason string) {
	if strings.TrimSpace(path) == "" {
		return "", 0, "empty path"
	}
	expanded, err := expandMediaPath(path)
	if err != nil {
		return "", 0, "cannot determine home directory"
	}
	if !filepath.IsAbs(expanded) {
		return "", 0, "path must be absolute"
	}
	resolvedPath, err := filepath.EvalSymlinks(filepath.Clean(expanded))
	if err != nil {
		if os.IsNotExist(err) {
			return "", 0, "not found"
		}
		return "", 0, "cannot resolve path"
	}
	info, err := os.Stat(resolvedPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", 0, "not found"
		}
		return "", 0, "cannot stat file"
	}
	if info.IsDir() {
		return "", 0, "is a directory, not a file"
	}
	if !info.Mode().IsRegular() {
		return "", 0, "is not a regular file"
	}
	// A hardlinked regular file is refused outright (F-A23W2-6):
	// a hard link inside an allowed dir can point at a denied
	// file (e.g. ~/.orion/config.json), and EvalSymlinks cannot
	// see it — the resolved path is the allowed alias, not the
	// denied target. Same rule as file_read (files.go, F-A5-P2-30):
	// ordinary files have nlink=1, and a hardlinked file is
	// refused with a clear reason instead of sent.
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return "", 0, "file has more than one hard link; refusing to send"
	}
	if mediaPathDeniedMode(resolvedPath, mode) {
		return "", 0, "that path is never sendable"
	}
	if maxBytes <= 0 || maxBytes > config.DefaultMediaMaxBytes {
		maxBytes = config.DefaultMediaMaxBytes
	}
	if info.Size() > maxBytes {
		return "", 0, "file is too large (" + formatMediaSize(info.Size()) + "; max " + formatMediaSize(maxBytes) + ")"
	}
	if len(allowDirs) > 0 {
		// Explicit media_allow_dirs: exactly those dirs, both modes.
		for _, dir := range allowDirs {
			if mediaWithin(resolvedPath, dir) {
				return resolvedPath, info.Size(), ""
			}
		}
		return "", 0, mediaAllowlistReason(allowDirs)
	}
	if mode.Full() {
		// Full access is the main user: anywhere on the laptop.
		return resolvedPath, info.Size(), ""
	}
	// Default mode, no explicit allowlist: confine to the
	// file-tool roots, resolved so a symlinked cwd/temp spelling
	// cannot false-refuse (or smuggle) a path.
	for _, root := range roots {
		if mediaWithin(resolvedPath, resolveMediaDir(root)) {
			return resolvedPath, info.Size(), ""
		}
	}
	return "", 0, "outside the allowed directories in default access mode: default security setting-এ এটা পারবে না, full access লাগবে (orion access-mode full), or add the directory to media_allow_dirs in ~/.orion/config.json and ask again"
}

// formatMediaSize renders a byte count the way the delivery report
// shows it: "512 B", "12 KB", "50 MB" (whole units, rounded).
func formatMediaSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+512)>>10)
	default:
		return fmt.Sprintf("%d MB", (n+(1<<19))>>20)
	}
}

// WithMediaDelivery installs the media-delivery config and the
// owner's access mode on the gateway. A zero MediaDeliveryConfig
// (or no option at all) disables extraction entirely: MEDIA: tags
// stay as visible text. Otherwise the config is resolved (limits
// clamped, defaults filled) and the allowlist dirs are resolved
// once, at construction, so a symlinked allowlist dir cannot be
// used to smuggle a path past the check. The mode is explicit and
// required (round 212): a zero/bogus mode normalizes to default,
// never silently full. Mode changes apply on restart, same as the
// tool registry.
func WithMediaDelivery(mc config.MediaDeliveryConfig, mode accessmode.Mode) GatewayOption {
	return func(g *TelegramGateway) {
		mc = mc.Resolve()
		g.mediaCfg = mc
		g.mediaAllow = resolveMediaAllowDirs(mc.AllowDirs)
		g.mediaMode = mode.Normalize()
	}
}

// shortUploadError renders an upload error for the user-visible
// failure note: the Telegram description when the server gave one,
// otherwise the (already redacted) error with its call-site prefix
// stripped, one line, capped. It never contains the bot token —
// callMultipart wraps every token-bearing error with g.redact.
func shortUploadError(err error) string {
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.Description != "" {
		return apiErr.Description
	}
	s := strings.TrimSpace(err.Error())
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	const prefix = "messaging: telegram "
	if strings.HasPrefix(s, prefix) {
		rest := s[len(prefix):]
		if i := strings.Index(rest, ": "); i >= 0 {
			s = rest[i+2:]
		}
	}
	s = strings.TrimPrefix(s, "request: ")
	r := []rune(s)
	if len(r) > 200 {
		s = string(r[:200]) + "..."
	}
	return s
}

// deliverMedia extracts MEDIA: tags from the agent's reply and
// uploads each deliverable file; see deliverMediaTracked.
func (g *TelegramGateway) deliverMedia(ctx context.Context, chatID int64, reply string) (string, string, bool) {
	return g.deliverMediaTracked(ctx, chatID, reply, nil, "")
}

// deliverMediaTracked is deliverMedia with the F13 tracker: it
// returns (cleanedReply, report, audioDelivered). cleanedReply is
// the reply with every MEDIA: line removed. report is "" when
// there were no tags, otherwise one line per file: "📎 Sent
// <name> (<size>)", "⛔ Could not send <path>: <reason>", or —
// when an upload's outcome is unknown (no reply: the file may
// have arrived) — an explicit may-have-arrived line, never a
// false "could not send". audioDelivered reports whether an
// audio file was CONFIRMED uploaded (M-J2 fix round 1, P2-2):
// the voice-reply double-answer guard keys on this, never on tag
// presence — a refused or unconfirmed audio tag must not
// suppress the spoken reply. A failure to upload one file never
// blocks the others or the text reply. When extraction is
// disabled (no option, or Enabled=false) the reply is returned
// untouched and no file is sent.
//
// With a tracker, the media references and a sendable plan text
// (cleaned reply + footer) are kept durably before the first
// upload and each upload outcome is accounted before the next
// file, so a crash or network drop mid-media recovers only the
// unconfirmed files (unknown ones after a warning) and never
// resends a confirmed file. footer is the already-formatted
// stats footer ("" when none) for that plan text.
//
// Invariant: every extracted tag is either delivered or replaced by
// a visible refusal/failure note. No MEDIA: line ever reaches the
// chat.
func (g *TelegramGateway) deliverMediaTracked(ctx context.Context, chatID int64, reply string, tracker *finalDelivery, footer string) (string, string, bool) {
	if g == nil || !g.mediaCfg.Enabled {
		return reply, "", false
	}
	cleaned, reqs, excess := extractMediaTags(reply, g.mediaCfg.MaxFiles)
	if len(reqs) == 0 && len(excess) == 0 {
		return reply, "", false
	}
	// First pass: dedupe and validate, collecting the uploadable
	// references so the tracker can keep them before any upload.
	// Dedupe by resolved path, first occurrence wins: the model
	// sometimes repeats a tag, and double-sending the same file is
	// pure noise. A refused tag dedupes on its cleaned absolute
	// path (its resolved path is unknown).
	type mediaEntry struct {
		req      mediaRequest
		resolved string
		size     int64
		reason   string
		method   string
		refIdx   int
	}
	var entries []mediaEntry
	var refs []turnJobMedia
	seen := make(map[string]bool)
	for _, req := range reqs {
		key := req.path
		if expanded, err := expandMediaPath(req.path); err == nil {
			key = filepath.Clean(expanded)
		}
		resolved, size, reason := validateMediaPathMode(req.path, g.mediaAllow, g.mediaCfg.MaxBytes, g.mediaMode)
		if resolved != "" {
			key = resolved
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		e := mediaEntry{req: req, resolved: resolved, size: size, reason: reason, refIdx: -1}
		if reason == "" {
			e.method = routeMedia(filepath.Ext(resolved))
			e.refIdx = len(refs)
			refs = append(refs, turnJobMedia{Path: resolved, Method: e.method, State: mediaStatePending})
		}
		entries = append(entries, e)
	}
	if tracker != nil && len(refs) > 0 {
		planText := cleaned
		if footer != "" {
			if planText != "" {
				planText += "\n\n"
			}
			planText += footer
		}
		tracker.storeMediaPlan(planText, refs)
	}
	audioDelivered := false
	var lines []string
	for _, e := range entries {
		if e.reason != "" {
			lines = append(lines, "⛔ Could not send "+e.req.path+": "+e.reason)
			g.logf("telegram media: refused %s: %s", e.req.path, e.reason)
			continue
		}
		if err := g.uploadMedia(ctx, chatID, e.method, e.resolved); err != nil {
			if classifyDeliveryError(err) == deliveryUnknown {
				tracker.mediaOutcome(e.refIdx, mediaStateUnknown)
				lines = append(lines, "⚠️ Sending "+filepath.Base(e.resolved)+" may have succeeded — the connection dropped before Telegram confirmed it; it may already have arrived.")
				g.logf("telegram media: send %s via %s unknown (may have arrived): %v", filepath.Base(e.resolved), e.method, err)
				continue
			}
			tracker.mediaOutcome(e.refIdx, mediaStateFailed)
			lines = append(lines, "⛔ Could not send "+filepath.Base(e.resolved)+": "+shortUploadError(err))
			g.logf("telegram media: failed to send %s via %s: %v", filepath.Base(e.resolved), e.method, err)
			continue
		}
		tracker.mediaOutcome(e.refIdx, mediaStateSent)
		lines = append(lines, "📎 Sent "+filepath.Base(e.resolved)+" ("+formatMediaSize(e.size)+")")
		g.logf("telegram media: sent %s via %s (%d bytes)", filepath.Base(e.resolved), e.method, e.size)
		if e.method == "sendAudio" || e.method == "sendVoice" {
			audioDelivered = true
		}
	}
	for _, path := range excess {
		if seen[path] {
			continue
		}
		seen[path] = true
		lines = append(lines, "⛔ Could not send "+path+": too many files in one reply — max "+strconv.Itoa(g.mediaCfg.MaxFiles))
		g.logf("telegram media: refused %s: too many files in one reply", path)
	}
	if len(lines) == 0 {
		return cleaned, "", audioDelivered
	}
	return cleaned, strings.Join(lines, "\n"), audioDelivered
}

// uploadMedia sends one validated file with the Bot API method the
// routing table chose. resolvedPath is the symlink-resolved path
// validation returned — the upload opens it, never the tag path.
func (g *TelegramGateway) uploadMedia(ctx context.Context, chatID int64, method, resolvedPath string) error {
	switch method {
	case "sendPhoto":
		return g.SendPhoto(ctx, chatID, resolvedPath)
	case "sendVideo":
		return g.SendVideo(ctx, chatID, resolvedPath)
	case "sendAudio":
		return g.SendAudio(ctx, chatID, resolvedPath)
	case "sendVoice":
		return g.SendVoice(ctx, chatID, resolvedPath)
	default:
		return g.SendDocument(ctx, chatID, resolvedPath)
	}
}

// SendDocument uploads filePath to chatID as a Telegram document.
// It is the default for unknown extensions (see routeMedia).
func (g *TelegramGateway) SendDocument(ctx context.Context, chatID int64, filePath string) error {
	_, err := g.callMultipart(ctx, "sendDocument", "document", filePath, chatID)
	return err
}

// SendPhoto uploads filePath to chatID as a Telegram photo.
func (g *TelegramGateway) SendPhoto(ctx context.Context, chatID int64, filePath string) error {
	_, err := g.callMultipart(ctx, "sendPhoto", "photo", filePath, chatID)
	return err
}

// SendVideo uploads filePath to chatID as a Telegram video.
func (g *TelegramGateway) SendVideo(ctx context.Context, chatID int64, filePath string) error {
	_, err := g.callMultipart(ctx, "sendVideo", "video", filePath, chatID)
	return err
}

// SendAudio uploads filePath to chatID as a Telegram audio file.
func (g *TelegramGateway) SendAudio(ctx context.Context, chatID int64, filePath string) error {
	_, err := g.callMultipart(ctx, "sendAudio", "audio", filePath, chatID)
	return err
}

// SendVoice uploads filePath to chatID as a Telegram voice message.
// Telegram requires OGG encoded with Opus for voice messages; the
// router only sends .ogg/.opus here.
func (g *TelegramGateway) SendVoice(ctx context.Context, chatID int64, filePath string) error {
	_, err := g.callMultipart(ctx, "sendVoice", "voice", filePath, chatID)
	return err
}

// mediaUploadTimeout bounds one file upload: a 50 MB upload over a
// slow link can take minutes, far past g.client's 35 s timeout, so
// the media client carries no Timeout and the context is the only
// deadline. The turn context's cancellation (daemon shutdown) still
// aborts the upload through the derived context.
const mediaUploadTimeout = 10 * time.Minute

// callMultipart uploads one file, retrying flood control (429)
// after Telegram's retry_after like call() does (P0 #4): a 429 means
// the upload was not processed, so re-sending cannot duplicate the
// media. Each attempt re-opens and re-streams the file through
// callMultipartOnce (the verified-open checks run again per
// attempt). The 10-minute mediaUploadTimeout bounds the whole
// sequence, waits included.
func (g *TelegramGateway) callMultipart(ctx context.Context, method, fieldName, filePath string, chatID int64) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, mediaUploadTimeout)
	defer cancel()
	var lastErr error
	for attempt := 0; attempt < telegramMaxRateLimitAttempts; attempt++ {
		result, err := g.callMultipartOnce(ctx, method, fieldName, filePath, chatID)
		if err == nil {
			return result, nil
		}
		lastErr = err
		var apiErr *apiError
		if !errors.As(err, &apiErr) || !apiErr.isRateLimited() ||
			attempt == telegramMaxRateLimitAttempts-1 {
			return nil, err
		}
		wait := apiErr.rateLimitWait(telegramRateLimitMaxWait)
		g.logf("telegram %s: rate limited (429), retrying in %s (attempt %d/%d)", method, wait, attempt+2, telegramMaxRateLimitAttempts)
		if err := g.sleepRateLimit(ctx, wait); err != nil {
			return nil, fmt.Errorf("messaging: telegram %s: waiting out rate limit: %w", method, err)
		}
	}
	return nil, lastErr
}

// callMultipartOnce POSTs a multipart/form-data body to a Bot API
// method. The file is streamed from disk through an io.Pipe into
// the multipart writer: the whole file is never held in memory,
// and the pipe bounds the in-flight chunk. It reuses the endpoint
// construction and token redaction of call() and the same
// apiResponse error handling, but it does NOT use g.client (35 s
// timeout) — it uses a dedicated client with no Timeout, built from
// g.client's Transport (falling back to http.DefaultTransport),
// so proxy behaviour is shared and the context carries the
// 10-minute per-file deadline. filePath must be the resolved path
// validation returned, never the raw tag path. The file is opened
// with openVerifiedMediaFile (F-A23W2-12): O_NOFOLLOW + fd-path
// verification + denylist/size/hard-link re-checks on the opened
// descriptor, so a file swapped between validation and open is
// refused before a byte is read.
func (g *TelegramGateway) callMultipartOnce(ctx context.Context, method, fieldName, filePath string, chatID int64) (json.RawMessage, error) {
	f, err := openVerifiedMediaFileMode(filePath, g.mediaCfg.MaxBytes, g.mediaMode)
	if err != nil {
		return nil, fmt.Errorf("messaging: telegram %s: open file: %w", method, err)
	}
	defer f.Close()

	// The writer goroutine streams the multipart body into the
	// pipe: chat_id field, then the file part (basename only —
	// the filename parameter must never be a full path), then the
	// closing boundary. A copy error closes the pipe with that
	// error, so the reader side unblocks instead of hanging.
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	writeErr := make(chan error, 1)
	go func() {
		err := func() error {
			if err := mw.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
				return err
			}
			part, err := mw.CreateFormFile(fieldName, filepath.Base(filePath))
			if err != nil {
				return err
			}
			// Enforce the size cap while streaming (F-A23W2-24):
			// the cap was only checked at stat time, so a file
			// growing mid-upload could exceed it. Copy at most
			// limit bytes, then probe one more byte: if the file
			// has more, it grew past the cap and the upload is
			// aborted before any byte over the cap is sent. The
			// probe byte itself is discarded, never written to
			// the part. Same clamp as validateMediaPath.
			limit := g.mediaCfg.MaxBytes
			if limit <= 0 || limit > config.DefaultMediaMaxBytes {
				limit = config.DefaultMediaMaxBytes
			}
			if _, err := io.Copy(part, io.LimitReader(f, limit)); err != nil {
				return err
			}
			var one [1]byte
			if n, _ := f.Read(one[:]); n > 0 {
				return fmt.Errorf("file grew past the %s limit during upload; refusing to send more", formatMediaSize(limit))
			}
			return mw.Close()
		}()
		if err != nil {
			_ = pw.CloseWithError(err)
		} else {
			_ = pw.Close()
		}
		writeErr <- err
	}()

	// The token is URL-escaped before it is interpolated into the
	// path (see call()): a malformed token containing "/" or "?"
	// must not alter the request path or query.
	endpoint := fmt.Sprintf("%s/bot%s/%s", g.baseURL, url.PathEscape(g.token), method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, pr)
	if err != nil {
		// Safe to log: g.redact returns the token-free wrapper; the
		// raw err must never be logged.
		return nil, g.redact(fmt.Errorf("messaging: telegram %s: create request: %w", method, err))
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")

	transport := http.DefaultTransport
	if g.client != nil && g.client.Transport != nil {
		transport = g.client.Transport
	}
	mediaClient := &http.Client{Transport: transport}
	resp, err := mediaClient.Do(req)
	// The writer goroutine always terminates once the request body
	// is closed (Do closes it on return, success or failure), so
	// waiting for its error cannot hang; a failed copy must
	// surface even when Do itself returned an error first.
	werr := <-writeErr
	if err != nil {
		return nil, g.redact(fmt.Errorf("messaging: telegram %s: request: %w", method, err))
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil {
		return nil, fmt.Errorf("messaging: telegram %s: read response: %w", method, err)
	}

	// The response decides first: a server that rejects early
	// (e.g. 429 flood control without draining a large upload)
	// closes the request body while the writer is still
	// streaming, so werr is a closed-pipe error caused BY the
	// rejection. Returning it would mask the apiError and lose
	// the media with no 429 retry. The writer error surfaces
	// only on an otherwise-OK response (e.g. the file grew past
	// the cap mid-upload but the server accepted a truncated
	// part — that must not be reported as success).
	result, err := parseAPIResponse(method, resp, data)
	if err != nil {
		return nil, g.redact(err)
	}
	if werr != nil {
		return nil, fmt.Errorf("messaging: telegram %s: upload file: %w", method, werr)
	}
	return result, nil
}
