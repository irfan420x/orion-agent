package messaging

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

// F26: one session with 1 running + 7 queued turns must not hold
// all global slots; another session still starts, and the queued
// session keeps its order.
func TestDiscordQueuedSessionDoesNotStarveOtherSessionF26(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	g, err := NewDiscordGateway(DiscordConfig{
		Token:          discordTestToken,
		AllowedUserIDs: []string{discordOwnerID, discordOtherID},
	}, WithDiscordRESTBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}

	releaseA := make(chan struct{})
	started := make(chan string, 16)
	var mu sync.Mutex
	var order []string
	handler := func(ctx context.Context, chatID int64, text string, _ []model.ImageContent, _ func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		mu.Lock()
		order = append(order, text)
		mu.Unlock()
		started <- text
		if text == "a1" {
			<-releaseA
		}
		return "ok " + text, nil, nil
	}
	msg := func(id int, channel, author, text string) discordMessage {
		var m discordMessage
		m.ID = fmt.Sprint(900000000000000000 + id)
		m.ChannelID = channel
		m.Content = text
		m.Author.ID = author
		return m
	}
	ctx := context.Background()
	g.maybeHandle(ctx, handler, msg(1, discordDMChannel, discordOwnerID, "a1"))
	if got := <-started; got != "a1" {
		t.Fatalf("first started = %q, want a1", got)
	}
	for i := 2; i <= 8; i++ {
		g.maybeHandle(ctx, handler, msg(i, discordDMChannel, discordOwnerID, fmt.Sprintf("a%d", i)))
	}
	// Let queued turns settle into whatever wait they take (old
	// code: they grab the remaining 7 global slots; fixed code:
	// they wait in the per-session queue holding no slot).
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) && len(g.sem) < discordMaxConcurrentTurns {
		time.Sleep(5 * time.Millisecond)
	}
	g.maybeHandle(ctx, handler, msg(9, discordOtherChanID, discordOtherID, "b1"))
	select {
	case got := <-started:
		if got != "b1" {
			t.Fatalf("started while a1 blocked = %q, want b1 (queued a-turns must not hold global slots)", got)
		}
	case <-time.After(2 * time.Second):
		close(releaseA)
		t.Fatal("session B never started: 1 running + 7 queued turns of session A held all global slots")
	}
	close(releaseA)
	for i := 2; i <= 8; i++ {
		want := fmt.Sprintf("a%d", i)
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("queued order broken: got %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("queued turn %s never started", want)
		}
	}
	g.turnsWG.Wait()
	mu.Lock()
	defer mu.Unlock()
	want := []string{"a1", "b1", "a2", "a3", "a4", "a5", "a6", "a7", "a8"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("start order = %v, want %v", order, want)
	}
}

func f26Gateway(t *testing.T, sent chan<- string) *DiscordGateway {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sent != nil && r.Method == http.MethodPost {
			body := make([]byte, 4096)
			n, _ := r.Body.Read(body)
			sent <- string(body[:n])
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	g, err := NewDiscordGateway(DiscordConfig{
		Token:          discordTestToken,
		AllowedUserIDs: []string{discordOwnerID, discordOtherID},
	}, WithDiscordRESTBaseURL(srv.URL))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func f26Msg(id int, channel, author, text string) discordMessage {
	var m discordMessage
	m.ID = fmt.Sprint(910000000000000000 + id)
	m.ChannelID = channel
	m.Content = text
	m.Author.ID = author
	return m
}

// F26: the per-session queue is bounded; overflow is refused
// with a busy reply and never runs, queued turns still run.
func TestDiscordSessionQueueLimitF26(t *testing.T) {
	sent := make(chan string, 64)
	g := f26Gateway(t, sent)
	release := make(chan struct{})
	started := make(chan string, 64)
	handler := func(ctx context.Context, chatID int64, text string, _ []model.ImageContent, _ func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		started <- text
		if text == "a1" {
			<-release
		}
		return "", nil, nil
	}
	ctx := context.Background()
	g.maybeHandle(ctx, handler, f26Msg(1, discordDMChannel, discordOwnerID, "a1"))
	if got := <-started; got != "a1" {
		t.Fatalf("first started = %q, want a1", got)
	}
	for i := 0; i < discordMaxQueuedTurnsPerSession; i++ {
		g.maybeHandle(ctx, handler, f26Msg(2+i, discordDMChannel, discordOwnerID, fmt.Sprintf("q%d", i)))
	}
	g.maybeHandle(ctx, handler, f26Msg(100, discordDMChannel, discordOwnerID, "overflow"))
	busy := false
	deadline := time.After(2 * time.Second)
	for !busy {
		select {
		case body := <-sent:
			if len(body) > 0 && strings.Contains(body, "still working through earlier messages") {
				busy = true
			}
		case <-deadline:
			t.Fatal("overflow turn got no busy reply")
		}
	}
	close(release)
	g.turnsWG.Wait()
	close(started)
	ran := map[string]bool{}
	for text := range started {
		ran[text] = true
	}
	if ran["overflow"] {
		t.Fatal("overflow turn ran despite queue limit")
	}
	for i := 0; i < discordMaxQueuedTurnsPerSession; i++ {
		if !ran[fmt.Sprintf("q%d", i)] {
			t.Fatalf("queued turn q%d never ran", i)
		}
	}
}

// F26: a turn cancelled while queued never runs and does not
// block later turns of the same session.
func TestDiscordQueuedTurnCancellationF26(t *testing.T) {
	g := f26Gateway(t, nil)
	release := make(chan struct{})
	started := make(chan string, 8)
	handler := func(ctx context.Context, chatID int64, text string, _ []model.ImageContent, _ func(core.ProgressEvent)) (string, *core.TurnStats, error) {
		started <- text
		if text == "a1" {
			<-release
		}
		return "", nil, nil
	}
	ctx := context.Background()
	g.maybeHandle(ctx, handler, f26Msg(1, discordDMChannel, discordOwnerID, "a1"))
	if got := <-started; got != "a1" {
		t.Fatalf("first started = %q, want a1", got)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	g.maybeHandle(cancelCtx, handler, f26Msg(2, discordDMChannel, discordOwnerID, "a2-cancelled"))
	cancel()
	g.maybeHandle(ctx, handler, f26Msg(3, discordDMChannel, discordOwnerID, "a3"))
	close(release)
	g.turnsWG.Wait()
	close(started)
	var ran []string
	for text := range started {
		ran = append(ran, text)
	}
	// a1 was already consumed from started above.
	if fmt.Sprint(ran) != "[a3]" {
		t.Fatalf("ran after a1 = %v, want [a3] (cancelled queued turn skipped)", ran)
	}
}
