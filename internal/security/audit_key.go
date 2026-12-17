// Audit-log HMAC key management.
//
// The v2 audit chain (see audit.go) is HMAC-SHA256 under a single
// persistent 32-byte key. The key used to live next to the log
// (audit.key in the log directory); since rc8 it lives in a
// SEPARATE directory — <log-dir>-keys/audit.key, e.g. ~/.orion-keys/
// audit.key for a log in ~/.orion (P2-O8). Co-locating the key with
// the log meant anyone who could read or write the log directory
// got the key that authenticates it; the separate directory (0700,
// key file 0600) means a log-directory compromise no longer yields
// the key. It is generated with crypto/rand the first time a log in
// that directory is opened and reused on every later open; the same
// key must verify every v2 entry, so a key file with the wrong
// length is an error and is never silently replaced (replacing the
// key would orphan the whole v2 chain). The key bytes are never
// logged, printed, or included in any error message.
//
// Migration: a key left at the old location (<log-dir>/audit.key)
// by an earlier build is MOVED — same bytes, new location, old file
// removed — the first time the log is opened, so the v2 chain keeps
// verifying under the same key and no upgrade silently orphans the
// old key. If keys exist at both locations with DIFFERENT bytes the
// open fails rather than guessing which one is authoritative. A
// leftover old-location key with identical bytes is removed
// best-effort (it is the same key, so a leftover copy is untidy
// rather than a security issue).
package security

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// auditKeyFilename is the key file name inside the key directory.
const auditKeyFilename = "audit.key"

// auditKeyLen is the HMAC-SHA256 key length in bytes (256-bit key).
const auditKeyLen = 32

// Bounded audit state reads (statecap15 r263): the key is
// exactly auditKeyLen bytes and the head checkpoint JSON is
// <200B, so 4KiB caps are generous. Plain os.ReadFile blocked
// forever on a FIFO at either path (audit open/verify hung)
// and loaded an arbitrarily large file before the length/
// malformed checks ran. O_NONBLOCK open, regular file only,
// cap+1 read, refuse over-cap (never truncate); over-cap/
// non-regular maps onto each caller's existing read-error leg,
// missing/corrupt semantics unchanged. Symlink-to-regular
// preserved (follow variant; local helper until
// internal/statefile promotes to main).
const (
	maxAuditKeyFileBytes = 4 << 10
	maxAuditHeadBytes    = 4 << 10
)

func readAuditStateFileBounded(path string, capBytes int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("audit state file %q is not a regular file; refusing to load", path)
	}
	if info.Size() > capBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", path, capBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", path, capBytes)
	}
	return data, nil
}

// auditKeyDir returns the directory holding the HMAC key for a log
// in dir: a sibling of the log directory, never the log directory
// itself (P2-O8).
func auditKeyDir(dir string) string {
	return dir + "-keys"
}

// auditKeyPath returns the path of the HMAC key for a log in dir.
func auditKeyPath(dir string) string {
	return filepath.Join(auditKeyDir(dir), auditKeyFilename)
}

// auditKeyLegacyPath returns the pre-rc8 key location
// (<log-dir>/audit.key), used only for migration.
func auditKeyLegacyPath(dir string) string {
	return filepath.Join(dir, auditKeyFilename)
}

// loadOrCreateAuditKey loads the 32-byte HMAC key for a log in dir,
// generating and storing a fresh crypto/rand key (mode 0600) when
// none exists. The key directory is created 0700 and the directory
// entry is fsynced so a newly created key survives a crash: losing
// the key would orphan every v2 entry already in the log. A
// pre-existing key file has its mode tightened to 0600 on every
// load. Concurrent first opens race safely: creation uses O_EXCL
// and the loser re-reads the winner's key instead of overwriting
// it. A key left at the legacy location is migrated (see
// migrateAuditKey); the O_EXCL key-creation race is unchanged.
func loadOrCreateAuditKey(dir string) ([]byte, error) {
	path := auditKeyPath(dir)
	data, err := readAuditStateFileBounded(path, maxAuditKeyFileBytes)
	if err == nil {
		if len(data) != auditKeyLen {
			return nil, fmt.Errorf("security: audit key %s has length %d, want %d", path, len(data), auditKeyLen)
		}
		// Enforce the mode on every load, not only on creation.
		if err := chmodRegularBound(path, 0o600); err != nil {
			return nil, fmt.Errorf("security: chmod audit key %s: %w", path, err)
		}
		// A legacy key left behind by a crashed migration: the
		// new location is authoritative. Identical bytes are
		// the same key, so the leftover is removed best-effort;
		// different bytes mean someone planted a second key,
		// and the open fails rather than guessing.
		legacy, lerr := readAuditStateFileBounded(auditKeyLegacyPath(dir), maxAuditKeyFileBytes)
		if lerr == nil {
			if !bytes.Equal(legacy, data) {
				return nil, fmt.Errorf("security: audit keys exist at both %s and %s with different values; refusing to guess which is authoritative", path, auditKeyLegacyPath(dir))
			}
			_ = os.Remove(auditKeyLegacyPath(dir))
		} else if !os.IsNotExist(lerr) {
			// Fail closed (statecap15): a present-but-unreadable
			// legacy key (FIFO/over-cap/permission) is tamper
			// evidence, not something to silently ignore.
			return nil, fmt.Errorf("security: read audit key %s: %w", auditKeyLegacyPath(dir), lerr)
		}
		return data, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("security: read audit key %s: %w", path, err)
	}

	// No key at the new location: migrate a legacy key if one
	// exists, so an upgrade keeps verifying the same v2 chain.
	if legacy, lerr := readAuditStateFileBounded(auditKeyLegacyPath(dir), maxAuditKeyFileBytes); lerr == nil {
		if len(legacy) != auditKeyLen {
			return nil, fmt.Errorf("security: audit key %s has length %d, want %d", auditKeyLegacyPath(dir), len(legacy), auditKeyLen)
		}
		if err := migrateAuditKey(dir, legacy); err != nil {
			return nil, err
		}
		return legacy, nil
	} else if !os.IsNotExist(lerr) {
		return nil, fmt.Errorf("security: read audit key %s: %w", auditKeyLegacyPath(dir), lerr)
	}

	key := make([]byte, auditKeyLen)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("security: generate audit key: %w", err)
	}
	if err := os.MkdirAll(auditKeyDir(dir), 0o700); err != nil {
		return nil, fmt.Errorf("security: create audit key dir %s: %w", auditKeyDir(dir), err)
	}
	if err := chmodDirNoFollow(auditKeyDir(dir), 0o700); err != nil {
		return nil, fmt.Errorf("security: chmod audit key dir %s: %w", auditKeyDir(dir), err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			// Lost the creation race: the winner's key is the key.
			return loadOrCreateAuditKey(dir)
		}
		return nil, fmt.Errorf("security: create audit key %s: %w", path, err)
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("security: write audit key %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("security: fsync audit key %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("security: close audit key %s: %w", path, err)
	}
	if err := fsyncDir(auditKeyDir(dir)); err != nil {
		return nil, fmt.Errorf("security: fsync audit key dir %s: %w", auditKeyDir(dir), err)
	}
	return key, nil
}

// migrateAuditKey moves a legacy key (same bytes) to the new
// location: create the key directory (0700), write the key with
// O_EXCL (0600, fsynced), then remove the legacy file so only one
// copy remains. A concurrent migrator that wins the O_EXCL race is
// fine when it wrote the same key; a different key there is an
// error, not a key to overwrite.
func migrateAuditKey(dir string, legacy []byte) error {
	keyDir := auditKeyDir(dir)
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		return fmt.Errorf("security: create audit key dir %s: %w", keyDir, err)
	}
	if err := chmodDirNoFollow(keyDir, 0o700); err != nil {
		return fmt.Errorf("security: chmod audit key dir %s: %w", keyDir, err)
	}
	path := auditKeyPath(dir)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			winner, rerr := readAuditStateFileBounded(path, maxAuditKeyFileBytes)
			if rerr != nil {
				return fmt.Errorf("security: read migrated audit key %s: %w", path, rerr)
			}
			if !bytes.Equal(winner, legacy) {
				return fmt.Errorf("security: audit keys exist at both %s and %s with different values; refusing to guess which is authoritative", path, auditKeyLegacyPath(dir))
			}
			// Same key: another migrator already moved it.
		} else {
			return fmt.Errorf("security: create audit key %s: %w", path, err)
		}
	} else {
		if _, err := f.Write(legacy); err != nil {
			_ = f.Close()
			return fmt.Errorf("security: write audit key %s: %w", path, err)
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return fmt.Errorf("security: fsync audit key %s: %w", path, err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("security: close audit key %s: %w", path, err)
		}
		if err := fsyncDir(keyDir); err != nil {
			return fmt.Errorf("security: fsync audit key dir %s: %w", keyDir, err)
		}
	}
	// The key now lives at the new location: remove the legacy
	// file so the key no longer sits next to the log. A removal
	// failure is an error — a leftover legacy copy would defeat
	// the relocation — except that the file is already gone.
	if err := os.Remove(auditKeyLegacyPath(dir)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("security: remove legacy audit key %s: %w", auditKeyLegacyPath(dir), err)
	}
	if err := fsyncDir(dir); err != nil {
		return fmt.Errorf("security: fsync audit key dir %s: %w", dir, err)
	}
	return nil
}

// fsyncDir fsyncs a directory so a newly created or renamed file in
// it is durable across a crash.
func fsyncDir(dir string) error {
	// statecap26: O_NONBLOCK+IsDir — plain os.Open blocks forever
	// on a FIFO at the dir path (planted or swap-raced).
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("dir-sync: %q is not a directory; refusing to sync", dir)
	}
	return d.Sync()
}

// chmodDirNoFollow chmods a plain directory via a NOFOLLOW
// non-blocking fd (statecap29 r278): a symlinked/non-dir plant at
// the final component is refused, never followed, and the inode
// checked is the inode chmodded. Symlinked ancestors still work.
func chmodDirNoFollow(dir string, perm os.FileMode) error {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}

// chmodRegularBound chmods a regular file via a non-blocking fd
// (statecap29 r278), refusing non-regular plants. Symlink-to-
// regular follow preserved (statecap15 audit-key pin); the inode
// checked is the inode chmodded, closing the read->chmod swap.
func chmodRegularBound(path string, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("security: %q is not a regular file; refusing to chmod", path)
	}
	return f.Chmod(perm)
}
