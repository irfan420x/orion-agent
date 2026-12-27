package messaging

// Speech-to-text voice input (owner order 2026-12-11): Groq
// Whisper (whisper-large-v3) transcription of Telegram voice
// notes (and audio files) behind the explicit speech_to_text
// enabled toggle. Fake transcription endpoint throughout — no
// real key, no network beyond httptest.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// fakeSTT is a fake OpenAI-compatible transcription endpoint. It
// records every request's auth header and multipart fields, and
// answers from a scripted list of (status, body) responses; the
// last response repeats.
type fakeSTT struct {
	mu        sync.Mutex
	requests  []sttRequest
	responses []sttResponse
}

type sttRequest struct {
	auth     string
	model    string
	language string
	hasLang  bool
	filename string
	fileLen  int
}

type sttResponse struct {
	status int
	body   string
}

func (f *fakeSTT) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
		http.NotFound(w, r)
		return
	}
	req := sttRequest{auth: r.Header.Get("Authorization")}
	if err := r.ParseMultipartForm(32 << 20); err == nil {
		req.model = r.FormValue("model")
		_, req.hasLang = r.MultipartForm.Value["language"]
		req.language = r.FormValue("language")
		if file, hdr, err := r.FormFile("file"); err == nil {
			data, _ := io.ReadAll(file)
			req.fileLen = len(data)
			req.filename = hdr.Filename
			file.Close()
		}
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	n := len(f.requests)
	resp := f.responses[len(f.responses)-1]
	if n-1 < len(f.responses) {
		resp = f.responses[n-1]
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.status)
	fmt.Fprint(w, resp.body)
}

func (f *fakeSTT) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeSTT) snapshot() []sttRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sttRequest(nil), f.requests...)
}

func sttSettings(baseURL string) config.STTSettings {
	return config.STTSettings{
		Configured: true,
		Enabled:    true,
		APIKey:     "test-groq-key",
		Model:      "whisper-large-v3",
		BaseURL:    baseURL,
		Language:   "bn",
	}
}

// voiceGateway builds a gateway against a fake Telegram server
// carrying one voice update, with STT wired to the fake endpoint.
func voiceGateway(t *testing.T, upd Update, fileBytes map[string][]byte, stt config.STTSettings) (*TelegramGateway, *streamFake) {
	t.Helper()
	fake := &streamFake{updates: []Update{upd}, fileBytes: fileBytes}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithSpeechToText(stt), WithAllowAll(time.Hour))
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	return g, fake
}

type turnRecorder struct {
	mu    sync.Mutex
	texts []string
}

func (r *turnRecorder) handler() TurnFunc {
	return func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		r.mu.Lock()
		r.texts = append(r.texts, text)
		r.mu.Unlock()
		return "turn reply", nil, nil
	}
}

func (r *turnRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.texts)
}

func (r *turnRecorder) first() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.texts) == 0 {
		return ""
	}
	return r.texts[0]
}

func TestVoiceNoteTranscribedIntoTurn(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{200, `{"text":"আজকে আবহাওয়া কেমন?"}`}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	upd := mediaUpdate(1, 77, 77, "voice")
	g, _ := voiceGateway(t, upd, map[string][]byte{"voice-1": []byte("fake-ogg-bytes")}, sttSettings(sttSrv.URL+"/v1"))
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "voice turn", func() bool { return rec.count() == 1 })
	if got := rec.first(); !strings.Contains(got, "আজকে আবহাওয়া কেমন?") || !strings.Contains(got, "Voice message transcript") {
		t.Errorf("turn text = %q, want the transcript marked as a voice transcript", got)
	}
	reqs := stt.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("STT requests = %d, want 1", len(reqs))
	}
	r := reqs[0]
	if r.auth != "Bearer test-groq-key" || r.model != "whisper-large-v3" || r.language != "bn" || r.fileLen != len("fake-ogg-bytes") {
		t.Errorf("STT request = %+v, want bearer key, whisper-large-v3, bn, the voice bytes", r)
	}
	if !strings.HasSuffix(r.filename, ".ogg") {
		t.Errorf("uploaded filename = %q, want .ogg for a Telegram voice note", r.filename)
	}
}

func TestVoiceNoteToggleOffZeroRequests(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{200, `{"text":"x"}`}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	settings := sttSettings(sttSrv.URL + "/v1")
	settings.Enabled = false
	upd := mediaUpdate(1, 77, 77, "voice")
	g, fake := voiceGateway(t, upd, map[string][]byte{"voice-1": []byte("fake-ogg")}, settings)
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	want := cannotProcessMediaMessage("voice")
	waitFor(t, "cannot-process reply while STT off", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == want {
				return true
			}
		}
		return false
	})
	if stt.count() != 0 {
		t.Errorf("STT requests = %d, want 0 while the toggle is off", stt.count())
	}
	if rec.count() != 0 {
		t.Errorf("turns = %d, want 0 while the toggle is off", rec.count())
	}
}

func TestVoiceNoteAuthErrorNoRetryHonestReply(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{401, `{"error":{"message":"Invalid API Key","code":"invalid_api_key"}}`}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	upd := mediaUpdate(1, 77, 77, "voice")
	g, fake := voiceGateway(t, upd, map[string][]byte{"voice-1": []byte("fake-ogg")}, sttSettings(sttSrv.URL+"/v1"))
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "transcription-failed reply", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == VoiceTranscriptionFailedMessage {
				return true
			}
		}
		return false
	})
	if stt.count() != 1 {
		t.Errorf("STT requests = %d, want exactly 1 (auth errors never retry)", stt.count())
	}
	if rec.count() != 0 {
		t.Errorf("turns = %d, want 0 on transcription failure", rec.count())
	}
}

func TestVoiceNoteTransientRetryOnceThenSuccess(t *testing.T) {
	old := sttRetryDelay
	sttRetryDelay = time.Millisecond
	defer func() { sttRetryDelay = old }()
	stt := &fakeSTT{responses: []sttResponse{
		{500, `{"error":{"message":"boom"}}`},
		{200, `{"text":"দ্বিতীয়বার সফল"}`},
	}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	upd := mediaUpdate(1, 77, 77, "voice")
	g, _ := voiceGateway(t, upd, map[string][]byte{"voice-1": []byte("fake-ogg")}, sttSettings(sttSrv.URL+"/v1"))
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "voice turn after one retry", func() bool { return rec.count() == 1 })
	if !strings.Contains(rec.first(), "দ্বিতীয়বার সফল") {
		t.Errorf("turn text = %q", rec.first())
	}
	if stt.count() != 2 {
		t.Errorf("STT requests = %d, want 2 (one transient retry)", stt.count())
	}
}

func TestVoiceNoteMalformedResponseHonestReply(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{200, `not json at all`}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	upd := mediaUpdate(1, 77, 77, "voice")
	g, fake := voiceGateway(t, upd, map[string][]byte{"voice-1": []byte("fake-ogg")}, sttSettings(sttSrv.URL+"/v1"))
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "transcription-failed reply on malformed body", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == VoiceTranscriptionFailedMessage {
				return true
			}
		}
		return false
	})
	if stt.count() != 1 || rec.count() != 0 {
		t.Errorf("requests=%d turns=%d, want 1/0", stt.count(), rec.count())
	}
}

func TestVoiceNoteEmptyTranscriptHonestReply(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{200, `{"text":"   "}`}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	upd := mediaUpdate(1, 77, 77, "voice")
	g, fake := voiceGateway(t, upd, map[string][]byte{"voice-1": []byte("fake-ogg")}, sttSettings(sttSrv.URL+"/v1"))
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "empty-transcript reply", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == VoiceEmptyTranscriptMessage {
				return true
			}
		}
		return false
	})
	if rec.count() != 0 {
		t.Errorf("turns = %d, want 0 for an empty transcript", rec.count())
	}
}

func TestVoiceNoteOversizedRefusedBeforeDownload(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{200, `{"text":"x"}`}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	upd := mediaUpdate(1, 77, 77, "voice")
	upd.Message.Voice.Duration = MaxVoiceDurationSeconds + 1
	g, fake := voiceGateway(t, upd, map[string][]byte{"voice-1": []byte("fake-ogg")}, sttSettings(sttSrv.URL+"/v1"))
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "too-large reply", func() bool {
		sent, _, _ := fake.snapshot()
		for _, m := range sent {
			if m.Text == VoiceTooLargeMessage {
				return true
			}
		}
		return false
	})
	if stt.count() != 0 || rec.count() != 0 {
		t.Errorf("requests=%d turns=%d, want 0/0 for an oversized voice note", stt.count(), rec.count())
	}
	fake.mu.Lock()
	getFileCalls := len(fake.getFileIDs)
	fake.mu.Unlock()
	if getFileCalls != 0 {
		t.Errorf("getFile calls = %d, want 0 (refused on duration before download)", getFileCalls)
	}
}

func TestAudioFileTranscribedWithAutoLanguage(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{200, `{"text":"hello from audio"}`}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	settings := sttSettings(sttSrv.URL + "/v1")
	settings.Language = "auto"
	upd := mediaUpdate(1, 77, 77, "audio")
	g, _ := voiceGateway(t, upd, map[string][]byte{"audio-1": []byte("fake-mp3")}, settings)
	rec := &turnRecorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "audio turn", func() bool { return rec.count() == 1 })
	if !strings.Contains(rec.first(), "hello from audio") {
		t.Errorf("turn text = %q", rec.first())
	}
	reqs := stt.snapshot()
	if len(reqs) != 1 || reqs[0].hasLang {
		t.Errorf("STT requests = %+v, want 1 with no language field for auto", reqs)
	}
}

// Groq Whisper accepts only flac/mp3/mp4/mpeg/mpga/m4a/ogg/opus/
// wav/webm uploads (live 400 unsupported_audio_format,
// 2026-12-12): Telegram voice notes arrive as .oga, which must
// be uploaded as .ogg (same Ogg/Opus container) or every voice
// note is rejected. Supported extensions pass through unchanged;
// an unknown voice extension still defaults to .ogg.
func TestVoiceFilenameMapsOgaToOgg(t *testing.T) {
	cases := []struct {
		filePath, kind, mime, want string
	}{
		{"voice/file_1.oga", "voice", "audio/ogg", "voice.ogg"},
		{"voice/file_1.OGA", "voice", "audio/ogg", "voice.ogg"},
		{"music/song.oga", "audio", "audio/ogg", "voice.ogg"},
		{"voice/file_1.ogg", "voice", "audio/ogg", "voice.ogg"},
		{"voice/file_1.opus", "voice", "audio/ogg", "voice.opus"},
		{"music/song.mp3", "audio", "audio/mpeg", "voice.mp3"},
		{"music/song.m4a", "audio", "audio/mp4", "voice.m4a"},
		{"music/song.wav", "audio", "audio/wav", "voice.wav"},
		{"music/song.flac", "audio", "audio/flac", "voice.flac"},
		{"music/song.webm", "audio", "audio/webm", "voice.webm"},
		{"music/song.mp4", "audio", "audio/mp4", "voice.mp4"},
		{"music/song.mpeg", "audio", "audio/mpeg", "voice.mpeg"},
		{"music/song.mpga", "audio", "audio/mpeg", "voice.mpga"},
		{"voice/file_1", "voice", "", "voice.ogg"},
		{"voice/file_1.xyz", "voice", "", "voice.ogg"},
		{"music/song.xyz", "audio", "audio/ogg", "audio.ogg"},
	}
	for _, c := range cases {
		if got := voiceFilename(c.filePath, c.kind, c.mime); got != c.want {
			t.Errorf("voiceFilename(%q, %q, %q) = %q, want %q", c.filePath, c.kind, c.mime, got, c.want)
		}
	}
}

// A rejected transcription must carry a redacted, capped excerpt
// of the endpoint's error body: without it the log only said
// "request rejected (status 400)" and the .oga cause above was
// invisible (2026-12-12). The excerpt is log-only — the user
// still gets VoiceTranscriptionFailedMessage.
func TestTranscriptionErrorIncludesRedactedCappedBodyExcerpt(t *testing.T) {
	body := `{"error":{"message":"file must be one of the following types: [flac mp3 mp4 mpeg mpga m4a ogg opus wav webm]","code":"unsupported_audio_format"}}` +
		" Bearer abcdefgh12345678 " + strings.Repeat("x", 1000)
	stt := &fakeSTT{responses: []sttResponse{{400, body}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	g, err := NewTelegramGateway(testToken, WithSpeechToText(sttSettings(sttSrv.URL+"/v1")))
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	_, err = g.transcribe(context.Background(), []byte("fake-ogg"), "voice.ogg")
	if err == nil {
		t.Fatal("transcribe succeeded against a 400 endpoint, want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "status 400") || !strings.Contains(msg, "unsupported_audio_format") {
		t.Errorf("error = %q, want status 400 and the endpoint's error code", msg)
	}
	if strings.Contains(msg, "abcdefgh12345678") {
		t.Errorf("error leaks a bearer token from the response body: %q", msg)
	}
	if !strings.Contains(msg, "[REDACTED]") {
		t.Errorf("error = %q, want the body excerpt redacted", msg)
	}
	if n := len([]rune(msg)); n > 420 {
		t.Errorf("error is %d runes, want the body excerpt capped at 300 chars", n)
	}
	if stt.count() != 1 {
		t.Errorf("STT requests = %d, want 1 (400 never retries)", stt.count())
	}
}

// The excerpt must also scrub the exact configured API key
// (whatever shape a custom endpoint's key takes — the scanner
// cannot know it) and strip control characters, so a hostile
// or echoing error body can neither leak the credential into
// the log nor inject terminal escapes into it (review fix
// round 1, 2026-12-12). The Groq-shaped key here is
// lowercase+digits only, the shape that slipped past
// RedactSecrets before the gsk_ detector existed.
func TestTranscriptionErrorExcerptScrubsExactKeyAndControlChars(t *testing.T) {
	const groqKey = "gsk_testfake1234567890abcdefghij1234567890"
	settings := sttSettings("") // base URL filled in below
	settings.APIKey = "zzcustomkey98765"
	body := `{"api_key":"` + groqKey + `"} bare ` + groqKey +
		" echoed " + settings.APIKey + " again " + settings.APIKey +
		" \x1b[31mred\x07bell\x00nul\x7f end"
	stt := &fakeSTT{responses: []sttResponse{{400, body}}}
	sttSrv := httptest.NewServer(stt)
	defer sttSrv.Close()
	settings.BaseURL = sttSrv.URL + "/v1"
	g, err := NewTelegramGateway(testToken, WithSpeechToText(settings))
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	_, err = g.transcribe(context.Background(), []byte("fake-ogg"), "voice.ogg")
	if err == nil {
		t.Fatal("transcribe succeeded against a 400 endpoint, want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "status 400") || !strings.Contains(msg, "api_key") {
		t.Errorf("error = %q, want status 400 and the excerpt's non-secret text kept", msg)
	}
	if strings.Contains(msg, groqKey) {
		t.Errorf("error leaks a Groq key from the response body: %q", msg)
	}
	if strings.Contains(msg, settings.APIKey) {
		t.Errorf("error leaks the exact configured API key echoed by the endpoint: %q", msg)
	}
	if !strings.Contains(msg, "[REDACTED]") {
		t.Errorf("error = %q, want the excerpt redacted", msg)
	}
	if strings.ContainsAny(msg, "\x1b\x07\x00\x7f\n\r") {
		t.Errorf("error = %q, want control characters stripped and a single line", msg)
	}
	if stt.count() != 1 {
		t.Errorf("STT requests = %d, want 1 (400 never retries)", stt.count())
	}
}

// F39: each language mode reaches the endpoint separately —
// explicit "bn" and "en" are sent as the language field, while
// "auto" omits the field so the endpoint detects Bengali or
// English itself. Fake endpoint only; no live microphone.
func TestTranscribeLanguageFieldModes(t *testing.T) {
	cases := []struct {
		lang     string
		wantLang string
		hasLang  bool
	}{
		{"bn", "bn", true},
		{"en", "en", true},
		{"auto", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			stt := &fakeSTT{responses: []sttResponse{{200, `{"text":"ok"}`}}}
			srv := httptest.NewServer(stt)
			defer srv.Close()
			settings := sttSettings(srv.URL + "/v1")
			settings.Language = tc.lang
			g := &TelegramGateway{sttCfg: settings}
			if _, err := g.transcribe(context.Background(), []byte("fake-ogg"), "voice.ogg"); err != nil {
				t.Fatalf("transcribe(%q): %v", tc.lang, err)
			}
			reqs := stt.snapshot()
			if len(reqs) != 1 || reqs[0].hasLang != tc.hasLang || reqs[0].language != tc.wantLang {
				t.Errorf("language %q: requests = %+v, want 1 with hasLang=%v language=%q", tc.lang, reqs, tc.hasLang, tc.wantLang)
			}
		})
	}
}
