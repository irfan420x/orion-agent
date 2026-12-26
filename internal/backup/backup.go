// Package backup snapshots the Orion data dir (~/.orion) with
// rotation and a verified restore path (F-A17-13, rc23).
//
// Before this package there was no backup of ~/.orion at all: one
// config file, one data dir, no .bak anywhere — a wipe of the data
// dir took config, memory, sessions, permission rules and budgets
// together, with nothing to restore from. Snapshot copies the
// whole data dir into a timestamped snapshot directory (default
// <parent-of-data-dir>/.orion-backups/orion-<timestamp>-<rand>,
// newest 7 kept) with a manifest.json listing every file's size
// and SHA-256. Restore verifies every hash BEFORE writing
// anything, so a corrupt snapshot is refused instead of
// half-restored, then copies the files back (overwriting what is
// there, adding what is missing; files in the data dir that are
// not in the snapshot are left alone).
//
// Symlinks are never followed or copied: a link inside the data
// dir pointing outside it must not pull outside files into a
// snapshot (or recreate the link on restore). Non-regular files
// (sockets, devices, fifos) are skipped the same way.
//
// LIVE, NOT QUIESCED (F-A18-8): a snapshot is a live copy — the
// daemon is never paused while files are copied, so the snapshot
// may mix moments (see Snapshot). Each file's hash covers the bytes
// copied, so every file is self-consistent, but there is no
// cross-file instant. The manifest records this honestly
// (quiesced=false plus a plain-language note) so a restore operator
// knows what they are getting; a real quiesce needs a shared lock
// on every daemon persistence write, surveyed in Snapshot's doc
// comment and deliberately not built for rc24.
//
// WIRING (coordinator): the daemon never calls this on its own
// — snapshots are an operator action. Suggested entry points:
//
//	// cmd/oriond/main.go, flag handling (restore before the app starts):
//	restore := flag.String("restore", "", "restore ~/.orion from a backup snapshot and exit")
//	// ... after cfg.DataDir is known:
//	if *restore != "" {
//	    if err := backup.Restore(*restore, cfg.DataDir); err != nil { ...; return 1 }
//	    fmt.Fprintln(os.Stderr, "oriond: restored data dir from snapshot; start normally to run")
//	    return 0
//	}
//
//	// cmd/orion/main.go, a `orion backup` subcommand:
//	path, err := backup.Snapshot(cfg.DataDir, backup.DefaultDir(cfg.DataDir))
//	// + backup.Prune(dir, backup.DefaultKeep) for rotation.
//
// The snapshot format is versioned: Snapshot writes version 2
// (payload under data/, manifest.json metadata at the snapshot
// root — F05, so a user manifest.json cannot collide with the
// metadata); Restore also reads legacy version 1 (payload at the
// root) and refuses versions it does not understand.
package backup

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// DefaultKeep is how many snapshots rotation keeps.
const DefaultKeep = 7

// manifestVersion is the legacy v1 format: payload files at the
// snapshot root, manifest.json beside them — a user file named
// manifest.json at the data root collided with the metadata
// (F05). manifestVersionV2 separates them: payload under data/,
// metadata at the snapshot root. Snapshot writes v2 only;
// Restore/List read both, so old snapshots stay restorable.
const manifestVersion = 1
const manifestVersionV2 = 2

// payloadDirName is the v2 payload directory inside a snapshot.
const payloadDirName = "data"

// supportedManifestVersion reports whether Restore/List can read
// a manifest of this version.
func supportedManifestVersion(v int) bool {
	return v == manifestVersion || v == manifestVersionV2
}

// manifestFileName is the manifest's file name inside a snapshot.
const manifestFileName = "manifest.json"

// maxManifestBytes caps a manifest read (statecap10 r258): one
// entry is ~150 bytes of JSON, so 16MiB still admits ~100k files,
// while a crafted huge manifest cannot load whole into memory
// before the version check can reject it.
const maxManifestBytes = 16 << 20

// openRegularRead opens path for reading, refusing a symlinked or
// non-regular file (statecap10 r258). The package policy —
// symlinks never followed or copied, non-regular skipped — was
// enforced at Snapshot walk time only: a crafted snapshot entry
// that is a FIFO hung Restore's verify open forever, a symlink
// entry pulled an outside file in (the crafter controls the
// manifest hash), and a regular file swapped for either between
// the walk and the copy did the same to Snapshot. O_NONBLOCK
// makes the FIFO open return so the fstat refusal can fire;
// O_NOFOLLOW refuses the link at open, not after a racy Lstat.
func openRegularRead(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("backup: %q is not a regular file; refusing to read", path)
	}
	return f, nil
}

// readManifest reads a snapshot manifest under maxManifestBytes
// through openRegularRead: plain os.ReadFile blocked forever on a
// FIFO manifest (List's skip leg never got to run) and loaded a
// huge one whole.
func readManifest(path string) ([]byte, error) {
	f, err := openRegularRead(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxManifestBytes {
		return nil, fmt.Errorf("backup: manifest %q is over the %d byte cap; refusing to load", path, maxManifestBytes)
	}
	return data, nil
}

// safeFileMode caps a file mode to what a snapshot may carry or a
// restore may apply (P1-5 partial, r230): the manifest is
// plaintext and unsigned, so its Mode field is crafter-controlled
// input — uncapped, mode 0777 restored config.json group/other
// writable. Perm() strips setuid/setgid/sticky; clearing 0o022
// additionally removes group/other write, which is never
// legitimate in the private 0o700 data dir. Owner bits and
// group/other read+execute survive, so normal 0600/0644/0755
// files round-trip unchanged, executable bit included.
func safeFileMode(mode fs.FileMode) fs.FileMode {
	return mode.Perm() &^ 0o022
}

// absurdManifestMode reports whether a manifest Mode could never
// come from Snapshot (which only emits regular files): nothing
// left after capping (zero perm, or group/other-write bits only),
// or any bit outside Perm|ModeSetuid|ModeSetgid|ModeSticky (type
// bits, arbitrary high bits). Setuid/setgid/sticky themselves are
// capped by safeFileMode, not refused — an old snapshot of a
// setuid source file still restores, minus the dangerous bits.
func absurdManifestMode(mode fs.FileMode) bool {
	return safeFileMode(mode) == 0 ||
		mode&^(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0
}

// pendingCardsFileName + pendingCardsKeyFileName are the
// daemon-gate pending-approval cards and their HMAC key
// (internal/permissions pending_cards.go; keyPath = cards path
// + ".key"). They snapshot/restore as a pair — both or neither
// (locks contract r58 §1b/§2): cards without their key fail MAC
// and drop, and replacing a live .key under a running daemon
// silently invalidates its live cards.
const (
	pendingCardsFileName    = "pending-cards.json"
	pendingCardsKeyFileName = "pending-cards.json.key"
)

// slashBase returns the final element of a slash-separated
// data-dir-relative path.
func slashBase(relSlash string) string {
	if i := strings.LastIndexByte(relSlash, '/'); i >= 0 {
		return relSlash[i+1:]
	}
	return relSlash
}

// hasFoldSuffix reports whether s ends with suffix under ASCII
// case folding. Protected-name checks fold case because on a
// case-insensitive filesystem (APFS, macOS supported)
// ORIOND.LOCK and PENDING-CARDS.JSON.KEY ARE the live lock/key:
// a case-sensitive check would let a crafted manifest rename
// straight onto them (locks s3 re-review P3-new-2). On Linux
// the folded names are distinct files skipped conservatively.
func hasFoldSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

// isPendingCardsName reports whether a basename names a
// pending-cards pair half under case folding, at any depth. A
// nested pair-named entry can alias the live top-level pair
// through a symlinked parent dir (dataDir/sub -> . plus crafted
// sub/pending-cards.json.key; locks s3 re-review P3-new-1), and
// a top-level case variant aliases it on APFS, so only the
// exact top-level names keep pair semantics — every other
// pair-named entry is skipped, the same conservative shape as
// *.lock at any depth.
func isPendingCardsName(base string) bool {
	return strings.EqualFold(base, pendingCardsFileName) ||
		strings.EqualFold(base, pendingCardsKeyFileName)
}

// isRuntimeArtifact reports whether a data-dir-relative path is
// a runtime artifact Snapshot must skip (locks contract r58 §2):
// any *.lock (flock identity follows the inode — a restored
// lock file is a replaced inode, so holder and newcomer can
// both believe they hold the lock) and any in-flight atomic-
// write temp .*.tmp (the stores' CreateTemp shape; a restored
// temp is litter that can masquerade as state). A non-dot
// *.tmp is operator data and is kept. The .lock suffix folds
// case (see hasFoldSuffix).
func isRuntimeArtifact(relSlash string) bool {
	base := slashBase(relSlash)
	if hasFoldSuffix(base, ".lock") {
		return true
	}
	return strings.HasPrefix(base, ".") && strings.HasSuffix(base, ".tmp")
}

// liveSnapshotNote is recorded in every manifest Snapshot writes
// (F-A18-8): the snapshot is live, not quiesced, and the operator
// restoring it must know that. The note is deliberately plain
// language — it is read by an operator at 3am deciding whether to
// trust a restore, not by code.
const liveSnapshotNote = "live snapshot: files were copied one by one while the daemon may have been writing; each file's hash covers the bytes copied, but files may come from different moments, so a restore may mix moments (e.g. memory.json from after a turn whose sessions.json predates it). No daemon writes were paused."

// DefaultDir returns the default backup root for a data dir: a
// sibling of the data dir, so a snapshot never lives inside the
// tree it backs up (a wipe of the data dir then leaves the
// snapshots alone).
func DefaultDir(dataDir string) string {
	return filepath.Join(filepath.Dir(dataDir), ".orion-backups")
}

// manifestFile is one file's entry in the manifest.
type manifestFile struct {
	Path   string      `json:"path"` // relative, slash-separated
	Size   int64       `json:"size"`
	SHA256 string      `json:"sha256"`
	Mode   fs.FileMode `json:"mode"`
}

// manifest is the snapshot's manifest.json.
type manifest struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Source    string    `json:"source"`
	// Quiesced reports whether the daemon's persistence writes were
	// paused while the files were copied. It is always false today
	// (F-A18-8): Snapshot takes a live copy — see Snapshot. The
	// field exists so a future quiesced snapshot can say so
	// truthfully, and so an operator (or a future Restore) can tell
	// a live snapshot from a quiesced one without guessing. A
	// manifest written before this field existed (rc23 and older)
	// decodes as false, which is correct: those were live too.
	Quiesced bool `json:"quiesced"`
	// Consistency describes what cross-file consistency the
	// snapshot provides. For a live snapshot it is
	// liveSnapshotNote; a future quiesced format would say what
	// was held and when.
	Consistency string         `json:"consistency"`
	Files       []manifestFile `json:"files"`
}

// SnapshotInfo is one snapshot as List reports it.
type SnapshotInfo struct {
	Path      string
	CreatedAt time.Time
	Files     int
	TotalSize int64
}

// refuseSymlinkBackupDir refuses dir when its final component
// exists as a symlink or a non-directory (bkpsnap1306). Absent
// is fine — the caller creates it. Ancestor symlinks are not
// inspected: only the named backup dir itself must be plain.
func refuseSymlinkBackupDir(dir string) error {
	// trailclean1312: Clean first — Lstat("link/") and
	// Lstat("link/.") report the target directory, so a
	// trailing-slash/dot spelling skipped the refusal; the
	// helper must not depend on caller spelling.
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("backup: stat backup dir %q: %w", dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("backup: backup dir %q is a symlink; refusing to snapshot through it (replace it with a real directory)", dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("backup: backup dir %q is not a directory; refusing to snapshot into it", dir)
	}
	return nil
}

// Snapshot copies dataDir into a new timestamped snapshot under
// backupDir and returns the snapshot's path. backupDir is created
// when missing. The snapshot name embeds the creation time plus
// 4 random hex chars, so two snapshots in the same second never
// collide. Rotation is NOT done here — call Prune after Snapshot
// (the CLI does) so a caller that snapshots in a loop cannot
// delete the snapshot it just made by mistake.
//
// LIVE SNAPSHOT (F-A18-8): Snapshot does NOT quiesce the daemon.
// It copies the data dir file by file while oriond may be writing,
// so the snapshot may mix moments: memory.json can postdate
// sessions.json, subagent-state.json can predate budget.json, and
// a transcript can end mid-turn. Every file's hash covers exactly
// the bytes copied, so each file is self-consistent, but there is
// no cross-file instant — a restore resurrects a mix of moments,
// not one instant. The manifest records this honestly
// (quiesced=false plus a plain-language note) so the operator
// restoring it knows what they are getting; `orion backup --help`
// says the same. Every daemon persistence write is individually
// atomic (temp file + fsync + rename), so a live snapshot never
// contains a torn file — only files from different moments.
//
// A real quiesce was surveyed for rc24 and deliberately NOT built:
// it would need a shared lock around every daemon persistence write
// (the candidate design is a reader-writer flock on a dedicated
// backup.lock in the data dir, backup holding it exclusively for
// the copy), and the write paths that would ALL have to take it are
// spread across eight packages:
//
//   - memory.FileStore.saveLocked → memory.json (shared and per-chat
//     chats/<id>/memory.json), internal/memory/file_store.go
//   - memory.TypedStore.writeFileLocked → memories/*.json,
//     internal/memory/typed.go
//   - memory.SessionLog.writeLocked / Clear →
//     chats/<id>/session-memory.md, internal/memory/session.go
//   - messaging.SessionStore.saveLocked → sessions.json,
//     internal/messaging/session.go
//   - subagent.writePersistedState → subagent-state.json,
//     internal/subagent/persistence.go
//   - budget.saveLocked → budget.json, internal/budget/budget.go
//   - messaging.persistAllowAllDeadline → allow-all deadline file,
//     internal/messaging/telegram.go
//   - session.Transcript.appendLocked / WriteCurrent →
//     sessions/<id>.jsonl and sessions/current.json,
//     internal/session/transcript.go
//   - permissions.RuleStore.saveLocked → permissions.json,
//     internal/permissions/rules.go
//   - security.AuditLog.Append → audit.jsonl (+ signed head),
//     internal/security/audit.go — a hot path (every audited action)
//   - config.Save → config.json, internal/config/config.go
//   - app.writeChatProviderOverride → chats/<id>/ provider override,
//     internal/app/chats.go
//   - app conversation export → exports/conversation-*.md,
//     internal/app/commands.go
//   - the orion CLI's own writes (config.Save, rules changes) would
//     need the shared lock too, or a CLI write could still race a
//     backup.
//
// That is a cross-package change on hot paths (audit appends,
// transcript appends) plus new stall semantics — a backup holding
// the exclusive lock for a whole copy would stall every daemon
// persist for that long, and a missed write path would leave the
// snapshot mixed-moment while the manifest claims it is quiesced,
// which is worse than an honest live snapshot. Until all of those
// paths are wired and proven, the honest live snapshot plus this
// survey is the safe state. The flock idiom itself already exists
// in-tree (security/audit.go, session/transcript.go,
// tools/planning.go) if a future RC takes the quiesce on.
func Snapshot(dataDir, backupDir string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", fmt.Errorf("backup: data dir must not be empty")
	}
	if strings.TrimSpace(backupDir) == "" {
		return "", fmt.Errorf("backup: backup dir must not be empty")
	}
	srcAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", fmt.Errorf("backup: resolve data dir: %w", err)
	}
	dstRootAbs, err := filepath.Abs(backupDir)
	if err != nil {
		return "", fmt.Errorf("backup: resolve backup dir: %w", err)
	}
	info, err := os.Stat(srcAbs)
	if err != nil {
		return "", fmt.Errorf("backup: stat data dir %q: %w", srcAbs, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("backup: data dir %q is not a directory", srcAbs)
	}
	// Dir-leg containment (bkpsnap1306, saver class rounds
	// 1267–1305): a planted symlink at backupDir made the old
	// MkdirAll(dst) a no-op through the link and copied the
	// whole data dir into the link target. Refuse a symlinked
	// or non-directory FINAL component of backupDir, before
	// and after MkdirAll; symlinked ancestors stay allowed
	// (operator home, macOS /var). A legit symlinked
	// .orion-backups is now refused — behaviour change flagged
	// for Vega/Atlas. TOCTOU residual (swap between the
	// post-check and the copy) is the same class as 1300–1305.
	if err := refuseSymlinkBackupDir(dstRootAbs); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dstRootAbs, 0o700); err != nil {
		return "", fmt.Errorf("backup: create backup dir: %w", err)
	}
	if err := refuseSymlinkBackupDir(dstRootAbs); err != nil {
		return "", err
	}
	// Create the snapshot dir exclusively: the name is a
	// timestamp plus a 16-bit random suffix, so a pre-planted
	// entry at a predicted name is feasible. MkdirAll would
	// follow a planted symlink (and a later RemoveAll(dst) on
	// copy failure would delete through it); a pre-existing
	// real dir could carry planted symlink subdirs for the
	// walk to write through. Exclusive Mkdir + fresh-suffix
	// retry means dst is always a fresh, empty, plain dir
	// this call created.
	var dst string
	for attempt := 0; ; attempt++ {
		var randBytes [2]byte
		if _, err := rand.Read(randBytes[:]); err != nil {
			return "", fmt.Errorf("backup: random snapshot suffix: %w", err)
		}
		name := fmt.Sprintf("orion-%s-%s", time.Now().Format("20060102-150405"), hex.EncodeToString(randBytes[:]))
		dst = filepath.Join(dstRootAbs, name)
		err := os.Mkdir(dst, 0o700)
		if err == nil {
			break
		}
		if os.IsExist(err) && attempt < 32 {
			continue
		}
		return "", fmt.Errorf("backup: create snapshot dir: %w", err)
	}
	// v2 payload root (F05): create data/ even for an empty data
	// dir so Restore never sees a v2 snapshot without it.
	if err := os.Mkdir(filepath.Join(dst, payloadDirName), 0o700); err != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("backup: create snapshot payload dir: %w", err)
	}
	// Pending-cards pair (locks contract r58 §2): both or
	// neither. Decide before the walk — exactly one of cards /
	// .key present means the pair is already mismatched and
	// neither is snapshotted. Presence means a regular file
	// under Lstat, matching what the walk will copy: a
	// symlinked half is skipped by the walk, so counting it
	// present (os.Stat follows the link) would snapshot the
	// regular half alone.
	regularPresent := func(name string) bool {
		fi, err := os.Lstat(filepath.Join(srcAbs, name))
		return err == nil && fi.Mode().IsRegular()
	}
	skipPendingPair := regularPresent(pendingCardsFileName) != regularPresent(pendingCardsKeyFileName)
	// A snapshot that fails part-way is removed, never left
	// half-populated for Restore to trip over.
	man := manifest{Version: manifestVersionV2, CreatedAt: time.Now(), Source: srcAbs, Quiesced: false, Consistency: liveSnapshotNote}
	walkErr := filepath.WalkDir(srcAbs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Never copy the backup tree itself when it lives
		// inside the data dir (a caller passing a nested
		// backupDir): snapshots of snapshots grow without
		// bound and restore would resurrect them.
		if path == dstRootAbs || (d.IsDir() && strings.HasPrefix(path, dstRootAbs+string(filepath.Separator))) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(srcAbs, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if err := os.MkdirAll(filepath.Join(dst, payloadDirName, rel), 0o700); err != nil {
				return fmt.Errorf("backup: create dir %q: %w", rel, err)
			}
			return nil
		}
		// Symlinks and non-regular files are skipped, never
		// followed: see the package comment.
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		// Runtime artifacts never snapshot (locks contract
		// r58 §2): *.lock and in-flight .*.tmp at any depth.
		relSlash := filepath.ToSlash(rel)
		if isRuntimeArtifact(relSlash) {
			return nil
		}
		// Pair-named files snapshot only as the exact top-level
		// pair: Restore always skips nested/case-variant pair
		// names (they can alias the live pair — see
		// isPendingCardsName), so emitting them would put
		// unrestorable entries in the manifest.
		exactPairHalf := relSlash == pendingCardsFileName || relSlash == pendingCardsKeyFileName
		if isPendingCardsName(slashBase(relSlash)) && (skipPendingPair || !exactPairHalf) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		sum, err := copyFileHashed(path, filepath.Join(dst, payloadDirName, rel), fi.Mode())
		if err != nil {
			return err
		}
		man.Files = append(man.Files, manifestFile{
			Path:   filepath.ToSlash(rel),
			Size:   fi.Size(),
			SHA256: sum,
			// Record the capped mode: the manifest states what a
			// restore will actually apply (see safeFileMode).
			Mode: safeFileMode(fi.Mode()),
		})
		return nil
	})
	if walkErr != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("backup: copy data dir: %w", walkErr)
	}
	manData, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("backup: encode manifest: %w", err)
	}
	if err := writeManifestFile(filepath.Join(dst, manifestFileName), append(manData, '\n')); err != nil {
		_ = os.RemoveAll(dst)
		return "", fmt.Errorf("backup: write manifest: %w", err)
	}
	return dst, nil
}

// writeManifestFile writes data to path (0600), refusing a planted entry:
// statecap27 — plain os.WriteFile follows a symlink (truncating
// its target, creating a dangling link's target) and blocks
// forever on a FIFO. O_NOFOLLOW refuses links at open,
// O_NONBLOCK makes a FIFO open return so the regular-only
// fstat refusal can fire; the plant is never unlinked. A
// regular file is truncated and overwritten exactly as
// os.WriteFile did.
func writeManifestFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return fmt.Errorf("manifest file %q is not a regular file; refusing to write", path)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// copyFileHashed copies src to dst (creating parent dirs,
// preserving the mode capped by safeFileMode) and returns the
// SHA-256 of the bytes copied. dst is written via a temp file +
// rename so a failed copy never leaves a partial file behind.
func copyFileHashed(src, dst string, mode fs.FileMode) (string, error) {
	in, err := openRegularRead(src)
	if err != nil {
		return "", fmt.Errorf("backup: open %q: %w", src, err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", fmt.Errorf("backup: create dir for %q: %w", dst, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".backup-*.tmp")
	if err != nil {
		return "", fmt.Errorf("backup: create temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(safeFileMode(mode)); err != nil {
		tmp.Close()
		return "", fmt.Errorf("backup: chmod temp file: %w", err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), in); err != nil {
		tmp.Close()
		return "", fmt.Errorf("backup: copy %q: %w", src, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", fmt.Errorf("backup: sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("backup: close temp file: %w", err)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return "", fmt.Errorf("backup: rename temp file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// resolveExistingPrefix resolves symlinks in the longest
// existing prefix of p and appends the not-yet-existing tail
// lexically. Restore destinations routinely have parents that
// do not exist yet (a nested file restoring into a fresh data
// dir), and filepath.EvalSymlinks refuses those outright. A
// prefix component that exists but cannot be resolved — a
// dangling or looping symlink, a permission failure — is an
// error, never silently treated as lexical: the caller fails
// closed and skips the entry.
func resolveExistingPrefix(p string) (string, error) {
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(p)
		if err == nil {
			parts := append([]string{resolved}, tail...)
			return filepath.Join(parts...), nil
		}
		if _, lerr := os.Lstat(p); !os.IsNotExist(lerr) {
			return "", err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", err
		}
		tail = append([]string{filepath.Base(p)}, tail...)
		p = parent
	}
}

// restoreDstAliases reports whether writing relSlash under the
// resolved data dir would land somewhere other than its lexical
// location: a symlinked parent component aliasing another
// in-tree path (sub -> . landing on the live pending-cards
// pair/config) or escaping the data dir entirely (sub ->
// /elsewhere). The destination's final component is not
// resolved — copyFileHashed renames a temp file over it, which
// replaces a symlinked dst itself, never its target. Snapshot
// never emits entries under a symlinked dir (its walk skips
// symlinks), so no legitimate snapshot needs write-through;
// a data dir whose subdir was replaced by a symlink after the
// snapshot skips those files instead of writing through.
// Resolution failure also reports true (fail closed).
func restoreDstAliases(dataResolved, relSlash string) bool {
	dst := filepath.Join(dataResolved, filepath.FromSlash(relSlash))
	parentResolved, err := resolveExistingPrefix(filepath.Dir(dst))
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(dataResolved, filepath.Join(parentResolved, filepath.Base(dst)))
	if err != nil {
		return true
	}
	return filepath.ToSlash(rel) != relSlash
}

// refuseSymlinkRootDir refuses dir when its final component
// exists as a symlink or a non-directory (bkprestore1307).
// Ancestor symlinks are not inspected: only the named root
// itself must be plain (operator home, macOS /var stay legal).
// absentOK permits a not-yet-existing root the caller creates
// (Restore's data dir) or treats as empty (List).
func refuseSymlinkRootDir(dir, what string, absentOK bool) error {
	// trailclean1312: Clean first — Lstat("link/") and
	// Lstat("link/.") report the target directory, so a
	// trailing-slash/dot spelling (List/Prune take the
	// operator spelling raw) skipped the refusal.
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		if absentOK && os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("backup: stat %s %q: %w", what, dir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("backup: %s %q is a symlink; refusing to use it through the link (replace it with a real directory)", what, dir)
	}
	if !info.IsDir() {
		return fmt.Errorf("backup: %s %q is not a directory; refusing to use it", what, dir)
	}
	return nil
}

// snapshotSrcAliases is restoreDstAliases' mirror on the read
// side (bkprestore1307): it reports whether reading relSlash
// under the resolved snapshot dir would land somewhere other
// than its lexical location — a symlinked intermediate dir
// inside the snapshot (sub -> /elsewhere) pulling an outside
// file in under a crafter-controlled manifest hash.
// openRegularRead's O_NOFOLLOW binds only the leaf. Snapshot
// never emits entries under a symlinked dir (its walk skips
// symlinks), so no legitimate snapshot needs read-through.
// Resolution failure also reports true (fail closed).
func snapshotSrcAliases(snapResolved, relSlash string) bool {
	src := filepath.Join(snapResolved, filepath.FromSlash(relSlash))
	parentResolved, err := resolveExistingPrefix(filepath.Dir(src))
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(snapResolved, filepath.Join(parentResolved, filepath.Base(src)))
	if err != nil {
		return true
	}
	return filepath.ToSlash(rel) != relSlash
}

// Restore copies a snapshot back into dataDir. Every file's hash
// is verified against the manifest BEFORE anything is written,
// so a corrupt snapshot is refused whole instead of restoring
// half the files and then failing. Restored files overwrite what
// is there and add what is missing; files in the data dir that
// are not in the snapshot are left alone (a merge restore, not a
// wipe-and-replace — deleting the operator's newer files because
// a snapshot predates them would be data loss, not recovery).
// Lock files (*.lock, incl. oriond.lock) are never verified or
// restored: runtime artifacts, not data, and flock follows the
// inode — replacing a live lock file would silently drop that
// lock (F-A18-2, generalised by locks contract r58 §2). The
// pending-cards pair restores both-or-neither and never over a
// live .key, and no entry writes through a symlinked parent
// dir to a different location (see skip set in Restore).
func Restore(snapshotPath, dataDir string) error {
	if strings.TrimSpace(snapshotPath) == "" {
		return fmt.Errorf("backup: snapshot path must not be empty")
	}
	if strings.TrimSpace(dataDir) == "" {
		return fmt.Errorf("backup: data dir must not be empty")
	}
	snapAbs, err := filepath.Abs(snapshotPath)
	if err != nil {
		return fmt.Errorf("backup: resolve snapshot path: %w", err)
	}
	// Root-leg containment (bkprestore1307): a planted symlink
	// at snapshotPath was read through for manifest + files,
	// and one at dataDir was written through (MkdirAll no-ops,
	// restoreDstAliases resolves through the link). Refuse a
	// symlinked/non-dir final component of either root before
	// reading or writing anything; ancestors stay allowed.
	if err := refuseSymlinkRootDir(snapAbs, "snapshot dir", false); err != nil {
		return err
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Errorf("backup: resolve data dir: %w", err)
	}
	if err := refuseSymlinkRootDir(dataAbs, "data dir", true); err != nil {
		return err
	}
	if _, err := resolveExistingPrefix(snapAbs); err != nil {
		return fmt.Errorf("backup: resolve snapshot dir %q: %w", snapAbs, err)
	}
	manData, err := readManifest(filepath.Join(snapAbs, manifestFileName))
	if err != nil {
		return fmt.Errorf("backup: read manifest in %q: %w", snapAbs, err)
	}
	var man manifest
	if err := json.Unmarshal(manData, &man); err != nil {
		return fmt.Errorf("backup: corrupt manifest in %q: %w", snapAbs, err)
	}
	if !supportedManifestVersion(man.Version) {
		return fmt.Errorf("backup: unsupported manifest version %d in %q (want %d or %d)", man.Version, snapAbs, manifestVersion, manifestVersionV2)
	}
	// Payload root: v1 files sit at the snapshot root, v2 under
	// data/ (F05). A symlinked v2 payload dir is refused, never
	// read through.
	payloadAbs := snapAbs
	if man.Version == manifestVersionV2 {
		payloadAbs = filepath.Join(snapAbs, payloadDirName)
		if err := refuseSymlinkRootDir(payloadAbs, "snapshot payload dir", false); err != nil {
			return err
		}
	}
	payloadResolved, err := resolveExistingPrefix(payloadAbs)
	if err != nil {
		return fmt.Errorf("backup: resolve snapshot payload dir %q: %w", payloadAbs, err)
	}
	// Canonicalise manifest paths once, before any policy
	// decision: filepath.Join cleans, so matching f.Path
	// verbatim let aliases bypass the skip set while landing
	// on the protected file ("./pending-cards.json.key"
	// replaced a live key, "oriond.lock/" a live lock,
	// "pending-cards.json/." restored lone cards). Every
	// consumer below — inManifest, skip, unsafe check,
	// verify, copy — sees the same cleaned slash path Join
	// will produce.
	for i := range man.Files {
		man.Files[i].Path = path.Clean(man.Files[i].Path)
	}
	// Skip set (locks contract r58 §2): every *.lock at any
	// depth (F-A18-2 generalised — flock follows the inode, so
	// replacing any live lock file silently drops that lock),
	// and the pending-cards pair unless the manifest carries
	// both halves AND no live .key exists to replace. A lone
	// half, or a pair over a live key, restores neither half:
	// the live pair stays consistent, and a mismatched restored
	// pair would only drop every card on MAC failure. The
	// lexical checks fold case and match the pair by basename
	// (locks s3 re-review P3-new-1/P3-new-2: nested or
	// case-variant pair names alias the live pair through a
	// symlinked parent or a case-insensitive filesystem), and
	// any entry whose destination parent resolves through a
	// symlink to a different location is skipped whole — see
	// restoreDstAliases. Skip is evaluated in both the verify
	// and copy phases, so a symlink planted mid-restore is
	// re-checked at write time.
	inManifest := map[string]bool{}
	for _, f := range man.Files {
		inManifest[f.Path] = true
	}
	_, liveKeyErr := os.Stat(filepath.Join(dataDir, pendingCardsKeyFileName))
	restorePendingPair := inManifest[pendingCardsFileName] && inManifest[pendingCardsKeyFileName] && liveKeyErr != nil
	// Resolve the data dir root the same way destinations are
	// resolved, so a data dir under a symlinked prefix (macOS
	// /var -> /private/var) compares equal on both sides. A
	// root resolution error means an existing component is a
	// dangling/looping symlink — refuse before writing.
	dataResolved, err := resolveExistingPrefix(dataAbs)
	if err != nil {
		return fmt.Errorf("backup: resolve data dir %q: %w", dataAbs, err)
	}
	skip := func(relSlash string) bool {
		base := slashBase(relSlash)
		if hasFoldSuffix(base, ".lock") {
			return true
		}
		if isPendingCardsName(base) {
			if relSlash == pendingCardsFileName || relSlash == pendingCardsKeyFileName {
				return !restorePendingPair
			}
			return true
		}
		return restoreDstAliases(dataResolved, relSlash)
	}
	// Verify first, write second: hash every snapshot file and
	// refuse the whole restore on the first mismatch.
	for _, f := range man.Files {
		if f.Path == "." || f.Path == ".." || strings.HasPrefix(f.Path, "../") || path.IsAbs(f.Path) {
			return fmt.Errorf("backup: manifest in %q has unsafe path %q", snapAbs, f.Path)
		}
		if skip(f.Path) {
			continue
		}
		// Fail closed on a snapshot-side alias before anything
		// is read (bkprestore1307): a symlinked intermediate
		// dir inside the snapshot would pull an outside file
		// in under the crafter's manifest hash.
		if snapshotSrcAliases(payloadResolved, f.Path) {
			return fmt.Errorf("backup: snapshot entry %q resolves through a symlinked directory; restore refused", f.Path)
		}
		// Fail closed on absurd manifest modes before anything
		// is written (P1-5 partial, r230): see absurdManifestMode.
		// Skipped entries are exempt, like hash verification — an
		// old manifest's lock entry must not block the restore.
		if absurdManifestMode(f.Mode) {
			return fmt.Errorf("backup: manifest in %q has absurd mode %v for %q; restore refused", snapAbs, f.Mode, f.Path)
		}
		p := filepath.Join(payloadAbs, filepath.FromSlash(f.Path))
		sum, err := hashFile(p)
		if err != nil {
			return fmt.Errorf("backup: verify %q: %w", f.Path, err)
		}
		if sum != f.SHA256 {
			return fmt.Errorf("backup: snapshot file %q is corrupt (hash mismatch); restore refused", f.Path)
		}
		fi, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("backup: stat %q: %w", f.Path, err)
		}
		if fi.Size() != f.Size {
			return fmt.Errorf("backup: snapshot file %q has size %d, manifest says %d; restore refused", f.Path, fi.Size(), f.Size)
		}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("backup: create data dir: %w", err)
	}
	// Re-check the data root after creation (bkprestore1307,
	// bkpsnap1306 pre+post shape): a link swapped in between
	// the first check and MkdirAll must not be written through.
	if err := refuseSymlinkRootDir(dataAbs, "data dir", false); err != nil {
		return err
	}
	// F06: recover a restore interrupted mid-install before
	// starting a new one, so the data dir returns to the whole
	// previous state first.
	if err := recoverInterruptedRestore(dataDir); err != nil {
		return err
	}
	var entries []manifestFile
	seen := map[string]bool{}
	for _, f := range man.Files {
		if skip(f.Path) {
			continue
		}
		if seen[f.Path] {
			return fmt.Errorf("backup: manifest has duplicate path %q; restore refused", f.Path)
		}
		seen[f.Path] = true
		if snapshotSrcAliases(payloadResolved, f.Path) {
			return fmt.Errorf("backup: snapshot entry %q resolves through a symlinked directory; restore refused", f.Path)
		}
		// Preflight every destination before writing anything:
		// a directory (or non-dir ancestor) where a file must
		// land refuses the whole restore with the previous
		// state untouched.
		if err := preflightRestoreDst(dataDir, f.Path); err != nil {
			return err
		}
		entries = append(entries, f)
	}
	// Stage verified copies inside the data dir (same
	// filesystem, so install is rename). A staging failure —
	// including no free space — happens before any destination
	// is touched.
	stageDir, err := os.MkdirTemp(dataDir, restoreStagePrefix+"*")
	if err != nil {
		return fmt.Errorf("backup: create restore staging dir: %w", err)
	}
	defer os.RemoveAll(stageDir)
	journal := restoreJournal{State: "staging"}
	for _, f := range entries {
		src := filepath.Join(payloadAbs, filepath.FromSlash(f.Path))
		staged := filepath.Join(stageDir, "new", filepath.FromSlash(f.Path))
		sum, err := copyFileHashed(src, staged, f.Mode)
		if err != nil {
			return fmt.Errorf("backup: stage %q: %w", f.Path, err)
		}
		if sum != f.SHA256 {
			return fmt.Errorf("backup: staged %q hash mismatch; restore refused", f.Path)
		}
		dst := filepath.Join(dataDir, filepath.FromSlash(f.Path))
		je := restoreJournalEntry{Path: f.Path}
		if fi, err := os.Lstat(dst); err == nil && fi.Mode().IsRegular() {
			je.Existed = true
			je.Mode = fi.Mode().Perm()
			backupCopy := filepath.Join(stageDir, "old", filepath.FromSlash(f.Path))
			if _, err := copyFileHashed(dst, backupCopy, fi.Mode()); err != nil {
				return fmt.Errorf("backup: save previous %q for rollback: %w", f.Path, err)
			}
		} else if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("backup: stat destination %q: %w", f.Path, err)
		}
		journal.Entries = append(journal.Entries, je)
	}
	// Journal before install: if the process dies mid-install,
	// the next Restore finds stage+journal and rolls back to
	// the whole previous state (recoverInterruptedRestore).
	journal.State = "installing"
	jdata, err := json.Marshal(journal)
	if err != nil {
		return fmt.Errorf("backup: encode restore journal: %w", err)
	}
	if err := writeManifestFile(filepath.Join(stageDir, restoreJournalName), jdata); err != nil {
		return fmt.Errorf("backup: write restore journal: %w", err)
	}
	var installed []restoreJournalEntry
	for i, f := range entries {
		if restoreInstallHook != nil {
			if err := restoreInstallHook(f.Path); err != nil {
				rbErr := rollbackRestore(dataDir, stageDir, installed)
				if rbErr != nil {
					return fmt.Errorf("backup: restore %q: %w (rollback also failed: %v; staging kept at %q)", f.Path, err, rbErr, stageDir)
				}
				return fmt.Errorf("backup: restore %q: %w (rolled back to previous state)", f.Path, err)
			}
		}
		dst := filepath.Join(dataDir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			rbErr := rollbackRestore(dataDir, stageDir, installed)
			if rbErr != nil {
				return fmt.Errorf("backup: restore %q: %w (rollback also failed: %v)", f.Path, err, rbErr)
			}
			return fmt.Errorf("backup: restore %q: %w (rolled back to previous state)", f.Path, err)
		}
		staged := filepath.Join(stageDir, "new", filepath.FromSlash(f.Path))
		if err := os.Rename(staged, dst); err != nil {
			rbErr := rollbackRestore(dataDir, stageDir, installed)
			if rbErr != nil {
				return fmt.Errorf("backup: restore %q: %w (rollback also failed: %v)", f.Path, err, rbErr)
			}
			return fmt.Errorf("backup: restore %q: %w (rolled back to previous state)", f.Path, err)
		}
		installed = append(installed, journal.Entries[i])
	}
	return nil
}

const restoreStagePrefix = ".orion-restore-staging-"
const restoreJournalName = "restore-journal.json"

// restoreInstallHook is a test seam: when set, it runs before
// each install rename and may fail the install.
var restoreInstallHook func(relSlash string) error

type restoreJournalEntry struct {
	Path    string      `json:"path"`
	Existed bool        `json:"existed"`
	Mode    fs.FileMode `json:"mode,omitempty"`
}

type restoreJournal struct {
	State   string                `json:"state"`
	Entries []restoreJournalEntry `json:"entries"`
}

func preflightRestoreDst(dataDir, relSlash string) error {
	parts := strings.Split(relSlash, "/")
	cur := dataDir
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil // remaining tail does not exist yet
			}
			return fmt.Errorf("backup: preflight %q: %w", relSlash, err)
		}
		last := i == len(parts)-1
		if !last && !fi.IsDir() {
			return fmt.Errorf("backup: destination %q conflicts with existing non-directory %q; restore refused", relSlash, strings.Join(parts[:i+1], "/"))
		}
		if last && fi.IsDir() {
			return fmt.Errorf("backup: destination %q is an existing directory; restore refused", relSlash)
		}
		if last && !fi.Mode().IsRegular() && fi.Mode()&fs.ModeSymlink == 0 {
			return fmt.Errorf("backup: destination %q is not a regular file; restore refused", relSlash)
		}
	}
	return nil
}

func rollbackRestore(dataDir, stageDir string, installed []restoreJournalEntry) error {
	for i := len(installed) - 1; i >= 0; i-- {
		je := installed[i]
		dst := filepath.Join(dataDir, filepath.FromSlash(je.Path))
		if !je.Existed {
			if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove installed %q: %w", je.Path, err)
			}
			continue
		}
		old := filepath.Join(stageDir, "old", filepath.FromSlash(je.Path))
		if _, err := copyFileHashed(old, dst, je.Mode); err != nil {
			return fmt.Errorf("restore previous %q: %w", je.Path, err)
		}
	}
	return nil
}

// recoverInterruptedRestore rolls back any staging dir left by
// a restore that died mid-install (journal state "installing"),
// then removes it. Staging dirs without a journal never touched
// a destination and are simply removed.
func recoverInterruptedRestore(dataDir string) error {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return fmt.Errorf("backup: scan data dir for interrupted restore: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), restoreStagePrefix) {
			continue
		}
		stageDir := filepath.Join(dataDir, e.Name())
		jdata, err := os.ReadFile(filepath.Join(stageDir, restoreJournalName))
		if err == nil {
			var journal restoreJournal
			if jerr := json.Unmarshal(jdata, &journal); jerr == nil && journal.State == "installing" {
				if rbErr := rollbackRestore(dataDir, stageDir, journal.Entries); rbErr != nil {
					return fmt.Errorf("backup: recover interrupted restore in %q: %w", stageDir, rbErr)
				}
			}
		}
		if err := os.RemoveAll(stageDir); err != nil {
			return fmt.Errorf("backup: remove interrupted restore staging %q: %w", stageDir, err)
		}
	}
	return nil
}

// hashFile returns the SHA-256 hex of a file's contents.
func hashFile(path string) (string, error) {
	f, err := openRegularRead(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// List returns the snapshots under backupDir, newest first. A
// directory without a readable manifest is skipped, never fatal:
// a half-written snapshot (a crash mid-Snapshot leaves none —
// Snapshot removes it — but a hand-made directory is possible)
// must not hide the good snapshots.
func List(backupDir string) ([]SnapshotInfo, error) {
	// Root-leg containment (bkprestore1307): ReadDir followed a
	// planted symlink at backupDir and reported the target's
	// snapshots — which Prune then RemoveAll'd outside the
	// intended root. Refuse a symlinked/non-dir final
	// component; absent stays nil, nil; ancestors allowed.
	if err := refuseSymlinkRootDir(backupDir, "backup dir", true); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("backup: list %q: %w", backupDir, err)
	}
	var out []SnapshotInfo
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(backupDir, e.Name())
		manData, err := readManifest(filepath.Join(p, manifestFileName))
		if err != nil {
			continue
		}
		var man manifest
		if err := json.Unmarshal(manData, &man); err != nil || !supportedManifestVersion(man.Version) {
			continue
		}
		var total int64
		for _, f := range man.Files {
			total += f.Size
		}
		out = append(out, SnapshotInfo{Path: p, CreatedAt: man.CreatedAt, Files: len(man.Files), TotalSize: total})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].Path > out[j].Path
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// Prune deletes all but the newest keep snapshots under
// backupDir and returns the removed paths. keep <= 0 keeps
// nothing. A snapshot that cannot be read as a snapshot (no
// valid manifest) is never deleted by Prune: it is not a
// snapshot this code owns.
func Prune(backupDir string, keep int) ([]string, error) {
	snaps, err := List(backupDir)
	if err != nil {
		return nil, err
	}
	if keep < 0 {
		keep = 0
	}
	if len(snaps) <= keep {
		return nil, nil
	}
	var removed []string
	for _, s := range snaps[keep:] {
		if err := os.RemoveAll(s.Path); err != nil {
			return removed, fmt.Errorf("backup: remove old snapshot %q: %w", s.Path, err)
		}
		removed = append(removed, s.Path)
	}
	return removed, nil
}
