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
			write("go", "#!/bin/sh\necho \"$*\" >> \""+log+"\"\nwhile [ $# -gt 0 ]; do if [ \"$1\" = \"-o\" ]; then shift; printf '#!/bin/sh\\nexit 0\\n' > \"$1\"; chmod +x \"$1\"; fi; shift; done\nexit 0\n")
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
