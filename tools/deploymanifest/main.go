// Command deploymanifest binds a deployed or rollback binary pair to
// the exact commit and bytes that were verified, so deploy/rollback
// identity is a checked digest manifest instead of a filename plus a
// marker line (ChatGPT audit FINDINGS #19, RELEASE.md deployment
// truth §2/§5; docs/staged-update-runbook.md §1/§3/§9).
//
// Usage:
//
//	deploymanifest create -sha <full-sha> -out PREV.manifest \
//	    ~/.orion/bin/oriond.prev-<sha> ~/.orion/bin/orion.prev-<sha>
//	deploymanifest verify -manifest PREV.manifest -dir ~/.orion/bin \
//	    -sha <full-sha>
//
// create refuses a non-full-length SHA and an empty or duplicate
// file set; verify fails closed on a missing or digest-mismatched
// file, a weakened (short-SHA/empty) manifest, an expected-SHA
// mismatch, or a weakened entry name (depname723: create only
// emits unique base names, so verify refuses empty, "."/"..",
// separator-bearing or duplicate names instead of digesting
// bytes outside -dir; depsym726: create and verify also
// refuse non-regular files, so a symlink inside -dir cannot
// digest bytes outside it either; depout729: create refuses
// an -out that is one of the bound files — same path, symlink
// or hardlink — instead of truncating the deployed pair it
// just digested; deplink732: create also refuses a
// non-regular -out — symlink to a non-bound file, dangling
// symlink or FIFO — instead of writing through the link and
// truncating/creating its target; depread737: verify also
// refuses a non-regular or oversized -manifest instead of
// following a symlink, blocking on a FIFO, or reading an
// unbounded file — the read-side residual of depsym726/
// deplink732; depdup739: create and verify also refuse two
// entries that are the same file - a hardlinked pair is one
// inode under two names, so the manifest certified daemon
// bytes as the CLI too and replacing either name replaced
// both; depzero741: create and verify also refuse a
// zero-byte bound file / non-positive entry size - a
// truncated-to-zero daemon or CLI is never a deployable
// pair, yet size 0 plus the empty-input digest verified
// green; depkeys744: verify also refuses duplicate or
// case-variant-duplicate JSON keys at any object level -
// bare json.Unmarshal is last-wins and case-insensitive, so
// a manifest whose face binds the pair at commit A verified
// green against one file at commit B, every guard above
// running on the overwritten value; the invdup742 class in
// this sibling tool; deparg747: verify also refuses
// positional arguments instead of silently discarding them —
// `verify -manifest M <sha>` ran with no expected-SHA check
// and `verify -manifest M <dir>` checked "." instead of the
// named directory, both exiting 0 "verified" for a weaker
// question than the operator asked; depempty749: verify also
// refuses an explicitly empty -sha/-dir instead of reading it
// as "not given" — `-sha ""` (unset script variable) ran with
// no expected-SHA check and `-dir ""` digested the pair in the
// current directory, both exit 0 "verified"; depwrite752:
// create and verify also refuse to exit 0 when the success
// line itself cannot be written — the discarded Fprintf error
// left empty/truncated retained evidence under a green gate,
// the invout748 class in this sibling tool; depswap757: the
// -out write itself is verified on the open fd before any
// truncation — the O_TRUNC-at-open write truncated a
// swapped-in hardlink of a bound file (or any regular
// victim) before the post-open check could refuse, and a
// hardlinked -out was overwritten through the link like the
// symlink deplink732 refuses, the Vega deplink732 residual;
// depdupflag766: create and verify also refuse a repeated
// flag instead of resolving it last-wins silently —
// `verify -dir /elsewhere -dir . -sha OTHER -sha RIGHT`
// verified "." against RIGHT only and `create -out A -out B`
// wrote only B, leaving a stale A as apparent evidence, both
// exit 0, the depkeys744 duplicate-key class at the CLI
// layer; depboundlink769: create and verify also refuse
// a bound file hardlinked to a name outside the bound
// set — depdup739 closed the pair-internal collapse and
// depswap757 the hardlinked -out, but a rollback binary
// linked to the live name certified green while
// replacing that outside name replaced the pair member
// too; depmanlink773: verify also refuses a hardlinked
// -manifest and a symlinked -dir — the Vega depread737
// residual: one inode serving as both PREV and DEPLOYED
// manifests verified green while updating either name
// rewrote the rollback truth, and a -dir symlink digested
// the pair outside the named directory, the manifest/dir
// identity asymmetry against depswap757/depboundlink769/
// depsym726); depparlink775: the immediate parent
// directory of the -manifest, the -out and every bound
// file must likewise be the real directory — a symlinked
// parent retargeted which manifest verify read, where
// create wrote deploy truth, and which pair create
// digested, the depmanlink773 -dir redirect one level up
// on this tool's own paths (invevlink774 closed the
// testinventory-events twin); depexec777: create and
// verify also refuse a bound file without owner-execute
// — the pair is binaries, and a member that lost its
// exec bits (cp without -p, archive extraction) created
// and verified green as deploy/rollback truth for bytes
// nobody can execute, the depzero741 non-deployable-pair
// class one attribute over; depperm781: create and
// verify also refuse a bound file that is world-writable
// or carries setuid/setgid — any local user could
// overwrite the certified bytes in place between verify
// and exec/rollback, and a setuid/setgid member executes
// with the owner's/group's privileges, a shape create
// never certified, the depboundlink769/depexec777
// exclusive-ownership class one attribute over;
// depparperm787: a world-writable non-sticky immediate
// parent directory of the -manifest, the -out or a bound
// file (the verify -dir is the entries' parent) is refused
// too — anyone could unlink/rename-replace the certified
// name between create/verify and exec/rollback, bypassing
// every inode mode check; sticky world-writable (1777)
// parents stay allowed; depghost791: create and verify
// also refuse a bound/entry name carrying whitespace,
// invisible format/control runes (Cf/Cc) or invalid UTF-8
// — "oriond<U+200B>" rendered as the real daemon name and
// created/verified green while the real oriond was absent,
// and an invalid-UTF-8 name JSON-marshals to U+FFFD,
// certifying a name not on disk, the invzwsp790 ghost
// class in this sibling tool; depinvis801: create and
// verify also refuse invisible/whitespace/punctuation-only
// header provenance — a bound/entry name, the -out /
// -manifest base name, or an explicit verify -sha with no
// ASCII alphanumeric — create -out $'\u200b' wrote deploy
// truth under a near-blank name exit 0 and verify
// -manifest $'\u200b' verified green against it, the
// invinvis800 class in this sibling tool; deppath805:
// create and verify also refuse Cf/Cc runes or invalid
// UTF-8 anywhere in the -out/-manifest/-dir path —
// depinvis801 guarded only the base name, but create's
// success line prints the full -out path raw, so a newline
// in a directory component forged a second success line
// binding a fake manifest to a fake SHA in retained
// evidence, exit 0. A plain space stays legitimate in
// paths, and directory components carry no alphanumeric
// demand (".", "/" are genuine).
// Exit status is 1 on a verification
// failure, 2 on usage/input errors, 0 only when every named
// file matches.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// FileEntry is one manifest-bound file: base name, size and digest.
type FileEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest binds a file set to the full commit it was built from.
type Manifest struct {
	SHA   string      `json:"sha"`
	Files []FileEntry `json:"files"`
}

func validFullSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// refuseSymlinkedParent binds the immediate parent
// directory's identity, like the final component
// (depsym726/deplink732/depread737) and the -dir
// (depmanlink773). Lstat, never Stat: the parent must be
// the real directory, not a link retargeting the read,
// write or digest outside the named directory
// (depparlink775). A bare filename (parent ".") and real
// parents are unchanged; ancestors above the immediate
// parent stay unrefused, the final-component limit every
// prior leg carries.
func refuseSymlinkedParent(path string) error {
	parent := filepath.Dir(path)
	pinfo, err := os.Lstat(parent)
	if err != nil {
		return err
	}
	if pinfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("parent directory %s of %s is a symlink; refusing to follow it outside the named directory", parent, path)
	}
	if !pinfo.IsDir() {
		return fmt.Errorf("parent %s of %s is not a directory (mode %s); refusing", parent, path, pinfo.Mode())
	}
	// depparperm787: the parent directory's mode is bound
	// too, like the bound pair's (depperm781) and the
	// manifest inode's (depmanperm783). A world-writable
	// non-sticky parent lets any local user unlink/
	// rename-replace the bound binary, manifest or -out by
	// name between create/verify and exec/rollback,
	// bypassing every inode mode check. Sticky
	// world-writable (1777, the /tmp shape) stays allowed:
	// only the owner can rename there. Group-writable
	// shared layouts stay allowed, as for the files.
	if pinfo.Mode().Perm()&0o002 != 0 && pinfo.Mode()&os.ModeSticky == 0 {
		return fmt.Errorf("parent directory %s of %s is world-writable without the sticky bit (mode %s); refusing to bind a name anyone can replace", parent, path, pinfo.Mode())
	}
	return nil
}

// digestFile digests one regular file and also returns the
// FileInfo it identity-checked, so callers can refuse a set
// whose entries collapse to one inode (depdup739).
func digestFile(path string) (FileEntry, os.FileInfo, error) {
	// depsym726: refuse anything that is not a regular file.
	// A bare os.Open follows symlinks, so a verify entry
	// inside -dir could be a link to bytes outside -dir and
	// verify green while the deployed pair is absent as
	// regular files (depname723 closed the entry-name half
	// of this escape); create likewise bound the target's
	// bytes under the link's name. Lstat + regular check,
	// then SameFile against the opened handle so a swap
	// between check and open is refused too. A hard link is
	// a regular file with the same inode and bytes, so the
	// digest binding still holds for it — but only while
	// the bound set exclusively owns that inode
	// (depboundlink769, below). depparlink775: the
	// immediate parent is bound too, so create cannot
	// digest a pair through a symlinked directory.
	if err := refuseSymlinkedParent(path); err != nil {
		return FileEntry{}, nil, err
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return FileEntry{}, nil, err
	}
	if !linfo.Mode().IsRegular() {
		return FileEntry{}, nil, fmt.Errorf("%s is not a regular file (mode %s); refusing to digest through a link or special file", path, linfo.Mode())
	}
	// O_NOFOLLOW|O_NONBLOCK like readManifest and the -out
	// write (depdup739): a bare os.Open after the Lstat
	// followed a swapped-in symlink and blocked forever on
	// a swapped-in FIFO, before the SameFile check below
	// could refuse either.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return FileEntry{}, nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return FileEntry{}, nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return FileEntry{}, nil, fmt.Errorf("%s changed between check and open; refusing to digest", path)
	}
	// depexec777: the bound pair is binaries, so a member
	// without owner-execute is never deployable — the
	// depzero741 class one attribute over. A pair that lost
	// its exec bits (cp without -p, archive extraction)
	// created and verified green while systemd/the operator
	// could not execute the certified bytes. The fd mode is
	// the digested inode's own, not a re-stat of the path.
	if finfo.Mode().Perm()&0o100 == 0 {
		return FileEntry{}, nil, fmt.Errorf("%s is not executable (mode %s); refusing to bind a binary nobody can execute", path, finfo.Mode())
	}
	// depperm781: the bound pair must stay exclusively
	// owner-controlled, like its inode (depboundlink769).
	// A world-writable member can be overwritten in place
	// by any local user between verify and exec/rollback,
	// so the digest certified bytes the pair does not
	// exclusively control; a setuid/setgid member executes
	// with the owner's/group's privileges, a shape create
	// never certified. Group-writable stays allowed
	// (shared deploy groups are a real layout); only the
	// anyone-writable and privilege bits refuse. The fd
	// mode is the digested inode's own, like depexec777.
	if finfo.Mode().Perm()&0o002 != 0 {
		return FileEntry{}, nil, fmt.Errorf("%s is world-writable (mode %s); refusing to bind a binary anyone can overwrite", path, finfo.Mode())
	}
	if finfo.Mode()&os.ModeSetuid != 0 {
		return FileEntry{}, nil, fmt.Errorf("%s is setuid (mode %s); refusing to bind a binary that executes with the owner's privileges", path, finfo.Mode())
	}
	if finfo.Mode()&os.ModeSetgid != 0 {
		return FileEntry{}, nil, fmt.Errorf("%s is setgid (mode %s); refusing to bind a binary that executes with the group's privileges", path, finfo.Mode())
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return FileEntry{}, nil, err
	}
	return FileEntry{
		Name:   filepath.Base(path),
		Size:   size,
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, finfo, nil
}

// refuseDuplicateIdentity fails when two bound entries are
// the same file (depdup739). Name dedup alone let a
// hardlinked oriond/orion pair - one inode, daemon bytes
// under both names - create and verify green as a two-file
// deploy truth, and replacing either name replaced both.
// Distinct files with identical bytes are a real pair and
// pass; only identity collapses the set.
func refuseDuplicateIdentity(names []string, infos []os.FileInfo) error {
	for i := range infos {
		for j := i + 1; j < len(infos); j++ {
			if os.SameFile(infos[i], infos[j]) {
				return fmt.Errorf("%s and %s are the same file; refusing to bind one inode as two deploy files", names[i], names[j])
			}
		}
	}
	return nil
}

// refuseHardlinkedBound fails when a bound entry's inode
// also lives under a name outside the bound set
// (depboundlink769). depdup739 refuses two bound entries
// collapsing to one inode and depswap757 refuses an -out
// with link count > 1, but a pair member hardlinked to
// e.g. the live binary name created and verified green:
// replacing or truncating the outside name replaces the
// rollback binary too, and the manifest certified an
// inode the pair does not exclusively own. Runs after
// refuseDuplicateIdentity so a pair-internal collapse
// keeps its naming-both refusal; a single-link pair is
// unaffected. Infos are the digestFile fd stats, so the
// link count is the digested inode's, not a re-stat.
func refuseHardlinkedBound(names []string, infos []os.FileInfo) error {
	for i, info := range infos {
		if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
			return fmt.Errorf("%s has %d links; refusing to bind a file hardlinked to a name outside the bound set", names[i], st.Nlink)
		}
	}
	return nil
}

// createManifest digests paths and binds them to sha. Entries are
// sorted by base name so the manifest is deterministic.
// hasASCIIAlnum reports whether s contains an ASCII letter
// or digit (depinvis801: genuine header provenance —
// PREV.manifest, oriond.prev-<sha>, a 40-hex sha — always
// does; empty, whitespace, invisible format/control and
// punctuation-only values never do, the invinvis800 rule).
func hasASCIIAlnum(s string) bool {
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return true
		}
	}
	return false
}

// ghostName reports a bound/entry name that is not the
// name it renders as (depghost791): whitespace, invisible
// format/control runes (Cf/Cc — U+200B, U+FEFF, newline;
// none of Cf is unicode.IsSpace) or invalid UTF-8, which
// JSON would marshal to U+FFFD. depinvis801 widens it to
// names with no ASCII alphanumeric at all: a bound entry
// named "---" bound punctuation-only deploy truth green.
// Real pair names (oriond.prev-<sha>) contain none of
// these and always carry an alphanumeric.
func ghostName(name string) bool {
	if !utf8.ValidString(name) || !hasASCIIAlnum(name) {
		return true
	}
	return strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.In(r, unicode.Cf, unicode.Cc)
	}) >= 0
}

// ghostPath reports a header-provenance path (-out,
// -manifest, -dir) carrying a rune that is not the path it
// renders as (deppath805): invisible format/control runes
// (Cf/Cc — U+200B, newline, tab) or invalid UTF-8 anywhere
// in the path, directory components included. Create's
// success line prints the full -out path raw, so a newline
// in a directory component forged a second success line in
// retained evidence; depinvis801 guarded only the base
// name. Unlike ghostName, a plain space stays allowed — it
// is legitimate in real paths and cannot forge a line —
// and no alphanumeric is demanded of directory components
// (".", "..", "/" are genuine dirs).
func ghostPath(path string) bool {
	if !utf8.ValidString(path) {
		return true
	}
	return strings.IndexFunc(path, func(r rune) bool {
		return unicode.In(r, unicode.Cf, unicode.Cc)
	}) >= 0
}

func createManifest(sha string, paths []string) (Manifest, error) {
	if !validFullSHA(sha) {
		return Manifest{}, fmt.Errorf("sha %q is not a full 40-hex commit", sha)
	}
	if len(paths) == 0 {
		return Manifest{}, fmt.Errorf("no files to bind")
	}
	seen := map[string]bool{}
	m := Manifest{SHA: sha}
	var names []string
	var infos []os.FileInfo
	for _, p := range paths {
		e, info, err := digestFile(p)
		if err != nil {
			return Manifest{}, err
		}
		if ghostName(e.Name) {
			return Manifest{}, fmt.Errorf("file name %q is a ghost name (whitespace, invisible format/control rune, invalid UTF-8 or no alphanumeric); refusing to bind a name that is not the name it renders as", e.Name)
		}
		if seen[e.Name] {
			return Manifest{}, fmt.Errorf("duplicate file name %q", e.Name)
		}
		// depzero741: a zero-byte file is a truncated
		// binary, never a deployable pair member; binding
		// it would certify the corruption as deploy truth.
		if e.Size == 0 {
			return Manifest{}, fmt.Errorf("%s is empty (0 bytes); refusing to bind a truncated file", e.Name)
		}
		seen[e.Name] = true
		names = append(names, e.Name)
		infos = append(infos, info)
		m.Files = append(m.Files, e)
	}
	if err := refuseDuplicateIdentity(names, infos); err != nil {
		return Manifest{}, err
	}
	if err := refuseHardlinkedBound(names, infos); err != nil {
		return Manifest{}, err
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Name < m.Files[j].Name })
	return m, nil
}

// verify recomputes every entry under dir. expectSHA, when given,
// must equal the manifest SHA. Any mismatch is an error naming the
// file; nothing is treated as verified by name alone.
func (m Manifest) verify(dir, expectSHA string) error {
	if !validFullSHA(m.SHA) {
		return fmt.Errorf("manifest sha %q is not a full 40-hex commit", m.SHA)
	}
	if len(m.Files) == 0 {
		return fmt.Errorf("manifest binds no files")
	}
	if expectSHA != "" && expectSHA != m.SHA {
		return fmt.Errorf("manifest sha %s does not match expected %s", m.SHA, expectSHA)
	}
	// depmanlink773: the -dir identity itself is bound,
	// like the entry names (depname723) and entry files
	// (depsym726). A symlinked -dir digested the pair in
	// the link target — outside the named directory — and
	// verified green, so a retargeted link silently
	// changed which pair the manifest certified. Lstat,
	// never Stat: the final component must be the real
	// directory. Symlinked ancestors above dir stay
	// unrefused, the final-component limit every prior
	// leg carries.
	dinfo, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if dinfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("-dir %s is a symlink; refusing to digest a pair outside the named directory", dir)
	}
	if !dinfo.IsDir() {
		return fmt.Errorf("-dir %s is not a directory (mode %s); refusing to verify", dir, dinfo.Mode())
	}
	// depname723: re-check the invariant create guarantees.
	// The manifest is untrusted input here; without this a
	// "../oriond" entry digests bytes outside dir and verify
	// goes green while the pair in dir is absent/different,
	// and duplicate entries inflate the bound-file count.
	seen := map[string]bool{}
	for _, want := range m.Files {
		if want.Name == "" || want.Name == "." || want.Name == ".." ||
			want.Name != filepath.Base(want.Name) {
			return fmt.Errorf("manifest entry name %q is not a plain base name", want.Name)
		}
		if ghostName(want.Name) {
			return fmt.Errorf("manifest entry name %q is a ghost name (whitespace, invisible format/control rune, invalid UTF-8 or no alphanumeric); refusing to verify a name that is not the name it renders as", want.Name)
		}
		if seen[want.Name] {
			return fmt.Errorf("duplicate manifest entry %q", want.Name)
		}
		seen[want.Name] = true
		// depzero741: re-check the non-empty invariant
		// create guarantees, like depname723 re-checks
		// names - a hand-written size-0 entry with the
		// empty-input digest verified green against a
		// truncated-to-zero file.
		if want.Size <= 0 {
			return fmt.Errorf("manifest entry %q is empty (size %d); refusing to verify a truncated file", want.Name, want.Size)
		}
	}
	var names []string
	var infos []os.FileInfo
	for _, want := range m.Files {
		got, info, err := digestFile(filepath.Join(dir, want.Name))
		if err != nil {
			return fmt.Errorf("%s: %w", want.Name, err)
		}
		if got.Size != want.Size || got.SHA256 != want.SHA256 {
			return fmt.Errorf("%s: digest mismatch (manifest size %d sha256 %s, on disk size %d sha256 %s)",
				want.Name, want.Size, want.SHA256, got.Size, got.SHA256)
		}
		names = append(names, want.Name)
		infos = append(infos, info)
	}
	// depdup739: re-check the identity invariant create
	// guarantees, like depname723 re-checks names - a pair
	// collapsed to a hardlink after create must not verify.
	if err := refuseDuplicateIdentity(names, infos); err != nil {
		return err
	}
	// depboundlink769: likewise a pair member hardlinked
	// to an outside name after create must not verify.
	return refuseHardlinkedBound(names, infos)
}

// maxManifestBytes caps the manifest read. A manifest binds a
// binary pair, so its JSON is a few hundred bytes; 1 MiB is
// generous headroom, not a format limit create can approach.
const maxManifestBytes = 1 << 20

// refuseUnsafeManifestMode refuses a manifest inode that
// is not exclusively owner-controlled (depmanperm783),
// mirroring the bound-pair depperm781 checks: a
// world-writable manifest can be rewritten in place by
// any local user between create and verify/rollback, so
// the gate would certify truth nobody exclusively owns;
// setuid/setgid is a shape create never emits.
// Group-writable stays allowed (shared deploy groups).
func refuseUnsafeManifestMode(path string, mode os.FileMode) error {
	switch {
	case mode.Perm()&0o002 != 0:
		return fmt.Errorf("%s is world-writable (mode %s); refusing a manifest anyone can overwrite", path, mode)
	case mode&os.ModeSetuid != 0:
		return fmt.Errorf("%s is setuid (mode %s); refusing a manifest create never emits", path, mode)
	case mode&os.ModeSetgid != 0:
		return fmt.Errorf("%s is setgid (mode %s); refusing a manifest create never emits", path, mode)
	}
	return nil
}

// readManifest reads the untrusted manifest fail-closed
// (depread737). A bare os.ReadFile followed symlinks (verify
// green through a link to a manifest elsewhere), blocked
// forever opening a FIFO, and read unbounded input (/dev/zero
// symlink, huge file) into memory — the deploy/rollback gate
// hung or OOMed instead of refusing. Mirror digestFile:
// Lstat + regular check, O_NOFOLLOW|O_NONBLOCK open, SameFile
// against the handle so a swap between check and open is
// refused, and a size-capped read so growth after the stat
// cannot exceed the cap either.
func readManifest(path string) ([]byte, error) {
	// depparlink775: bind the immediate parent too, so
	// verify cannot read a manifest through a symlinked
	// directory (the depmanlink773 -dir redirect on the
	// manifest path itself).
	if err := refuseSymlinkedParent(path); err != nil {
		return nil, err
	}
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file (mode %s); refusing to read a manifest through a link or special file", path, linfo.Mode())
	}
	if linfo.Size() > maxManifestBytes {
		return nil, fmt.Errorf("%s is %d bytes, over the %d-byte manifest cap; refusing to read it", path, linfo.Size(), maxManifestBytes)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, fmt.Errorf("%s changed between check and open; refusing to read", path)
	}
	// depmanperm783: fd mode, like depperm781.
	if err := refuseUnsafeManifestMode(path, finfo.Mode()); err != nil {
		return nil, err
	}
	// depmanlink773: the manifest inode must be
	// exclusively owned, like the -out create writes
	// (depswap757) and the bound pair (depboundlink769).
	// A hardlinked manifest — one inode serving as both
	// PREV.manifest and DEPLOYED.manifest — verified
	// green while updating either name rewrote the other
	// manifest's truth. The fd stat is the read inode's
	// own link count, not a re-stat of the path.
	if st, ok := finfo.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return nil, fmt.Errorf("%s has %d links; refusing to read a manifest hardlinked to another name", path, st.Nlink)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxManifestBytes {
		return nil, fmt.Errorf("%s grew over the %d-byte manifest cap while reading; refusing it", path, maxManifestBytes)
	}
	return data, nil
}

// maxManifestDepth caps the duplicate-key walk. A manifest
// create emits nests 3 deep (object, files array, entry
// object); 32 is generous headroom, and refusing deeper
// nesting keeps the recursive walk bounded on the
// 1 MiB-capped untrusted input instead of recursing on
// pathological brackets.
const maxManifestDepth = 32

// checkManifestKeys token-walks the untrusted manifest JSON
// and refuses any object - top level or file entry - whose
// keys repeat under case-insensitive normalization
// (depkeys744) or fall outside the exact key set create
// emits (depfield761). A bare json.Unmarshal resolves
// duplicate keys last-wins and binds case-insensitively, so
// {"sha":A,"files":[pair],"sha":B,"files":[one]} verified
// green against B/one while the manifest on its face binds
// A/pair, and {"sha":A,"SHA":B} resolved to B - the
// depname723/depzero741/depdup739 guards all ran on the
// overwritten value. Unmarshal also ignores unknown fields,
// so {"sha":A,"files":[pair],"files2":[one]} or an entry
// carrying "path":"/elsewhere" verified green while the
// face claims were never checked, and a lone case-variant
// {"SHA":A,"Files":[...]} bound through case-insensitive
// matching in a form create never emits. Create emits each
// key once, in exact case, from {sha, files} at the top
// level and {name, size, sha256} per entry, so anything
// else is a weakened/hand-written manifest with two
// interpretations, never deploy truth (the invdup742
// class). Malformed JSON returns nil here: the Unmarshal
// right after reports the syntax error with its existing
// message.
func checkManifestKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil // malformed: Unmarshal reports it
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil // wrong shape: Unmarshal reports it
	}
	return scanManifestObject(dec, manifestTopKeys, true)
}

var (
	manifestTopKeys   = map[string]bool{"sha": true, "files": true}
	manifestEntryKeys = map[string]bool{"name": true, "size": true, "sha256": true}
)

// scanManifestObject walks one manifest object whose opening
// brace is already consumed, refusing duplicate (under
// case-insensitive normalization) and unknown/case-variant
// keys. The top-level "files" value is walked as entries so
// entry keys get the entry key set; every other value is
// skipped generically (a wrong-shaped value is Unmarshal's
// error to report, but duplicate keys inside it still
// refuse here).
func scanManifestObject(dec *json.Decoder, allowed map[string]bool, top bool) error {
	seen := map[string]bool{}
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return nil
		}
		key, ok := ktok.(string)
		if !ok {
			return nil
		}
		norm := strings.ToLower(key)
		if seen[norm] {
			return fmt.Errorf("duplicate manifest key %q; refusing a manifest with two interpretations", key)
		}
		seen[norm] = true
		if !allowed[key] {
			return fmt.Errorf("unknown manifest key %q; refusing a manifest create never emits", key)
		}
		if top && key == "files" {
			err = scanManifestFiles(dec)
		} else {
			err = scanManifestValue(dec, 1)
		}
		if err != nil {
			return err
		}
	}
	_, _ = dec.Token() // consume closing brace
	return nil
}

// scanManifestFiles walks the top-level "files" value: an
// array whose object elements are entries checked against
// the entry key set. A non-array value or non-object element
// is skipped generically for Unmarshal to report.
func scanManifestFiles(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return nil
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '[' {
		return scanManifestRest(dec, tok, 1)
	}
	for dec.More() {
		etok, err := dec.Token()
		if err != nil {
			return nil
		}
		if delim, ok := etok.(json.Delim); ok && delim == '{' {
			if err := scanManifestObject(dec, manifestEntryKeys, false); err != nil {
				return err
			}
		} else if err := scanManifestRest(dec, etok, 2); err != nil {
			return err
		}
	}
	_, _ = dec.Token() // consume closing bracket
	return nil
}

func scanManifestValue(dec *json.Decoder, depth int) error {
	if depth > maxManifestDepth {
		return fmt.Errorf("manifest nesting over %d deep; refusing it", maxManifestDepth)
	}
	tok, err := dec.Token()
	if err != nil {
		return nil // malformed: Unmarshal reports it
	}
	return scanManifestRest(dec, tok, depth)
}

// scanManifestRest skips the remainder of a value whose first
// token is already consumed, still refusing duplicate keys
// in any nested object.
func scanManifestRest(dec *json.Decoder, tok json.Token, depth int) error {
	if depth > maxManifestDepth {
		return fmt.Errorf("manifest nesting over %d deep; refusing it", maxManifestDepth)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil // scalar consumed
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			ktok, err := dec.Token()
			if err != nil {
				return nil
			}
			key, ok := ktok.(string)
			if !ok {
				return nil
			}
			norm := strings.ToLower(key)
			if seen[norm] {
				return fmt.Errorf("duplicate manifest key %q; refusing a manifest with two interpretations", key)
			}
			seen[norm] = true
			if err := scanManifestValue(dec, depth+1); err != nil {
				return err
			}
		}
		_, _ = dec.Token() // consume closing brace
	case '[':
		for dec.More() {
			if err := scanManifestValue(dec, depth+1); err != nil {
				return err
			}
		}
		_, _ = dec.Token() // consume closing bracket
	}
	return nil
}

// writeSuccessLine writes a create/verify success line and
// reports whether it landed whole (depwrite752). Scripts
// redirect the line to retained deploy evidence, so a
// discarded write error (ENOSPC, broken pipe, short write)
// exited 0 green over empty/truncated proof — the invout748
// class. io.WriteString passes the count through unchecked,
// so a short write with a nil error is checked here too.
func writeSuccessLine(stdout, stderr io.Writer, line string) bool {
	if n, err := io.WriteString(stdout, line); err != nil || n != len(line) {
		if err == nil {
			err = io.ErrShortWrite
		}
		fmt.Fprintln(stderr, "deploymanifest: write success line:", err)
		return false
	}
	return true
}

// writeManifest writes data to out, verifying the open fd
// before truncating anything (depswap757, the Vega
// deplink732 residual). The previous write opened with
// O_TRUNC and only then checked the fd was regular, and
// never re-verified it against the bound inodes: a swap of
// -out between the depout729/deplink732 path checks and the
// open — to a hardlink of a bound file, or any regular
// victim — was truncated at open before any refusal could
// run. An -out hardlinked to a non-bound file was likewise
// overwritten through the link, silently truncating the
// other name. So: open WITHOUT O_TRUNC (O_EXCL|O_CREATE
// when -out does not exist yet, so a swapped-in link fails
// EEXIST instead of being followed; O_NOFOLLOW|O_NONBLOCK
// always, so a symlink/FIFO swap refuses instead of
// writing through or blocking), then verify the fd —
// regular, SameFile as the pre-open Lstat when it existed,
// not SameFile as any bound file, link count 1 — and only
// then Truncate(0) and write. Every refusal leaves the
// victim/bound bytes untouched.
func writeManifest(out string, data []byte, bound []os.FileInfo) error {
	// depparlink775: bind the immediate parent before
	// opening anything, so create cannot write deploy
	// truth through a symlinked directory into its
	// target; the refusal leaves the target untouched.
	if err := refuseSymlinkedParent(out); err != nil {
		return err
	}
	linfo, lerr := os.Lstat(out)
	flags := os.O_WRONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	switch {
	case lerr == nil:
		if !linfo.Mode().IsRegular() {
			return fmt.Errorf("-out %s is not a regular file (mode %s); refusing to write through a link or special file", out, linfo.Mode())
		}
	case os.IsNotExist(lerr):
		flags |= os.O_CREATE | os.O_EXCL
	default:
		return lerr
	}
	wf, err := os.OpenFile(out, flags, 0o644)
	if err != nil {
		return err
	}
	finfo, err := wf.Stat()
	if err != nil {
		wf.Close()
		return err
	}
	refuse := ""
	switch {
	case !finfo.Mode().IsRegular():
		refuse = fmt.Sprintf("-out %s is not a regular file; refusing to write through a link or special file", out)
	case lerr == nil && !os.SameFile(linfo, finfo):
		refuse = fmt.Sprintf("-out %s changed between check and open; refusing to write", out)
	case lerr == nil && refuseUnsafeManifestMode(out, finfo.Mode()) != nil:
		// depmanperm783: never manufacture/keep an
		// anyone-writable manifest; bytes untouched.
		refuse = refuseUnsafeManifestMode(out, finfo.Mode()).Error()
	default:
		for _, b := range bound {
			if os.SameFile(finfo, b) {
				refuse = fmt.Sprintf("-out %s is a bound file; refusing to overwrite it with the manifest", out)
				break
			}
		}
		if refuse == "" {
			if st, ok := finfo.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
				refuse = fmt.Sprintf("-out %s has %d links; refusing to write through a hardlink and truncate the other name", out, st.Nlink)
			}
		}
	}
	if refuse != "" {
		wf.Close()
		return fmt.Errorf("%s", refuse)
	}
	if lerr != nil {
		// depmanperm783: a fresh -out under umask 000
		// would be born world-writable; pin 0644 so
		// create never emits what verify refuses.
		if err := wf.Chmod(0o644); err != nil {
			wf.Close()
			return err
		}
	}
	if err := wf.Truncate(0); err != nil {
		wf.Close()
		return err
	}
	if n, err := wf.Write(data); err != nil || n != len(data) {
		wf.Close()
		if err == nil {
			err = io.ErrShortWrite
		}
		return err
	}
	return wf.Close()
}

// onceFlags registers string flags that may be given at most
// once (depdupflag766). Plain fs.String flags resolve a
// repeat last-wins silently, so the first occurrence — the
// directory, expected SHA, manifest, bound SHA or -out the
// operator or deploy script named first — was discarded and
// the gate exited 0 for a different question, or left the
// first -out unwritten with a stale manifest standing as
// apparent evidence. Set records the first repeated flag
// name; run refuses it after Parse, before anything is read,
// digested or written. All forms (-sha X, -sha=X, --sha X)
// count as the same flag; positional arguments stop flag
// parsing exactly as before.
type onceFlags struct{ dup string }

type onceString struct {
	target *string
	name   string
	owner  *onceFlags
	seen   bool
}

func (o *onceString) String() string {
	if o.target == nil {
		return ""
	}
	return *o.target
}

func (o *onceString) Set(v string) error {
	if o.seen && o.owner.dup == "" {
		o.owner.dup = o.name
	}
	o.seen = true
	*o.target = v
	return nil
}

func (o *onceFlags) stringVar(fs *flag.FlagSet, target *string, name, value, usage string) {
	*target = value
	fs.Var(&onceString{target: target, name: name, owner: o}, name, usage)
}

// refuseDuplicate reports a repeated flag as a usage error.
func (o *onceFlags) refuseDuplicate(stderr io.Writer, sub string) bool {
	if o.dup == "" {
		return false
	}
	fmt.Fprintf(stderr, "%s: duplicate -%s flag; refusing to discard the first occurrence\n", sub, o.dup)
	return true
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: deploymanifest create|verify ...")
		return 2
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("create", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var once onceFlags
		var shaVal, outVal string
		once.stringVar(fs, &shaVal, "sha", "", "full 40-hex commit the files were built from")
		once.stringVar(fs, &outVal, "out", "", "manifest path to write")
		sha, out := &shaVal, &outVal
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if once.refuseDuplicate(stderr, "create") {
			return 2
		}
		if *out == "" {
			fmt.Fprintln(stderr, "create: -out is required")
			return 2
		}
		// depinvis801: the -out base name is header
		// provenance too. `-out $'\u200b'` (or whitespace/
		// punctuation-only, an unset-variable fragment)
		// wrote deploy truth under a near-blank name and
		// printed a near-blank success line, exit 0 — the
		// retained evidence could not be named or found
		// by the operator reading the gate output, the
		// invinvis800 class. Genuine PREV.manifest always
		// contains an ASCII alphanumeric; directory
		// components are untouched. Refuse before
		// digesting, so nothing is written.
		if !hasASCIIAlnum(filepath.Base(*out)) {
			fmt.Fprintf(stderr, "create: -out %q has no alphanumeric base name (unset variable?); refusing to write deploy truth under a blank-provenance name\n", *out)
			return 2
		}
		// deppath805: the full -out path is printed raw in
		// the success line, so a Cf/Cc rune or invalid
		// UTF-8 in a directory component (a newline above
		// all) forges a second success line in retained
		// evidence. Refuse before digesting, so nothing
		// is written.
		if ghostPath(*out) {
			fmt.Fprintf(stderr, "create: -out %q is a ghost path (invisible format/control rune or invalid UTF-8 in a path component); refusing to print deploy truth under a name that is not the name it renders as\n", *out)
			return 2
		}
		// depout729: -out must not be one of the bound
		// files. Without this, create digested the pair
		// and then os.WriteFile truncated a bound binary
		// (same path, or a symlink/hardlink to it) and
		// replaced it with manifest JSON: the manifest
		// bound bytes that no longer existed and the
		// deployed/rollback pair was destroyed by the
		// tool meant to protect it. SameFile covers all
		// three shapes; a not-yet-existing -out cannot be
		// a bound file. Refuse before digesting, so
		// nothing is written and the pair is untouched.
		if outInfo, err := os.Stat(*out); err == nil {
			for _, p := range fs.Args() {
				if inInfo, err := os.Stat(p); err == nil && os.SameFile(outInfo, inInfo) {
					fmt.Fprintf(stderr, "create: -out %s is the bound file %s; refusing to overwrite it with the manifest\n", *out, p)
					return 2
				}
			}
		}
		// deplink732: -out must be a regular file (or not
		// exist yet). depout729 covers -out naming a bound
		// file, but the bare os.WriteFile below followed
		// symlinks: a link to a non-bound file truncated
		// that file into manifest JSON, a dangling link
		// created its target outside the intended path so
		// no regular manifest existed at -out, and a FIFO
		// blocked the write open. Refuse before digesting
		// when Lstat already shows non-regular; the write
		// itself (writeManifest, depswap757) re-verifies
		// the open fd before truncating, so a swap after
		// this check is refused with bytes untouched.
		if outInfo, err := os.Lstat(*out); err == nil && !outInfo.Mode().IsRegular() {
			fmt.Fprintf(stderr, "create: -out %s is not a regular file (mode %s); refusing to write through a link or special file\n", *out, outInfo.Mode())
			return 2
		}
		m, err := createManifest(*sha, fs.Args())
		if err != nil {
			fmt.Fprintln(stderr, "create:", err)
			return 2
		}
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			fmt.Fprintln(stderr, "create:", err)
			return 2
		}
		// depswap757: hand the bound identities to the
		// write so the open fd is re-verified against them
		// before any truncation (writeManifest).
		var bound []os.FileInfo
		for _, p := range fs.Args() {
			info, err := os.Stat(p)
			if err != nil {
				fmt.Fprintln(stderr, "create:", err)
				return 2
			}
			bound = append(bound, info)
		}
		if err := writeManifest(*out, append(data, '\n'), bound); err != nil {
			fmt.Fprintln(stderr, "create:", err)
			return 2
		}
		if !writeSuccessLine(stdout, stderr, fmt.Sprintf("manifest %s sha %s files %d\n", *out, m.SHA, len(m.Files))) {
			return 2
		}
		return 0
	case "verify":
		fs := flag.NewFlagSet("verify", flag.ContinueOnError)
		fs.SetOutput(stderr)
		var once onceFlags
		var manVal, dirVal, shaVal string
		once.stringVar(fs, &manVal, "manifest", "", "manifest path to check")
		once.stringVar(fs, &dirVal, "dir", ".", "directory holding the named files")
		once.stringVar(fs, &shaVal, "sha", "", "expected full commit (optional)")
		man, dir, sha := &manVal, &dirVal, &shaVal
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if once.refuseDuplicate(stderr, "verify") {
			return 2
		}
		// deparg747: verify takes no positional arguments.
		// Silently discarding one meant `verify -manifest M
		// <sha>` ran with no expected-SHA check and `verify
		// -manifest M <dir>` checked "." — exit 0 "verified"
		// for a pair never checked against the commit or
		// directory the operator named. Refuse before
		// reading the manifest; the flag form is the only
		// checked form (create's positionals are its files,
		// by design).
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "verify: unexpected argument %q (want -manifest/-dir/-sha flags only)\n", fs.Arg(0))
			return 2
		}
		// depempty749: an explicitly empty -sha/-dir is not
		// "not given". `-sha ""` (unset EXPECTED in a deploy
		// script) read as no expected-SHA check and `-dir ""`
		// (unset BIN_DIR) digested the pair in the current
		// directory (filepath.Join("", name) == name) — both
		// exit 0 "verified" for a weaker question than the
		// operator asked, the deparg747 class. Visit
		// distinguishes given-empty from omitted: omitted
		// -sha stays optional, omitted -dir stays ".".
		// depinvis801 widens the -sha half: an explicit
		// invisible/whitespace/punctuation-only -sha (no
		// ASCII alphanumeric) is the same unset-variable
		// fragment and refuses as usage, not a sha
		// mismatch — the invinvis800 rule. -dir keeps the
		// empty-only refusal: ".", ".." and "/" are
		// legitimate no-alphanumeric dirs and a near-blank
		// dir already fails closed on Lstat.
		emptyFlag := ""
		fs.Visit(func(f *flag.Flag) {
			if (f.Name == "sha" && !hasASCIIAlnum(*sha)) || (f.Name == "dir" && *dir == "") {
				emptyFlag = f.Name
			}
		})
		if emptyFlag != "" {
			fmt.Fprintf(stderr, "verify: -%s is empty of alphanumeric provenance (unset variable?); refusing to verify a weaker question\n", emptyFlag)
			return 2
		}
		if *man == "" {
			fmt.Fprintln(stderr, "verify: -manifest is required")
			return 2
		}
		// depinvis801: the -manifest base name is header
		// provenance like create's -out — verify against
		// an invisible/whitespace/punctuation-only-named
		// manifest verified green while the retained
		// evidence could not be named from the gate
		// output. Genuine PREV.manifest always contains
		// an ASCII alphanumeric; refuse before reading.
		if !hasASCIIAlnum(filepath.Base(*man)) {
			fmt.Fprintf(stderr, "verify: -manifest %q has no alphanumeric base name (unset variable?); refusing to verify blank-provenance evidence\n", *man)
			return 2
		}
		// deppath805: the -manifest/-dir paths are header
		// provenance like create's -out — a Cf/Cc rune or
		// invalid UTF-8 in a directory component verified
		// green against evidence the operator cannot name
		// from the gate output, and error lines print
		// these paths raw. Refuse before reading.
		if ghostPath(*man) {
			fmt.Fprintf(stderr, "verify: -manifest %q is a ghost path (invisible format/control rune or invalid UTF-8 in a path component); refusing to verify evidence under a name that is not the name it renders as\n", *man)
			return 2
		}
		if ghostPath(*dir) {
			fmt.Fprintf(stderr, "verify: -dir %q is a ghost path (invisible format/control rune or invalid UTF-8 in a path component); refusing to verify a pair under a name that is not the name it renders as\n", *dir)
			return 2
		}
		data, err := readManifest(*man)
		if err != nil {
			fmt.Fprintln(stderr, "verify:", err)
			return 2
		}
		if err := checkManifestKeys(data); err != nil {
			fmt.Fprintln(stderr, "verify:", err)
			return 2
		}
		var m Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			fmt.Fprintln(stderr, "verify:", err)
			return 2
		}
		if err := m.verify(*dir, *sha); err != nil {
			fmt.Fprintln(stderr, "verify FAILED:", err)
			return 1
		}
		if !writeSuccessLine(stdout, stderr, fmt.Sprintf("verified sha %s files %d\n", m.SHA, len(m.Files))) {
			return 2
		}
		return 0
	default:
		fmt.Fprintf(stderr, "unknown subcommand %q (want create|verify)\n", args[0])
		return 2
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
