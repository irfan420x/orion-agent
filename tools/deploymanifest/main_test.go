package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testSHA = "66c6ff7408ee0bf58b073b622e39152cd67a20e1"

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDeployManifestCreateVerify(t *testing.T) {
	t.Run("roundtrip is deterministic and digest-bound", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		m, err := createManifest(testSHA, []string{d, c})
		if err != nil {
			t.Fatal(err)
		}
		if m.SHA != testSHA || len(m.Files) != 2 {
			t.Fatalf("manifest = %+v", m)
		}
		// Sorted by name regardless of input order.
		if m.Files[0].Name != "orion.prev-"+testSHA || m.Files[1].Name != "oriond.prev-"+testSHA {
			t.Fatalf("files not sorted: %+v", m.Files)
		}
		for _, f := range m.Files {
			if len(f.SHA256) != 64 || f.Size == 0 {
				t.Fatalf("entry lacks digest/size: %+v", f)
			}
		}
		if err := m.verify(dir, testSHA); err != nil {
			t.Fatalf("verify clean pair: %v", err)
		}
		if err := m.verify(dir, ""); err != nil {
			t.Fatalf("verify without expected sha: %v", err)
		}
	})

	t.Run("tampered or missing prev bytes fail closed", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-x", "daemon-bytes")
		m, err := createManifest(testSHA, []string{d})
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, "oriond.prev-x", "daemon-bytes!")
		if err := m.verify(dir, testSHA); err == nil || !strings.Contains(err.Error(), "oriond.prev-x") {
			t.Fatalf("tampered verify err = %v, want named mismatch", err)
		}
		if err := os.Remove(d); err != nil {
			t.Fatal(err)
		}
		if err := m.verify(dir, testSHA); err == nil {
			t.Fatal("missing file verified ok")
		}
	})

	t.Run("sha binding is full-length and enforced", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond", "bytes")
		for _, bad := range []string{"", "66c6ff74", testSHA + "00", strings.ToUpper(testSHA), "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"} {
			if _, err := createManifest(bad, []string{d}); err == nil {
				t.Fatalf("createManifest(%q) ok, want refusal", bad)
			}
		}
		m, err := createManifest(testSHA, []string{d})
		if err != nil {
			t.Fatal(err)
		}
		other := "45ef1672d8d75b4c7a4df1a317402f6f4b3123a3"
		if err := m.verify(dir, other); err == nil {
			t.Fatal("verify with wrong expected sha ok")
		}
		// A hand-edited manifest cannot weaken the binding.
		weak := Manifest{SHA: "66c6ff74", Files: m.Files}
		if err := weak.verify(dir, ""); err == nil {
			t.Fatal("verify of short-sha manifest ok")
		}
		empty := Manifest{SHA: testSHA}
		if err := empty.verify(dir, ""); err == nil {
			t.Fatal("verify of empty manifest ok")
		}
	})

	t.Run("create refuses empty and duplicate file sets", func(t *testing.T) {
		dir := t.TempDir()
		a := writeFile(t, dir, "oriond", "a")
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		b := writeFile(t, sub, "oriond", "b")
		if _, err := createManifest(testSHA, nil); err == nil {
			t.Fatal("create with no files ok")
		}
		if _, err := createManifest(testSHA, []string{a, b}); err == nil {
			t.Fatal("create with duplicate basenames ok")
		}
		if _, err := createManifest(testSHA, []string{filepath.Join(dir, "nope")}); err == nil {
			t.Fatal("create with missing file ok")
		}
	})

	t.Run("verify refuses weakened entry names", func(t *testing.T) {
		// depname723: create only emits unique base names, but
		// verify trusted a hand-edited manifest's names, so an
		// entry like ../oriond.prev-x digested bytes OUTSIDE
		// -dir and verified green while the deployed pair in
		// -dir was absent; duplicates verified too.
		dir := t.TempDir()
		deploy := filepath.Join(dir, "bin")
		if err := os.Mkdir(deploy, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := writeFile(t, dir, "oriond.prev-x", "daemon-bytes")
		sub := filepath.Join(deploy, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, sub, "oriond.prev-x", "daemon-bytes")
		base, err := createManifest(testSHA, []string{outside})
		if err != nil {
			t.Fatal(err)
		}
		entry := base.Files[0]
		for _, name := range []string{"../oriond.prev-x", "sub/oriond.prev-x", "", ".", ".."} {
			weak := Manifest{SHA: testSHA, Files: []FileEntry{{Name: name, Size: entry.Size, SHA256: entry.SHA256}}}
			if err := weak.verify(deploy, testSHA); err == nil {
				t.Fatalf("verify of entry name %q ok, want refusal", name)
			}
		}
		writeFile(t, deploy, "oriond.prev-x", "daemon-bytes")
		dup := Manifest{SHA: testSHA, Files: []FileEntry{entry, entry}}
		if err := dup.verify(deploy, testSHA); err == nil {
			t.Fatal("verify of duplicate entries ok, want refusal")
		}
		// The honest manifest still verifies.
		if err := base.verify(deploy, testSHA); err != nil {
			t.Fatalf("verify honest manifest: %v", err)
		}
	})

	t.Run("symlink entries never digest outside bytes", func(t *testing.T) {
		// depsym726: depname723 refused weakened entry names,
		// but an entry inside -dir could still be a symlink to
		// bytes outside -dir; digestFile's bare os.Open followed
		// it, so verify went green while the deployed pair in
		// -dir was absent as regular files, and create bound
		// the target's bytes under the link's name.
		dir := t.TempDir()
		deploy := filepath.Join(dir, "bin")
		if err := os.Mkdir(deploy, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := writeFile(t, dir, "oriond.prev-x", "daemon-bytes")
		base, err := createManifest(testSHA, []string{outside})
		if err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(deploy, "oriond.prev-x")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if err := base.verify(deploy, testSHA); err == nil {
			t.Fatal("verify of symlink entry ok, want refusal")
		}
		if _, err := createManifest(testSHA, []string{link}); err == nil {
			t.Fatal("create from symlink ok, want refusal")
		}
		// A directory entry is refused by type, not by a
		// read error after open.
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(link, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := base.verify(deploy, testSHA); err == nil {
			t.Fatal("verify of directory entry ok, want refusal")
		}
		// The honest regular pair still verifies.
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		writeFile(t, deploy, "oriond.prev-x", "daemon-bytes")
		if err := base.verify(deploy, testSHA); err != nil {
			t.Fatalf("verify honest manifest: %v", err)
		}
	})

	t.Run("cli create then verify, tamper exits nonzero", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		man := filepath.Join(dir, "PREV.manifest")
		var out, errb bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &out, &errb); code != 0 {
			t.Fatalf("create exit %d stderr %s", code, errb.String())
		}
		out.Reset()
		errb.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &out, &errb); code != 0 {
			t.Fatalf("verify exit %d stderr %s", code, errb.String())
		}
		if !strings.Contains(out.String(), testSHA) {
			t.Fatalf("verify output lacks sha: %q", out.String())
		}
		writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes-corrupted")
		out.Reset()
		errb.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &out, &errb); code == 0 {
			t.Fatal("verify of corrupted prev pair exited 0")
		}
		if code := run([]string{"bogus"}, &out, &errb); code != 2 {
			t.Fatalf("bogus subcommand exit %d, want 2", code)
		}
	})
}

// depout729: create digested the bound files, then wrote the
// manifest to -out with no check against that set, so -out
// naming a bound file (same path, symlink or hardlink to it)
// truncated the deployed/rollback binary and replaced it with
// manifest JSON — the manifest bound bytes that no longer
// existed and the pair it protected was destroyed by the tool.
// Create must refuse (exit 2, nothing written) and leave every
// bound file byte-identical; a distinct -out still works.
func TestCreateRefusesOutOverwritingBoundFile(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	link := filepath.Join(dir, "PREV.manifest")
	if err := os.Symlink(d, link); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(dir, "PREV2.manifest")
	if err := os.Link(c, hard); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"same path": d,
		"symlink":   link,
		"hardlink":  hard,
	} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 {
			t.Errorf("%s: create exit %d, want 2 (stderr %s)", name, code, stderr.String())
		}
		for path, want := range map[string]string{d: "daemon-bytes", c: "cli-bytes"} {
			got, err := os.ReadFile(path)
			if err != nil || string(got) != want {
				t.Errorf("%s: bound file %s = %q err %v, want %q untouched", name, path, got, err, want)
			}
		}
	}
	// A distinct -out still creates and verifies. Drop the
	// hardlink fixture first: while it exists the bound
	// file is hardlinked outside the set, which
	// depboundlink769 refuses in its own right.
	if err := os.Remove(hard); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, "PREV3.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("distinct -out create exit %d stderr %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify after distinct -out exit %d stderr %s", code, stderr.String())
	}
}

// deplink732: depout729 refuses -out only when it SameFile-
// matches a bound file, but the manifest write was a bare
// os.WriteFile, which follows symlinks: a -out link to a
// non-bound file truncated that file and replaced it with
// manifest JSON, a dangling link created its target outside
// the intended path (no regular manifest at -out), and a FIFO
// -out blocked the write open. Create must refuse non-regular
// -out (exit 2, target byte-identical, nothing created); a new
// or existing regular -out still creates/overwrites+verifies.
func TestCreateRefusesNonRegularOut(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")

	victim := writeFile(t, dir, "victim.txt", "victim-bytes")
	link := filepath.Join(dir, "PREV.manifest")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	danglingTarget := filepath.Join(dir, "elsewhere.manifest")
	dangling := filepath.Join(dir, "PREV2.manifest")
	if err := os.Symlink(danglingTarget, dangling); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "PREV3.manifest")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}

	for name, out := range map[string]string{
		"symlink to non-bound": link,
		"dangling symlink":     dangling,
		"fifo":                 fifo,
	} {
		done := make(chan int, 1)
		go func(out string) {
			var stdout, stderr bytes.Buffer
			done <- run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr)
		}(out)
		select {
		case code := <-done:
			if code != 2 {
				t.Errorf("%s: create exit %d, want 2", name, code)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: create blocked on non-regular -out", name)
		}
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != "victim-bytes" {
		t.Errorf("victim = %q err %v, want untouched", got, err)
	}
	if _, err := os.Lstat(danglingTarget); !os.IsNotExist(err) {
		t.Errorf("dangling target created (err %v), want absent", err)
	}
	for path, want := range map[string]string{d: "daemon-bytes", c: "cli-bytes"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("bound file %s = %q err %v, want %q untouched", path, got, err, want)
		}
	}
	// Existing regular -out still overwrites and verifies.
	man := writeFile(t, dir, "PREV4.manifest", "stale")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("regular -out create exit %d stderr %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify after regular -out exit %d stderr %s", code, stderr.String())
	}
}

// depread737: verify must refuse a non-regular or oversized manifest
// instead of following a symlink, blocking on a FIFO, or reading an
// unbounded file into memory. The manifest is untrusted input to the
// deploy/rollback gate; depsym726/deplink732 closed the digest and
// create-write sides, this pins the read side.
func TestVerifyRefusesNonRegularOrOversizedManifest(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("create exit %d stderr %s", code, stderr.String())
	}

	link := filepath.Join(dir, "LINK.manifest")
	if err := os.Symlink(man, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "FIFO.manifest")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	big := writeFile(t, dir, "BIG.manifest", strings.Repeat(" ", (1<<20)+1))

	for name, path := range map[string]string{
		"symlink to valid manifest": link,
		"fifo":                      fifo,
		"oversized regular":         big,
	} {
		done := make(chan int, 1)
		go func(path string) {
			var out, errb bytes.Buffer
			done <- run([]string{"verify", "-manifest", path, "-dir", dir, "-sha", testSHA}, &out, &errb)
		}(path)
		select {
		case code := <-done:
			if code != 2 {
				t.Errorf("%s: verify exit %d, want 2 (refused, not verified/failed)", name, code)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: verify blocked on manifest read", name)
		}
	}

	// The regular manifest still verifies.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("regular manifest verify exit %d stderr %s", code, stderr.String())
	}
}

// depdup739: bound files were deduped by name only, never by
// identity, so a hardlinked pair (daemon bytes under both the
// oriond and orion names) created and verified green as a
// two-file deploy truth.
func TestCreateVerifyRefuseDuplicateIdentity(t *testing.T) {
	t.Run("create refuses a hardlinked pair", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := filepath.Join(dir, "orion.prev-"+testSHA)
		if err := os.Link(d, c); err != nil {
			t.Fatal(err)
		}
		if _, err := createManifest(testSHA, []string{d, c}); err == nil ||
			!strings.Contains(err.Error(), "oriond.prev-") ||
			!strings.Contains(err.Error(), "orion.prev-") ||
			!strings.Contains(err.Error(), "same file") {
			t.Fatalf("create hardlinked pair err = %v, want refusal naming both", err)
		}
	})

	t.Run("verify refuses a pair collapsed to one inode", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond", "same-bytes")
		c := writeFile(t, dir, "orion", "same-bytes")
		m, err := createManifest(testSHA, []string{d, c})
		if err != nil {
			t.Fatal(err)
		}
		// Distinct files with identical bytes are a real pair.
		if err := m.verify(dir, testSHA); err != nil {
			t.Fatalf("verify distinct identical pair: %v", err)
		}
		if err := os.Remove(c); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(d, c); err != nil {
			t.Fatal(err)
		}
		if err := m.verify(dir, testSHA); err == nil ||
			!strings.Contains(err.Error(), "oriond") ||
			!strings.Contains(err.Error(), "same file") {
			t.Fatalf("verify collapsed pair err = %v, want refusal naming both", err)
		}
	})
}

// depzero741: nothing refused a zero-byte bound file, so a
// truncated-to-zero daemon/CLI created and verified green -
// the manifest certified the exact corruption it exists to
// catch as verified deploy truth.
func TestCreateVerifyRefuseZeroByteFile(t *testing.T) {
	t.Run("create refuses an empty bound file", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		if _, err := createManifest(testSHA, []string{d, c}); err == nil ||
			!strings.Contains(err.Error(), "oriond.prev-") ||
			!strings.Contains(err.Error(), "empty") {
			t.Fatalf("create empty bound file err = %v, want refusal naming it", err)
		}
	})

	t.Run("verify refuses a zero-size entry against an empty file", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "oriond", "")
		m := Manifest{SHA: testSHA, Files: []FileEntry{{
			Name:   "oriond",
			Size:   0,
			SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		}}}
		if err := m.verify(dir, testSHA); err == nil ||
			!strings.Contains(err.Error(), "oriond") ||
			!strings.Contains(err.Error(), "empty") {
			t.Fatalf("verify zero-size entry err = %v, want refusal naming it", err)
		}
	})

	t.Run("verify refuses a negative-size entry", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "oriond", "daemon-bytes")
		m := Manifest{SHA: testSHA, Files: []FileEntry{{
			Name:   "oriond",
			Size:   -1,
			SHA256: strings.Repeat("0", 64),
		}}}
		if err := m.verify(dir, testSHA); err == nil ||
			!strings.Contains(err.Error(), "oriond") ||
			!strings.Contains(err.Error(), "empty") {
			t.Fatalf("verify negative-size entry err = %v, want refusal naming it", err)
		}
	})
}

// depkeys744: verify parsed the untrusted manifest with a bare
// json.Unmarshal, which resolves duplicate keys last-wins and
// binds case-insensitively (the invdup742 class, residual in
// this sibling tool). A manifest whose face binds the pair at
// commit A verified green against one file at commit B: every
// depname723/depzero741/depdup739 guard ran on the overwritten
// value, never on what the manifest states first. Create emits
// each key once in exact case, so verify refuses any object —
// top level or file entry — whose keys repeat under
// case-insensitive normalization.
func TestVerifyRefusesDuplicateManifestKeys(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	m, err := createManifest(testSHA, []string{d, c})
	if err != nil {
		t.Fatal(err)
	}
	entry := func(e FileEntry) string {
		return fmt.Sprintf(`{"name":%q,"size":%d,"sha256":%q}`, e.Name, e.Size, e.SHA256)
	}
	// m.Files is sorted: orion before oriond.
	cli, daemon := entry(m.Files[0]), entry(m.Files[1])
	otherSHA := strings.Repeat("a", 40)

	cases := map[string]string{
		// Face binds the pair at otherSHA; last-wins checks
		// one file at testSHA and goes green.
		"duplicate sha and files keys": fmt.Sprintf(
			`{"sha":%q,"files":[%s,%s],"sha":%q,"files":[%s]}`,
			otherSHA, cli, daemon, testSHA, daemon),
		// Case-variant duplicate: "SHA" overwrites "sha".
		"case-variant duplicate sha key": fmt.Sprintf(
			`{"sha":%q,"SHA":%q,"files":[%s,%s]}`,
			otherSHA, testSHA, cli, daemon),
		// Duplicate key inside a file entry: the zero digest
		// on the face is overwritten by the real one.
		"duplicate key inside file entry": fmt.Sprintf(
			`{"sha":%q,"files":[%s,{"name":%q,"size":%d,"sha256":%q,"sha256":%q}]}`,
			testSHA, cli, m.Files[1].Name, m.Files[1].Size,
			strings.Repeat("0", 64), m.Files[1].SHA256),
	}
	for name, body := range cases {
		man := writeFile(t, dir, "DUP.manifest", body)
		var stdout, stderr bytes.Buffer
		code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "duplicate") {
			t.Errorf("%s: verify exit %d stderr %q, want exit 2 refusing the duplicate key",
				name, code, stderr.String())
		}
	}

	// A manifest create itself wrote still verifies.
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("create exit %d stderr %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean manifest verify exit %d stderr %s", code, stderr.String())
	}
}

// deparg747: verify silently discarded positional arguments, so
// `verify -manifest M <sha>` (or <dir>) ran with no expected-SHA
// check (or -dir .) and exited 0 "verified" for a pair never
// checked against the commit/directory the operator named.
func TestVerifyRefusesPositionalArgs(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("create exit %d stderr %s", code, stderr.String())
	}
	otherSHA := strings.Repeat("a", 40)
	for name, args := range map[string][]string{
		// Positional SHA the manifest does not bind: dropped,
		// so no expected-SHA check ran and verify went green.
		"positional sha": {"verify", "-manifest", man, "-dir", dir, otherSHA},
		// Positional dir: dropped, so -dir defaulted to "."
		// instead of the directory the operator named.
		"positional dir": {"verify", "-manifest", man, dir},
		// Even a positional that happens to match is a usage
		// error: the flag form is the only checked form.
		"positional matching sha": {"verify", "-manifest", man, "-dir", dir, "-sha", testSHA, testSHA},
	} {
		stdout.Reset()
		stderr.Reset()
		code := run(args, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "unexpected") {
			t.Errorf("%s: verify exit %d stdout %q stderr %q, want exit 2 refusing the positional argument",
				name, code, stdout.String(), stderr.String())
		}
	}
	// The flag form still verifies.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("flag-form verify exit %d stderr %s", code, stderr.String())
	}
}

// depempty749: verify treated an explicitly empty flag value as
// "not given" and silently weakened the check — `-sha ""` (unset
// EXPECTED in a deploy script) ran with no expected-SHA check and
// `-dir ""` (unset BIN_DIR) digested the pair in the current
// directory (filepath.Join("", name) == name), both exiting 0
// "verified" for a weaker question than the operator asked, the
// deparg747 class. Omitted -sha stays optional and omitted -dir
// stays "."; given-but-empty is a usage error.
func TestVerifyRefusesEmptySHAOrDirFlag(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("create exit %d stderr %s", code, stderr.String())
	}
	// cwd holds the matching pair, so pre-fix `-dir ""` verifies
	// green against cwd instead of refusing.
	t.Chdir(dir)
	for name, args := range map[string][]string{
		"empty sha": {"verify", "-manifest", man, "-dir", dir, "-sha", ""},
		"empty dir": {"verify", "-manifest", man, "-dir", "", "-sha", testSHA},
	} {
		stdout.Reset()
		stderr.Reset()
		code := run(args, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "empty") {
			t.Errorf("%s: verify exit %d stdout %q stderr %q, want exit 2 refusing the empty flag value",
				name, code, stdout.String(), stderr.String())
		}
	}
	// Omitted -sha (optional) and the full flag form still verify.
	for name, args := range map[string][]string{
		"omitted sha": {"verify", "-manifest", man, "-dir", dir},
		"full form":   {"verify", "-manifest", man, "-dir", dir, "-sha", testSHA},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Errorf("%s: verify exit %d stderr %s, want 0", name, code, stderr.String())
		}
	}
}

// depwrite752: run() discarded the error from both success-line
// writes (create "manifest ...", verify "verified ...") and
// returned 0. Deploy/rollback scripts redirect that line to
// retained evidence (runbook §1/§3/§9), so a write failure —
// ENOSPC, broken pipe, short write — left empty/truncated
// evidence while the gate exited 0 green: deploy truth claimed,
// proof never landed. The invout748 class in the sibling tool.
// A success-line write failure is an output error: exit 2,
// stderr named, never green.
type depFailingWriter struct{ err error }

func (w depFailingWriter) Write([]byte) (int, error) { return 0, w.err }

// depShortWriter accepts part of the line and reports success:
// a short write is still lost evidence.
type depShortWriter struct{}

func (depShortWriter) Write(p []byte) (int, error) { return len(p) / 2, nil }

func TestSuccessLineWriteFailureIsNeverGreen(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
	}
	if want := "manifest " + man + " sha " + testSHA + " files 2\n"; stdout.String() != want {
		t.Fatalf("clean create stdout %q, want %q", stdout.String(), want)
	}
	for name, bad := range map[string]interface{ Write([]byte) (int, error) }{
		"write error": depFailingWriter{err: syscall.ENOSPC},
		"short write": depShortWriter{},
	} {
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, bad, &stderr); code != 2 || !strings.Contains(stderr.String(), "write") {
			t.Errorf("%s verify: exit %d stderr %q, want exit 2 naming the write failure", name, code, stderr.String())
		}
		man2 := filepath.Join(dir, "NEXT.manifest")
		stderr.Reset()
		if code := run([]string{"create", "-sha", testSHA, "-out", man2, d, c}, bad, &stderr); code != 2 || !strings.Contains(stderr.String(), "write") {
			t.Errorf("%s create: exit %d stderr %q, want exit 2 naming the write failure", name, code, stderr.String())
		}
	}
	// The clean verify still verifies with its exact line.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean verify exit %d stderr %s", code, stderr.String())
	}
	if want := "verified sha " + testSHA + " files 2\n"; stdout.String() != want {
		t.Fatalf("clean verify stdout %q, want %q", stdout.String(), want)
	}
}

// depswap757: Vega deplink732 residual — the -out write
// opened with O_TRUNC and only then checked the fd, and the
// fd was never re-verified against the bound inodes, so a
// swap of -out to a hardlink of a bound file (or any regular
// victim) between the depout729/deplink732 path checks and
// the open truncated it before any refusal. Deterministic
// sibling: an -out hardlinked to a non-bound file was
// overwritten through the link, silently truncating the
// other name — the hardlink form of the symlink write
// deplink732 refuses. Create must refuse a hardlinked -out
// (exit 2, other name byte-identical); the write itself
// verifies the open fd (regular, same identity as checked,
// not a bound file, single link) before truncating. A new
// or existing single-link regular -out still creates and
// overwrites fully.
func TestCreateRefusesHardlinkedOut(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")

	victim := writeFile(t, dir, "victim.txt", "victim-bytes")
	hard := filepath.Join(dir, "PREV.manifest")
	if err := os.Link(victim, hard); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", hard, d, c}, &stdout, &stderr); code != 2 {
		t.Errorf("hardlinked -out: create exit %d, want 2 (stderr %s)", code, stderr.String())
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != "victim-bytes" {
		t.Errorf("victim = %q err %v, want untouched", got, err)
	}
	// Existing single-link regular -out with longer stale
	// content still overwrites fully and verifies.
	man := writeFile(t, dir, "PREV2.manifest", strings.Repeat("stale-", 200))
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("regular -out create exit %d stderr %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify after regular -out exit %d stderr %s", code, stderr.String())
	}
}

// depswap757 seam: writeManifest is where a post-check swap
// lands, so pin it directly — an -out that is (by swap or
// directly) a hardlink of a bound file, a symlink to a
// victim, or a FIFO is refused with every other byte
// untouched; a new -out is created.
func TestWriteManifestVerifiesFdBeforeTruncating(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	dinfo, err := os.Stat(d)
	if err != nil {
		t.Fatal(err)
	}
	bound := []os.FileInfo{dinfo}

	hardBound := filepath.Join(dir, "PREV.manifest")
	if err := os.Link(d, hardBound); err != nil {
		t.Fatal(err)
	}
	victim := writeFile(t, dir, "victim.txt", "victim-bytes")
	link := filepath.Join(dir, "PREV2.manifest")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "PREV3.manifest")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{
		"hardlink of bound": hardBound,
		"symlink to victim": link,
		"fifo":              fifo,
	} {
		done := make(chan error, 1)
		go func(out string) { done <- writeManifest(out, []byte("manifest\n"), bound) }(out)
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: writeManifest ok, want refusal", name)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s: writeManifest blocked", name)
		}
	}
	for path, want := range map[string]string{d: "daemon-bytes", victim: "victim-bytes"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q err %v, want %q untouched", path, got, err, want)
		}
	}
	man := filepath.Join(dir, "PREV4.manifest")
	if err := writeManifest(man, []byte("manifest\n"), bound); err != nil {
		t.Fatalf("new -out writeManifest: %v", err)
	}
	if got, err := os.ReadFile(man); err != nil || string(got) != "manifest\n" {
		t.Errorf("new manifest = %q err %v", got, err)
	}
}

// depfield761: verify decoded the untrusted manifest with bare
// json.Unmarshal after the depkeys744 duplicate walk, and
// Unmarshal ignores unknown fields and binds keys
// case-insensitively. A hand-written manifest whose face carries
// binding claims create never emits — a second file list under
// "files2", an entry "path" pointing elsewhere, case-variant
// "SHA"/"Name" keys — verified exit 0 while those face claims
// were never checked: the depkeys744 face-vs-checked divergence,
// unknown-field half.
func TestVerifyRefusesUnknownManifestKeys(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	m, err := createManifest(testSHA, []string{d, c})
	if err != nil {
		t.Fatal(err)
	}
	entry := func(e FileEntry) string {
		return fmt.Sprintf(`{"name":%q,"size":%d,"sha256":%q}`, e.Name, e.Size, e.SHA256)
	}
	cli, daemon := entry(m.Files[0]), entry(m.Files[1])
	otherSHA := strings.Repeat("a", 40)

	cases := map[string]string{
		// Face binds a second pair at otherSHA under a key
		// create never emits; only sha/files are checked.
		"unknown top-level files2 key": fmt.Sprintf(
			`{"sha":%q,"files":[%s,%s],"files2":[%s],"commit":%q}`,
			testSHA, cli, daemon, daemon, otherSHA),
		// Case-variant single keys bind through Unmarshal's
		// case-insensitive matching, not the create form.
		"case-variant top-level keys": fmt.Sprintf(
			`{"SHA":%q,"Files":[%s,%s]}`, testSHA, cli, daemon),
		// Entry face claims a path outside -dir; the name
		// is what gets digested.
		"unknown entry path key": fmt.Sprintf(
			`{"sha":%q,"files":[%s,{"name":%q,"size":%d,"sha256":%q,"path":"/etc/passwd"}]}`,
			testSHA, cli, m.Files[1].Name, m.Files[1].Size, m.Files[1].SHA256),
		"case-variant entry keys": fmt.Sprintf(
			`{"sha":%q,"files":[%s,{"Name":%q,"Size":%d,"SHA256":%q}]}`,
			testSHA, cli, m.Files[1].Name, m.Files[1].Size, m.Files[1].SHA256),
	}
	for name, body := range cases {
		man := writeFile(t, dir, "FIELD.manifest", body)
		var stdout, stderr bytes.Buffer
		code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "key") {
			t.Errorf("%s: verify exit %d stdout %q stderr %q, want exit 2 refusing the unknown key",
				name, code, stdout.String(), stderr.String())
		}
	}

	// A manifest create itself wrote still verifies.
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("create exit %d stderr %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean manifest verify exit %d stderr %s", code, stderr.String())
	}
}

// depdupflag766: plain string flags resolve a repeat
// last-wins silently (Go flag package), so the face of the
// command and the checked question diverge — the depkeys744
// duplicate-key class at the CLI layer, sibling of
// deparg747/depempty749. `verify -dir /nonexistent -dir .
// -sha OTHER -sha RIGHT` verified "." against RIGHT only,
// exit 0; `create -sha OTHER -sha RIGHT -out A -out B`
// bound RIGHT, wrote only B, and left a stale A standing as
// apparent evidence. Every flag may be given at most once,
// in any form; a repeat is exit 2 naming the flag, refused
// before anything is read, digested or written.
func TestDuplicateFlagsAreNeverGreen(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("create exit %d stderr %s", code, stderr.String())
	}
	otherSHA := strings.Repeat("a", 40)
	for name, args := range map[string][]string{
		// First -sha never checked: pre-fix verified green
		// against the second.
		"verify duplicate sha": {"verify", "-manifest", man, "-dir", dir, "-sha", otherSHA, "-sha", testSHA},
		// First -dir never checked: pre-fix verified green
		// against the second.
		"verify duplicate dir": {"verify", "-manifest", man, "-dir", filepath.Join(dir, "absent"), "-dir", dir, "-sha", testSHA},
		// First -manifest never read: pre-fix verified green
		// against the second.
		"verify duplicate manifest": {"verify", "-manifest", filepath.Join(dir, "absent.manifest"), "-manifest", man, "-dir", dir, "-sha", testSHA},
		// The =-form and --form are the same flag.
		"verify duplicate sha forms": {"verify", "-manifest", man, "-dir", dir, "-sha=" + otherSHA, "--sha", testSHA},
	} {
		stdout.Reset()
		stderr.Reset()
		code := run(args, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "duplicate") {
			t.Errorf("%s: verify exit %d stdout %q stderr %q, want exit 2 refusing the duplicate flag",
				name, code, stdout.String(), stderr.String())
		}
	}
	// Create repeats refuse before writing anything: neither
	// -out name may appear.
	outA := filepath.Join(dir, "A.manifest")
	outB := filepath.Join(dir, "B.manifest")
	for name, args := range map[string][]string{
		"create duplicate sha": {"create", "-sha", otherSHA, "-sha", testSHA, "-out", outA, d, c},
		"create duplicate out": {"create", "-sha", testSHA, "-out", outA, "-out", outB, d, c},
	} {
		stdout.Reset()
		stderr.Reset()
		code := run(args, &stdout, &stderr)
		if code != 2 || !strings.Contains(stderr.String(), "duplicate") {
			t.Errorf("%s: create exit %d stdout %q stderr %q, want exit 2 refusing the duplicate flag",
				name, code, stdout.String(), stderr.String())
		}
	}
	for _, p := range []string{outA, outB} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s exists after refused create (err %v); nothing may be written", p, err)
		}
	}
	// Single-occurrence forms still create and verify,
	// including -flag=value.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"create", "-sha=" + testSHA, "-out=" + outA, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("single-flag create exit %d stderr %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest=" + outA, "-dir=" + dir, "-sha=" + testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("single-flag verify exit %d stderr %s", code, stderr.String())
	}
}

// depboundlink769: depdup739 refused two bound entries
// collapsing to one inode and depswap757 refused an -out
// with link count > 1, but a bound file hardlinked to a
// name OUTSIDE the bound set (e.g. oriond.prev-<sha>
// linked to the live oriond) still created and verified
// green: replacing or truncating the outside name
// replaces the rollback binary too, and the manifest
// certified an inode the pair does not exclusively own.
// The first subcase is the red-style probe for the Vega
// depout729 residual (-out symlink to an unrelated file):
// already closed on main by deplink732/depswap757, it
// must stay refused with the victim byte-identical.
func TestCreateVerifyRefuseBoundFileHardlinkedOutsideSet(t *testing.T) {
	t.Run("probe: -out symlink to unrelated file stays refused", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		victim := writeFile(t, dir, "victim.txt", "victim-bytes")
		out := filepath.Join(dir, "PREV.manifest")
		if err := os.Symlink(victim, out); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 {
			t.Fatalf("symlink-to-unrelated -out exit %d, want 2 (stderr %s)", code, stderr.String())
		}
		if b, err := os.ReadFile(victim); err != nil || string(b) != "victim-bytes" {
			t.Fatalf("victim = %q err %v, want untouched victim-bytes", b, err)
		}
	})

	t.Run("create refuses bound file hardlinked outside the set", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		outside := filepath.Join(dir, "oriond")
		if err := os.Link(d, outside); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, "PREV.manifest")
		var stdout, stderr bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 {
			t.Fatalf("create hardlinked-bound exit %d, want 2 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "hardlink") {
			t.Fatalf("stderr %q does not name the hardlink refusal", stderr.String())
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatalf("manifest exists after refused create (err %v); nothing may be written", err)
		}
		if b, err := os.ReadFile(d); err != nil || string(b) != "daemon-bytes" {
			t.Fatalf("bound file = %q err %v, want untouched daemon-bytes", b, err)
		}
	})

	t.Run("verify refuses pair member hardlinked outside after create", func(t *testing.T) {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		out := filepath.Join(dir, "PREV.manifest")
		var stdout, stderr bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 0 {
			t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
		}
		outside := filepath.Join(dir, "oriond")
		if err := os.Link(d, outside); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", out, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 1 {
			t.Fatalf("verify hardlinked-bound exit %d, want 1 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "hardlink") {
			t.Fatalf("stderr %q does not name the hardlink refusal", stderr.String())
		}
		// Removing the outside name restores the single-link
		// pair: verify is green again, so only the extra
		// link was refused, not the pair itself.
		if err := os.Remove(outside); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", out, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
			t.Fatalf("verify single-link pair exit %d stderr %s", code, stderr.String())
		}
	})
}

// depmanlink773: the Vega depread737 residual — verify bound
// the manifest's bytes and the pair's digests, but not the
// manifest inode's exclusive ownership or the -dir identity.
// One inode serving as both PREV.manifest and
// DEPLOYED.manifest verified green (updating either name
// rewrites the rollback truth), and a -dir naming a symlink
// digested the pair outside the named directory, exit 0.
// Create already refuses a hardlinked -out (depswap757) and
// a bound file hardlinked outside the set
// (depboundlink769); verify now refuses the same shapes on
// its inputs.
func TestVerifyRefusesHardlinkedManifestOrSymlinkedDir(t *testing.T) {
	setup := func(t *testing.T) (dir, man string) {
		t.Helper()
		dir = t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		man = filepath.Join(dir, "PREV.manifest")
		var stdout, stderr bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
			t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
		}
		return dir, man
	}

	t.Run("verify refuses a hardlinked manifest", func(t *testing.T) {
		dir, man := setup(t)
		other := filepath.Join(dir, "DEPLOYED.manifest")
		if err := os.Link(man, other); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{man, other} {
			var stdout, stderr bytes.Buffer
			if code := run([]string{"verify", "-manifest", path, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 2 {
				t.Fatalf("verify hardlinked manifest %s exit %d, want 2 (stdout %s stderr %s)", path, code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), "hardlink") {
				t.Fatalf("stderr %q does not name the hardlink refusal", stderr.String())
			}
		}
		// Removing the second name restores the single-link
		// manifest: verify is green again, so only the extra
		// link was refused, not the manifest itself.
		if err := os.Remove(other); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
			t.Fatalf("verify single-link manifest exit %d stderr %s", code, stderr.String())
		}
	})

	t.Run("verify refuses a symlinked dir", func(t *testing.T) {
		dir, man := setup(t)
		link := filepath.Join(t.TempDir(), "bindir")
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if code := run([]string{"verify", "-manifest", man, "-dir", link, "-sha", testSHA}, &stdout, &stderr); code != 1 {
			t.Fatalf("verify symlinked dir exit %d, want 1 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "symlink") {
			t.Fatalf("stderr %q does not name the symlink refusal", stderr.String())
		}
		// The real directory still verifies green.
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
			t.Fatalf("verify real dir exit %d stderr %s", code, stderr.String())
		}
	})
}

// depparlink775: depmanlink773 refuses a symlinked -dir and
// invevlink774 refuses a symlinked immediate parent for
// testinventory events, but deploymanifest bound only the
// final component of its own paths — a symlinked immediate
// parent directory retargeted which manifest verify reads,
// where create writes deploy truth, and which pair create
// digests, all exit 0. The immediate parent of the
// -manifest, the -out and every bound file must be the real
// directory; ancestors above it stay unrefused, the
// final-component limit every prior leg carries.
func TestSymlinkedParentDirIsNeverGreen(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
	}
	// Control: real parents verify green.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify real parents exit %d stderr %s", code, stderr.String())
	}

	link := filepath.Join(t.TempDir(), "linkdir")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}

	// Verify through a symlinked manifest parent is refused.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", filepath.Join(link, "PREV.manifest"), "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 2 {
		t.Errorf("verify symlinked manifest parent exit %d, want 2 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
	} else if !strings.Contains(stderr.String(), "symlink") {
		t.Errorf("stderr %q does not name the symlink refusal", stderr.String())
	}

	// Create writing through a symlinked -out parent is
	// refused and creates nothing in the link target.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"create", "-sha", testSHA, "-out", filepath.Join(link, "NEW.manifest"), d, c}, &stdout, &stderr); code != 2 {
		t.Errorf("create symlinked out parent exit %d, want 2 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
	} else if !strings.Contains(stderr.String(), "symlink") {
		t.Errorf("stderr %q does not name the symlink refusal", stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(dir, "NEW.manifest")); !os.IsNotExist(err) {
		t.Errorf("NEW.manifest exists in link target after refused create (err %v)", err)
	}

	// Create digesting bound files through a symlinked
	// parent is refused.
	stdout.Reset()
	stderr.Reset()
	out := filepath.Join(dir, "BOUND.manifest")
	if code := run([]string{"create", "-sha", testSHA, "-out", out, filepath.Join(link, "oriond.prev-"+testSHA), filepath.Join(link, "orion.prev-"+testSHA)}, &stdout, &stderr); code != 2 {
		t.Errorf("create symlinked bound parent exit %d, want 2 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
	} else if !strings.Contains(stderr.String(), "symlink") {
		t.Errorf("stderr %q does not name the symlink refusal", stderr.String())
	}
}

// depexec777: the bound pair is binaries (oriond + orion);
// depzero741 refuses a zero-byte member as never deployable,
// but a member that lost its owner-execute bit (cp without
// -p, archive extraction) created and verified green —
// deploy/rollback truth for bytes nobody can execute.
func TestNonExecutableBoundFileIsNeverGreen(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
	}
	// Control: executable pair verifies green.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify executable pair exit %d stderr %s", code, stderr.String())
	}

	// Verify refuses once a member loses owner-execute,
	// even though size and digest still match.
	if err := os.Chmod(d, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code == 0 {
		t.Errorf("verify non-executable pair exit 0, want refusal (stdout %s)", stdout.String())
	} else if !strings.Contains(stderr.String(), "executable") {
		t.Errorf("stderr %q does not name the executable refusal", stderr.String())
	}

	// Create refuses to bind a non-executable pair and
	// writes no manifest.
	out := filepath.Join(dir, "NEW.manifest")
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 {
		t.Errorf("create non-executable pair exit %d, want 2 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
	} else if !strings.Contains(stderr.String(), "executable") {
		t.Errorf("stderr %q does not name the executable refusal", stderr.String())
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Errorf("NEW.manifest exists after refused create (err %v)", err)
	}
}

// depperm781: a bound pair member that is world-writable
// or carries setuid/setgid is never deploy truth — any
// local user could overwrite the certified bytes in place
// between verify and exec/rollback, and a setuid member
// executes with the owner's privileges, a shape create
// never certified (depexec777 class, one attribute over).
func TestUnsafeModeBoundFileIsNeverGreen(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
	}
	// Control: 0755 pair verifies green.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify clean pair exit %d stderr %s", code, stderr.String())
	}

	for _, tc := range []struct {
		name string
		mode os.FileMode
		want string
	}{
		{"world-writable", 0o777, "world-writable"},
		{"setuid", os.ModeSetuid | 0o755, "setuid"},
		{"setgid", os.ModeSetgid | 0o755, "setgid"},
	} {
		if err := os.Chmod(d, tc.mode); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code == 0 {
			t.Errorf("verify %s pair exit 0, want refusal (stdout %s)", tc.name, stdout.String())
		} else if !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("verify %s stderr %q does not name the %s refusal", tc.name, stderr.String(), tc.want)
		}
		// Create refuses to bind it and writes no manifest.
		out := filepath.Join(dir, "NEW-"+tc.name+".manifest")
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 {
			t.Errorf("create %s pair exit %d, want 2 (stdout %s stderr %s)", tc.name, code, stdout.String(), stderr.String())
		} else if !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("create %s stderr %q does not name the %s refusal", tc.name, stderr.String(), tc.want)
		}
		if _, err := os.Lstat(out); !os.IsNotExist(err) {
			t.Errorf("NEW-%s.manifest exists after refused create (err %v)", tc.name, err)
		}
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Control again: restored 0755 pair verifies green.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify restored pair exit %d stderr %s", code, stderr.String())
	}
}

// depmanperm783: the manifest inode itself must stay
// owner-controlled, like the bound pair (depperm781). A
// world-writable manifest verified green while any local
// user could rewrite deploy truth in place, and create
// into a pre-existing world-writable -out manufactured
// that state; setuid/setgid is the same shape.
func TestUnsafeModeManifestIsNeverGreen(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
	}
	// Controls: 0644 and group-writable 0664 verify green.
	for _, mode := range []os.FileMode{0o644, 0o664} {
		if err := os.Chmod(man, mode); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
			t.Fatalf("verify manifest mode %o exit %d stderr %s", mode, code, stderr.String())
		}
	}
	for _, tc := range []struct {
		name string
		mode os.FileMode
		want string
	}{
		{"world-writable", 0o666, "world-writable"},
		{"setuid", os.ModeSetuid | 0o644, "setuid"},
		{"setgid", os.ModeSetgid | 0o644, "setgid"},
	} {
		if err := os.Chmod(man, tc.mode); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code == 0 {
			t.Errorf("verify %s manifest exit 0, want refusal (stdout %s)", tc.name, stdout.String())
		} else if !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("verify %s stderr %q does not name the %s refusal", tc.name, stderr.String(), tc.want)
		}
		// Create into a pre-existing unsafe -out refuses
		// and leaves its bytes untouched.
		out := filepath.Join(dir, "NEW-"+tc.name+".manifest")
		if err := os.WriteFile(out, []byte("victim-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(out, tc.mode); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 {
			t.Errorf("create into %s -out exit %d, want 2 (stdout %s stderr %s)", tc.name, code, stdout.String(), stderr.String())
		} else if !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("create %s stderr %q does not name the %s refusal", tc.name, stderr.String(), tc.want)
		}
		if data, err := os.ReadFile(out); err != nil || string(data) != "victim-bytes" {
			t.Errorf("%s -out bytes = %q err %v, want untouched victim-bytes", tc.name, data, err)
		}
		if err := os.Chmod(man, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Control again: restored 0644 manifest verifies green.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify restored manifest exit %d stderr %s", code, stderr.String())
	}
}

// depparperm787: the immediate parent directory's mode is
// bound too, like the bound pair (depperm781), the manifest
// inode (depmanperm783) and the parent symlink identity
// (depparlink775). A world-writable non-sticky parent lets
// any local user unlink/rename-replace the bound binary,
// manifest or -out by name between create/verify and
// exec/rollback, bypassing every inode mode check;
// invparperm784 mirror. Sticky world-writable (1777, the
// /tmp shape) and group-writable parents stay allowed.
func TestWorldWritableParentDirIsNeverGreen(t *testing.T) {
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("clean create exit %d stderr %s", code, stderr.String())
	}
	// Controls: group-writable 0775 and sticky
	// world-writable 1777 parents verify green.
	for _, mode := range []os.FileMode{0o775, os.ModeSticky | 0o777} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
			t.Fatalf("verify parent mode %v exit %d stderr %s", mode, code, stderr.String())
		}
	}
	// World-writable non-sticky parent: verify and create
	// both refuse, naming the parent refusal.
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code == 0 {
		t.Errorf("verify world-writable parent exit 0, want refusal (stdout %s)", stdout.String())
	} else if !strings.Contains(stderr.String(), "world-writable without the sticky bit") {
		t.Errorf("verify stderr %q does not name the parent refusal", stderr.String())
	}
	out := filepath.Join(dir, "NEW.manifest")
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 {
		t.Errorf("create world-writable parent exit %d, want 2 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
	} else if !strings.Contains(stderr.String(), "world-writable without the sticky bit") {
		t.Errorf("create stderr %q does not name the parent refusal", stderr.String())
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		t.Errorf("NEW.manifest exists after refused create (err %v)", err)
	}
	// Control again: restored parent verifies green.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Fatalf("verify restored parent exit %d stderr %s", code, stderr.String())
	}
}

// depghost791: a bound/entry name carrying whitespace,
// invisible format/control runes or invalid UTF-8 renders
// as (or marshals to) a name that is not the real binary
// name — "oriond<U+200B>" created and verified green while
// the real oriond was absent. Create and verify both refuse.
func TestGhostNameIsNeverGreen(t *testing.T) {
	ghosts := []string{
		"oriond\u200b",     // zero-width space (Cf)
		"oriond\ufeff",     // BOM (Cf)
		"oriond\u00a0prev", // NBSP (space)
		" oriond",          // leading space
		"oriond ",          // trailing space
		"oriond\nprev",     // newline (Cc)
		"oriond\tprev",     // tab (Cc/space)
		"oriond\xffprev",   // invalid UTF-8
	}
	for _, ghost := range ghosts {
		dir := t.TempDir()
		g := writeFile(t, dir, ghost, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		if _, err := createManifest(testSHA, []string{g, c}); err == nil {
			t.Errorf("create ghost name %q: nil error, want refusal", ghost)
		} else if !strings.Contains(err.Error(), "ghost") {
			t.Errorf("create ghost name %q: error %q does not name the ghost refusal", ghost, err)
		}
		sum := sha256.Sum256([]byte("daemon-bytes"))
		m := Manifest{SHA: testSHA, Files: []FileEntry{
			{Name: ghost, Size: int64(len("daemon-bytes")), SHA256: hex.EncodeToString(sum[:])},
		}}
		if err := m.verify(dir, testSHA); err == nil {
			t.Errorf("verify ghost entry %q: nil error, want refusal", ghost)
		} else if !strings.Contains(err.Error(), "ghost") {
			t.Errorf("verify ghost entry %q: error %q does not name the ghost refusal", ghost, err)
		}
	}
	// CLI surface: refused create exits 2 and writes nothing.
	dir := t.TempDir()
	g := writeFile(t, dir, "oriond\u200b", "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, g, c}, &stdout, &stderr); code != 2 {
		t.Errorf("create ghost exit %d, want 2 (stdout %s stderr %s)", code, stdout.String(), stderr.String())
	}
	if _, err := os.Lstat(man); !os.IsNotExist(err) {
		t.Errorf("manifest exists after refused ghost create (err %v)", err)
	}
	// Control: the real prev-<sha> pair still creates/verifies.
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	m, err := createManifest(testSHA, []string{d, c})
	if err != nil {
		t.Fatalf("create legit pair: %v", err)
	}
	if err := m.verify(dir, testSHA); err != nil {
		t.Fatalf("verify legit pair: %v", err)
	}
}

// depinvis801: depghost791 refuses whitespace/Cf/Cc entry
// names and depempty749 refuses explicit empty verify
// -sha/-dir, but no ASCII-alphanumeric requirement existed —
// the invinvis800 class in this sibling tool. Probe on main:
// create -out $'\u200b' / '   ' / '---' wrote the manifest
// under a near-blank name exit 0, verify -manifest $'\u200b'
// verified green against it, and a bound entry named '---'
// bound punctuation-only deploy truth. Genuine provenance
// (PREV.manifest, oriond.prev-<sha>, a 40-hex sha) always
// contains an ASCII alphanumeric.
func TestInvisibleOrPunctuationOnlyProvenanceIsNeverGreen(t *testing.T) {
	// Punctuation-only bound/entry names: create and verify refuse.
	for _, name := range []string{"---", "...", "___"} {
		dir := t.TempDir()
		g := writeFile(t, dir, name, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		if _, err := createManifest(testSHA, []string{g, c}); err == nil {
			t.Errorf("create punctuation-only entry %q: nil error, want refusal", name)
		} else if !strings.Contains(err.Error(), "alphanumeric") {
			t.Errorf("create punctuation-only entry %q: error %q does not name the alphanumeric refusal", name, err)
		}
		sum := sha256.Sum256([]byte("daemon-bytes"))
		m := Manifest{SHA: testSHA, Files: []FileEntry{
			{Name: name, Size: int64(len("daemon-bytes")), SHA256: hex.EncodeToString(sum[:])},
		}}
		if err := m.verify(dir, testSHA); err == nil {
			t.Errorf("verify punctuation-only entry %q: nil error, want refusal", name)
		} else if !strings.Contains(err.Error(), "alphanumeric") {
			t.Errorf("verify punctuation-only entry %q: error %q does not name the alphanumeric refusal", name, err)
		}
	}
	// Invisible/whitespace/punctuation-only -out base name:
	// refused before writing, nothing created.
	for _, base := range []string{"\u200b", "\ufeff", "   ", "---"} {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		out := filepath.Join(dir, base)
		var stdout, stderr bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "alphanumeric") {
			t.Errorf("create -out base %q: exit %d stderr %q, want exit 2 refusing the blank-provenance name", base, code, stderr.String())
		}
		if _, err := os.Lstat(out); !os.IsNotExist(err) {
			t.Errorf("create -out base %q: file exists after refusal (err %v)", base, err)
		}
	}
	// Invisible/whitespace/punctuation-only -manifest base
	// name and explicit -sha: verify refuses as usage error
	// even when the manifest bytes themselves are genuine.
	dir := t.TempDir()
	d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(dir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Fatalf("create legit manifest exit %d stderr %s", code, stderr.String())
	}
	data, err := os.ReadFile(man)
	if err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{"\u200b", "   ", "---"} {
		ghostMan := filepath.Join(dir, base)
		if err := os.WriteFile(ghostMan, data, 0o644); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", ghostMan, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "alphanumeric") {
			t.Errorf("verify -manifest base %q: exit %d stderr %q, want exit 2 refusing the blank-provenance name", base, code, stderr.String())
		}
	}
	for _, sha := range []string{"\u200b", "   ", "---"} {
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", sha}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "alphanumeric") {
			t.Errorf("verify -sha %q: exit %d stderr %q, want exit 2 refusing the blank-provenance sha", sha, code, stderr.String())
		}
	}
	// Control: genuine names and sha still verify green.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Errorf("verify legit exit %d stderr %s, want 0", code, stderr.String())
	}
}

// deppath805: depinvis801 guards only the base name of
// -out/-manifest, but create's success line prints the full
// -out path raw, so a newline in a directory component
// forged a second success line in retained evidence, exit 0
// (probe on main fe64f0d7: -out under
// "x<LF>manifest /tmp/FAKE.manifest sha bbbb...(40) files 2<LF>z"
// printed that fake binding as its own evidence line).
// Cf/Cc/invalid-UTF-8 anywhere in the -out/-manifest/-dir
// path refuses; a plain space stays legitimate in paths.
func TestGhostPathComponentIsNeverGreen(t *testing.T) {
	ghostDirs := []string{
		"x\nmanifest /tmp/FAKE.manifest sha " + strings.Repeat("b", 40) + " files 2\nz",
		"bin\u200b",  // zero-width space (Cf) directory
		"bin\tprev",  // tab (Cc) directory
		"bin\xffbin", // invalid UTF-8 directory
	}
	for _, gd := range ghostDirs {
		dir := t.TempDir()
		d := writeFile(t, dir, "oriond.prev-"+testSHA, "daemon-bytes")
		c := writeFile(t, dir, "orion.prev-"+testSHA, "cli-bytes")
		ghostDir := filepath.Join(dir, gd)
		if err := os.MkdirAll(ghostDir, 0o755); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(ghostDir, "PREV.manifest")
		var stdout, stderr bytes.Buffer
		if code := run([]string{"create", "-sha", testSHA, "-out", out, d, c}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "ghost") {
			t.Errorf("create -out under ghost dir %q: exit %d stdout %q stderr %q, want exit 2 ghost refusal", gd, code, stdout.String(), stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("create -out under ghost dir %q: stdout %q, want no success line", gd, stdout.String())
		}
		if _, err := os.Lstat(out); !os.IsNotExist(err) {
			t.Errorf("create -out under ghost dir %q: file exists after refusal (err %v)", gd, err)
		}
		// Verify side: genuine manifest bytes under the ghost
		// directory, and the pair itself under a ghost -dir,
		// both refuse as usage errors.
		man := filepath.Join(dir, "PREV.manifest")
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
			t.Fatalf("create legit manifest exit %d stderr %s", code, stderr.String())
		}
		data, err := os.ReadFile(man)
		if err != nil {
			t.Fatal(err)
		}
		ghostMan := filepath.Join(ghostDir, "PREV.manifest")
		if err := os.WriteFile(ghostMan, data, 0o644); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", ghostMan, "-dir", dir, "-sha", testSHA}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "ghost") {
			t.Errorf("verify -manifest under ghost dir %q: exit %d stdout %q stderr %q, want exit 2 ghost refusal", gd, code, stdout.String(), stderr.String())
		}
		writeFile(t, ghostDir, "oriond.prev-"+testSHA, "daemon-bytes")
		writeFile(t, ghostDir, "orion.prev-"+testSHA, "cli-bytes")
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"verify", "-manifest", man, "-dir", ghostDir, "-sha", testSHA}, &stdout, &stderr); code != 2 || !strings.Contains(stderr.String(), "ghost") {
			t.Errorf("verify -dir ghost dir %q: exit %d stdout %q stderr %q, want exit 2 ghost refusal", gd, code, stdout.String(), stderr.String())
		}
	}
	// Control: a plain space in a directory component is a
	// legitimate path and still creates/verifies green.
	dir := t.TempDir()
	spaceDir := filepath.Join(dir, "my bin")
	if err := os.MkdirAll(spaceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	d := writeFile(t, spaceDir, "oriond.prev-"+testSHA, "daemon-bytes")
	c := writeFile(t, spaceDir, "orion.prev-"+testSHA, "cli-bytes")
	man := filepath.Join(spaceDir, "PREV.manifest")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"create", "-sha", testSHA, "-out", man, d, c}, &stdout, &stderr); code != 0 {
		t.Errorf("create space-dir exit %d stderr %s, want 0", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"verify", "-manifest", man, "-dir", spaceDir, "-sha", testSHA}, &stdout, &stderr); code != 0 {
		t.Errorf("verify space-dir exit %d stderr %s, want 0", code, stderr.String())
	}
}
