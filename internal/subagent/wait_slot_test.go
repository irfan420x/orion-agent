package subagent

import (
	"context"
	"testing"
	"time"
)

func TestWaitReleasesCapacityBeforeListener(t *testing.T) {
	m := NewManagerWithExecutor(1, func(context.Context, string) (string, Usage, error) { return "ok", Usage{}, nil })
	defer m.Shutdown()
	release := make(chan struct{})
	defer close(release)
	m.SetOnFinish(func(string, int64) { <-release })
	id, err := m.Spawn("first", 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err = m.Wait(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Spawn("second", 0); err != nil {
		t.Fatal("slot still held after Wait", err)
	}
}
