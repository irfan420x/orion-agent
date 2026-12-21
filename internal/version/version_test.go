package version

import (
	"regexp"
	"runtime/debug"
	"testing"
)

// semverPattern matches a semantic version, with an optional
// prerelease suffix (e.g. 0.2.0-rc2): the release candidates carry
// one, so a bare X.Y.Z pattern would reject the current version.
var semverPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

func TestVersionIsSemver(t *testing.T) {
	if Version == "" {
		t.Fatal("Version must not be empty")
	}
	if !semverPattern.MatchString(Version) {
		t.Fatalf("Version %q is not semantic-version shaped (want e.g. 0.2.0-rc2)", Version)
	}
}

// stubBuildInfo replaces the build-info seam for one test and
// restores it afterwards. A nil info simulates a binary with no
// embedded build settings at all.
func stubBuildInfo(t *testing.T, revision string, modified bool) {
	t.Helper()
	old := readBuildInfo
	t.Cleanup(func() { readBuildInfo = old })
	if revision == "" && !modified {
		readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
		return
	}
	settings := []debug.BuildSetting{}
	if revision != "" {
		settings = append(settings, debug.BuildSetting{Key: "vcs.revision", Value: revision})
	}
	if modified {
		settings = append(settings, debug.BuildSetting{Key: "vcs.modified", Value: "true"})
	}
	info := &debug.BuildInfo{Settings: settings}
	readBuildInfo = func() (*debug.BuildInfo, bool) { return info, true }
}

// TestStringWithoutLdflags checks that a binary built without ldflags
// (plain `go build`, the deploy path) still proves which build it is:
// the embedded vcs.revision is reported in full, a dirty tree is
// marked dirty, and with no build info at all only the version is
// reported, with no placeholder commit or date.
func TestStringWithoutLdflags(t *testing.T) {
	const rev = "45ef1672d8d75b4c7a4df1a317402f6f4b3123a3"
	cases := []struct {
		name     string
		revision string
		modified bool
		want     string
	}{
		{"no build info", "", false, Version},
		{"clean vcs revision", rev, false, Version + " commit " + rev},
		{"dirty vcs revision", rev, true, Version + " commit " + rev + " dirty"},
		{"dirty without revision", "", true, Version + " dirty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubBuildInfo(t, tc.revision, tc.modified)
			if got := String(); got != tc.want {
				t.Fatalf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestStringWithLdflags checks the full build description a binary
// built by install.sh or the Makefile reports.
func TestStringWithLdflags(t *testing.T) {
	oldCommit, oldDate := Commit, BuildDate
	defer func() { Commit, BuildDate = oldCommit, oldDate }()
	Commit, BuildDate = "abc1234", "2026-11-13T05:00:00Z"

	t.Run("ldflags only", func(t *testing.T) {
		stubBuildInfo(t, "", false)
		want := Version + " commit abc1234 built 2026-11-13T05:00:00Z"
		if got := String(); got != want {
			t.Fatalf("String() = %q, want %q", got, want)
		}
	})

	// The ldflags commit stays authoritative when both are present,
	// but a dirty embedded tree is still marked: a release string
	// must not hide that the binary was built from modified source.
	t.Run("ldflags wins, dirty still marked", func(t *testing.T) {
		stubBuildInfo(t, "45ef1672d8d75b4c7a4df1a317402f6f4b3123a3", true)
		want := Version + " commit abc1234 dirty built 2026-11-13T05:00:00Z"
		if got := String(); got != want {
			t.Fatalf("String() = %q, want %q", got, want)
		}
	})
}
