package security

// statecap15 r263: audit key (new/legacy/read-only) and audit head
// reads must be bounded (cap 4KiB, regular-file only, FIFO must
// not block); missing semantics unchanged, over-cap/non-regular
// refused, files untouched. A non-missing legacy-key probe error
// fails closed instead of being ignored.

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func statecap15WriteKey(t *testing.T, dir string, key []byte) string {
	t.Helper()
	if err := os.MkdirAll(auditKeyDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	path := auditKeyPath(dir)
	if err := os.WriteFile(path, key, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStatecap15AuditKeyOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	big := bytes.Repeat([]byte("k"), 4<<10+1)
	path := statecap15WriteKey(t, dir, big)
	if _, err := loadOrCreateAuditKey(dir); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap audit key: err=%v, want cap refusal", err)
	}
	if _, err := loadAuditKeyReadOnly(dir); err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap audit key (read-only): err=%v, want cap refusal", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, big) {
		t.Fatalf("key file changed: err=%v identical=%v", err, bytes.Equal(after, big))
	}
}

func TestStatecap15AuditKeyFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(auditKeyDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(auditKeyPath(dir), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { _, err := loadOrCreateAuditKey(dir); done <- err }()
	go func() { _, err := loadAuditKeyReadOnly(dir); done <- err }()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("FIFO audit key loaded without error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("audit key load blocked on FIFO")
		}
	}
}

func TestStatecap15AuditLegacyKeyFIFOFailsClosed(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	statecap15WriteKey(t, dir, key)
	if err := syscall.Mkfifo(auditKeyLegacyPath(dir), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { _, err := loadOrCreateAuditKey(dir); done <- err }()
	go func() { _, err := loadAuditKeyReadOnly(dir); done <- err }()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("FIFO legacy audit key ignored without error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("legacy audit key probe blocked on FIFO")
		}
	}
}

func TestStatecap15AuditHeadOverCapAndFIFORefused(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	path := filepath.Join(dir, "audit.jsonl.head")
	if err := writeHead(path, key, 7, "abc123"); err != nil {
		t.Fatal(err)
	}
	orig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	big := string(orig) + strings.Repeat(" ", 4<<10)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := readHead(path, key); err == nil || ok {
		t.Fatalf("over-cap audit head: ok=%v err=%v, want refusal", ok, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := readHead(path, key); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO audit head loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readHead blocked on FIFO")
	}
}

func TestStatecap15AuditKeyHeadMissingValidSymlinkUnchanged(t *testing.T) {
	dir := t.TempDir()
	if key, err := loadAuditKeyReadOnly(dir); err != nil || key != nil {
		t.Fatalf("missing read-only key: %v %v", key, err)
	}
	if _, ok, err := readHead(filepath.Join(dir, "nope.head"), nil); err != nil || ok {
		t.Fatalf("missing head: ok=%v err=%v", ok, err)
	}
	key := bytes.Repeat([]byte("k"), auditKeyLen)
	real := filepath.Join(dir, "real.key")
	if err := os.WriteFile(real, key, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(auditKeyDir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, auditKeyPath(dir)); err != nil {
		t.Fatal(err)
	}
	got, err := loadOrCreateAuditKey(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("valid key via symlink: %v %v", got, err)
	}
	got, err = loadAuditKeyReadOnly(dir)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("valid read-only key via symlink: %v %v", got, err)
	}
}
