#!/usr/bin/env bash
# install.sh — build and install Orion (orion CLI + oriond daemon).
#
#   ./install.sh                 install to /usr/local/bin if writable,
#                                otherwise ~/.local/bin
#   ./install.sh --prefix DIR    install binaries to DIR/bin
#   ./install.sh --systemd       also install the oriond systemd user unit
#                                (and enable + start it, if systemd --user works)
#   ./install.sh --help          show usage
#
# Idempotent: re-running rebuilds and reinstalls the binaries, and
# never overwrites an existing ~/.orion/config.json. The default
# config is written only on first install, with no secrets in it —
# add your provider API key / Telegram token afterwards (see README).
#
# Build info (version from the exact-match git tag, VCS commit +
# build date) is baked into the binaries with -ldflags -X, so
# `orion version` reports the real build. When HEAD is not exactly
# on a tag, no -X Version is passed and the binary reports the
# source default in internal/version/version.go (the release this
# tree is working towards) — never "dev", never a stale tag
# (F-A6-P2-16: the rc10 binary reported rc9 because Version was a
# const ldflags could not override).
set -euo pipefail

# P0 (instgoflags835, makegoflags834 install.sh-mirror
# residual): the captures below are guarded, but the
# environment still reached the go tool itself.
# GOFLAGS=-overlay=<json> replaces source files during every
# build_one go build (probe-verified go1.27.4: claimed
# version stamp intact, overlaid code baked), and
# -tags/-gcflags/-mod reshape the build the same class,
# while the version sanity check still passes green. The
# GOENV file is a second source: empty env GOFLAGS does not
# override GOENV GOFLAGS, GOENV=off + GOFLAGS= empty does.
# Pin both, exported, before any build (hermetic go config;
# no GOFLAGS/GOENV use in CI/scripts/docs). Residual:
# CHECK_BIN seam, shape-valid forged stream; GOENV-reliant
# hosts (private GOPROXY in GOENV) fail closed red, never
# green. install_ldprov813_test.go guards every build.
GOFLAGS=""
GOENV="off"
export GOFLAGS GOENV
# P0 (insttoolchain839, gotoolchain838 install.sh-mirror
# residual): GOFLAGS/GOENV are pinned above, but
# GOTOOLCHAIN still reached the go tool itself.
# Probe on main 0edb5346 (real install.sh, local
# go1.27.4): GOTOOLCHAIN=go1.27.5+path with a forged
# go1.27.5 first on PATH made the real go tool exec the
# forged binary as its toolchain for all 3 build_one
# builds, env unneutralised — install only went red at
# the version sanity check because the forged binary
# wrote nothing; a forged toolchain writing a fake
# binary that prints the expected version line goes
# fully green. Same-version +path does not switch; a
# higher version does. GOWORK source-reshape is
# red/by-design on this zero-dependency module
# (gotoolchain838 probe), but workspace mode is unpinned
# hermeticity debt: stray go.work discovery, a future
# dependency's replace, go.work go/toolchain lines
# feeding the switch. Pin both, exported, in this block
# ahead of every go invocation (the only go exec site
# is build_one; GO resolution is command -v, no exec).
# Residual: forged `go` on PATH (operator seam); local
# go older than go.mod fails closed red, never green.
# install_ldprov813_test.go guards every build.
GOTOOLCHAIN="local"
GOWORK="off"
export GOTOOLCHAIN GOWORK
# P0 (insttarget841, maketarget840 install.sh-mirror
# residual): GOFLAGS/GOENV/GOTOOLCHAIN/GOWORK are pinned
# above, but GOOS/GOARCH still reached the go tool
# itself. Probe on main 35128896 (stub-go harness, real
# install.sh): GOOS=linux GOARCH=arm64 reached all 3
# build_one builds unneutralised; the real cross triple
# is non-executable on the host (maketarget840 probe:
# aarch64 pair, exec format error 126 on x86_64), and
# build_one rename-installs it into BIN_DIR before the
# version sanity check dies — a working install is
# overwritten by dead binaries under a claimed host
# provenance. Pin both empty, exported, in this block
# ahead of every go invocation (empty = native target,
# go env verified; GOENV=off already pinned above, so
# no GOENV file value can refill them). Residual:
# ci.yml GOOS/GOARCH mirror; direct cross-compile
# outside install.sh (operator seam); intentional
# cross-install via env is no longer possible
# (fail-closed native, same as Makefile maketarget840).
# install_ldprov813_test.go guards every build.
GOOS=""
GOARCH=""
export GOOS GOARCH
# P0 (instgoroot846, makegoroot845 install.sh-mirror
# residual): GOFLAGS/GOENV/GOTOOLCHAIN/GOWORK/GOOS/
# GOARCH are pinned above, but GOROOT still reached the
# go tool itself. Probe on main f6af74b1 (stub-go
# harness, real install.sh): GOROOT=/tmp/forged-goroot
# reached all 3 build_one builds unneutralised, install
# exit 0 green; real go1.27.4 resolves std/pkg/tool
# under the env GOROOT (forged root: cannot find GOROOT
# directory; a reshaped root = foreign std/toolchain)
# while the ldflags version sanity still passes if the
# binaries print the expected line. Pin empty, exported,
# in this block ahead of every go invocation (empty =
# baked-in root, go env verified; GOENV=off already
# pinned above, so no GOENV file value can refill it —
# empty GOROOT alone loses to a GOENV-file GOROOT).
# Residual: ci.yml GOROOT mirror; forged go on PATH
# (operator seam); GOROOT-reliant hosts fail closed
# red, never green. install_ldprov813_test.go guards
# every build.
GOROOT=""
export GOROOT

PROG="install.sh"
PREFIX=""
WITH_SYSTEMD=0

usage() {
	cat <<EOF
Usage: $PROG [--prefix DIR] [--systemd] [--help]

Build Orion from source and install the binaries.

Options:
  --prefix DIR   install binaries to DIR/bin (default: /usr/local/bin
                 when writable, otherwise ~/.local/bin)
  --systemd      install the oriond systemd user unit
                 (~/.config/systemd/user/orion.service) and enable
                 + start it, plus enable linger (see below)
  --help, -h     show this help

The default config is written to ~/.orion/config.json only if no
config exists there yet; an existing config is never overwritten.
EOF
}

die() {
	echo "$PROG: error: $*" >&2
	exit 1
}

while [ $# -gt 0 ]; do
	case "$1" in
	--prefix)
		[ $# -ge 2 ] || die "--prefix needs a directory argument"
		PREFIX="$2"
		shift 2
		;;
	--prefix=*)
		PREFIX="${1#--prefix=}"
		shift
		;;
	--systemd)
		WITH_SYSTEMD=1
		shift
		;;
	--help | -h)
		usage
		exit 0
		;;
	*)
		die "unknown argument: $1 (try --help)"
		;;
	esac
done

# The repo root is the directory this script lives in, so the script
# works when run from the repo root (./install.sh) or from anywhere
# else by absolute path.
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$REPO_ROOT"

[ -f go.mod ] || die "go.mod not found in $REPO_ROOT — run this script from the Orion repo"
[ -d cmd/orion ] || die "cmd/orion not found in $REPO_ROOT — this does not look like the Orion repo"

# Go toolchain: prefer one on PATH, then the per-user installs this
# VM/container setup is known to use. /usr/local/go does not survive
# restores here, so it is only a last resort.
GO=""
if command -v go >/dev/null 2>&1; then
	GO="$(command -v go)"
elif [ -x "$HOME/go1.27.5/bin/go" ]; then
	GO="$HOME/go1.27.5/bin/go"
elif [ -x /usr/local/go/bin/go ]; then
	GO=/usr/local/go/bin/go
else
	die "go toolchain not found (need Go 1.27.5+). Install Go from https://go.dev/dl and put it on PATH, e.g. ~/go1.27.5/bin/go"
fi

# Build info for `orion version`. Outside a git checkout the commit
# is "unknown" and version.String() leaves it out.
# P0 (instldprov813, makeldprov812 install.sh-mirror residual):
# these captures feed the -ldflags string below and were
# unvalidated — a wrapper git/date exiting 0 with garbage or
# space-bearing output injected extra -X flags (forged
# Version/Commit) and fake provenance while the install stayed
# green. Each capture is now exact-shape-or-unknown/empty:
# COMMIT is the git rev-parse --short shape (7-40 lower-hex) or
# unknown, BUILD_DATE is exact YYYY-MM-DDTHH:MM:SSZ or unknown,
# TAG_VERSION is a release version shape or empty (no -X, source
# default). Genuine values byte-identical.
# install_ldprov813_test.go guards all three captures.
# P0 (instdaterange818, cidaterange816/makedaterange817
# install.sh mirror): digit shape alone accepted an impossible
# 9999-99-99T99:99:99Z into ldflags BuildDate, green.
# BUILD_DATE now also guards range-valid month 01-12, day
# 01-31, hour 00-23, minute/second 00-59, else unknown;
# genuine date byte-identical. Residual: range-valid forged
# date. (Feb-31/leap/year-0000 closed by instdatecal822
# below.)
# P0 (instdatecal822, cidatecal820 install.sh mirror): the
# BUILD_DATE guard was range-valid only, so a wrapper date
# exiting 0 with 2026-02-31, non-leap 2026-02-29,
# 2026-04-31 or 0000-01-01 baked an impossible timestamp
# into ldflags BuildDate, green. BUILD_DATE now also guards
# calendar-valid year >= 1, 30-day months, Feb leap rule
# 4/100/400, else unknown; genuine date byte-identical.
# Residual: calendar-valid forged date.
# install_ldprov813_test.go guards the capture.
if command -v git >/dev/null 2>&1 && COMMIT="$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null)"; then
	:
else
	COMMIT="unknown"
fi
[[ $COMMIT =~ ^[0-9a-f]{7,40}$ ]] || COMMIT="unknown"
BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null)" || BUILD_DATE=""
[[ $BUILD_DATE =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${BUILD_DATE:0:4})); m=$((10#${BUILD_DATE:5:2})); d=$((10#${BUILD_DATE:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || BUILD_DATE="unknown"
# Version from the exact-match tag (v0.2.0-rc11 -> 0.2.0-rc11). On an
# untagged commit TAG_VERSION is empty and Version is left at its
# source default (see internal/version/version.go), so the installed
# binary still reports a sane version.
TAG_VERSION=""
if command -v git >/dev/null 2>&1; then
	TAG_VERSION="$(git -C "$REPO_ROOT" describe --tags --exact-match 2>/dev/null | sed -E 's/^v//')" || TAG_VERSION=""
fi
[[ $TAG_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || TAG_VERSION=""
LDFLAGS="-X github.com/irfan/orion/internal/version.Commit=${COMMIT} -X github.com/irfan/orion/internal/version.BuildDate=${BUILD_DATE}"
if [ -n "$TAG_VERSION" ]; then
	LDFLAGS="$LDFLAGS -X github.com/irfan/orion/internal/version.Version=${TAG_VERSION}"
fi
# P0 (instverdef825, makeverdef824 install.sh mirror): the
# "building orion ... (version ...)" echo fallback captured the
# source default with an unvalidated greedy sed (LAST quoted
# string, no shape/single-line pin), so valid Go
# `var Version = "0.2.0-rc25" // pinned "not-a-version"` made the
# install log publish a fake version green while the binary
# reports 0.2.0-rc25. DISPLAY_VERSION is TAG_VERSION, else the
# FIRST quoted string exact-shape-or-unknown (single-line
# pinned, makeverdef824 pattern); genuine default byte-
# identical. Residual: shape-valid wrong default in version.go.
# install_ldprov813_test.go guards the capture.
DISPLAY_VERSION="$TAG_VERSION"
if [ -z "$DISPLAY_VERSION" ]; then
	DISPLAY_VERSION="$(grep -E '^var Version' internal/version/version.go 2>/dev/null | sed -E 's/^[^"]*"([^"]+)".*/\1/' 2>/dev/null)" || DISPLAY_VERSION=""
	[[ $DISPLAY_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] || DISPLAY_VERSION="unknown"
fi

# Install target: an explicit --prefix wins; otherwise /usr/local/bin
# when writable, else ~/.local/bin (no sudo needed, on PATH in most
# setups once ~/.local/bin is added — see the note printed below).
if [ -n "$PREFIX" ]; then
	BIN_DIR="${PREFIX%/}/bin"
elif [ -w /usr/local/bin ]; then
	BIN_DIR="/usr/local/bin"
else
	BIN_DIR="$HOME/.local/bin"
fi
mkdir -p "$BIN_DIR" || die "cannot create $BIN_DIR"
# Stale staging temps from a SIGKILLed earlier run (SIGKILL cannot run
# the EXIT trap, so a killed build can leave a 0-byte .install-* file
# behind). They are inert, but clean them so interrupted installs do
# not accumulate junk in the bin dir. Installs are not run
# concurrently; a concurrent install's live temp file would match
# this pattern, so never run two installs at once.
rm -f "$BIN_DIR"/.install-*

# Atomic install: every file this script writes to its final location
# goes through a temp file in the same directory + rename, never a
# direct write. A direct `go build -o $BIN_DIR/orion` (or `cat >
# config.json`) leaves a half-written binary / torn config behind if
# the install is killed mid-write — and a torn config.json is never
# repaired, because the "already exists, leave it untouched" check
# below sees the file and skips it. With temp+rename, a kill at any
# point leaves either the old complete file or no file at all, and a
# re-run always completes. (The three binaries are still installed
# one after another, so a kill between them can leave a mixed-version
# set — each binary is whole, but orion/oriond may briefly be from
# different builds. Fully atomic multi-binary swaps would need a
# staged directory + symlink flip, which is out of scope here.)
#
# install_file SRC DEST moves a finished file into place atomically
# (same filesystem: temp files are created in the destination dir)
# and makes it executable. Dies on failure.
install_file() {
	# $1 = temp file, $2 = destination
	mv -f "$1" "$2" || die "cannot install $2"
	chmod 0755 "$2" || die "cannot chmod $2"
}

# Staging temp files, removed on any exit (a SIGKILL cannot run the
# trap, but a leftover .install-*.tmp in the bin dir is inert and the
# next run overwrites it via mktemp anyway).
STAGE_TMP=""
cleanup_stage() {
	[ -n "$STAGE_TMP" ] && rm -f $STAGE_TMP
	# Always succeed: this runs as the EXIT trap, and a failing trap
	# would override the script's real exit code with 1.
	return 0
}
trap cleanup_stage EXIT

build_one() {
	# $1 = go package, $2 = binary name: build to a temp file in
	# BIN_DIR, then rename into place.
	local pkg="$1" name="$2" tmp
	tmp="$(mktemp "$BIN_DIR/.install-${name}.XXXXXX")" || die "cannot create temp file in $BIN_DIR"
	STAGE_TMP="$STAGE_TMP $tmp"
	"$GO" build -trimpath -ldflags "$LDFLAGS" -o "$tmp" "$pkg" || die "build failed: $pkg"
	install_file "$tmp" "$BIN_DIR/$name"
	STAGE_TMP="${STAGE_TMP% $tmp}"
}

echo "building orion, oriond and orion-seccomp (version ${DISPLAY_VERSION}, commit ${COMMIT}, built ${BUILD_DATE})..."
build_one ./cmd/orion orion
if [ -d cmd/oriond ]; then
	build_one ./cmd/oriond oriond
	HAS_ORIOND=1
else
	echo "note: cmd/oriond not present — installing orion only"
	HAS_ORIOND=0
fi

# Seccomp launcher: the sandbox's orion-seccomp helper is discovered
# next to the orion binary, so install it alongside when present in
# the tree. The shell_exec sandbox defaults ON when bwrap is
# available (owner option KA; warn-and-run off when bwrap is
# missing), code_exec and MCP servers are always confined,
# and an enabled shell_exec FAILS CLOSED (refused, F-A3-1)
# without the launcher unless the operator explicitly opted into
# unfiltered runs with sandbox.allow_without_seccomp=true — so a
# fresh install without the launcher ships broken confinement,
# not a degraded one. The launcher is therefore a REQUIRED
# install, not an optional extra: die if its source is absent
# instead of silently skipping it.
# CGO_ENABLED=0 keeps it static so it runs inside the chroot.
if [ -d internal/sandbox/cmd/launcher ]; then
	CGO_ENABLED=0 build_one ./internal/sandbox/cmd/launcher orion-seccomp
	echo "installed seccomp launcher: $BIN_DIR/orion-seccomp"
else
	die "internal/sandbox/cmd/launcher not present — the sandbox (opt-in shell_exec, always-on code_exec/MCP confinement) needs its launcher; refusing a launcher-less install"
fi

# Default config, first install only. Never overwrite an existing
# config: it may hold API keys and a Telegram token. This matches
# config.Default() (default provider ollama, local-first, sandbox
# default resolved at load: on when bwrap is available) and is
# written 0600. Secrets are added afterwards by the user, never here.
CONFIG_DIR="$HOME/.orion"
CONFIG_PATH="$CONFIG_DIR/config.json"

# write_default_config writes the first-install default config to
# $CONFIG_PATH via temp file + rename (see the atomic-install note
# above). It never overwrites an existing file — callers check first.
# This matches config.Default() (default provider ollama,
# local-first, sandbox default resolved at load) and is written
# 0600. Secrets are added afterwards by the user, never here.
write_default_config() {
	mkdir -p "$CONFIG_DIR"
	chmod 0700 "$CONFIG_DIR"
	rm -f "$CONFIG_DIR"/.install-config.*
	# Write via a temp file + rename, like the binaries above: a
	# kill during a direct `cat > config.json` would leave a torn
	# config that this script then refuses to overwrite (the
	# "already exists" branch), so the install would look done
	# while Orion cannot start. mktemp is 0600 already; chmod
	# explicitly so the mode never depends on that.
	# The sandbox block deliberately omits "enabled" (owner
	# option KA): the default is resolved at config load — ON
	# when bwrap is available, warn-and-run OFF with a loud
	# warning when bwrap is missing. Writing an explicit false
	# here would cement the old default-off and defeat KA on
	# every fresh install; writing true would brick shell_exec
	# on hosts with no working backend. The root is recorded so
	# the default (or `orion sandbox on`) needs no further setup,
	# and an explicit choice is recorded only when the operator
	# makes one (`orion sandbox on|off`).
	CONFIG_TMP="$(mktemp "$CONFIG_DIR/.install-config.XXXXXX")" || die "cannot create temp config in $CONFIG_DIR"
	STAGE_TMP="$STAGE_TMP $CONFIG_TMP"
	cat >"$CONFIG_TMP" <<EOF
{
  "default_provider": "ollama",
  "providers": {
    "openai": {
      "name": "openai",
      "api_key": "",
      "base_url": "",
      "model": "gpt-4o-mini"
    },
    "deepseek": {
      "name": "deepseek",
      "api_key": "",
      "base_url": "https://api.deepseek.com/v1",
      "model": "deepseek-chat"
    },
    "anthropic": {
      "name": "anthropic",
      "api_key": "",
      "base_url": "",
      "model": "claude-sonnet-4-5"
    },
    "ollama": {
      "name": "ollama",
      "api_key": "",
      "base_url": "http://localhost:11434",
      "model": "llama3.1"
    }
  },
  "model": "",
  "telegram_token": "",
  "telegram_allowed_chats": [],
  "data_dir": "$HOME/.orion",
  "max_steps": 20,
  "timeout_seconds": 120,
  "sandbox": {
    "root": "$HOME/.orion/sandbox"
  }
}
EOF
	chmod 0600 "$CONFIG_TMP" || die "cannot chmod temp config"
	mv -f "$CONFIG_TMP" "$CONFIG_PATH" || die "cannot install $CONFIG_PATH"
	STAGE_TMP="${STAGE_TMP% $CONFIG_TMP}"
	echo "wrote default config to $CONFIG_PATH (edit it or use 'orion config' to add keys)"
}

# Default config, first install only. Never overwrite an existing
# config: it may hold API keys and a Telegram token.
if [ -f "$CONFIG_PATH" ]; then
	echo "config already exists at $CONFIG_PATH — leaving it untouched"
else
	write_default_config
fi

# Sanity check: the installed binary must at least report its version
# (needs no config, so a broken config cannot fail the install).
# P0 (instsanver827, makeverstat772 deploy-side mirror residual):
# only the exit status mattered — the output was never compared
# against the provenance claimed in the building echo and baked
# via ldflags, so a binary reporting a fake version/commit/date
# (ldflags -X drift, stale pair) installed green. Capture the
# output, print it unchanged, and die on a nonzero status,
# non-single-line output, a wrong program/version field, or a
# missing commit/built token. Each comparison is skipped only
# when this script's own value is the intentional unknown
# fallback (the binary then reports the source default, the
# embedded vcs revision, or no date). Genuine lines, dirty
# marker included, pass byte-identical.
# install_ldprov813_test.go guards the check.
# P0 (instdsan829, instsanver827 residual): only orion was
# bound. oriond is built with the same LDFLAGS and prints
# `oriond <version.String()> ...` for `version`, but nothing
# ran it at install time, so a stale/mixed daemon pair (fake
# version/commit/date) installed green — and the daemon is
# the long-running poller. The binding is one function run
# for both binaries (prog=orion / oriond).
# P0 (secver831, instdsan829 residual): orion-seccomp had no
# version command, so it stayed unbound — built with the same
# LDFLAGS and installed next to the pair, yet never run at
# install time, so a stale/mismatched helper (the binary that
# confines code_exec/MCP and opted-in shell_exec) installed
# green. The launcher now answers the exact single argument
# `version` with `orion-seccomp <version.String()>`, and the
# same binding runs for it; its install is required above, so
# the binary is always present to bind.
check_version_sanity() {
	# $1 = binary path, $2 = expected program field
	local bin="$1" prog="$2" out status got_prog rest got
	out="$("$bin" version)" && status=0 || status=$?
	[ -n "$out" ] && printf '%s\n' "$out"
	[ "$status" -eq 0 ] || die "version sanity check failed: $bin version exited $status — the installed binary does not report its version cleanly; do not use this install"
	case "$out" in
	*$'\n'*) die "version sanity check failed: $bin version printed multiple lines ('$out') — expected one '$prog <version> ...' line; do not use this install" ;;
	esac
	got_prog="${out%% *}"
	rest="${out#* }"
	got="${rest%% *}"
	[ "$got_prog" = "$prog" ] || die "version sanity check failed: $bin version reports '$out', not an '$prog <version> ...' line; do not use this install"
	if [ "$DISPLAY_VERSION" != "unknown" ] && [ "$got" != "$DISPLAY_VERSION" ]; then
		die "version sanity check failed: $bin version reports version '$got' but this install claimed '$DISPLAY_VERSION' — ldflags provenance did not land or the pair is stale; do not use this install"
	fi
	if [ "$COMMIT" != "unknown" ]; then
		case " $out " in
		*" commit $COMMIT "*) ;;
		*) die "version sanity check failed: $bin version reports '$out' without 'commit $COMMIT' — ldflags provenance did not land or the pair is stale; do not use this install" ;;
		esac
	fi
	if [ "$BUILD_DATE" != "unknown" ]; then
		case " $out " in
		*" built $BUILD_DATE "*) ;;
		*) die "version sanity check failed: $bin version reports '$out' without 'built $BUILD_DATE' — ldflags provenance did not land or the pair is stale; do not use this install" ;;
		esac
	fi
}
check_version_sanity "$BIN_DIR/orion" orion
if [ "$HAS_ORIOND" -eq 1 ]; then
	check_version_sanity "$BIN_DIR/oriond" oriond
fi
check_version_sanity "$BIN_DIR/orion-seccomp" orion-seccomp
if ! "$BIN_DIR/orion" config show >/dev/null 2>&1; then
	# A config that is not valid JSON at all cannot hold usable keys
	# — it is almost certainly a torn write from an interrupted
	# install (pre-atomic installer) or a bad hand-edit. Back it up
	# and replace it with a fresh default, so a re-install recovers
	# instead of leaving Orion unstartable. Any other failure (valid
	# JSON but a key-less default provider, an unknown provider, ...)
	# is left alone: the file may hold secrets and the user must fix
	# it. python3 is only the JSON check; without it, warn as before.
	if command -v python3 >/dev/null 2>&1 && ! python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$CONFIG_PATH" 2>/dev/null; then
		BACKUP="$CONFIG_PATH.corrupt.$(date +%Y%m%d%H%M%S)"
		if mv -f "$CONFIG_PATH" "$BACKUP" 2>/dev/null; then
			echo "warning: $CONFIG_PATH is not valid JSON — moved it to $BACKUP and writing a fresh default config" >&2
			write_default_config
			"$BIN_DIR/orion" config show >/dev/null 2>&1 || echo "warning: fresh default config still unreadable — check $CONFIG_PATH" >&2
		else
			echo "warning: installed orion cannot read $CONFIG_PATH — check the config (e.g. a key-less default provider) before running" >&2
		fi
	else
		echo "warning: installed orion cannot read $CONFIG_PATH — check the config (e.g. a key-less default provider) before running" >&2
	fi
fi

# Sandbox probe (F-A21-11): `orion config show` prints the live
# probe result (sandbox_probe: available/unavailable), not just
# the config flag. Warn when the probe reports unavailable AND
# the sandbox is enabled — an enabled shell_exec will refuse
# every command on this host until the host allows user
# namespaces (or the agent runs as root); see README.md "Sandbox
# (shell_exec)". When the sandbox is off (explicit off, or the KA
# warn-and-run default when bwrap is missing) config show prints
# a sandbox_warning line — surface it at install time too, so a
# fresh install never silently runs shell_exec unconfined. Warn,
# never fail the install. When config show itself fails the
# probe is skipped here — the config failure is already warned
# about above.
if SANDBOX_SHOW="$("$BIN_DIR/orion" config show 2>/dev/null)"; then
	if printf '%s\n' "$SANDBOX_SHOW" | grep -q "sandbox_enabled: true" && printf '%s\n' "$SANDBOX_SHOW" | grep -q "sandbox_probe:.*unavailable"; then
		PROBE_LINE="$(printf '%s\n' "$SANDBOX_SHOW" | grep "sandbox_probe:" | head -n 1)"
		echo "warning: $PROBE_LINE — shell_exec will refuse commands on this host (see README.md \"Sandbox (shell_exec)\"); fix the host's user-namespace support or run as root, then restart oriond to re-probe" >&2
	fi
	if printf '%s\n' "$SANDBOX_SHOW" | grep -q "^sandbox_warning:"; then
		WARNING_LINE="$(printf '%s\n' "$SANDBOX_SHOW" | grep "^sandbox_warning:" | head -n 1)"
		echo "warning: $WARNING_LINE" >&2
	fi
fi

# Optional systemd user unit for the oriond daemon.
if [ "$WITH_SYSTEMD" -eq 1 ]; then
	[ "$HAS_ORIOND" -eq 1 ] || die "--systemd needs oriond, but cmd/oriond is not present in this repo"
	[ -f "$REPO_ROOT/deploy/systemd/orion.service" ] || die "deploy/systemd/orion.service not found in $REPO_ROOT"
	UNIT_DIR="$HOME/.config/systemd/user"
	mkdir -p "$UNIT_DIR"
	rm -f "$UNIT_DIR"/.install-orion.*
	# Point ExecStart at the binary we actually installed (the unit
	# file defaults to /home/irfan/.orion/bin/oriond). Escape sed-special
	# characters in the path first (|, & and backslash). Written via
	# temp+rename like everything else in this script.
	ESCAPED_BIN_DIR="$(printf '%s' "$BIN_DIR" | sed -e 's/[|&\\]/\\&/g')"
	UNIT_TMP="$(mktemp "$UNIT_DIR/.install-orion.XXXXXX")" || die "cannot create temp unit in $UNIT_DIR"
	STAGE_TMP="$STAGE_TMP $UNIT_TMP"
	sed "s|^ExecStart=.*|ExecStart=$ESCAPED_BIN_DIR/oriond|" "$REPO_ROOT/deploy/systemd/orion.service" >"$UNIT_TMP" || die "cannot render orion.service"
	chmod 0644 "$UNIT_TMP" || die "cannot chmod temp unit"
	mv -f "$UNIT_TMP" "$UNIT_DIR/orion.service" || die "cannot install $UNIT_DIR/orion.service"
	STAGE_TMP="${STAGE_TMP% $UNIT_TMP}"
	echo "installed systemd user unit to $UNIT_DIR/orion.service"
	if command -v systemctl >/dev/null 2>&1; then
		# F-A16-6: enable --now, not just enable — an enabled-but-
		# never-started unit leaves the operator believing the
		# bot is running when it is not. (A failed start is still
		# reported: the whole enable --now must succeed for the
		# success message.)
		#
		# rc24: a failed reload/enable MUST fail the install
		# loudly (non-zero exit + clear error), not warn and exit
		# 0 — the old warning was easy to miss, so the operator
		# walked away believing the bot was running when the unit
		# had never started. The unit file itself is already
		# installed at this point, so the fix is to run the
		# command by hand (or re-run install.sh) once systemd
		# works; systemctl's own error is left visible (no
		# 2>/dev/null) so the reason is not hidden. The
		# "systemctl not found" branch below stays a warning:
		# a non-systemd host genuinely has nothing to enable.
		if systemctl --user daemon-reload && systemctl --user enable --now orion.service; then
			echo "orion.service enabled and started"
		else
			die "could not reload/enable/start the user systemd instance (systemctl --user daemon-reload && systemctl --user enable --now orion.service failed) — orion.service was installed to $UNIT_DIR/orion.service but is NOT enabled or running; fix systemd and run the command above once logged in, or re-run install.sh --systemd"
		fi
	else
		echo "warning: systemctl not found — unit installed but not enabled; enable it on a systemd host" >&2
	fi
	# F-A16-6: loginctl enable-linger — without it a user unit
	# stops on logout and does not start at boot until the user
	# logs in, which silently defeats "the daemon runs as a
	# service". Best-effort: loginctl may be absent (containers)
	# or the call may fail, and the unit still works while the
	# user is logged in — so warn, never fail the install.
	if command -v loginctl >/dev/null 2>&1; then
		if loginctl enable-linger "$USER" 2>/dev/null; then
			echo "linger enabled for $USER — oriond starts at boot and survives logout"
		else
			echo "warning: could not enable linger for $USER (oriond will stop on logout and will not start at boot until you log in); enable it by hand: loginctl enable-linger $USER" >&2
		fi
	else
		echo "warning: loginctl not found — linger not enabled (oriond will stop on logout); enable it on a systemd host: loginctl enable-linger $USER" >&2
	fi
fi

echo
echo "installed:"
echo "  $BIN_DIR/orion"
[ "$HAS_ORIOND" -eq 1 ] && echo "  $BIN_DIR/oriond"
[ -x "$BIN_DIR/orion-seccomp" ] && echo "  $BIN_DIR/orion-seccomp"
echo "config: $CONFIG_PATH"
echo "sandbox: on by default when bwrap is available, warn-and-run off when bwrap is missing (toggle with 'orion sandbox on|off|status' — see README.md \"Sandbox (shell_exec)\"); egress/script detection is heuristic friction + disclosure, not containment"
case ":$PATH:" in
*":$BIN_DIR:"*) ;;
*)
	echo "note: $BIN_DIR is not on your PATH — add it, e.g.: export PATH=\"\$PATH:$BIN_DIR\""
	;;
esac
echo "next: orion config set-api-key <openai|anthropic|deepseek> <key>   (or run Ollama locally)"
echo "      orion run \"what time is it?\""
echo "      orion telegram test   (after setting a Telegram bot token)"
echo "      set telegram_allowed_chats in $CONFIG_PATH to your chat ID — oriond refuses to start with an empty allowlist (send /whoami to the bot to learn it)"
