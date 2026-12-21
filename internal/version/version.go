// Package version holds the single shared Orion version string, so
// cmd/orion and cmd/oriond (and any future binary) cannot drift apart.
package version

import "runtime/debug"

// Version is the Orion release version, in semantic-version form.
//
// It is a var, not a const, so the build can set it from the git tag
// with -ldflags -X (see the Makefile and install.sh): the tag is the
// source of truth at release time. The value here is the fallback
// for an untagged build — the version of the release this source
// tree is working towards — so a build from a commit between tags
// still reports a sane version, never "dev" and never a stale tag
// from an earlier release. Release checklist (CHANGELOG.md):
// `orion version` must match the tag before any push.
var Version = "0.2.0-rc25"

// Commit and BuildDate are set at build time with -ldflags -X
// (install.sh and the Makefile do this). Built without ldflags they
// keep their defaults, and String falls back to the VCS revision
// embedded in the binary (see below).
var (
	Commit    = "dev"
	BuildDate = "unknown"
)

// readBuildInfo is the seam for the binary's embedded build
// settings. A plain `go build` from a checkout stamps vcs.revision
// and vcs.modified into the binary even with no -ldflags; reading
// them is what makes a deployed banner prove which build is running
// instead of reporting the bare release version. Tests replace it.
var readBuildInfo = debug.ReadBuildInfo

// String returns the full build description: the version, the commit
// it was built from, and the build date when known. The ldflags
// commit wins when set (release builds); otherwise the embedded
// vcs.revision is reported in full. A binary built from a modified
// tree is marked "dirty" either way, so a matching revision alone
// never passes as a clean build.
func String() string {
	revision, modified := vcsIdentity()
	return format(Version, Commit, BuildDate, revision, modified)
}

// vcsIdentity extracts vcs.revision and vcs.modified from the
// embedded build settings. Both are absent when the binary was
// built outside a VCS checkout or with -buildvcs=false.
func vcsIdentity() (revision string, modified bool) {
	info, ok := readBuildInfo()
	if !ok || info == nil {
		return "", false
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	return revision, modified
}

// format is the pure core of String: ldflags values, embedded VCS
// identity in, one banner line out.
func format(version, commit, buildDate, revision string, modified bool) string {
	s := version
	if commit == "" || commit == "dev" || commit == "unknown" {
		commit = revision
	}
	if commit != "" {
		s += " commit " + commit
	}
	if modified {
		s += " dirty"
	}
	if buildDate != "" && buildDate != "unknown" {
		s += " built " + buildDate
	}
	return s
}
