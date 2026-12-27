package messaging

// F15 (stability plan): same-chat location, text, voice and photo are
// queued in receive order; other chats stay independent and origins do
// not mix. Location->text was fixed by ciflake1352 (dispatch FIFO
// ticket); photo and voice dispatches took no ticket, so a following
// text turn overtook them while the download/transcription ran. These
// tests gate the download/transcription so the overtake is
// deterministic, not a scheduling race.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/origin"
)

type f15Turn struct {
	chatID  int64
	text    string
	images  int
	lat     float64
	hasOrig bool
}

type f15Recorder struct {
	mu    sync.Mutex
	turns []f15Turn
}

func (r *f15Recorder) handler() TurnFunc {
	return func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		o, ok := origin.FromContext(ctx)
		r.mu.Lock()
		r.turns = append(r.turns, f15Turn{chatID: chatID, text: text, images: len(images), lat: o.Lat, hasOrig: ok && o.HasCoords})
		r.mu.Unlock()
		return "ok", nil, nil
	}
}

func (r *f15Recorder) snapshot() []f15Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]f15Turn(nil), r.turns...)
}

func (r *f15Recorder) has(chatID int64, substr string) bool {
	for _, tr := range r.snapshot() {
		if tr.chatID == chatID && strings.Contains(tr.text, substr) {
			return true
		}
	}
	return false
}

// assertAbsentFor fails if a matching turn appears within the window.
// The gated predecessor cannot complete, so a correct queue keeps the
// turn absent for the whole window; a broken queue runs it at once.
func (r *f15Recorder) assertAbsentFor(t *testing.T, chatID int64, substr string) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if r.has(chatID, substr) {
			t.Fatalf("turn %q for chat %d ran before its gated predecessor finished (receive order violated); turns=%+v", substr, chatID, r.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// gatedHandler blocks requests whose path contains match until release
// is closed, signalling entry first.
type gatedHandler struct {
	next    http.Handler
	match   string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	relOnce sync.Once
}

// open releases gated requests; safe to call more than once, and
// deferred by tests so a failure path never leaves PollStream
// shutdown waiting on a gated download/transcription.
func (g *gatedHandler) open() { g.relOnce.Do(func() { close(g.release) }) }

func (g *gatedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.URL.Path, g.match) {
		g.once.Do(func() { close(g.entered) })
		<-g.release
	}
	g.next.ServeHTTP(w, r)
}

func TestF15PhotoThenTextSameChatOrderOtherChatIndependent(t *testing.T) {
	store := origin.NewStore(nil)
	photo := photoUpdate(2, 77, 77)
	photo.Message.Caption = "photo question"
	fake := &streamFake{
		updates: []Update{
			mediaUpdate(1, 77, 77, "location"),
			photo,
			{UpdateID: 3, Message: &TGMessage{MessageID: 3, Chat: TGChat{ID: 77}, From: &TGUser{ID: 77}, Text: "text after photo"}},
			{UpdateID: 4, Message: &TGMessage{MessageID: 4, Chat: TGChat{ID: 88}, From: &TGUser{ID: 88}, Text: "other chat text"}},
		},
		fileBytes: map[string][]byte{"big": visionJPEG},
	}
	gate := &gatedHandler{next: fake, match: "getFile", entered: make(chan struct{}), release: make(chan struct{})}
	srv := httptest.NewServer(gate)
	defer srv.Close()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowAll(time.Hour),
		WithOriginStore(store),
		WithModelInfo(func(chatID int64) (string, string) { return "deepseek", "deepseek-flash" }))
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	rec := &f15Recorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)
	defer gate.open() // LIFO: release the gate before PollStream shutdown waits

	<-gate.entered // photo download in flight, gated
	// Other chat is independent: its turn runs while chat 77's photo
	// is still downloading.
	waitFor(t, "other chat turn", func() bool { return rec.has(88, "other chat text") })
	// Same chat: the text after the photo must wait for the photo.
	rec.assertAbsentFor(t, 77, "text after photo")

	gate.open()
	waitFor(t, "photo and text turns", func() bool {
		return rec.has(77, "photo question") && rec.has(77, "text after photo")
	})
	turns := rec.snapshot()
	photoIdx, textIdx := -1, -1
	for i, tr := range turns {
		if tr.chatID == 77 && strings.Contains(tr.text, "photo question") {
			photoIdx = i
			if tr.images != 1 {
				t.Errorf("photo turn images = %d, want 1", tr.images)
			}
			if !tr.hasOrig || tr.lat != 1.29 {
				t.Errorf("photo turn origin lat=%v ok=%v, want the location shared before it (1.29)", tr.lat, tr.hasOrig)
			}
		}
		if tr.chatID == 77 && strings.Contains(tr.text, "text after photo") {
			textIdx = i
		}
		if tr.chatID == 88 && tr.hasOrig {
			t.Errorf("other chat turn got chat 77's origin: %+v", tr)
		}
	}
	if photoIdx < 0 || textIdx < 0 || photoIdx > textIdx {
		t.Errorf("chat 77 turn order photo=%d text=%d, want photo before text; turns=%+v", photoIdx, textIdx, turns)
	}
}

func TestF15VoiceThenTextSameChatOrder(t *testing.T) {
	stt := &fakeSTT{responses: []sttResponse{{200, `{"text":"voice words"}`}}}
	gate := &gatedHandler{next: stt, match: "/audio/transcriptions", entered: make(chan struct{}), release: make(chan struct{})}
	sttSrv := httptest.NewServer(gate)
	defer sttSrv.Close()

	fake := &streamFake{
		updates: []Update{
			mediaUpdate(1, 77, 77, "voice"),
			{UpdateID: 2, Message: &TGMessage{MessageID: 2, Chat: TGChat{ID: 77}, From: &TGUser{ID: 77}, Text: "text after voice"}},
		},
		fileBytes: map[string][]byte{"voice-1": []byte("fake-ogg-bytes")},
	}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowAll(time.Hour),
		WithSpeechToText(sttSettings(sttSrv.URL+"/v1")))
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	rec := &f15Recorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)
	defer gate.open() // LIFO: release the gate before PollStream shutdown waits

	<-gate.entered // transcription in flight, gated
	rec.assertAbsentFor(t, 77, "text after voice")

	gate.open()
	waitFor(t, "voice and text turns", func() bool {
		return rec.has(77, "voice words") && rec.has(77, "text after voice")
	})
	turns := rec.snapshot()
	if len(turns) != 2 || !strings.Contains(turns[0].text, "voice words") || !strings.Contains(turns[1].text, "text after voice") {
		t.Errorf("turn order = %+v, want voice transcript before following text", turns)
	}
}

// Debounce-on counterpart of TestLocationShareStoredAckedAndInjectedNextTurn
// (debounce off), with two chats sharing different locations interleaved:
// each turn must carry its own chat's origin.
func TestF15LocationThenTextDebounceOnTwoChatOrigins(t *testing.T) {
	store := origin.NewStore(nil)
	locB := mediaUpdate(2, 88, 88, "location")
	locB.Message.Location = &TGLocation{Longitude: 104.0, Latitude: 2.5}
	fake := &streamFake{updates: []Update{
		mediaUpdate(1, 77, 77, "location"),
		locB,
		{UpdateID: 3, Message: &TGMessage{MessageID: 3, Chat: TGChat{ID: 77}, From: &TGUser{ID: 77}, Text: "chat a question"}},
		{UpdateID: 4, Message: &TGMessage{MessageID: 4, Chat: TGChat{ID: 88}, From: &TGUser{ID: 88}, Text: "chat b question"}},
	}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	g, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowAll(time.Hour),
		WithOriginStore(store), WithMessageDebounce(50*time.Millisecond))
	if err != nil {
		t.Fatalf("NewTelegramGateway: %v", err)
	}
	rec := &f15Recorder{}
	cancel, errCh := runPollStream(t, g, rec.handler())
	defer stopPollStream(t, cancel, errCh)

	waitFor(t, "both debounced turns", func() bool {
		return rec.has(77, "chat a question") && rec.has(88, "chat b question")
	})
	for _, tr := range rec.snapshot() {
		switch tr.chatID {
		case 77:
			if !tr.hasOrig || tr.lat != 1.29 {
				t.Errorf("chat 77 turn origin lat=%v ok=%v, want 1.29", tr.lat, tr.hasOrig)
			}
		case 88:
			if !tr.hasOrig || tr.lat != 2.5 {
				t.Errorf("chat 88 turn origin lat=%v ok=%v, want 2.5 (origins mixed?)", tr.lat, tr.hasOrig)
			}
		}
	}
}
