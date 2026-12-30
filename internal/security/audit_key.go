//go:build !windows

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

// checkAuditKeyDir refuses a symlinked/non-dir key dir
// (auditkey1289): statecap29's chmodDirNoFollow refused a
// planted symlinked key dir on create/migrate, but the read
// legs followed one already containing an audit.key and
// adopted a planted key from outside the intended dir.
// Absent is fine (missing-key/create semantics unchanged);
// symlinked ancestors above the final key dir still work.
func checkAuditKeyDir(dir string) error {
	keyDir := auditKeyDir(dir)
	info, err := os.Lstat(keyDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("security: stat audit key dir %s: %w", keyDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("security: audit key dir %s is not a directory; refusing", keyDir)
	}
	return nil
}

// openAuditKeyDir opens the key dir fd-bound NOFOLLOW
// (auditkey1289): the inode checked is the inode used, so a
// post-check swap for a symlink cannot redirect key I/O
// outside the intended dir (os.OpenRoot would follow a
// swapped final symlink; a NOFOLLOW dir fd does not).
func openAuditKeyDir(dir string) (*os.File, error) {
	keyDir := auditKeyDir(dir)
	d, err := os.OpenFile(keyDir, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if info, err := d.Stat(); err != nil {
		_ = d.Close()
		return nil, err
	} else if !info.IsDir() {
		_ = d.Close()
		return nil, fmt.Errorf("security: audit key dir %s is not a directory; refusing", keyDir)
	}
	return d, nil
}

// readAuditKeyBounded reads the key through the pinned key
// dir fd (auditkey1289): bounded, regular-only, non-blocking
// as readAuditStateFileBounded, but the dir leg cannot be
// swapped for a symlink between check and read. A symlinked
// key FILE still follows (statecap15/29 pin). With tighten,
// a correct-length key is chmodded 0600 on the same fd that
// was read (mode enforced on every load, as before).
// Missing dir/file returns an IsNotExist error unchanged.
func readAuditKeyBounded(dir string, tighten bool) ([]byte, error) {
	d, err := openAuditKeyDir(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	fd, err := syscall.Openat(int(d.Fd()), auditKeyFilename, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), auditKeyPath(dir))
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("audit state file %q is not a regular file; refusing to load", auditKeyPath(dir))
	}
	if info.Size() > maxAuditKeyFileBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", auditKeyPath(dir), maxAuditKeyFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAuditKeyFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxAuditKeyFileBytes {
		return nil, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", auditKeyPath(dir), maxAuditKeyFileBytes)
	}
	if tighten && len(data) == auditKeyLen {
		if err := f.Chmod(0o600); err != nil {
			return nil, fmt.Errorf("security: chmod audit key %s: %w", auditKeyPath(dir), err)
		}
	}
	return data, nil
}

// createAuditKeyFile stores key as the new audit.key
// (auditkey1289): key dir created 0700 if absent, then the
// file is created O_EXCL|O_NOFOLLOW 0600 relative to the
// pinned NOFOLLOW dir fd, fsynced, and the dir fd fsynced,
// so neither a planted nor a post-check-swapped symlinked
// key dir can land the key outside. An existing key returns
// the raw IsExist error for the callers' race legs.
func createAuditKeyFile(dir string, key []byte) error {
	keyDir := auditKeyDir(dir)
	if err := checkAuditKeyDir(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(keyDir, 0o700); err != nil {
		return fmt.Errorf("security: create audit key dir %s: %w", keyDir, err)
	}
	d, err := openAuditKeyDir(dir)
	if err != nil {
		return fmt.Errorf("security: open audit key dir %s: %w", keyDir, err)
	}
	defer d.Close()
	if err := d.Chmod(0o700); err != nil {
		return fmt.Errorf("security: chmod audit key dir %s: %w", keyDir, err)
	}
	fd, err := syscall.Openat(int(d.Fd()), auditKeyFilename,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return err
		}
		return fmt.Errorf("security: create audit key %s: %w", auditKeyPath(dir), err)
	}
	f := os.NewFile(uintptr(fd), auditKeyPath(dir))
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		return fmt.Errorf("security: write audit key %s: %w", auditKeyPath(dir), err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("security: fsync audit key %s: %w", auditKeyPath(dir), err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("security: close audit key %s: %w", auditKeyPath(dir), err)
	}
	if err := d.Sync(); err != nil {
		return fmt.Errorf("security: fsync audit key dir %s: %w", keyDir, err)
	}
	return nil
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
	if err := checkAuditKeyDir(dir); err != nil {
		return nil, err
	}
	// Dir-fd pinned bounded read; mode tightened to 0600 on
	// the read fd on every load (auditkey1289).
	data, err := readAuditKeyBounded(dir, true)
	if err == nil {
		if len(data) != auditKeyLen {
			return nil, fmt.Errorf("security: audit key %s has length %d, want %d", path, len(data), auditKeyLen)
		}
		// A legacy key left behind by a crashed migration: the
		// new location is authoritative. Identical bytes are
		// the same key, so the leftover is removed best-effort;
		// different bytes mean someone planted a second key,
		// and the open fails rather than guessing.
		// legacycreate1293: probe + remove through a pinned
		// NOFOLLOW log-dir fd held across both, so a planted
		// symlinked final log dir (or a post-check swap)
		// cannot resolve/delete a legacy key outside dir.
		legacy, logDir, lerr := readLegacyKeyPinned(dir)
		if logDir != nil {
			defer logDir.Close()
		}
		if lerr == nil {
			if !bytes.Equal(legacy, data) {
				return nil, fmt.Errorf("security: audit keys exist at both %s and %s with different values; refusing to guess which is authoritative", path, auditKeyLegacyPath(dir))
			}
			_ = syscall.Unlinkat(int(logDir.Fd()), auditKeyFilename)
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
	// legacycreate1293: pinned read; the same log-dir fd is
	// held into migrate so its remove/fsync act on the
	// inode the key was read from, never a swapped dir.
	legacy, logDir, lerr := readLegacyKeyPinned(dir)
	if logDir != nil {
		defer logDir.Close()
	}
	if lerr == nil {
		if len(legacy) != auditKeyLen {
			return nil, fmt.Errorf("security: audit key %s has length %d, want %d", auditKeyLegacyPath(dir), len(legacy), auditKeyLen)
		}
		if err := migrateAuditKeyPinned(dir, legacy, logDir); err != nil {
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
	if err := createAuditKeyFile(dir, key); err != nil {
		if os.IsExist(err) {
			// Lost the creation race: the winner's key is the key.
			return loadOrCreateAuditKey(dir)
		}
		return nil, err
	}
	return key, nil
}

// openLegacyKeyLogDir opens the log dir fd-bound NOFOLLOW
// (legacycreate1293): a planted symlinked final log dir is
// refused, and the inode checked is the inode used, so a
// post-check swap cannot redirect legacy-key I/O outside
// the intended dir. Absent dir returns the raw IsNotExist
// error (missing-key semantics unchanged); symlinked
// ancestors above the final dir still work.
func openLegacyKeyLogDir(dir string) (*os.File, error) {
	// Clean strips a trailing slash that would make the
	// open follow a final symlink instead of refusing it.
	d, err := os.OpenFile(filepath.Clean(dir), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if info, err := d.Stat(); err != nil {
		_ = d.Close()
		return nil, err
	} else if !info.IsDir() {
		_ = d.Close()
		return nil, fmt.Errorf("security: audit log dir %s is not a directory (symlink refused)", dir)
	}
	return d, nil
}

// readLegacyKeyPinned reads the legacy key (<dir>/audit.key)
// through the pinned log-dir fd (legacycreate1293):
// bounded, regular-only, non-blocking as
// readAuditStateFileBounded, same error strings. The open
// dir fd is returned (nil only when the dir itself could
// not be opened) so callers hold the same inode across
// compare/remove/migrate; caller closes it. A symlinked
// legacy key FILE still follows (statecap15/29 pin).
// Distinct name from legacykey1292's read-only-leg helper
// so the pending slices union without a symbol clash;
// Atlas may dedupe the pinned readers at promote.
func readLegacyKeyPinned(dir string) ([]byte, *os.File, error) {
	d, err := openLegacyKeyLogDir(dir)
	if err != nil {
		// statecap28 pin: a symlinked final log dir with
		// NO legacy key inside still fresh-creates/loads;
		// only adopting or deleting a legacy key through
		// the symlink is refused. The existence probe is
		// never trusted for adoption: present (or
		// unstatable) keeps the refusal, absent means this
		// leg takes no legacy action at all, so a key
		// planted after the probe is neither read nor
		// deleted here. auditsave1290 refuses the
		// symlinked dir earlier in NewAuditLog regardless.
		if _, serr := os.Lstat(auditKeyLegacyPath(dir)); os.IsNotExist(serr) {
			return nil, nil, os.ErrNotExist
		}
		return nil, nil, err
	}
	fd, err := syscall.Openat(int(d.Fd()), auditKeyFilename, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, d, err
	}
	f := os.NewFile(uintptr(fd), auditKeyLegacyPath(dir))
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, d, err
	}
	if !info.Mode().IsRegular() {
		return nil, d, fmt.Errorf("audit state file %q is not a regular file; refusing to load", auditKeyLegacyPath(dir))
	}
	if info.Size() > maxAuditKeyFileBytes {
		return nil, d, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", auditKeyLegacyPath(dir), maxAuditKeyFileBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAuditKeyFileBytes+1))
	if err != nil {
		return nil, d, err
	}
	if int64(len(data)) > maxAuditKeyFileBytes {
		return nil, d, fmt.Errorf("audit state file %q over the %d byte cap; refusing to load", auditKeyLegacyPath(dir), maxAuditKeyFileBytes)
	}
	return data, d, nil
}

func migrateAuditKey(dir string, legacy []byte) error {
	logDir, err := openLegacyKeyLogDir(dir)
	if err != nil {
		return fmt.Errorf("security: open audit log dir %s: %w", dir, err)
	}
	defer logDir.Close()
	return migrateAuditKeyPinned(dir, legacy, logDir)
}

// migrateAuditKey moves a legacy key (same bytes) to the new
// location: create the key directory (0700), write the key with
// O_EXCL (0600, fsynced), then remove the legacy file so only one
// copy remains. A concurrent migrator that wins the O_EXCL race is
// fine when it wrote the same key; a different key there is an
// error, not a key to overwrite.
func migrateAuditKeyPinned(dir string, legacy []byte, logDir *os.File) error {
	path := auditKeyPath(dir)
	if err := createAuditKeyFile(dir, legacy); err != nil {
		if !os.IsExist(err) {
			return err
		}
		winner, rerr := readAuditKeyBounded(dir, false)
		if rerr != nil {
			return fmt.Errorf("security: read migrated audit key %s: %w", path, rerr)
		}
		if !bytes.Equal(winner, legacy) {
			return fmt.Errorf("security: audit keys exist at both %s and %s with different values; refusing to guess which is authoritative", path, auditKeyLegacyPath(dir))
		}
		// Same key: another migrator already moved it.
	}
	// The key now lives at the new location: remove the legacy
	// file so the key no longer sits next to the log. A removal
	// failure is an error — a leftover legacy copy would defeat
	// the relocation — except that the file is already gone.
	if err := syscall.Unlinkat(int(logDir.Fd()), auditKeyFilename); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("security: remove legacy audit key %s: %w", auditKeyLegacyPath(dir), err)
	}
	if err := logDir.Sync(); err != nil {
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
