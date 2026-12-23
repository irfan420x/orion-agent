package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/irfan/orion/internal/browserargs"
)

// Exercise the production extract entry point while another extract owns
// the profile. Cancellation must return while that owner still holds it.
func TestBrowserExtractCancelledWhileQueued(t *testing.T) {
	swapResolver(t, publicResolver())
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	b, err := newBrowserTool(BrowserDeps{Enabled: true, Binary: "sh"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 1)
	b.start = func(context.Context, string, string, bool) (*browserProcess, error) {
		started <- struct{}{}
		return nil, errors.New("unexpected browser start")
	}
	browserExtractMu565 <- struct{}{}
	locked := true
	defer func() {
		if locked {
			<-browserExtractMu565
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, e := b.executeExtractPage302(ctx, browserargs.Args{URL: "https://example.com/"})
		done <- e
	}()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want canceled", err)
		}
	case <-time.After(250 * time.Millisecond):
		<-browserExtractMu565
		locked = false
		<-done
		t.Fatal("cancelled extract remained queued behind another owner")
	}
	select {
	case <-started:
		t.Fatal("cancelled extract started browser")
	default:
	}
	if _, err := os.Stat(filepath.Join(cache, "orion", "chrome-profile")); !os.IsNotExist(err) {
		t.Fatalf("cancelled request touched profile: %v", err)
	}
}

// A separately opened flock is the same kernel contention another CLI or
// daemon process creates. It must protect the live DevTools port marker.
func TestBrowserExtractProfileLockAcrossProcesses(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	base := filepath.Join(cache, "orion")
	profile := filepath.Join(base, "chrome-profile")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	port := filepath.Join(profile, "DevToolsActivePort")
	if err := os.WriteFile(port, []byte("live marker"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(profile+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	release, err := lockBrowserExtract565(ctx)
	if err == nil {
		release()
		t.Fatal("acquired another process's profile lock")
	}
	if data, err := os.ReadFile(port); err != nil || string(data) != "live marker" {
		t.Fatalf("live port changed: %q %v", data, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	release, err = lockBrowserExtract565(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := persistentBrowserProfileDir565(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(port); !os.IsNotExist(err) {
		t.Fatalf("stale port not removed after acquisition: %v", err)
	}
}
