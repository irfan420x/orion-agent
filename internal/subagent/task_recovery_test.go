package subagent

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestLateUsageSettlesBeforeListenerReturns(t *testing.T) {
	started, release, returned, held, unlock := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	m := NewManagerWithExecutor(1, func(ctx context.Context, brief string) (string, Usage, error) {
		if brief == "second" {
			return "ok", Usage{}, nil
		}
		close(started)
		<-release
		defer close(returned)
		return "late", Usage{Tokens: 321}, nil
	})
	defer m.Shutdown()
	free := sync.OnceFunc(func() { close(unlock) })
	defer free()
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	m.SetOnFinish(func(id string, chat int64) {
		if chat == 7 {
			close(held)
			<-unlock
		}
	})
	id, e := m.SpawnForChat(7, "first", time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	<-started
	m.Cancel(id)
	<-held
	resume()
	<-returned
	until := time.Now().Add(3 * time.Second)
	for time.Now().Before(until) {
		r, _ := m.GetResult(id)
		if r.UsageSettled {
			break
		}
		time.Sleep(time.Millisecond)
	}
	r, _ := m.GetResult(id)
	_, e = m.Spawn("second", time.Minute)
	t.Logf("executor returned, listener held: settled=%t tokens=%d spawn=%v", r.UsageSettled, r.Usage.Tokens, e)
	if !r.UsageSettled || r.Usage.Tokens != 321 || e != nil {
		t.Error("completion listener delays late accounting or available capacity")
	}
	free()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r, _ = m.GetResult(id)
		if r.UsageSettled {
			break
		}
		time.Sleep(time.Millisecond)
	}
	t.Logf("listener released: settled=%t tokens=%d", r.UsageSettled, r.Usage.Tokens)
}
