// install_ldprov813_test.go — P0 (instldprov813, makeldprov812
// install.sh-mirror residual): install.sh captured COMMIT,
// BUILD_DATE and TAG_VERSION from git/date without validation and
// interpolated them into the -ldflags string. A wrapper git/date
// exiting 0 with garbage or space-bearing output injected extra
// -X flags (forged Version/Commit) and fake provenance while the
// install stayed green. Captures must be exact-shape-or-
// unknown/empty; genuine values byte-identical.
//
// instdaterange818 (cidaterange816/makedaterange817 install.sh
// mirror residual): the BUILD_DATE guard checked digit shape
// only, so a wrapper date exiting 0 with 9999-99-99T99:99:99Z
// baked an impossible timestamp into ldflags BuildDate, green.
// BUILD_DATE must also be range-valid (month 01-12, day 01-31,
// hour 00-23, minute/second 00-59) or unknown.
//
// instdatecal822 (cidatecal820 install.sh mirror residual): the
// BUILD_DATE guard was range-valid only, so a wrapper date
// exiting 0 with 2026-02-31, non-leap 2026-02-29, 2026-04-31
// or 0000-01-01 baked an impossible timestamp into ldflags
// BuildDate, green. BUILD_DATE must also be calendar-valid
// (year >= 1, 30-day months, Feb leap rule 4/100/400) or
// unknown; genuine/boundary dates byte-identical.
package orion_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallLdflagsProvenanceExactShape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	cases := []struct {
		name, commit, describe, date string
		want, notWant                []string
	}{
		{
			name:     "forged captures rejected",
			commit:   "deadbeef -X github.com/irfan/orion/internal/version.Version=9.9.9-forged",
			describe: "v1.2.3 -X github.com/irfan/orion/internal/version.Commit=forged",
			date:     "not-a-date",
			want: []string{
				"version.Commit=unknown",
				"version.BuildDate=unknown",
			},
			notWant: []string{"Commit=forged", "9.9.9-forged", "not-a-date", "version.Version="},
		},
		{
			name:     "impossible timestamp rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "9999-99-99T99:99:99Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"9999-99-99T99:99:99Z"},
		},
		{
			name:     "month out of range rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-13-01T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-13-01T00:00:00Z"},
		},
		{
			name:     "zero month and day rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-00-00T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-00-00T00:00:00Z"},
		},
		{
			name:     "day out of range rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-01-32T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-01-32T00:00:00Z"},
		},
		{
			name:     "hour out of range rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-01-01T24:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-01-01T24:00:00Z"},
		},
		{
			name:     "minute and second out of range rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-01-01T00:60:60Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-01-01T00:60:60Z"},
		},
		{
			name:     "february 31 rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-02-31T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-02-31T00:00:00Z"},
		},
		{
			name:     "february 30 in leap year rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2024-02-30T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2024-02-30T00:00:00Z"},
		},
		{
			name:     "february 29 in non-leap year rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-02-29T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-02-29T00:00:00Z"},
		},
		{
			name:     "february 29 in century non-leap year rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "1900-02-29T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"1900-02-29T00:00:00Z"},
		},
		{
			name:     "april 31 rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-04-31T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-04-31T00:00:00Z"},
		},
		{
			name:     "june 31 rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-06-31T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-06-31T00:00:00Z"},
		},
		{
			name:     "september 31 rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-09-31T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-09-31T00:00:00Z"},
		},
		{
			name:     "november 31 rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-11-31T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"2026-11-31T00:00:00Z"},
		},
		{
			name:     "year zero rejected",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "0000-01-01T00:00:00Z",
			want:     []string{"version.BuildDate=unknown"},
			notWant:  []string{"0000-01-01T00:00:00Z"},
		},
		{
			name:     "february 29 in leap year preserved",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2024-02-29T00:00:00Z",
			want:     []string{"version.BuildDate=2024-02-29T00:00:00Z"},
		},
		{
			name:     "february 29 in quadricentennial leap year preserved",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2000-02-29T00:00:00Z",
			want:     []string{"version.BuildDate=2000-02-29T00:00:00Z"},
		},
		{
			name:     "february 28 in non-leap year preserved",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-02-28T00:00:00Z",
			want:     []string{"version.BuildDate=2026-02-28T00:00:00Z"},
		},
		{
			name:     "april 30 preserved",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-04-30T00:00:00Z",
			want:     []string{"version.BuildDate=2026-04-30T00:00:00Z"},
		},
		{
			name:     "year one preserved",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "0001-01-01T00:00:00Z",
			want:     []string{"version.BuildDate=0001-01-01T00:00:00Z"},
		},
		{
			name:     "boundary timestamp preserved",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-12-31T23:59:59Z",
			want:     []string{"version.BuildDate=2026-12-31T23:59:59Z"},
		},
		{
			name:     "genuine captures preserved",
			commit:   "abc1234",
			describe: "v0.2.0-rc25",
			date:     "2026-12-22T04:12:39Z",
			want: []string{
				"version.Commit=abc1234",
				"version.BuildDate=2026-12-22T04:12:39Z",
				"version.Version=0.2.0-rc25",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "go.log")
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' '"+tc.commit+"';; *describe*) printf '%s\\n' '"+tc.describe+"';; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '"+tc.date+"'\n")
			write("go", installStubGoScript(log))
			cmd := exec.Command("bash", filepath.Join(root, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = root
			cmd.Env = append(os.Environ(),
				"HOME="+filepath.Join(dir, "home"),
				"PATH="+stub+":/usr/bin:/bin",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh failed: %v\n%s", err, out)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("read go log: %v\n%s", err, out)
			}
			for _, w := range tc.want {
				if !strings.Contains(string(got), w) {
					t.Errorf("ldflags missing %q\ngo log: %s", w, got)
				}
			}
			for _, nw := range tc.notWant {
				if strings.Contains(string(got), nw) {
					t.Errorf("ldflags must not contain %q\ngo log: %s", nw, got)
				}
			}
		})
	}
}

// P0 (instverdef825, makeverdef824 install.sh mirror residual):
// the install.sh "building orion ... (version ...)" echo fallback
// captured the source default with an unvalidated greedy sed —
// LAST quoted string on the `var Version` line, no shape check,
// no single-line pin — so valid Go
// `var Version = "0.2.0-rc25" // pinned "not-a-version"` made the
// install log publish `version not-a-version` green while the
// binary reports 0.2.0-rc25 (probe-verified on main 2d959bcc).
// The display version now extracts the first quoted string and
// is exact-shape-or-unknown (single-line pinned, makeverdef824
// pattern); genuine default byte-identical. Residual:
// shape-valid wrong default in version.go itself.
func TestInstallVersionDefaultGuardExactShape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	for _, tc := range []struct {
		name, versionGo, want string
	}{
		{"genuine default", "package version\n\nvar Version = \"0.2.0-rc25\"\n", "0.2.0-rc25"},
		{"genuine plain default", "package version\n\nvar Version = \"1.2.3\"\n", "1.2.3"},
		{"trailing quoted comment", "package version\n\nvar Version = \"0.2.0-rc25\" // pinned \"not-a-version\"\n", "0.2.0-rc25"},
		{"trailing quoted semver comment", "package version\n\nvar Version = \"0.2.0-rc25\" // was \"9.9.9\"\n", "0.2.0-rc25"},
		{"junk default", "package version\n\nvar Version = \"not-a-version\"\n", "unknown"},
		{"partial default", "package version\n\nvar Version = \"1.2\"\n", "unknown"},
		{"space default", "package version\n\nvar Version = \"0.2.0 rc25\"\n", "unknown"},
		{"multiline default", "package version\n\nvar Version = \"0.2.0-rc25\"\nvar Version = \"9.9.9-evil\"\n", "unknown"},
		{"no var line", "package version\n", "unknown"},
		{"unquoted default", "package version\n\nvar Version = dev\n", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tree := filepath.Join(dir, "tree")
			for _, d := range []string{"cmd/orion", "internal/version", "internal/sandbox/cmd/launcher"} {
				if err := os.MkdirAll(filepath.Join(tree, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(tree, "install.sh"), raw, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "internal/version/version.go"), []byte(tc.versionGo), 0o644); err != nil {
				t.Fatal(err)
			}
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) echo abc1234;; *describe*) exit 1;; esac\nexit 0\n")
			write("date", "#!/bin/sh\necho 2026-12-22T04:12:39Z\n")
			write("go", installStubGoScript(""))
			cmd := exec.Command("bash", filepath.Join(tree, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = tree
			cmd.Env = append(os.Environ(), "HOME="+filepath.Join(dir, "home"), "PATH="+stub+":/usr/bin:/bin")
			out, runErr := cmd.CombinedOutput()
			if runErr != nil {
				t.Fatalf("install.sh failed: %v\n%s", runErr, out)
			}
			if want := "(version " + tc.want + ", commit abc1234,"; !strings.Contains(string(out), want) {
				t.Errorf("install output lacks %q, fake default version published green (P0 instverdef825)\n%s", want, out)
			}
		})
	}
}

// installStubGoScript is a stub `go` for the install.sh tests
// above: it records its arguments (when log is non-empty) and
// writes a fake binary whose `version` line is derived from the
// -ldflags it received (Version/Commit/BuildDate), falling back
// to the source default in internal/version/version.go — the
// same provenance a genuine build reports, which the
// instsanver827 sanity check below binds. (The stub used to
// print nothing on `version`, which that check must reject.)
func installStubGoScript(log string) string {
	logLine := ""
	if log != "" {
		logLine = "echo \"$*\" >> \"" + log + "\"\n"
	}
	return "#!/bin/sh\n" + logLine + `ld=""; out=""; pkg=""
while [ $# -gt 0 ]; do case "$1" in -ldflags) shift; ld="$1";; -o) shift; out="$1";; ./cmd/*|./internal/*) pkg="$1";; esac; shift; done
ver=$(printf '%s' "$ld" | sed -n 's/.*version\.Version=\([^ ]*\).*/\1/p')
[ -n "$ver" ] || ver=$(sed -n 's/^var Version = "\([^"]*\)".*/\1/p' internal/version/version.go 2>/dev/null | head -n 1)
[ -n "$ver" ] || ver=0.2.0-rc25
commit=$(printf '%s' "$ld" | sed -n 's/.*version\.Commit=\([^ ]*\).*/\1/p')
bdate=$(printf '%s' "$ld" | sed -n 's/.*version\.BuildDate=\([^ ]*\).*/\1/p')
case "$pkg" in *launcher) prog=orion-seccomp;; *oriond) prog=oriond;; *) prog=orion;; esac
line="$prog $ver"
[ -n "$commit" ] && [ "$commit" != unknown ] && line="$line commit $commit"
[ -n "$bdate" ] && [ "$bdate" != unknown ] && line="$line built $bdate"
printf '#!/bin/sh\nif [ "$1" = version ]; then echo "%s (go)"; fi\nexit 0\n' "$line" > "$out"
chmod +x "$out"
exit 0
`
}

// P0 (instsanver827, makeverstat772 deploy-side mirror
// residual): the install.sh sanity check ran
// `"$BIN_DIR/orion" version` and only its exit status mattered
// — the output was never compared against the provenance the
// script claimed in its building echo and baked via ldflags
// (DISPLAY_VERSION / COMMIT / BUILD_DATE, exact-shape guarded
// by instldprov813/instdatecal822/instverdef825). Probe on
// main d16e7a04: building echo claimed 0.2.0-rc25 / abc1234 /
// 2026-12-22T04:12:39Z, the installed binary reported
// `orion 9.9.9-fake commit deadbee built 2000-01-01T00:00:00Z`,
// and the install exited 0 with the installed list — an
// ldflags -X drift or stale pair installs green with fake
// provenance. The sanity check now captures the output, prints
// it unchanged, and dies on a nonzero status, non-single-line
// output, a wrong program/version field, or a missing
// commit/built token; each comparison is skipped only when
// the script's own value is the intentional unknown fallback
// (binary then reports the source default / vcs revision /
// no date). Genuine lines, dirty marker included, pass.
func TestInstallVersionSanityBindsProvenance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	const genuine = "orion 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go, model-agnostic, telegram + opt-in discord)"
	for _, tc := range []struct {
		name, versionLine, commit, describe, date, versionGo string
		versionExit                                          int
		wantErr                                              bool
	}{
		{name: "genuine line passes", versionLine: genuine},
		{name: "dirty marker passes", versionLine: "orion 0.2.0-rc25 commit abc1234 dirty built 2026-12-22T04:12:39Z (go)"},
		{name: "unknown commit and date skipped", versionLine: "orion 0.2.0-rc25 commit abc1234def5678 (go)", commit: "GARBAGE", describe: "FAIL", date: "GARBAGE"},
		{name: "unknown display version skipped", versionLine: "orion not-a-version commit abc1234 built 2026-12-22T04:12:39Z (go)", describe: "FAIL", versionGo: "package version\n\nvar Version = \"not-a-version\"\n"},
		{name: "wrong version dies", versionLine: "orion 9.9.9-fake commit abc1234 built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "wrong commit dies", versionLine: "orion 0.2.0-rc25 commit deadbee built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "wrong build date dies", versionLine: "orion 0.2.0-rc25 commit abc1234 built 2000-01-01T00:00:00Z (go)", wantErr: true},
		{name: "missing commit token dies", versionLine: "orion 0.2.0-rc25 built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "missing built token dies", versionLine: "orion 0.2.0-rc25 commit abc1234 (go)", wantErr: true},
		{name: "empty version output dies", versionLine: "", wantErr: true},
		{name: "multiline version output dies", versionLine: genuine + "\norion 9.9.9-fake", wantErr: true},
		{name: "wrong program field dies", versionLine: "notorion 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "nonzero version exit dies", versionLine: genuine, versionExit: 3, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commit, describe, date, versionGo := tc.commit, tc.describe, tc.date, tc.versionGo
			if commit == "" {
				commit = "abc1234"
			}
			if describe == "" {
				describe = "v0.2.0-rc25"
			}
			if date == "" {
				date = "2026-12-22T04:12:39Z"
			}
			if versionGo == "" {
				versionGo = "package version\n\nvar Version = \"0.2.0-rc25\"\n"
			}
			dir := t.TempDir()
			tree := filepath.Join(dir, "tree")
			for _, d := range []string{"cmd/orion", "internal/version", "internal/sandbox/cmd/launcher"} {
				if err := os.MkdirAll(filepath.Join(tree, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(tree, "install.sh"), raw, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "internal/version/version.go"), []byte(versionGo), 0o644); err != nil {
				t.Fatal(err)
			}
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			describeCmd := "printf '%s\\n' '" + describe + "'"
			if describe == "FAIL" {
				describeCmd = "exit 1"
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' '"+commit+"';; *describe*) "+describeCmd+";; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '"+date+"'\n")
			exit := "0"
			if tc.versionExit != 0 {
				exit = "3"
			}
			// Stub go: orion reports the case line; the seccomp
			// helper always reports a genuine line (secver831
			// binds it too — its own cases live in
			// TestInstallSeccompVersionSanityBindsProvenance).
			// Package is the last argument.
			write("go", "#!/bin/sh\nout=\"\"; pkg=\"\"\nwhile [ $# -gt 0 ]; do case \"$1\" in -o) shift; out=\"$1\";; ./cmd/*|./internal/*) pkg=\"$1\";; esac; shift; done\ncase \"$pkg\" in *launcher) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' 'orion-seccomp 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z'; fi\nexit 0\nEOS\n;; *) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' '"+tc.versionLine+"'; exit "+exit+"; fi\nexit 0\nEOS\n;; esac\nchmod +x \"$out\"\nexit 0\n")
			cmd := exec.Command("bash", filepath.Join(tree, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = tree
			cmd.Env = append(os.Environ(), "HOME="+filepath.Join(dir, "home"), "PATH="+stub+":/usr/bin:/bin")
			out, runErr := cmd.CombinedOutput()
			if tc.wantErr {
				if runErr == nil {
					t.Errorf("install.sh exited 0 with version line %q, want sanity failure (P0 instsanver827)\n%s", tc.versionLine, out)
				}
				if !strings.Contains(string(out), "version sanity") {
					t.Errorf("install.sh failure does not name the version sanity check (P0 instsanver827)\n%s", out)
				}
				if strings.Contains(string(out), "\ninstalled:") {
					t.Errorf("install.sh printed the installed list despite version sanity failure (P0 instsanver827)\n%s", out)
				}
			} else {
				if runErr != nil {
					t.Fatalf("install.sh failed: %v\n%s", runErr, out)
				}
				if !strings.Contains(string(out), tc.versionLine) {
					t.Errorf("install output lacks the version line %q\n%s", tc.versionLine, out)
				}
			}
		})
	}
}

// P0 (instdsan829, instsanver827 residual): the install.sh
// sanity check bound only `$BIN_DIR/orion version`. oriond is
// built with the same LDFLAGS and prints `oriond
// <version.String()> ...` for `version`, but nothing ran it at
// install time. Probe on main e312ed48 (stub go: orion genuine
// 0.2.0-rc25/abc1234/2026-12-22, oriond reporting `oriond
// 9.9.9-fake commit deadbee built 2000-01-01T00:00:00Z`):
// install.sh exited 0 and printed the installed list including
// oriond — a stale/mixed daemon pair installs green, and the
// daemon is the long-running poller. The same binding now runs
// for oriond (prog=oriond) whenever it was installed.
func TestInstallDaemonVersionSanityBindsProvenance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	const genuine = "oriond 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go, model-agnostic, telegram + opt-in discord)"
	for _, tc := range []struct {
		name, daemonLine string
		daemonExit       int
		wantErr          bool
	}{
		{name: "genuine daemon line passes", daemonLine: genuine},
		{name: "dirty daemon marker passes", daemonLine: "oriond 0.2.0-rc25 commit abc1234 dirty built 2026-12-22T04:12:39Z (go)"},
		{name: "wrong daemon version dies", daemonLine: "oriond 9.9.9-fake commit abc1234 built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "wrong daemon commit dies", daemonLine: "oriond 0.2.0-rc25 commit deadbee built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "wrong daemon build date dies", daemonLine: "oriond 0.2.0-rc25 commit abc1234 built 2000-01-01T00:00:00Z (go)", wantErr: true},
		{name: "empty daemon output dies", daemonLine: "", wantErr: true},
		{name: "multiline daemon output dies", daemonLine: genuine + "\noriond 9.9.9-fake", wantErr: true},
		{name: "wrong daemon program field dies", daemonLine: "notoriond 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "cli line from daemon dies", daemonLine: "orion 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "nonzero daemon version exit dies", daemonLine: genuine, daemonExit: 3, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tree := filepath.Join(dir, "tree")
			for _, d := range []string{"cmd/orion", "cmd/oriond", "internal/version", "internal/sandbox/cmd/launcher"} {
				if err := os.MkdirAll(filepath.Join(tree, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(tree, "install.sh"), raw, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "internal/version/version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' 'abc1234';; *describe*) printf '%s\\n' 'v0.2.0-rc25';; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '2026-12-22T04:12:39Z'\n")
			exit := "0"
			if tc.daemonExit != 0 {
				exit = "3"
			}
			// Stub go: orion and the seccomp helper always
			// genuine; oriond reports the case line. Package is
			// the last argument.
			write("go", "#!/bin/sh\nout=\"\"; pkg=\"\"\nwhile [ $# -gt 0 ]; do case \"$1\" in -o) shift; out=\"$1\";; ./cmd/*|./internal/*) pkg=\"$1\";; esac; shift; done\ncase \"$pkg\" in *launcher) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' 'orion-seccomp 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z'; fi\nexit 0\nEOS\n;; *oriond) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' '"+tc.daemonLine+"'; exit "+exit+"; fi\nexit 0\nEOS\n;; *) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' 'orion 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go)'; fi\nexit 0\nEOS\n;; esac\nchmod +x \"$out\"\nexit 0\n")
			cmd := exec.Command("bash", filepath.Join(tree, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = tree
			cmd.Env = append(os.Environ(), "HOME="+filepath.Join(dir, "home"), "PATH="+stub+":/usr/bin:/bin")
			out, runErr := cmd.CombinedOutput()
			if tc.wantErr {
				if runErr == nil {
					t.Errorf("install.sh exited 0 with daemon line %q, want sanity failure (P0 instdsan829)\n%s", tc.daemonLine, out)
				}
				if !strings.Contains(string(out), "version sanity") {
					t.Errorf("install.sh failure does not name the version sanity check (P0 instdsan829)\n%s", out)
				}
				if strings.Contains(string(out), "\ninstalled:") {
					t.Errorf("install.sh printed the installed list despite daemon sanity failure (P0 instdsan829)\n%s", out)
				}
			} else {
				if runErr != nil {
					t.Fatalf("install.sh failed: %v\n%s", runErr, out)
				}
				if !strings.Contains(string(out), tc.daemonLine) {
					t.Errorf("install output lacks the daemon version line %q\n%s", tc.daemonLine, out)
				}
			}
		})
	}
}

// P0 (secver831, instdsan829 residual): the install.sh sanity
// check bound orion and oriond, but orion-seccomp had no
// version command, so it stayed unbound — the helper is built
// with the same LDFLAGS and installed next to the pair, yet
// nothing ran it at install time. Probe on main 216f56d1:
// `orion-seccomp version` tried to exec a `version` binary and
// exited 127 despite ldflags baked in, so a stale/mismatched
// helper (the binary that confines code_exec/MCP and opted-in
// shell_exec) installed green. The launcher now answers the
// exact single argument `version` with one
// `orion-seccomp <version.String()>` line, and the same
// binding runs for it (prog=orion-seccomp) — its install is
// required, so the binary is always present to bind.
func TestInstallSeccompVersionSanityBindsProvenance(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	const genuine = "orion-seccomp 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z"
	for _, tc := range []struct {
		name, seccompLine string
		seccompExit       int
		wantErr           bool
	}{
		{name: "genuine seccomp line passes", seccompLine: genuine},
		{name: "dirty seccomp marker passes", seccompLine: "orion-seccomp 0.2.0-rc25 commit abc1234 dirty built 2026-12-22T04:12:39Z"},
		{name: "wrong seccomp version dies", seccompLine: "orion-seccomp 9.9.9-fake commit abc1234 built 2026-12-22T04:12:39Z", wantErr: true},
		{name: "wrong seccomp commit dies", seccompLine: "orion-seccomp 0.2.0-rc25 commit deadbee built 2026-12-22T04:12:39Z", wantErr: true},
		{name: "wrong seccomp build date dies", seccompLine: "orion-seccomp 0.2.0-rc25 commit abc1234 built 2000-01-01T00:00:00Z", wantErr: true},
		{name: "empty seccomp output dies", seccompLine: "", wantErr: true},
		{name: "multiline seccomp output dies", seccompLine: genuine + "\norion-seccomp 9.9.9-fake", wantErr: true},
		{name: "wrong seccomp program field dies", seccompLine: "notorion-seccomp 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z", wantErr: true},
		{name: "cli line from seccomp dies", seccompLine: "orion 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go)", wantErr: true},
		{name: "nonzero seccomp version exit dies", seccompLine: genuine, seccompExit: 3, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tree := filepath.Join(dir, "tree")
			for _, d := range []string{"cmd/orion", "cmd/oriond", "internal/version", "internal/sandbox/cmd/launcher"} {
				if err := os.MkdirAll(filepath.Join(tree, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(tree, "install.sh"), raw, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "go.mod"), []byte("module example.com/x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(tree, "internal/version/version.go"), []byte("package version\n\nvar Version = \"0.2.0-rc25\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' 'abc1234';; *describe*) printf '%s\\n' 'v0.2.0-rc25';; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '2026-12-22T04:12:39Z'\n")
			exit := "0"
			if tc.seccompExit != 0 {
				exit = "3"
			}
			// Stub go: orion and oriond always genuine; the
			// seccomp helper reports the case line. Package is
			// the last argument.
			write("go", "#!/bin/sh\nout=\"\"; pkg=\"\"\nwhile [ $# -gt 0 ]; do case \"$1\" in -o) shift; out=\"$1\";; ./cmd/*|./internal/*) pkg=\"$1\";; esac; shift; done\ncase \"$pkg\" in *launcher) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' '"+tc.seccompLine+"'; exit "+exit+"; fi\nexit 0\nEOS\n;; *oriond) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' 'oriond 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go)'; fi\nexit 0\nEOS\n;; *) cat > \"$out\" <<'EOS'\n#!/bin/sh\nif [ \"$1\" = version ]; then printf '%s\\n' 'orion 0.2.0-rc25 commit abc1234 built 2026-12-22T04:12:39Z (go)'; fi\nexit 0\nEOS\n;; esac\nchmod +x \"$out\"\nexit 0\n")
			cmd := exec.Command("bash", filepath.Join(tree, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = tree
			cmd.Env = append(os.Environ(), "HOME="+filepath.Join(dir, "home"), "PATH="+stub+":/usr/bin:/bin")
			out, runErr := cmd.CombinedOutput()
			if tc.wantErr {
				if runErr == nil {
					t.Errorf("install.sh exited 0 with seccomp line %q, want sanity failure (P0 secver831)\n%s", tc.seccompLine, out)
				}
				if !strings.Contains(string(out), "version sanity") {
					t.Errorf("install.sh failure does not name the version sanity check (P0 secver831)\n%s", out)
				}
				if strings.Contains(string(out), "\ninstalled:") {
					t.Errorf("install.sh printed the installed list despite seccomp sanity failure (P0 secver831)\n%s", out)
				}
			} else {
				if runErr != nil {
					t.Fatalf("install.sh failed: %v\n%s", runErr, out)
				}
				if !strings.Contains(string(out), tc.seccompLine) {
					t.Errorf("install output lacks the seccomp version line %q\n%s", tc.seccompLine, out)
				}
			}
		})
	}
}

// P0 (instgoflags835, makegoflags834 install.sh-mirror
// residual): install.sh never neutralised GOFLAGS/GOENV, so
// the environment reached every build_one go build.
// GOFLAGS=-overlay=<json> replaces source files during the
// build (probe-verified go1.27.4: claimed version stamp
// intact, overlaid code baked) and -tags/-gcflags/-mod
// reshape it the same class, while the version sanity check
// still passes green. The GOENV file is a second source:
// empty env GOFLAGS does not override GOENV GOFLAGS,
// GOENV=off + GOFLAGS= empty does. install.sh must export
// GOFLAGS empty + GOENV=off before any build, so every go
// invocation sees exactly that. Residual: CHECK_BIN seam,
// shape-valid forged stream; GOENV-reliant hosts fail
// closed red, never green.
func TestInstallGoflagsGoenvNeutralised(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	cases := []struct {
		name string
		env  []string
	}{
		{
			name: "forged GOFLAGS overlay and GOENV neutralised",
			env: []string{
				"GOFLAGS=-overlay=/tmp/evil-overlay.json -tags=live",
				"GOENV=/tmp/evil-goenv",
			},
		},
		{
			name: "forged GOFLAGS ldflags neutralised",
			env: []string{
				"GOFLAGS=-ldflags=-X=github.com/irfan/orion/internal/version.Version=9.9.9-fake",
				"GOENV=/tmp/evil-goenv",
			},
		},
		{
			name: "genuine empty environment pinned",
			env:  []string{"GOFLAGS=", "GOENV="},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "go-env.log")
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' 'abc1234';; *describe*) printf '%s\\n' 'v0.2.0-rc25';; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '2026-12-22T04:12:39Z'\n")
			// Stub go: log the GOFLAGS/GOENV it was invoked
			// with, then behave like installStubGoScript.
			body := installStubGoScript("")
			body = strings.Replace(body, "#!/bin/sh\n",
				"#!/bin/sh\necho \"GOFLAGS=[$GOFLAGS] GOENV=[$GOENV]\" >> \""+log+"\"\n", 1)
			write("go", body)
			cmd := exec.Command("bash", filepath.Join(root, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = root
			cmd.Env = append(os.Environ(),
				"HOME="+filepath.Join(dir, "home"),
				"PATH="+stub+":/usr/bin:/bin",
			)
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh failed: %v\n%s", err, out)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("read go env log: %v\n%s", err, out)
			}
			lines := strings.Split(strings.TrimSpace(string(got)), "\n")
			if len(lines) != 3 {
				t.Fatalf("go invoked %d times, want 3 builds\nlog: %s\n%s", len(lines), got, out)
			}
			for _, line := range lines {
				if line != "GOFLAGS=[] GOENV=[off]" {
					t.Errorf("go invoked with %q, want GOFLAGS=[] GOENV=[off] (P0 instgoflags835)", line)
				}
			}
		})
	}
}

// P0 (insttoolchain839, gotoolchain838 install.sh-mirror
// residual): install.sh pinned GOFLAGS/GOENV
// (instgoflags835) but never GOTOOLCHAIN/GOWORK, so the
// environment reached every build_one go build.
// GOTOOLCHAIN=<higher>+path makes the real go tool exec a
// forged PATH binary named go<version> as its toolchain
// (probe-verified go1.27.4 on 0edb5346: forged go1.27.5
// exec'd for all 3 builds, env unneutralised; install
// only went red at the version sanity check because the
// forged binary wrote nothing). GOWORK source-reshape is
// red/by-design on this zero-dependency module
// (gotoolchain838 probe) but workspace mode is unpinned
// hermeticity debt. install.sh must export
// GOTOOLCHAIN=local + GOWORK=off before any build, so
// every go invocation sees exactly that. Residual: forged
// `go` on PATH (operator seam); local go older than
// go.mod fails closed red, never green.
func TestInstallGotoolchainGoworkNeutralised(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	cases := []struct {
		name string
		env  []string
	}{
		{
			name: "forged GOTOOLCHAIN path and GOWORK neutralised",
			env: []string{
				"GOTOOLCHAIN=go1.27.5+path",
				"GOWORK=/tmp/evil-go.work",
			},
		},
		{
			name: "forged GOTOOLCHAIN auto neutralised",
			env: []string{
				"GOTOOLCHAIN=auto",
				"GOWORK=",
			},
		},
		{
			name: "genuine empty environment pinned",
			env:  []string{"GOTOOLCHAIN=", "GOWORK="},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "go-env.log")
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' 'abc1234';; *describe*) printf '%s\\n' 'v0.2.0-rc25';; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '2026-12-22T04:12:39Z'\n")
			// Stub go: log the GOTOOLCHAIN/GOWORK it was
			// invoked with, then behave like
			// installStubGoScript.
			body := installStubGoScript("")
			body = strings.Replace(body, "#!/bin/sh\n",
				"#!/bin/sh\necho \"GOTOOLCHAIN=[$GOTOOLCHAIN] GOWORK=[$GOWORK]\" >> \""+log+"\"\n", 1)
			write("go", body)
			cmd := exec.Command("bash", filepath.Join(root, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = root
			cmd.Env = append(os.Environ(),
				"HOME="+filepath.Join(dir, "home"),
				"PATH="+stub+":/usr/bin:/bin",
			)
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh failed: %v\n%s", err, out)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("read go env log: %v\n%s", err, out)
			}
			lines := strings.Split(strings.TrimSpace(string(got)), "\n")
			if len(lines) != 3 {
				t.Fatalf("go invoked %d times, want 3 builds\nlog: %s\n%s", len(lines), got, out)
			}
			for _, line := range lines {
				if line != "GOTOOLCHAIN=[local] GOWORK=[off]" {
					t.Errorf("go invoked with %q, want GOTOOLCHAIN=[local] GOWORK=[off] (P0 insttoolchain839)", line)
				}
			}
		})
	}
}

// P0 (insttarget841, maketarget840 install.sh-mirror
// residual): install.sh pinned GOFLAGS/GOENV
// (instgoflags835) and GOTOOLCHAIN/GOWORK
// (insttoolchain839) but never GOOS/GOARCH, so the
// environment reached every build_one go build.
// GOARCH=arm64 on an x86_64 host cross-builds the whole
// orion/oriond/orion-seccomp triple (maketarget840 probe:
// aarch64 pair, exec format error 126), and install.sh
// rename-installs the dead triple into BIN_DIR before
// the version sanity check dies — a working install is
// overwritten by non-executable binaries under a claimed
// host provenance. install.sh must export GOOS/GOARCH
// empty (native target; GOENV=off already pinned) before
// any build, so every go invocation sees exactly that.
// Residual: ci.yml GOOS/GOARCH mirror; direct
// cross-compile outside install.sh (operator seam).
func TestInstallGoosGoarchNeutralised(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	cases := []struct {
		name string
		env  []string
	}{
		{
			name: "forged GOOS GOARCH cross target neutralised",
			env: []string{
				"GOOS=linux",
				"GOARCH=arm64",
			},
		},
		{
			name: "forged GOOS windows neutralised",
			env: []string{
				"GOOS=windows",
				"GOARCH=amd64",
			},
		},
		{
			name: "genuine empty environment pinned",
			env:  []string{"GOOS=", "GOARCH="},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "go-env.log")
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' 'abc1234';; *describe*) printf '%s\\n' 'v0.2.0-rc25';; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '2026-12-22T07:04:00Z'\n")
			// Stub go: log the GOOS/GOARCH it was invoked
			// with, then behave like installStubGoScript.
			body := installStubGoScript("")
			body = strings.Replace(body, "#!/bin/sh\n",
				"#!/bin/sh\necho \"GOOS=[$GOOS] GOARCH=[$GOARCH]\" >> \""+log+"\"\n", 1)
			write("go", body)
			cmd := exec.Command("bash", filepath.Join(root, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = root
			cmd.Env = append(os.Environ(),
				"HOME="+filepath.Join(dir, "home"),
				"PATH="+stub+":/usr/bin:/bin",
			)
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh failed: %v\n%s", err, out)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("read go env log: %v\n%s", err, out)
			}
			lines := strings.Split(strings.TrimSpace(string(got)), "\n")
			if len(lines) != 3 {
				t.Fatalf("go invoked %d times, want 3 builds\nlog: %s\n%s", len(lines), got, out)
			}
			for _, line := range lines {
				if line != "GOOS=[] GOARCH=[]" {
					t.Errorf("go invoked with %q, want GOOS=[] GOARCH=[] (P0 insttarget841)", line)
				}
			}
		})
	}
}

// P0 (instgoroot846, makegoroot845 install.sh-mirror
// residual): install.sh pinned GOFLAGS/GOENV
// (instgoflags835), GOTOOLCHAIN/GOWORK
// (insttoolchain839) and GOOS/GOARCH (insttarget841)
// but never GOROOT, so the environment reached every
// build_one go build. Probe on main f6af74b1 (stub-go
// harness, real install.sh): GOROOT=/tmp/forged-goroot
// reached all 3 builds unneutralised, install exit 0
// green; real go1.27.4 resolves std/pkg/tool under the
// env GOROOT (forged root: cannot find GOROOT
// directory; a reshaped root = foreign std/toolchain)
// while the ldflags version sanity still passes if the
// binaries print the expected line. install.sh must
// export GOROOT empty (empty + GOENV=off already
// pinned = baked-in root) before any build, so every
// go invocation sees exactly that. Residual: ci.yml
// GOROOT mirror; forged go on PATH (operator seam);
// GOROOT-reliant hosts fail closed red.
func TestInstallGorootNeutralised(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is POSIX-only")
	}
	root := installTestRepoRoot(t)
	cases := []struct {
		name string
		env  []string
	}{
		{
			name: "forged GOROOT neutralised",
			env:  []string{"GOROOT=/tmp/forged-goroot"},
		},
		{
			name: "genuine empty environment pinned",
			env:  []string{"GOROOT="},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stub := filepath.Join(dir, "bin")
			if err := os.MkdirAll(stub, 0o755); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(dir, "go-env.log")
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(stub, name), []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("git", "#!/bin/sh\ncase \"$*\" in *rev-parse*) printf '%s\\n' 'abc1234';; *describe*) printf '%s\\n' 'v0.2.0-rc25';; esac\nexit 0\n")
			write("date", "#!/bin/sh\nprintf '%s\\n' '2026-12-22T07:58:00Z'\n")
			// Stub go: log the GOROOT it was invoked
			// with, then behave like installStubGoScript.
			body := installStubGoScript("")
			body = strings.Replace(body, "#!/bin/sh\n",
				"#!/bin/sh\necho \"GOROOT=[$GOROOT]\" >> \""+log+"\"\n", 1)
			write("go", body)
			cmd := exec.Command("bash", filepath.Join(root, "install.sh"), "--prefix", filepath.Join(dir, "prefix"))
			cmd.Dir = root
			cmd.Env = append(os.Environ(),
				"HOME="+filepath.Join(dir, "home"),
				"PATH="+stub+":/usr/bin:/bin",
			)
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh failed: %v\n%s", err, out)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("read go env log: %v\n%s", err, out)
			}
			lines := strings.Split(strings.TrimSpace(string(got)), "\n")
			if len(lines) != 3 {
				t.Fatalf("go invoked %d times, want 3 builds\nlog: %s\n%s", len(lines), got, out)
			}
			for _, line := range lines {
				if line != "GOROOT=[]" {
					t.Errorf("go invoked with %q, want GOROOT=[] (P0 instgoroot846)", line)
				}
			}
		})
	}
}
