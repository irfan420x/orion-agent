// Package tools — file tools: file_read, file_write, file_edit, file_list.
//
// All paths are confined to an allowlist (the process working directory
// and the OS temp directory) and sensitive directories ($HOME/.orion,
// $HOME/.ssh, $HOME/.gnupg) are never reachable, even when they sit
// under an allowed root. Symlinks are resolved before the check, so a
// symlink cannot smuggle a path out of bounds — and in default mode
// files are opened with O_NOFOLLOW and verified against the opened
// descriptor, so a symlink swapped in between the check and the open
// cannot redirect the access either (P2-O7); symlinked files are
// refused outright. Full access (P0-7, r215) is the main user:
// symlinks are followed (the opened fd must still be the confined
// resolved target), hardlinks are read, writes go through to the
// target, and the caps rise to 64 MiB. Default reads/writes are
// capped at 1MB and atomic; every failure is a typed
// ToolError. Nothing here touches the shell.
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// The factories for this file's tools (framework auto-discovery):
// each tool self-registers here, so adding a tool is one file.
func init() {
	RegisterFactory("file_read", func(deps ToolDeps) (Tool, error) {
		return &fileReadTool{roots: deps.FileRoots, mode: deps.AccessMode}, nil
	})
	RegisterFactory("file_write", func(deps ToolDeps) (Tool, error) {
		return &fileWriteTool{roots: deps.FileRoots, mode: deps.AccessMode}, nil
	})
	RegisterFactory("file_edit", func(deps ToolDeps) (Tool, error) {
		return &fileEditTool{roots: deps.FileRoots, mode: deps.AccessMode}, nil
	})
	RegisterFactory("file_list", func(deps ToolDeps) (Tool, error) {
		return &fileListTool{roots: deps.FileRoots, mode: deps.AccessMode}, nil
	})
}

const (
	maxFileRead = 1 * 1024 * 1024 // 1MB
	// defaultFileReadBytes bounds what one file_read returns to
	// the model at the default configured cap (M-H6 budgeted
	// retrieval): a large file returns its first lines up to
	// this budget plus range guidance, not a whole-file dump.
	// 24 KiB is 3/4 of file_read's 32 KiB per-tool cap, leaving
	// room for the guidance footer and the registry's
	// untrusted-data delimiters inside the cap. The live budget
	// scales with the configured cap (fileReadTool.budget), so
	// raising max_tool_result_bytes raises this bound too.
	defaultFileReadBytes = 24 * 1024
	maxFileWrite         = 1 * 1024 * 1024 // 1MB
	maxListEntries       = 200
	// maxListRead caps how many directory entries file_list reads
	// into memory. A directory with millions of entries must not
	// exhaust memory; the total is counted exactly up to this cap
	// and reported as "more than N" beyond it.
	maxListRead = 10000
	// maxFileReadTimeout bounds how long a file read may block when
	// the caller's context has no deadline. A fifo with no writer
	// blocks forever on read, and os.ReadFile does not watch the
	// context, so a read is abandoned after this long.
	maxFileReadTimeout = 30 * time.Second
	// Full-access caps (P0-7, r215): raised, not lifted — a
	// bounded window still guards memory exhaustion, while the
	// render budget bounds what reaches the model.
	maxFileReadFull  = 64 * 1024 * 1024
	maxFileWriteFull = 64 * 1024 * 1024
)

// fileReadCap / fileWriteCap are the mode-aware caps. Only an
// explicit full raises them; default/zero/bogus keep 1 MiB.
func fileReadCap(mode accessmode.Mode) int {
	if mode.Full() {
		return maxFileReadFull
	}
	return maxFileRead
}

func fileWriteCap(mode accessmode.Mode) int {
	if mode.Full() {
		return maxFileWriteFull
	}
	return maxFileWrite
}

// capLabel renders a cap the way the historical messages do:
// 1MB at the default cap (byte-identical), 64MB in full.
func capLabel(capBytes int) string {
	return fmt.Sprintf("%dMB", capBytes/(1024*1024))
}

// errHardlinkRefused is returned by readFileBounded for a regular
// file with more than one hard link (F-A5-P2-30): a hard link inside
// an allowed root can point at a sensitive file outside it, and the
// read path cannot distinguish the two names for one inode —
// device/inode checks only prove the file is the one at the path,
// not that no other name reaches it. Refusing nlink>1 is the
// least-breaking safe option: ordinary files have nlink=1, and a
// hardlinked file is refused with a clear error instead of read.
// Callers that must distinguish it from other read errors use
// errors.Is.
var errHardlinkRefused = errors.New("file has more than one hard link; refusing to read (a hard link inside the allowed directories could point at a file outside them)")

// readFileBounded safely opens path and reads up to maxFileRead+1
// bytes from it. path is the caller's absolute path BEFORE symlink
// resolution; confined is the confinePath result for the same path.
// The open uses path (O_NOFOLLOW), never confined: opening the
// resolved path would follow a symlink that confinePath itself just
// resolved, so a symlink swapped in before the check would be
// opened as its target. Opening path refuses a final-component
// symlink outright, and verifyFdPath then confirms the opened
// file's true path is exactly confined, so a parent directory
// swapped after confinePath cannot redirect the read into a
// sensitive directory either. The returned FileInfo is fstat of
// the opened file, so the caller's size checks describe the file
// actually read, not the path as it was before the open.
//
// It returns promptly when ctx is cancelled or after
// maxFileReadTimeout, instead of blocking forever on a fifo with no
// writer. Reading one byte past the cap is enough to know the file
// is over the cap; the caller truncates and marks it. A read that
// is abandoned leaves its goroutine blocked on the file until a
// writer appears (or the process exits) — one leaked goroutine per
// abandoned read, bounded by the number of such reads, which is
// far better than hanging the tool call.
func readFileBounded(ctx context.Context, path, confined string) ([]byte, os.FileInfo, error) {
	return readFileBoundedMode(ctx, path, confined, accessmode.Default)
}

// readFileBoundedMode is readFileBounded under an access mode.
// Full follows a final-component symlink (the fd-path check
// against confined still refuses a swap to a different target),
// allows hardlinks, and reads up to the full cap.
func readFileBoundedMode(ctx context.Context, path, confined string, mode accessmode.Mode) ([]byte, os.FileInfo, error) {
	type result struct {
		data []byte
		info os.FileInfo
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		var f *os.File
		var err error
		if mode.Full() {
			f, err = os.Open(path)
		} else {
			f, err = openNoFollow(path)
		}
		if err != nil {
			ch <- result{nil, nil, err}
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			ch <- result{nil, nil, err}
			return
		}
		if info.IsDir() {
			ch <- result{nil, nil, fmt.Errorf("path %q is a directory, not a file", path)}
			return
		}
		// A hardlinked regular file is refused outright, before
		// any byte is read (F-A5-P2-30; see errHardlinkRefused).
		// Directories and special files are unaffected: only
		// regular files can be a hard link to outside content.
		if info.Mode().IsRegular() && !mode.Full() {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
				ch <- result{nil, nil, errHardlinkRefused}
				return
			}
		}
		if err := verifyFdPath(f, confined); err != nil {
			ch <- result{nil, nil, err}
			return
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(fileReadCap(mode))+1))
		ch <- result{data, info, err}
	}()
	timer := time.NewTimer(maxFileReadTimeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.data, r.info, r.err
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-timer.C:
		return nil, nil, fmt.Errorf("timed out reading %q", path)
	}
}

// openNoFollow opens path for reading without following a
// final-component symlink (O_NOFOLLOW). A symlink is refused with a
// clear error instead of followed: the check (confinePath) and the
// open must never be separable by a swap in between.
func openNoFollow(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("path %q is a symlink; symlinked files are refused", path)
		}
		return nil, err
	}
	return f, nil
}

// verifyFdPath confirms the already-opened file f is the file at
// confined: its true on-disk path must be exactly the confined
// path. On Linux the true path comes from /proc/self/fd, which
// resolves through every symlink — including a parent directory
// swapped after confinePath ran — so a swapped parent is caught
// here even though the open itself succeeded. Where /proc is
// unavailable (e.g. macOS) it falls back to comparing the opened
// file's device+inode with a fresh Lstat of the path: a swap
// between open and Lstat that swaps the inode back is not caught
// by the fallback, which is documented here rather than assumed
// away. A file deleted between open and the check is refused
// (fail-closed).
func verifyFdPath(f *os.File, confined string) error {
	if resolved, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd())); err == nil {
		resolved = strings.TrimSuffix(resolved, " (deleted)")
		if filepath.Clean(resolved) != confined {
			return fmt.Errorf("path %q changed during open (now %q); refusing", confined, resolved)
		}
		return nil
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	linfo, err := os.Lstat(confined)
	if err != nil {
		return fmt.Errorf("cannot verify %q after open: %w", confined, err)
	}
	if !sameFile(info, linfo) {
		return fmt.Errorf("path %q changed during open; refusing", confined)
	}
	return nil
}

// sameFile reports whether two FileInfos describe the same file
// (same device and inode). It returns false when the platform does
// not expose device/inode data, so callers fail closed.
func sameFile(a, b os.FileInfo) bool {
	sa, okA := a.Sys().(*syscall.Stat_t)
	sb, okB := b.Sys().(*syscall.Stat_t)
	if !okA || !okB {
		return false
	}
	return sa.Dev == sb.Dev && sa.Ino == sb.Ino
}

// checkWriteTarget refuses a write target that is an existing
// symlink or directory, by Lstat (which never follows the final
// component). A symlink target must never be written through: the
// atomic rename below would replace the link itself, but refusing
// outright is clearer and closes the swap window before any write
// happens. A non-existent path is fine.
func checkWriteTarget(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("path %q is a symlink; symlinked files are refused", path)
	}
	if info.IsDir() {
		return fmt.Errorf("path %q is a directory", path)
	}
	return nil
}

// verifyParentDir re-checks the confinement of dir's longest existing
// ancestor immediately before creating directories or a temp file
// under it: confinePath checked the full path earlier, but a parent
// swapped since then would otherwise let MkdirAll / CreateTemp
// create files under a sensitive directory. It resolves symlinks
// the same way confinePath does, and applies the same roots and
// sensitive-directory rules.
func verifyParentDir(dir string, roots []string) error {
	return verifyParentDirMode(dir, roots, accessmode.Default)
}

func verifyParentDirMode(dir string, roots []string, mode accessmode.Mode) error {
	resolved, err := resolveSymlinks(dir)
	if err != nil {
		return err
	}
	if mode.Full() {
		roots = []string{string(filepath.Separator)}
	} else {
		for _, d := range sensitivePaths() {
			if within(resolved, d) {
				return fmt.Errorf("path %q is in a protected directory: default security setting-এ এটা পারবে না, full access লাগবে (orion access-mode full)", dir)
			}
		}
		if len(roots) == 0 {
			roots = defaultFileRoots()
		}
	}
	for _, r := range roots {
		if within(resolved, r) {
			return nil
		}
	}
	return fmt.Errorf("path %q is outside the allowed directories (working directory and temp directory)", dir)
}

// verifyWrittenFile re-opens a just-written file (O_NOFOLLOW, on
// the caller's unresolved path) and confirms its true path is the
// confined path, so a parent swapped during the write is caught.
func verifyWrittenFile(path, confined string) error {
	f, err := openNoFollow(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return verifyFdPath(f, confined)
}

// verifyWrittenFileKept is the post-write check both write tools
// run. On failure the written file is LEFT IN PLACE, never removed
// (P0 #6): by the time verification runs the rename has already
// committed, so the file at path is the only copy of the new
// content (for file_edit, of the edited file at all) — deleting it
// on a verification error turns a recoverable misplacement or a
// transient check failure into outright data loss, and if another
// writer replaced the file after the rename, the delete would
// destroy their version instead. The error says the file was kept
// so the caller can inspect/recover it.
func verifyWrittenFileKept(path, confined string) error {
	return verifyWrittenFileKeptMode(path, confined, accessmode.Default)
}

// verifyWrittenFileKeptMode: in full the write landed on the
// resolved target (confined), so verify that path directly —
// re-opening the caller's symlink with O_NOFOLLOW would refuse
// the very link full mode just wrote through.
func verifyWrittenFileKeptMode(path, confined string, mode accessmode.Mode) error {
	if mode.Full() {
		path = confined
	}
	if err := verifyWrittenFile(path, confined); err != nil {
		return fmt.Errorf("cannot verify %q after write; the written file was left in place for recovery, not deleted: %w", confined, err)
	}
	return nil
}

// errFileChanged reports that a write target changed between the
// moment a tool based its write on it and the moment just before
// the atomic rename (P0 #6). The write is refused rather than
// silently overwriting the intervening change; the caller can
// re-read and retry.
var errFileChanged = errors.New("file changed since it was read; retry")

// Per-path write locks (P0 #6): file_write and file_edit are
// read-modify-write operations, and two of them running
// concurrently on the same path (parallel tool calls, subagents)
// would each base their write on the same stale content and the
// last rename would silently discard the other's change. A lock
// keyed by the confined path serializes writers of one file
// within this process for the whole read-check-write-verify
// sequence; writers of different files never block each other.
// The lock alone cannot stop an external process, which is what
// the pre-rename guards below (content-hash CAS for file_edit,
// target-identity check for file_write) are for.
type filePathLockEntry struct {
	sem  chan struct{}
	refs int
}

var filePathLocks = struct {
	sync.Mutex
	entries map[string]*filePathLockEntry
}{entries: make(map[string]*filePathLockEntry)}

// lockFilePath acquires the write lock for key (a confined path),
// waiting until it is free or ctx is done. The returned function
// releases it and is safe to call more than once. A ctx that is
// already done never acquires, even when the lock is free: both
// select cases are ready then and Go chooses at random, so ctx is
// re-checked after acquiring and the token handed straight back —
// a cancelled file_write/file_edit must not proceed to rename.
func lockFilePath(ctx context.Context, key string) (func(), error) {
	filePathLocks.Lock()
	e := filePathLocks.entries[key]
	if e == nil {
		e = &filePathLockEntry{sem: make(chan struct{}, 1)}
		e.sem <- struct{}{}
		filePathLocks.entries[key] = e
	}
	e.refs++
	filePathLocks.Unlock()

	releaseRef := func() {
		filePathLocks.Lock()
		e.refs--
		if e.refs == 0 {
			delete(filePathLocks.entries, key)
		}
		filePathLocks.Unlock()
	}
	select {
	case <-e.sem:
	case <-ctx.Done():
		releaseRef()
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		e.sem <- struct{}{}
		releaseRef()
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			e.sem <- struct{}{}
			releaseRef()
		})
	}, nil
}

// editContentGuard returns the pre-rename CAS check for file_edit:
// the file at orig must still hold exactly the bytes the edit was
// computed from (SHA-256 compared). An external modification, a
// replacement, a symlink/hardlink swap, or growth past the read
// cap between the edit's read and its rename all fail the guard,
// so the rename never silently overwrites a change the edit never
// saw. It runs inside atomicWriteFileGuarded immediately before
// the rename, keeping the unguarded window to the rename itself.
func editContentGuard(ctx context.Context, orig, confined string, original []byte) func() error {
	return editContentGuardMode(ctx, orig, confined, original, accessmode.Default)
}

func editContentGuardMode(ctx context.Context, orig, confined string, original []byte, mode accessmode.Mode) func() error {
	want := sha256.Sum256(original)
	return func() error {
		// Fast-fail a swap to a symlink/non-regular file: opening
		// a writer-less fifo would otherwise stall the guard (and
		// the path lock) until the read timeout.
		if mode.Full() {
			// The edit target is the resolved file; a symlink
			// at orig is expected, a non-regular target is not.
			if sinfo, err := os.Stat(confined); err != nil || !sinfo.Mode().IsRegular() {
				return errFileChanged
			}
		} else if linfo, err := os.Lstat(orig); err != nil || !linfo.Mode().IsRegular() {
			return errFileChanged
		}
		readPath := orig
		if mode.Full() {
			readPath = confined
		}
		cur, info, err := readFileBoundedMode(ctx, readPath, confined, mode)
		if err != nil {
			return fmt.Errorf("%w: %v", errFileChanged, err)
		}
		if len(cur) > fileReadCap(mode) || int64(len(cur)) != info.Size() || sha256.Sum256(cur) != want {
			return errFileChanged
		}
		return nil
	}
}

// writeTargetState is the identity of a file_write target captured
// before the write, for the pre-rename guard: file_write is an
// unconditional overwrite of the target as it was when the tool
// started, but a target created or replaced by someone else while
// the write was in flight must not be silently clobbered.
type writeTargetState struct {
	exists bool
	dev    uint64
	ino    uint64
	size   int64
	mod    time.Time
	mode   os.FileMode
}

func captureWriteTarget(orig string) (writeTargetState, error) {
	info, err := os.Lstat(orig)
	if err != nil {
		if os.IsNotExist(err) {
			return writeTargetState{}, nil
		}
		return writeTargetState{}, err
	}
	st := writeTargetState{exists: true, size: info.Size(), mod: info.ModTime(), mode: info.Mode()}
	if sys, ok := info.Sys().(*syscall.Stat_t); ok {
		st.dev = uint64(sys.Dev)
		st.ino = uint64(sys.Ino)
	}
	return st, nil
}

// guard returns the pre-rename check for file_write: the target
// must still be exactly the file (or absence) captured earlier —
// same device/inode, size, mtime and mode. An intervening
// creation or replacement fails it, as does an in-place
// modification that changes size, mtime or mode. Residual: this
// is an identity check, not a content hash (file_write has no
// base content to hash), so a same-size in-place rewrite that
// leaves the mtime unchanged — restored after the rewrite, or
// landing within the same mtime tick — passes the guard and is
// overwritten. Closing that would mean hashing the target's
// content at capture and again pre-rename; until then the guard
// narrows, but does not eliminate, the external-writer window.
func (s writeTargetState) guard(orig string) func() error {
	return func() error {
		cur, err := captureWriteTarget(orig)
		if err != nil {
			return fmt.Errorf("%w: %v", errFileChanged, err)
		}
		if cur.exists != s.exists || cur.dev != s.dev || cur.ino != s.ino ||
			cur.size != s.size || !cur.mod.Equal(s.mod) || cur.mode != s.mode {
			return errFileChanged
		}
		return nil
	}
}

// absClean returns the absolute, cleaned form of a user-supplied
// path — the form the filesystem operations use, BEFORE symlink
// resolution. confinePath resolves symlinks on top of this; the
// two forms are kept separate so opens can use the unresolved path
// (O_NOFOLLOW) while verification compares against the resolved
// one. See readFileBounded.
//
// Tilde handling (tilde1199, song1198): a leading "~" or "~/"
// expands to the home directory here, BEFORE confinePathMode's
// sensitive/root checks, so expansion can never bypass them —
// ~/.ssh is refused exactly like the absolute spelling. A literal
// "~" segment anywhere else ("/home/x/~/Music", "x/~/y") or a
// "~user" form is refused with a steer error instead of being
// created as a real directory named "~": the model meant home,
// and silently writing under a literal ~ loses the file. A real
// directory named "~x" stays reachable as "./~x".
func absClean(p string) (string, error) {
	orig := p
	rest := p
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", fmt.Errorf("cannot expand %q: home directory unknown; use the full absolute path instead", p)
		}
		rest = strings.TrimPrefix(p, "~")
		rest = strings.TrimPrefix(rest, "/")
		if rest == "" {
			return filepath.Clean(home), nil
		}
		p = filepath.Join(home, rest)
	} else if strings.HasPrefix(p, "~") {
		return "", fmt.Errorf("path %q: \"~user\" forms are not expanded; use \"~/...\" for your home directory or the full absolute path, then retry", p)
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "~" {
			return "", fmt.Errorf("path %q contains a literal \"~\" segment; \"~\" only expands at the start — use \"~/...\" for your home directory or the full absolute path (e.g. \"/home/<user>/Music/...\"), then retry", orig)
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("cannot resolve path %q: %w", p, err)
	}
	return filepath.Clean(abs), nil
}

// defaultFileRoots are the directories file tools may touch: the process
// working directory and the OS temp directory. Everything else — /etc,
// $HOME, other users' files — is out of bounds.
// DefaultFileRoots is the exported view of defaultFileRoots for
// callers (the S6a role executor) that build a child registry whose
// FileRoots must be the defaults plus the role's write scopes.
func DefaultFileRoots() []string { return defaultFileRoots() }

func defaultFileRoots() []string {
	roots := []string{os.TempDir()}
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
	}
	return roots
}

// sensitiveEntryRels are the 14 tier-1 credential entries under
// home (sensitive-dirs contract §4.2: the agent's own config and
// keys, SSH/GPG, the cloud/CLI credential stores, and the
// credential files .netrc/.npmrc/.pypirc/.git-credentials), as
// home-relative slash paths. They are never reachable through
// file tools, even when they sit under an allowed root (e.g.
// cwd == $HOME). Whole .docker is denied (D3 default);
// .orion-keys is the home-relative default only (D7 default).
// Matching is home-scoped: ~/workspace/.netrc and ~/proj/.npmrc
// stay allowed (§7).
var sensitiveEntryRels = []string{
	".orion", ".ssh", ".gnupg",
	".aws", ".kube", ".docker", ".azure", ".orion-keys",
	".config/gcloud", ".config/gh",
	".netrc", ".npmrc", ".pypirc", ".git-credentials",
}

// sensitivePathsFor returns the denied path set for the given home
// (contract §3.2.1): for each tier-1 entry, the unresolved join
// plus its longest-existing-ancestor resolved form, consumed by
// within() exact-or-under — so .config/gcloud denies itself and
// descendants while .config/gcloudx and .config/other-app stay
// allowed, and a file entry denies itself plus anything under it
// (the §3.1 stated superset, e.g. .netrc existing as a directory)
// but never home itself or a sibling. The
// resolved form (F2) closes the symlinked-HOME, symlinked-entry,
// and symlinked-.config spellings, where the resolved candidate
// would otherwise match no unresolved join. If resolving an entry
// errors (dangling link, loop, permission), that entry falls back
// to its unresolved form only — never a wider denial; a candidate
// that itself fails resolution is refused by confinePath before
// comparison. Resolved variants are computed from the passed home,
// never a second os.UserHomeDir() lookup. Nil for empty home.
func sensitivePathsFor(home string) []string {
	if home == "" {
		return nil
	}
	out := make([]string, 0, len(sensitiveEntryRels))
	for _, rel := range sensitiveEntryRels {
		join := filepath.Join(home, filepath.FromSlash(rel))
		out = append(out, join)
		if resolved, err := resolveSymlinks(join); err == nil && resolved != join {
			out = append(out, resolved)
		}
	}
	return out
}

// SensitivePaths is the exported view of sensitivePaths for
// callers outside tools that must apply the same tier-1
// classification (MEDIA: delivery in internal/messaging, round
// 212): one canonical table, no per-surface mirror.
func SensitivePaths() []string { return sensitivePaths() }

// sensitivePaths is sensitivePathsFor at the process home.
func sensitivePaths() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return sensitivePathsFor("")
	}
	return sensitivePathsFor(home)
}

// within reports whether path is dir itself or inside it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

// resolveSymlinks resolves symlinks in abs, following the longest
// existing ancestor for paths that do not exist yet (e.g. a file to be
// created under a symlinked directory).
func resolveSymlinks(abs string) (string, error) {
	cur := abs
	var suffix []string
	for {
		if _, err := os.Lstat(cur); err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", fmt.Errorf("cannot resolve %q: %w", abs, err)
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

// confinePath validates a user-supplied path: it must resolve (after
// symlink resolution) inside one of roots — the working directory and
// the temp directory by default — and must not be inside a sensitive
// directory. It returns the resolved absolute path.
func confinePath(p string, roots []string) (string, error) {
	return confinePathMode(p, roots, accessmode.Default)
}

// confinePathMode is confinePath under an access mode. Full
// access is the laptop's main user: roots widen to / and the
// tier-1 sensitive check is off, so sensitive paths enter.
// Default is exactly the historical confinement, except the
// protected refusal says plainly that full access is needed
// (owner fallback rule: never silent, never fail-loop).
func confinePathMode(p string, roots []string, mode accessmode.Mode) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	// absClean expands a leading ~/ and refuses literal "~"
	// segments (tilde1199); the sensitive/root checks below run
	// on the expanded form, so neither can be bypassed.
	abs, err := absClean(p)
	if err != nil {
		return "", err
	}
	resolved, err := resolveSymlinks(abs)
	if err != nil {
		return "", err
	}
	if mode.Full() {
		roots = []string{string(filepath.Separator)}
	} else {
		for _, d := range sensitivePaths() {
			if within(resolved, d) {
				return "", fmt.Errorf("path %q is in a protected directory: default security setting-এ এটা পারবে না, full access লাগবে (orion access-mode full)", p)
			}
		}
		if len(roots) == 0 {
			roots = defaultFileRoots()
		}
	}
	for _, r := range roots {
		if within(resolved, r) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("path %q is outside the allowed directories (working directory and temp directory)", p)
}

// atomicWriteFile writes data to path via a temp file + rename, so a
// crash mid-write never leaves a torn file. The temp file is created
// in the same directory (same filesystem) with the given permissions.
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicWriteFileGuarded(path, data, perm, nil)
}

// atomicWriteFileGuarded is atomicWriteFile with a pre-rename guard
// (P0 #6): guard, when non-nil, runs after the temp file is fully
// written and fsynced, immediately before the rename. If it fails,
// the temp file is removed, the target is left untouched, and the
// guard's error is returned — the compare-and-swap half of the
// file tools' lost-update protection, checked as late as possible
// so the window an external change can slip through is only the
// rename itself.
func atomicWriteFileGuarded(path string, data []byte, perm os.FileMode, guard func() error) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".orion-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	fail := func(err error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if guard != nil {
		if err := guard(); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// fsync the directory so the rename itself is durable across
	// OS/power loss, not just a process crash (F-A5-P2-36): the
	// file fsync above only orders the file's own bytes, and
	// without a directory fsync a power cut can roll the rename
	// back. Best-effort on purpose: the rename already committed,
	// so a directory-sync failure must not misreport the write
	// itself as failed.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// decodeArgs unmarshals tool arguments, returning an invalid_args ToolError.
func decodeArgs(tool string, args json.RawMessage, dst any) error {
	if len(args) == 0 {
		return &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("missing arguments")}
	}
	if err := json.Unmarshal(args, dst); err != nil {
		return &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("invalid JSON arguments: %w", err)}
	}
	return nil
}

// ---------------------------------------------------------------- file_read

type fileReadTool struct {
	// roots confines the tool; nil means the default roots (working
	// directory and temp directory).
	roots []string
	mode  accessmode.Mode
	// resultCap is the configured global cap pushed by the
	// registry (resultCapAware); zero means the default. Atomic:
	// a cap push can land while a read is in flight.
	resultCap atomic.Int64
}

// SetResultCapBytes records the configured global cap so the
// read budget scales with it (see budget).
func (t *fileReadTool) SetResultCapBytes(configured int) {
	t.resultCap.Store(int64(clampConfiguredCap(configured)))
}

// budget is the byte budget one read returns: 3/4 of file_read's
// effective per-tool cap, leaving the remaining quarter for the
// footer and the registry's untrusted-data delimiters — raised
// caps return proportionally more, lowered caps proportionally
// less. At the default cap it is defaultFileReadBytes. At tiny
// configured caps (1024/2048) the quarter left over can be
// smaller than the footer plus delimiters, so the result may
// still exceed the cap and the registry's truncation is the
// backstop there; the 3/4 split only guarantees the content
// alone stays within the cap.
func (t *fileReadTool) budget() int {
	return CapForTool("file_read", int(t.resultCap.Load())) * 3 / 4
}

func (t *fileReadTool) Name() string { return "file_read" }

// RiskClass declares the tool safe: it only reads files.
func (t *fileReadTool) RiskClass() permissions.Class { return permissions.ClassSafe }

func (t *fileReadTool) Description() string {
	if t.mode.Full() {
		return "Read a text file. Large files: use start_line/end_line (1-based, inclusive) or grep first; without a range only first lines + guidance return, never a whole-file dump. Full access: main user, symlinks followed, 64MB read cap."
	}
	return "Read a text file. Large files: use start_line/end_line (1-based, inclusive) or grep first; without a range only first lines + guidance return, never a whole-file dump. default access mode: cwd + temp only; full mode widens. Symlinked files are refused."
}

func (t *fileReadTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":       map[string]any{"type": "string", "description": "Path of the file to read."},
				"start_line": map[string]any{"type": "integer", "description": "First line to return, 1-based. Use with grep to read only the relevant range of a large file."},
				"end_line":   map[string]any{"type": "integer", "description": "Last line to return, 1-based inclusive. Defaults to the end of the file (bounded by the read budget)."},
			},
			"required": []string{"path"},
		},
	}
}

type filePathArgs struct {
	Path string `json:"path"`
}

type fileReadArgs struct {
	Path      string `json:"path"`
	StartLine *int   `json:"start_line,omitempty"`
	EndLine   *int   `json:"end_line,omitempty"`
}

func (t *fileReadTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a fileReadArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	if a.StartLine != nil && *a.StartLine < 1 {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("start_line must be >= 1, got %d", *a.StartLine)}
	}
	if a.EndLine != nil && *a.EndLine < 1 {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("end_line must be >= 1, got %d", *a.EndLine)}
	}
	if a.StartLine != nil && a.EndLine != nil && *a.EndLine < *a.StartLine {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("end_line %d is before start_line %d", *a.EndLine, *a.StartLine)}
	}
	path, err := confinePathMode(a.Path, t.roots, t.mode)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	// orig is the unresolved absolute path: the open below uses it,
	// never the resolved path (see readFileBounded).
	orig, err := absClean(a.Path)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	if err := ctx.Err(); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	// The Stat and the read both describe the OPENED file now
	// (readFileBounded opens with O_NOFOLLOW and verifies the fd):
	// a symlink swapped in between confinePath and the open is
	// refused instead of followed, and the size below is the size
	// of the file actually read.
	data, info, err := readFileBoundedMode(ctx, orig, path, t.mode)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot read %q: %w", path, err)}
	}
	if info.IsDir() {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is a directory, not a file", path)}
	}
	// Budgeted retrieval (M-H6): a small file with no range is
	// returned byte-identical; a large file returns its first
	// lines up to the read budget plus range guidance; an
	// explicit range returns exactly those lines (bounded by the
	// same budget, with a footer saying where to continue). A
	// file over the 1MB read cap is rendered from its first 1MB
	// and the footer says so — never a silent partial dump.
	return renderFileReadCap(t.Name(), data, info, a, t.budget(), fileReadCap(t.mode))
}

// renderFileRead renders file_read output from the bounded read
// within budget bytes of content (plus footer). info is the
// opened file's fstat: the true size is known only when fstat
// itself reported past the 1MB read cap — for a FIFO (size 0)
// or a file that grew during the read, the size is unknown and
// the footer says so instead of inventing the capped byte
// count as an exact size.
func renderFileRead(tool string, data []byte, info os.FileInfo, a fileReadArgs, budget int) (string, error) {
	return renderFileReadCap(tool, data, info, a, budget, maxFileRead)
}

func renderFileReadCap(tool string, data []byte, info os.FileInfo, a fileReadArgs, budget, capBytes int) (string, error) {
	beyond := len(data) > capBytes
	usable := data
	if beyond {
		usable = data[:capBytes]
		for len(usable) > 0 && !utf8.Valid(usable) {
			usable = usable[:len(usable)-1]
		}
	}
	ranged := a.StartLine != nil || a.EndLine != nil
	if !ranged && !beyond && len(usable) <= budget {
		return string(usable), nil
	}
	lines := strings.SplitAfter(string(usable), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	totalLines := len(lines)
	start := 1
	if a.StartLine != nil {
		start = *a.StartLine
	}
	if start > totalLines {
		if beyond {
			// The file continues past the 1MB read window; the
			// requested line may exist there. Never claim it is
			// past the end of the file.
			return "", &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("start_line %d is past the %d lines in the first "+capLabel(capBytes)+" read (the file exceeds the "+capLabel(capBytes)+" read limit, so its later lines were not read); use grep to find relevant lines or shell_exec to read content past "+capLabel(capBytes)+"", start, totalLines)}
		}
		return "", &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("start_line %d is past the end of the file (%d lines read)", start, totalLines)}
	}
	end := totalLines
	if a.EndLine != nil && *a.EndLine < end {
		end = *a.EndLine
	}
	// Accumulate whole lines up to the byte budget. A single line
	// whose content is longer than the whole budget is cut
	// mid-line; cutLine / cutShown / cutLineBytes record that so
	// the footer can say the line itself was cut — claiming the
	// whole line was shown, or offering a range continuation
	// past it, would silently skip a remainder no range can
	// reach. A line whose content is exactly the budget is NOT
	// cut: only its newline overflows, the whole content is
	// shown, and claiming a cut would invent an unreachable
	// remainder that does not exist.
	var sb strings.Builder
	shownEnd := start - 1
	byteCut := false
	cutLine, cutShown, cutLineBytes := 0, 0, 0
	for i := start; i <= end; i++ {
		line := lines[i-1]
		if sb.Len()+len(line) > budget {
			if sb.Len() == 0 {
				content := strings.TrimSuffix(line, "\n")
				if len(content) <= budget {
					sb.WriteString(content)
					shownEnd = i
				} else {
					cut := line[:budget]
					for len(cut) > 0 && !utf8.ValidString(cut) {
						cut = cut[:len(cut)-1]
					}
					sb.WriteString(cut)
					shownEnd = i
					cutLine, cutShown = i, len(cut)
					cutLineBytes = len(content)
				}
			}
			byteCut = true
			break
		}
		sb.WriteString(line)
		shownEnd = i
	}
	// windowTruncLine is the final line in the read window when
	// the file continues past 1MB and that line has no newline
	// inside the window: only its in-window part was read, so
	// its full length is unknown and showing that part must
	// never be stated as showing the whole line (or, for a
	// budget-cut line reaching the window end, its in-window
	// length as its total). A final line ending with its
	// newline inside the window is whole.
	windowTruncLine := 0
	if beyond && totalLines > 0 && !strings.HasSuffix(lines[totalLines-1], "\n") {
		windowTruncLine = totalLines
	}
	shownWindowTrunc := windowTruncLine > 0 && shownEnd == windowTruncLine
	cutReachesWindow := cutLine > 0 && cutLine == windowTruncLine
	partial := byteCut || shownEnd < totalLines || start > 1 || beyond
	if !partial {
		return sb.String(), nil
	}
	if sb.Len() > 0 && !strings.HasSuffix(sb.String(), "\n") {
		sb.WriteString("\n")
	}
	// knownSize is exact only when fstat knew it: a regular file
	// past the cap, or a fully-read file (bytes read are the
	// size). Past the cap with an fstat at or under it (FIFO,
	// grew during read) the true size is unknown.
	knownSize := int64(len(data))
	sizeKnown := true
	if beyond {
		if info.Size() > int64(capBytes) {
			knownSize = info.Size()
		} else {
			sizeKnown = false
		}
	}
	// Footer sentences, assembled so the cut-line, beyond-limit
	// and unknown-size facts compose instead of each branch
	// restating (or misstating) the others.
	var foot []string
	switch {
	case cutLine > 0:
		foot = append(foot, fmt.Sprintf("showing the first %d bytes of line %d", cutShown, cutLine))
	case shownWindowTrunc:
		foot = append(foot, fmt.Sprintf("showing lines %d-%d of %d lines read, but line %d is cut off at the end of the "+capLabel(capBytes)+" read window", start, shownEnd, totalLines, windowTruncLine))
	case beyond:
		foot = append(foot, fmt.Sprintf("showing lines %d-%d of %d lines read", start, shownEnd, totalLines))
	case !ranged:
		foot = append(foot, fmt.Sprintf("showing lines %d-%d", start, shownEnd))
	default:
		foot = append(foot, fmt.Sprintf("showing lines %d-%d of %d", start, shownEnd, totalLines))
	}
	switch {
	case beyond && sizeKnown:
		foot = append(foot, fmt.Sprintf("file is %d bytes and exceeds the "+capLabel(capBytes)+" read limit, so only its first "+capLabel(capBytes)+" was read", knownSize))
	case beyond:
		foot = append(foot, "file size is unknown and exceeds the "+capLabel(capBytes)+" read limit, so only its first "+capLabel(capBytes)+" was read")
	case !ranged:
		foot = append(foot, fmt.Sprintf("file is %d bytes, %d lines", knownSize, totalLines))
	default:
		foot = append(foot, fmt.Sprintf("file is %d bytes", knownSize))
	}
	switch {
	case cutReachesWindow:
		// The cut line reaches the window end: cutLineBytes is
		// only its in-window length, never its total.
		foot = append(foot, fmt.Sprintf("line %d was cut at the %d-byte read budget (showing its first %d of at least %d bytes within the first "+capLabel(capBytes)+"); the remainder of line %d is not reachable with start_line/end_line ranges — use grep to search within it or shell_exec to extract the rest", cutLine, budget, cutShown, cutLineBytes, cutLine))
	case cutLine > 0:
		foot = append(foot, fmt.Sprintf("line %d was cut at the %d-byte read budget (showing its first %d of %d bytes); the remainder of line %d is not reachable with start_line/end_line ranges — use grep to search within it or shell_exec to extract the rest", cutLine, budget, cutShown, cutLineBytes, cutLine))
	case shownWindowTrunc:
		// The window-truncated final line fits the budget, so
		// its whole in-window part is shown — but that is not
		// the whole line, and no range can reach past the
		// window to the rest of it.
		shownBytes := len(strings.TrimSuffix(lines[windowTruncLine-1], "\n"))
		foot = append(foot, fmt.Sprintf("line %d continues past the "+capLabel(capBytes)+" read window — only its first %d bytes were read and are shown; the remainder of line %d is not reachable with start_line/end_line ranges — use grep to search within it or shell_exec to extract the rest", windowTruncLine, shownBytes, windowTruncLine))
	}
	switch {
	case cutLine > 0 && ranged && shownEnd < totalLines:
		foot = append(foot, fmt.Sprintf("Continue with start_line=%d for the following lines, skipping the rest of line %d", shownEnd+1, cutLine))
	case beyond:
		foot = append(foot, "Use grep to find relevant lines, then file_read with start_line/end_line, or shell_exec for content past "+capLabel(capBytes)+"")
	case !ranged && cutLine == 0 && shownEnd < totalLines:
		foot = append(foot, "Use grep to find relevant lines, then file_read with start_line/end_line for the range you need — do not re-read the whole file")
	case ranged && shownEnd < totalLines:
		foot = append(foot, fmt.Sprintf("Continue with start_line=%d if you need more", shownEnd+1))
	}
	sb.WriteString("[" + strings.Join(foot, "; ") + ".]")
	return sb.String(), nil
}

// ---------------------------------------------------------------- file_write

type fileWriteTool struct {
	roots []string
	mode  accessmode.Mode
}

func (t *fileWriteTool) Name() string { return "file_write" }

// RiskClass declares the tool destructive: it creates/overwrites files.
func (t *fileWriteTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *fileWriteTool) Description() string {
	if t.mode.Full() {
		return "Write content to a file (up to 64MB), creating parent directories as needed. Overwrites an existing file; refuses paths that are directories. Full access: main user, symlinks written through to their target."
	}
	return "Write content to a file (up to 1MB), creating parent directories as needed. Overwrites an existing file; refuses paths that are directories. default access mode: cwd + temp only; full mode widens. Symlinked files are refused."
}

func (t *fileWriteTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":    map[string]any{"type": "string", "description": "Path of the file to write."},
				"content": map[string]any{"type": "string", "description": "Content to write."},
			},
			"required": []string{"path", "content"},
		},
	}
}

type fileWriteArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (t *fileWriteTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a fileWriteArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	path, err := confinePathMode(a.Path, t.roots, t.mode)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	// orig is the unresolved absolute path: every filesystem
	// operation below uses it, never the resolved path, so a
	// symlink swapped in after confinePath is met by O_NOFOLLOW /
	// Lstat on the real path, not resolved away first.
	orig, err := absClean(a.Path)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	if len(a.Content) > fileWriteCap(t.mode) {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("content is %d bytes, over the %s write limit", len(a.Content), capLabel(fileWriteCap(t.mode)))}
	}
	// Full access writes through a symlink to its resolved
	// target (the link itself is preserved); default operates
	// on orig exactly as before.
	writePath := orig
	if t.mode.Full() {
		writePath = path
	}
	if err := ctx.Err(); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	// Serialize writers of this path within the process for the
	// whole check-write-verify sequence (P0 #6, see lockFilePath).
	unlock, err := lockFilePath(ctx, path)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	defer unlock()
	// Refuse an existing symlink or directory before writing: the
	// rename below would replace a symlink itself, but refusing
	// outright closes the swap window before any write happens.
	if err := checkWriteTarget(writePath); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	// Capture the target's identity now; the pre-rename guard
	// refuses the write if someone else creates/replaces/modifies
	// the target while this write is in flight (P0 #6).
	targetState, err := captureWriteTarget(writePath)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot stat %q: %w", path, err)}
	}
	if dir := filepath.Dir(writePath); dir != "" && dir != "." {
		// Re-check the parent's confinement immediately before
		// creating anything under it (see verifyParentDir): a
		// parent swapped after confinePath must not receive the
		// new directories or the temp file.
		if err := verifyParentDirMode(dir, t.roots, t.mode); err != nil {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot create parent directory %q: %w", dir, err)}
		}
	}
	// Atomic write, 0600: agent-written files are not world-readable.
	if err := atomicWriteFileGuarded(writePath, []byte(a.Content), 0o600, targetState.guard(writePath)); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot write %q: %w", path, err)}
	}
	// Post-write verification: re-open the result (O_NOFOLLOW) and
	// confirm it landed at the confined path. A parent swapped
	// during the write is caught here; the written file is left
	// in place for recovery, never deleted (P0 #6, see
	// verifyWrittenFileKept).
	if err := verifyWrittenFileKeptMode(orig, path, t.mode); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(a.Content), path), nil
}

// ---------------------------------------------------------------- file_edit

type fileEditTool struct {
	roots []string
	mode  accessmode.Mode
}

func (t *fileEditTool) Name() string { return "file_edit" }

// RiskClass declares the tool destructive: it modifies files.
func (t *fileEditTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *fileEditTool) Description() string {
	if t.mode.Full() {
		return "Replace an exact text match in a file. Fails if old_text is absent or matches more than once. Full access: main user, symlinks edited through to their target, 64MB cap."
	}
	return "Replace an exact text match in a file. Fails if old_text is absent or matches more than once. default access mode: cwd + temp only; full mode widens. Symlinked files are refused."
}

func (t *fileEditTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":     map[string]any{"type": "string", "description": "Path of the file to edit."},
				"old_text": map[string]any{"type": "string", "description": "Exact text to replace (must occur exactly once)."},
				"new_text": map[string]any{"type": "string", "description": "Replacement text."},
			},
			"required": []string{"path", "old_text", "new_text"},
		},
	}
}

type fileEditArgs struct {
	Path    string `json:"path"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

func (t *fileEditTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a fileEditArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	path, err := confinePathMode(a.Path, t.roots, t.mode)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	// orig is the unresolved absolute path: every filesystem
	// operation below uses it, never the resolved path (see
	// readFileBounded).
	orig, err := absClean(a.Path)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	if a.OldText == "" {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("old_text must not be empty")}
	}
	if err := ctx.Err(); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	// Serialize writers of this path within the process for the
	// whole read-edit-write-verify sequence (P0 #6, see
	// lockFilePath): a concurrent edit of the same file waits and
	// then re-reads the updated content instead of overwriting it
	// from a stale base.
	unlock, err := lockFilePath(ctx, path)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	defer unlock()
	// Fail fast on symlinks and non-regular files (fifo/socket/
	// device): the safe open below would block on a writer-less
	// fifo until the read timeout. This is only a fast path — the
	// read itself still goes through the O_NOFOLLOW open + fd
	// verification, so a swap between this check and the open
	// cannot redirect the read; and a missing file (Lstat error)
	// falls through to the read, which reports it.
	if t.mode.Full() {
		// Follow the link: only the target's kind matters.
		if sinfo, serr := os.Stat(orig); serr == nil {
			if sinfo.IsDir() {
				return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is a directory, not a file", path)}
			}
			if !sinfo.Mode().IsRegular() {
				return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is not a regular file", path)}
			}
		}
	} else if linfo, lerr := os.Lstat(orig); lerr == nil {
		if linfo.Mode()&os.ModeSymlink != 0 {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is a symlink; symlinked files are refused", path)}
		}
		if linfo.IsDir() {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is a directory, not a file", path)}
		}
		if !linfo.Mode().IsRegular() {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is not a regular file", path)}
		}
	}
	// The read describes the OPENED file (O_NOFOLLOW + fd-path
	// verification inside readFileBounded): a symlink swapped in
	// between confinePath and the open is refused, and the mode
	// below is the opened file's mode, not the path's.
	data, info, err := readFileBoundedMode(ctx, orig, path, t.mode)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot read %q: %w", path, err)}
	}
	if info.IsDir() {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is a directory, not a file", path)}
	}
	if !info.Mode().IsRegular() {
		// A fifo, socket or device would block (or never terminate)
		// on read; only regular files are editable here.
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is not a regular file", path)}
	}
	// The cap check must cover the bytes actually read, not only
	// the fstat size taken before the read (P0 #2): a file under
	// the cap at fstat that grows past it during the read comes
	// back as a truncated maxFileRead+1 buffer, and editing that
	// buffer would write it back over the file, silently losing
	// every byte past the cap. readFileBounded reads one byte
	// past the cap precisely so this is detectable.
	if info.Size() > int64(fileReadCap(t.mode)) || len(data) > fileReadCap(t.mode) {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("file %q is over the %s limit", path, capLabel(fileReadCap(t.mode)))}
	}
	// A regular file whose read returns a different byte count
	// than its fstat size changed while it was being read (grew
	// or shrank mid-read): data is a torn snapshot, and writing
	// an edit of it back would lose the concurrent change.
	// Refuse and let the caller retry on a stable file.
	if int64(len(data)) != info.Size() {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("file %q changed while being read; retry the edit", path)}
	}
	content := string(data)
	count := strings.Count(content, a.OldText)
	switch {
	case count == 0:
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("old_text not found in %q", path)}
	case count > 1:
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("old_text matches %d times in %q; it must match exactly once", count, path)}
	}
	updated := strings.Replace(content, a.OldText, a.NewText, 1)
	// The replacement may grow the file past the write cap (the read
	// cap only bounds the original); refuse instead of writing a file
	// larger than file_write would ever produce. The original is left
	// untouched.
	if len(updated) > fileWriteCap(t.mode) {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("edited file would be %d bytes, over the %s write limit", len(updated), capLabel(fileWriteCap(t.mode)))}
	}
	writePath := orig
	if t.mode.Full() {
		writePath = path
	}
	// Atomic write, preserving the file's existing permissions.
	// Re-check the target first: the file may have been swapped
	// for a symlink since the read (the rename would replace the
	// link itself, but refusing outright is clearer).
	if err := checkWriteTarget(writePath); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	// The content-hash guard runs immediately before the rename:
	// if the file changed since the read above (external writer),
	// the edit is refused instead of silently overwriting that
	// change (P0 #6).
	if err := atomicWriteFileGuarded(writePath, []byte(updated), info.Mode().Perm(), editContentGuardMode(ctx, orig, path, data, t.mode)); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot write %q: %w", path, err)}
	}
	// Post-write verification, as in file_write: a parent swapped
	// during the write is caught here, and the edited file is
	// left in place for recovery, never deleted (P0 #6, see
	// verifyWrittenFileKept).
	if err := verifyWrittenFileKeptMode(orig, path, t.mode); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: err}
	}
	return fmt.Sprintf("edited %s: replaced 1 occurrence (%d bytes -> %d bytes)", path, len(content), len(updated)), nil
}

// ---------------------------------------------------------------- file_list

type fileListTool struct {
	roots []string
	mode  accessmode.Mode
}

func (t *fileListTool) Name() string { return "file_list" }

// RiskClass declares the tool safe: it only lists directories.
func (t *fileListTool) RiskClass() permissions.Class { return permissions.ClassSafe }

func (t *fileListTool) Description() string {
	if t.mode.Full() {
		return "List the entries of a directory, sorted by name, with type and size. Full access: main user, symlinked directories followed."
	}
	return "List the entries of a directory, sorted by name, with type and size. default access mode: cwd + temp only; full mode widens. Symlinked directories are refused."
}

func (t *fileListTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{"type": "string", "description": "Path of the directory to list."},
			},
			"required": []string{"path"},
		},
	}
}

func (t *fileListTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a filePathArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	path, err := confinePathMode(a.Path, t.roots, t.mode)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	// orig is the unresolved absolute path: the open below uses it,
	// never the resolved path, so a symlink swapped in after
	// confinePath is met by O_NOFOLLOW on the real path.
	orig, err := absClean(a.Path)
	if err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: err}
	}
	if err := ctx.Err(); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: err}
	}
	// Open without following a final-component symlink (P2-O7):
	// a symlinked directory swapped in after confinePath is
	// refused instead of listed, and the fd-path check below
	// catches a parent swapped since the check.
	openFlags := os.O_RDONLY | syscall.O_NOFOLLOW
	if t.mode.Full() {
		openFlags = os.O_RDONLY
	}
	f, err := os.OpenFile(orig, openFlags, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is a symlink; symlinked directories are refused", path)}
		}
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot list %q: %w", path, err)}
	}
	if info, err := f.Stat(); err != nil {
		_ = f.Close()
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot list %q: %w", path, err)}
	} else if !info.IsDir() {
		_ = f.Close()
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("path %q is not a directory", path)}
	}
	if err := verifyFdPath(f, path); err != nil {
		_ = f.Close()
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot list %q: %w", path, err)}
	}
	var entries []os.DirEntry
	total := 0
	moreThanCap := false
	for {
		chunk, err := f.ReadDir(512)
		if err != nil && err != io.EOF {
			_ = f.Close()
			return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot list %q: %w", path, err)}
		}
		// ReadDir may return a final partial chunk together with
		// io.EOF; count it before stopping.
		total += len(chunk)
		if total > maxListRead {
			moreThanCap = true
			// Keep only the first maxListRead entries; the rest
			// are counted, not stored.
			entries = append(entries, chunk[:max(0, maxListRead-(total-len(chunk)))]...)
			break
		}
		entries = append(entries, chunk...)
		if err == io.EOF || len(chunk) == 0 {
			break
		}
	}
	if err := f.Close(); err != nil {
		return "", &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf("cannot list %q: %w", path, err)}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	if total == 0 {
		return fmt.Sprintf("%s: (empty directory)", path), nil
	}
	var sb strings.Builder
	sb.WriteString(path + ":\n")
	// Cap the output: a directory with 100k entries must not flood
	// the model context. Report the total so the cap is visible.
	shown := entries
	truncated := false
	if len(entries) > maxListEntries {
		shown = entries[:maxListEntries]
		truncated = true
	}
	for _, e := range shown {
		kind := "file"
		if e.IsDir() {
			kind = "dir"
		}
		size := int64(0)
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		fmt.Fprintf(&sb, "%s\t%s\t%d bytes\n", e.Name(), kind, size)
	}
	if moreThanCap {
		fmt.Fprintf(&sb, "... (more than %d entries, showing first %d)\n", maxListRead, maxListEntries)
	} else if truncated {
		fmt.Fprintf(&sb, "... (%d total entries, showing first %d)\n", total, maxListEntries)
	}
	return strings.TrimRight(sb.String(), "\n"), nil
}
