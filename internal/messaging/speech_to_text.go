package messaging

// Speech-to-text voice input (owner order 2026-12-11): Telegram
// voice notes and audio files are transcribed by Groq Whisper
// (whisper-large-v3, the owner-chosen model — turbo is weak on
// noisy Bengali) over the OpenAI-compatible
// /audio/transcriptions endpoint, and the transcript runs as a
// normal turn. The explicit speech_to_text enabled toggle gates
// everything: off (or unconfigured) means zero requests and the
// existing honest cannot-process reply, exactly as before.
//
// This is pipeline, not a tool: no catalog entry, no token cost
// beyond the transcript itself entering the turn as user text.
// The audio bytes live only in memory (capped, see
// MaxVoiceBytes) — no temp files to clean up. The transcript is
// never logged at info level (length + language only), matching
// the gateway's posture of never logging message text.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/security"
)

// MaxVoiceBytes caps a downloaded voice note / audio file.
// Telegram's Bot API itself refuses getFile downloads over
// 20 MiB, and Groq's transcription upload cap is above that, so
// 20 MiB refuses nothing Telegram would have served while
// bounding memory (the bytes plus the multipart copy).
const MaxVoiceBytes = 20 << 20

// MaxVoiceDurationSeconds caps voice-note length at 10 minutes:
// far past any real spoken instruction, and a longer recording
// is refused before download instead of after a paid upload.
const MaxVoiceDurationSeconds = 600

// VoiceTooLargeMessage is the honest reply when a voice note
// exceeds the duration/size caps.
const VoiceTooLargeMessage = "🎙️ ভয়েস মেসেজটি অনেক লম্বা — আমি সর্বোচ্চ ১০ মিনিটের (২০ MiB) ভয়েস নোট শুনতে পারি। ছোট করে পাঠালে ট্রান্সক্রাইব করে উত্তর দিতে পারব।"

// VoiceTranscriptionFailedMessage is the honest reply when
// transcription fails (download, auth, endpoint, malformed
// response): never silence, never a turn on a guessed text.
const VoiceTranscriptionFailedMessage = "🎙️ ভয়েস মেসেজটা ট্রান্সক্রাইব করা যায়নি, তাই শুনতে পারছি না। আবার পাঠিয়ে দেখুন, অথবা কথাটা লিখে পাঠান।"

// VoiceEmptyTranscriptMessage is the honest reply when the
// endpoint heard no speech in the audio.
const VoiceEmptyTranscriptMessage = "🎙️ ভয়েস মেসেজটায় কোনো কথা শুনতে পাইনি — হয়তো শব্দটা খুব কম ছিল। আবার একটু জোরে বলে পাঠান, অথবা লিখে পাঠান।"

// Package vars so tests can shrink them; production never
// changes them. sttTimeout bounds one transcription request
// (a 10-minute voice note still transcribes in seconds on
// Groq); sttRetryDelay is the pause before the one transient
// retry.
var (
	sttTimeout    = 90 * time.Second
	sttRetryDelay = 2 * time.Second
)

// errVoiceTooLarge marks a download refused for exceeding
// MaxVoiceBytes, so handleVoice can answer with the too-large
// message instead of the generic failure one.
var errVoiceTooLarge = errors.New("messaging: telegram voice exceeds MaxVoiceBytes")

// errEmptyTranscript marks a successful transcription with no
// speech in it.
var errEmptyTranscript = errors.New("messaging: transcription returned an empty transcript")

// WithSpeechToText installs the resolved speech_to_text config
// on the gateway. A zero/disabled settings value (or no option
// at all) keeps voice notes on the honest cannot-process path
// and makes zero transcription requests.
func WithSpeechToText(s config.STTSettings) GatewayOption {
	return func(g *TelegramGateway) {
		g.sttCfg = s
	}
}

// speechToTextEnabled reports whether voice transcription is
// on: the explicit toggle, with a usable endpoint. Config
// validation already rejects enabled-without-key on Groq at
// load; this stays fail-closed for hand-built gateways.
func (g *TelegramGateway) speechToTextEnabled() bool {
	return g != nil && g.sttCfg.Enabled && strings.TrimSpace(g.sttCfg.BaseURL) != "" &&
		strings.TrimSpace(g.sttCfg.Model) != ""
}

// sttHTTPClient is the transcription client: ProxyFromEnvironment
// like the provider layer (this deployment reaches the internet
// through an egress proxy), no Client.Timeout — the per-request
// deadline is a context (sttTimeout) so the caller's shorter
// deadline still wins.
func (g *TelegramGateway) sttHTTPClient() *http.Client {
	if g.sttClient != nil {
		return g.sttClient
	}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}
}

// transcribe sends audio bytes to the configured
// /audio/transcriptions endpoint and returns the transcript.
// One retry, transient failures only (5xx / 429 / transport —
// the model layer's failover classification): an auth, billing
// or malformed-response failure returns at once, so a bad key
// can never become a retry storm against a paid endpoint. The
// API key travels only in the Authorization header and never
// appears in a returned error.
func (g *TelegramGateway) transcribe(ctx context.Context, audio []byte, filename string) (string, error) {
	text, retryable, err := g.transcribeOnce(ctx, audio, filename)
	if err == nil || !retryable {
		return text, err
	}
	select {
	case <-ctx.Done():
		return "", err
	case <-time.After(sttRetryDelay):
	}
	text, _, err = g.transcribeOnce(ctx, audio, filename)
	return text, err
}

// transcribeOnce is one transcription attempt. retryable marks
// the transient classes the single retry may repeat.
func (g *TelegramGateway) transcribeOnce(ctx context.Context, audio []byte, filename string) (text string, retryable bool, err error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("model", g.sttCfg.Model); err != nil {
		return "", false, fmt.Errorf("messaging: build transcription request: %w", err)
	}
	// Language: "bn" by default (auto-detection misread Bengali
	// as Hindi in the 2026-12-11 smoke proof); an explicit code
	// ("bn", "en", ...) is sent as-is, while "auto" (or empty in
	// a hand-built config) omits the field so the endpoint
	// detects the spoken language itself.
	if lang := strings.TrimSpace(g.sttCfg.Language); lang != "" && lang != "auto" {
		if err := mw.WriteField("language", lang); err != nil {
			return "", false, fmt.Errorf("messaging: build transcription request: %w", err)
		}
	}
	if err := mw.WriteField("response_format", "json"); err != nil {
		return "", false, fmt.Errorf("messaging: build transcription request: %w", err)
	}
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return "", false, fmt.Errorf("messaging: build transcription request: %w", err)
	}
	if _, err := part.Write(audio); err != nil {
		return "", false, fmt.Errorf("messaging: build transcription request: %w", err)
	}
	if err := mw.Close(); err != nil {
		return "", false, fmt.Errorf("messaging: build transcription request: %w", err)
	}

	url := strings.TrimRight(g.sttCfg.BaseURL, "/") + "/audio/transcriptions"
	reqCtx, cancel := context.WithTimeout(ctx, sttTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, &body)
	if err != nil {
		return "", false, fmt.Errorf("messaging: build transcription request: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if key := strings.TrimSpace(g.sttCfg.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := g.sttHTTPClient().Do(req)
	if err != nil {
		// Transport failure: transient class, one retry. The
		// error is redacted — a proxy error could echo headers.
		return "", true, errors.New(security.RedactSecrets(fmt.Sprintf("messaging: transcription request failed: %v", err)))
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", true, fmt.Errorf("messaging: read transcription response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		class := model.ClassifyProviderError(&model.APIError{Provider: "speech_to_text", Status: resp.StatusCode, Body: string(respBody)})
		retryable := class == model.FailoverTransient || class == model.FailoverRateLimit
		// The redacted, capped body excerpt is what makes a 400
		// diagnosable from the log: without it the .oga
		// unsupported-format rejection (2026-12-12) read only as
		// "request rejected (status 400)". Log-only — the user
		// gets VoiceTranscriptionFailedMessage, never this text.
		if excerpt := sttErrorExcerpt(string(respBody), g.sttCfg.APIKey); excerpt != "" {
			return "", retryable, fmt.Errorf("messaging: transcription failed: %s (status %d): %s", sttErrorWhat(class), resp.StatusCode, excerpt)
		}
		return "", retryable, fmt.Errorf("messaging: transcription failed: %s (status %d)", sttErrorWhat(class), resp.StatusCode)
	}
	var decoded struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(respBody, &decoded); err != nil {
		return "", false, fmt.Errorf("messaging: malformed transcription response (not the OpenAI transcriptions shape): %v", err)
	}
	text = strings.TrimSpace(decoded.Text)
	if text == "" {
		return "", false, errEmptyTranscript
	}
	return text, false, nil
}

// sttErrorWhat names a classified transcription failure for the
// log (never sent to the user verbatim; the user gets
// VoiceTranscriptionFailedMessage).
func sttErrorWhat(class model.FailoverClass) string {
	switch class {
	case model.FailoverAuth:
		return "auth rejected (check speech_to_text.api_key)"
	case model.FailoverBilling:
		return "billing/quota exhausted"
	case model.FailoverRateLimit:
		return "rate limited"
	case model.FailoverModelNotFound:
		return "model or endpoint not found (check speech_to_text.model/base_url)"
	case model.FailoverTransient:
		return "endpoint error (transient)"
	default:
		return "request rejected"
	}
}

// sttErrorExcerpt renders an error response body for the log:
// secrets redacted, whitespace collapsed to one line, capped at
// 300 runes (ellipsis included) so a huge or hostile body can
// neither leak a credential nor flood the log.
//
// The exact configured API key is scrubbed explicitly, before
// and after RedactSecrets: the scanner only knows credential
// shapes, and a custom endpoint's key (or one echoed in a form
// no detector matches) must still never reach the log. Control
// characters are stripped first — ESC/BEL/NUL in a body would
// otherwise inject terminal escapes into the log, and stripping
// first also rejoins a secret split by a control character so
// the scrubbers below see it whole. Whitespace controls become
// a space (collapsed by Fields); other controls are dropped.
func sttErrorExcerpt(body, apiKey string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r):
			return -1
		default:
			return r
		}
	}, body)
	if key := strings.TrimSpace(apiKey); key != "" {
		clean = strings.ReplaceAll(clean, key, security.Redacted)
		clean = security.RedactSecrets(clean)
		clean = strings.ReplaceAll(clean, key, security.Redacted)
	} else {
		clean = security.RedactSecrets(clean)
	}
	excerpt := strings.Join(strings.Fields(clean), " ")
	if runes := []rune(excerpt); len(runes) > 300 {
		excerpt = string(runes[:297]) + "..."
	}
	return excerpt
}

// voiceFilename picks the upload filename for a downloaded
// voice/audio file: the extension Telegram's file_path carries
// when Groq Whisper accepts it (it validates the format by
// filename extension — live 400 unsupported_audio_format,
// 2026-12-12), else .ogg for voice notes (Opus) and the
// MIME-derived extension for audio files. Telegram voice notes
// arrive as .oga, which Groq rejects; .oga is the same
// Ogg/Opus container as .ogg, so it uploads as voice.ogg.
func voiceFilename(filePath, kind, mimeType string) string {
	switch ext := strings.ToLower(path.Ext(filePath)); ext {
	case ".oga":
		return "voice.ogg"
	case ".ogg", ".opus", ".mp3", ".m4a", ".wav", ".flac", ".webm", ".mp4", ".mpeg", ".mpga":
		return "voice" + ext
	}
	if kind == "voice" {
		return "voice.ogg"
	}
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "audio/mpeg":
		return "audio.mp3"
	case "audio/mp4", "audio/x-m4a":
		return "audio.m4a"
	case "audio/wav", "audio/x-wav":
		return "audio.wav"
	case "audio/flac":
		return "audio.flac"
	case "audio/ogg":
		return "audio.ogg"
	case "audio/webm":
		return "audio.webm"
	default:
		return "audio.mp3"
	}
}

// voiceTurnText marks the transcript as a voice transcript in
// the turn text: the model must know these words were heard,
// not typed (a mishearing is possible, and "I said it in the
// voice note" only makes sense with the marker), and the
// session history stays honest about where the words came
// from. A caption, when the sender added one, follows.
func voiceTurnText(transcript, caption string) string {
	text := "[Voice message transcript] " + transcript
	if caption = strings.TrimSpace(caption); caption != "" {
		text += "\n[Caption] " + caption
	}
	return text
}
