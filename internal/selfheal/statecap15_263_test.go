package selfheal

// statecap15 r263: proxy.env discovery read must be bounded
// (cap 64KiB, regular-file only, FIFO must not block); missing ->
// no-op, over-cap/non-regular -> error, nothing applied.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap15ProxyEnvOverCapRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.env")
	big := "HTTP_PROXY=http://127.0.0.1:3128\n#" + strings.Repeat("x", 64<<10) + "\n"
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	applied, err := DiscoverProxyEnv(path, func(k string) string { return env[k] }, func(k, v string) { env[k] = v })
	if err == nil {
		t.Fatalf("over-cap proxy.env applied %v without error", applied)
	}
	if len(env) != 0 {
		t.Fatalf("over-cap proxy.env mutated env: %v", env)
	}
}

func TestStatecap15ProxyEnvFIFODoesNotBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.env")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := DiscoverProxyEnv(path, func(string) string { return "" }, func(string, string) {})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO proxy.env loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("DiscoverProxyEnv blocked on FIFO")
	}
}

func TestStatecap15ProxyEnvMissingValidSymlinkUnchanged(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	set := func(k, v string) { env[k] = v }
	if applied, err := DiscoverProxyEnv(filepath.Join(dir, "nope.env"), get, set); err != nil || applied != nil {
		t.Fatalf("missing: %v %v", applied, err)
	}
	real := filepath.Join(dir, "real.env")
	if err := os.WriteFile(real, []byte("HTTP_PROXY=http://127.0.0.1:3128\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "proxy.env")
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	applied, err := DiscoverProxyEnv(path, get, set)
	if err != nil || len(applied) != 1 || env["HTTP_PROXY"] != "http://127.0.0.1:3128" {
		t.Fatalf("valid via symlink: %v %v %v", applied, err, env)
	}
}
