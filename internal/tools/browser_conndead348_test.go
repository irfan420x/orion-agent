package tools

import (
	"os"
	"strings"
	"testing"
	"time"
)

// r348 lane A: drivePage load/settle waits must fail fast when the
// DevTools connection dies (browser/tab death), not burn the full
// 20s nav timeout. Seam: the wait helpers drivePage selects through.
func TestBrowserConnDead348LoadWait(t *testing.T) {
	never := make(chan struct{})

	loadCh := make(chan struct{}, 1)
	loadCh <- struct{}{}
	if got, _ := waitBrowserLoad348(loadCh, make(chan string), make(chan struct{}), never); got != waitFired348 {
		t.Fatalf("load fired outcome = %v, want waitFired348", got)
	}

	crashCh := make(chan string, 1)
	crashCh <- "crash evidence"
	got, ev := waitBrowserLoad348(make(chan struct{}), crashCh, make(chan struct{}), never)
	if got != waitCrash348 || ev != "crash evidence" {
		t.Fatalf("crash outcome = %v %q, want waitCrash348 with evidence", got, ev)
	}

	done := make(chan struct{})
	close(done)
	start := time.Now()
	if got, _ := waitBrowserLoad348(make(chan struct{}), make(chan string), done, never); got != waitConnDead348 {
		t.Fatalf("conn dead outcome = %v, want waitConnDead348", got)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("conn dead wait took %v, want fail-fast", elapsed)
	}

	timeout := make(chan struct{}, 1)
	timeout <- struct{}{}
	if got, _ := waitBrowserLoad348(make(chan struct{}), make(chan string), make(chan struct{}), timeout); got != waitTimeout348 {
		t.Fatalf("timeout outcome = %v, want waitTimeout348", got)
	}
}

func TestBrowserConnDead348SettleWait(t *testing.T) {
	if got, _ := waitBrowserSettle348(time.Millisecond, make(chan string), make(chan struct{}), make(chan struct{})); got != waitFired348 {
		t.Fatalf("settle elapsed outcome = %v, want waitFired348", got)
	}

	done := make(chan struct{})
	close(done)
	start := time.Now()
	if got, _ := waitBrowserSettle348(time.Hour, make(chan string), done, make(chan struct{})); got != waitConnDead348 {
		t.Fatalf("settle conn dead outcome = %v, want waitConnDead348", got)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("settle conn dead wait took %v, want fail-fast", elapsed)
	}

	ctxDone := make(chan struct{})
	close(ctxDone)
	if got, _ := waitBrowserSettle348(time.Hour, make(chan string), make(chan struct{}), ctxDone); got != waitCtx348 {
		t.Fatalf("settle ctx outcome = %v, want waitCtx348", got)
	}
}

// Wiring pin (dropped-leg class): drivePage must pass client.done
// into both waits; a whole-file promotion dropping either leg
// re-opens the 20s silent hang and fails here.
func TestBrowserConnDead348Wiring(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"waitBrowserLoad348(loadCh, crash329b.ch, client.done,",
		"waitBrowserSettle348(settle, crash329b.ch, client.done,",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("browser.go missing wiring %q", want)
		}
	}
}
