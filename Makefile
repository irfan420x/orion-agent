# Orion — Makefile
#
#   make build     build orion + oriond into ./bin (with version ldflags)
#   make install   build and install to /usr/local/bin or ~/.local/bin
#                  (same rules as install.sh; prefer ./install.sh for
#                  the full flow including default config + --systemd)
#   make test      run the full test suite (CI parity: TMPDIR=/tmp,
#                  display vars unset, -timeout 20m -shuffle=on
#                  -count=1)
#   make ci        local mirror of .github/workflows/ci.yml:
#                  /tmp ENOSPC preflight, then gofmt check, vet,
#                  build, test — same gates, same order, same
#                  flags, reference env; every gate runs even
#                  when an earlier one fails (makecisplit709),
#                  every leg publishes its SHA-bound inventory
#                  with provenance (makegateinv715)
#   make race      local mirror of the CI race job
#                  (ciracevuln702): full suite under the race
#                  detector, same flags, reference env
#   make vulncheck local mirror of the CI vulncheck job
#                  (ciracevuln702): pinned govulncheck over
#                  ./... (needs network for module + vuln DB),
#                  publishes the SHA-bound vuln-inventory.md
#                  with provenance (makevulninv712)
#   make golden    run the M-G1 golden set (offline, recorded turns)
#   make vet       go vet ./...
#   make fmt       gofmt -l (fails if any file needs formatting)
#   make version   print the version the next build will report
#   make release-check  release gate (Audit 7, F-A7-P2-7; Audit 8,
#                  F-A8-P2-4): build orion, assert `orion version`
#                  matches the exact-match git tag, assert a plain
#                  build without ldflags reports the release in
#                  preparation (the fallback in internal/version),
#                  assert CHANGELOG.md has a heading for the tag,
#                  and assert the README test counts match the suite
#                  (it runs the full suite itself). Fails loudly
#                  otherwise; do not push when it fails.
#   make clean     remove ./bin
#
# Build info (version from the exact-match git tag, commit + date)
# is baked in with -ldflags -X so `orion version` reports the real
# build. An untagged build reports the source default in
# internal/version/version.go (never "dev", never a stale tag).

# P0 (makeflags844): the hermetic pins below guard the go
# tool, but MAKEFLAGS/GNUMAKEFLAGS reach make itself
# before any of them. Probe on main d8a840ec:
# MAKEFLAGS=-n make build exited 0 printing recipes with
# bin/ never created; GNUMAKEFLAGS=-n likewise; a
# failing recipe under -i ran and its failure was
# ignored (exit 0), under -t it was skipped (exit 0) —
# every gate (ci/test/build/fmt/race/vulncheck/golden/
# release-check) certifiable green by environment alone
# while nothing ran or failures were discarded. Long
# forms (--dry-run/--ignore-errors/--touch) normalize
# into the short-flag cluster that is the first word of
# $(MAKEFLAGS); argument options (-j4, --jobserver-auth)
# land in later words or start with '-', so only a
# dash-free first word is inspected. Env and
# command-line sources are indistinguishable in-makefile
# ($(origin MAKEFLAGS) is file for both), and pinning
# MAKEFLAGS empty does not unset the already-parsed
# mode (probe-verified), so refuse fail-closed at parse
# time, ahead of the GO-resolution shells: n/i/t/q in
# the cluster is an error, -j/-k/-s etc. unaffected.
# Direct `make -n` inspection is refused by design.
# Residual: MAKEFLAGS -f/-C/--eval (reshapes the
# makefile itself, operator seam like GO=), -W/-o (not
# retained in MAKEFLAGS), GOROOT env pin (later leg).
# rc25_makefile_test.go guards every source.
override _MAKEFLAGS844_CLUSTER := $(firstword $(MAKEFLAGS))
ifeq ($(findstring -,$(_MAKEFLAGS844_CLUSTER)),)
ifneq ($(strip $(foreach _f,n i t q,$(findstring $(_f),$(_MAKEFLAGS844_CLUSTER)))),)
$(error makeflags844: refusing dry-run/ignore-errors/touch/question make flags (MAKEFLAGS cluster '$(_MAKEFLAGS844_CLUSTER)'); gates must actually run and fail honestly — unset MAKEFLAGS/GNUMAKEFLAGS)
endif
endif

GO ?= go
# P0 (gotoolchain838, makegoflags834 residual): GOFLAGS/GOENV
# are pinned below, but GOTOOLCHAIN still reached the go tool
# itself. Probe on main 0edb5346 (scratch module, local
# go1.27.4): GOTOOLCHAIN=go1.27.5+path with a forged go1.27.5
# first on PATH made the real go tool exec the forged binary
# as its toolchain — go list and go test ./... exited 0
# printing forged output, so every gate (and the inventory
# certifying it) can be forged green wholesale. Same-version
# +path does not switch; a higher version does. Env
# GOTOOLCHAIN also reaches the parse-time `go version`
# GO-resolution shells below, so this pin sits ahead of them,
# not beside the GOFLAGS pin. GOWORK source-reshape probed
# red/by-design on this zero-dependency module (workspace
# replace-all red, versioned replace ignored, use-copy-only
# red, duplicate module red), but workspace mode is unpinned
# hermeticity debt: stray go.work discovery, a future
# dependency's replace, go.work go/toolchain lines feeding
# the switch. Pin both, exported, so env and command-line
# make GOTOOLCHAIN=/GOWORK= are neutralised for every recipe;
# $(shell) inherits make's original environment (export does
# not reach it — probe-verified), so the GO-resolution
# shells below carry the same pair as an explicit prefix
# (hermetic go config; no
# GOTOOLCHAIN/GOWORK use in CI/scripts/docs). Residual:
# install.sh mirror; forged `go` on PATH / explicit GO=
# (operator seam); local go older than go.mod fails closed
# red, never green. rc25_makefile_test.go guards every
# source.
override GOTOOLCHAIN := local
override GOWORK := off
export GOTOOLCHAIN GOWORK
# P0 (makegoroot845, makeflags844 residual): the pins
# above and below still left the toolchain root itself
# to the environment. Probe on main d8a840ec (real
# go1.27.4, scratch module): GOROOT=<forged> go env
# GOROOT reported the forged root and go build resolved
# std under it (package fmt is not in std
# (<forged>/src/fmt)) — stdlib and pkg/tool come from
# the env root, so a planted forged root (patched
# stdlib/tools) is what every gate compiles and tests
# with while provenance prints the resolved go version.
# Stub-go env-recording: env GOROOT reached the recipe
# shell and all four parse-time `go version` shells
# below; command-line make GOROOT= reached the recipe.
# Pin empty, exported, ahead of those shells (empty
# resolves to the go binary's baked-in root, go env
# verified; a GOENV-file GOROOT beats empty env GOROOT,
# so this depends on the GOENV=off pin below for
# recipes, and the shells carry GOROOT= GOENV=off as an
# explicit prefix since $(shell) inherits make's
# original environment). Env and command-line GOROOT
# are neutralised for every recipe. Residual:
# install.sh + ci.yml mirrors; forged `go` on PATH /
# explicit GO= (operator seam); GOROOT-reliant hosts
# (go binary moved from its baked root) fail closed
# red, never green. rc25_makefile_test.go guards every
# source.
override GOROOT :=
export GOROOT
# Go toolchain resolution (rc24, Audit 18 §10 step 6; rc25 F-A19-7
# adds the audit toolchain): fall back to the per-user Go installs
# this VM/container setup is known to use when `go` is not on PATH
# (/usr/local/go does not survive restores here, so it is only a
# last resort), plus the auditor's toolchain
# ($(HOME)/workspace/orion-audit/toolchain/go/bin/go — the audit
# VM's Go lives there, and it was missing from this list, so `make`
# without GO failed at parse time on that VM). Each candidate is
# verified by actually RUNNING it (`go version`), not just by
# `command -v` / file existence — a stale, broken or wrong-arch
# binary must not be picked up silently. When no candidate runs,
# fail here with the locations checked, instead of failing later
# with a cryptic "go: command not found" from a recipe. An
# explicitly supplied GO (make GO=...) is honoured as-is: a
# command-line assignment cannot be reassigned by the fallback
# chain, so a GO that does not run fails below with the locations
# checked, instead of silently falling back to a different
# toolchain than the operator asked for. (A GO from the environment
# falls back like the default.)
#
# F-A19-7: the parse-time failure below must not break Go-free
# targets (`make clean`, `make version`) on a Go-less host, so it
# only fires when a goal actually needs Go. An empty goal list is
# the default target (release-check), which needs Go.
GO_FREE_GOALS := clean version tmp-preflight
ifeq ($(strip $(MAKECMDGOALS)),)
_NEEDS_GO := yes
else
_NEEDS_GO := $(filter-out $(GO_FREE_GOALS),$(MAKECMDGOALS))
endif
ifeq ($(shell GOROOT= GOENV=off GOTOOLCHAIN=local GOWORK=off $(GO) version >/dev/null 2>&1 && echo ok),)
GO := $(HOME)/go1.27.5/bin/go
endif
ifeq ($(shell GOROOT= GOENV=off GOTOOLCHAIN=local GOWORK=off $(GO) version >/dev/null 2>&1 && echo ok),)
GO := /usr/local/go/bin/go
endif
ifeq ($(shell GOROOT= GOENV=off GOTOOLCHAIN=local GOWORK=off $(GO) version >/dev/null 2>&1 && echo ok),)
GO := $(HOME)/workspace/orion-audit/toolchain/go/bin/go
endif
ifeq ($(shell GOROOT= GOENV=off GOTOOLCHAIN=local GOWORK=off $(GO) version >/dev/null 2>&1 && echo ok),)
ifneq ($(_NEEDS_GO),)
$(error Go toolchain not found or not runnable: checked 'go' on PATH, $(HOME)/go1.27.5/bin/go, /usr/local/go/bin/go and $(HOME)/workspace/orion-audit/toolchain/go/bin/go (need Go 1.27.5+); install Go from https://go.dev/dl or pass a working toolchain with make GO=/path/to/go)
endif
endif
# P0 (gofmtpin724): the format gates must run the resolved
# toolchain's gofmt, not bare `gofmt` from PATH. When GO fell
# back to a toolchain path above (go not on PATH), PATH gofmt
# is absent (gate cannot run on exactly the hosts the fallback
# exists for) or a different toolchain's formatter, while
# format-inventory.md provenance claims `toolchain: $(GO)
# version` — a verdict attributed to a compiler that never
# produced it. Derive GOFMT as the sibling gofmt next to a
# path GO when it exists (real installs ship bin/gofmt); with
# no sibling (GO=go on PATH, or a wrapper GO) fall back to
# PATH gofmt. An explicit GOFMT is honoured as-is.
# P0 (gofmtfb756, Vega gofmtpin724 residual): `?=` kept an
# explicitly empty GOFMT= (unset script variable) so the
# recipe ran `-l .` (127), and $(wildcard) selected a
# non-executable sibling on existence alone (126) — the gate
# permanently red on fallback hosts for non-formatting
# reasons. Derive whenever GOFMT is empty (override, so a
# command-line GOFMT= derives too; explicit non-empty still
# honoured), and select the sibling only when it is a
# regular executable file (a symlink to one counts), else
# PATH gofmt, still fail-closed red when absent.
ifeq ($(strip $(GOFMT)),)
ifeq ($(findstring /,$(GO)),)
override GOFMT := gofmt
else
override GOFMT := $(shell if [ -f "$(dir $(GO))gofmt" ] && [ -x "$(dir $(GO))gofmt" ]; then echo "$(dir $(GO))gofmt"; else echo gofmt; fi)
endif
endif
# P0 (makerelovr832): override, so a command-line
# VERSION_PKG= cannot redirect the -X provenance stamps.
override VERSION_PKG := github.com/irfan/orion/internal/version
# P0 (makegoflags834, makerelovr832 residual): the captures
# and overrides below are guarded, but the environment still
# reached the go tool itself. GOFLAGS=-ldflags=-X=.../version.
# Version=9.9.9-fake stamps any go build passing no -ldflags
# of its own (probe-verified on main 70d24523: release-check
# plain-build leg reported `orion 9.9.9-fake` exit 0; forging
# to the CHANGELOG want masks the stale source-default drift
# that leg exists to catch), and GOFLAGS=-run/-skip/-tags
# silently reshapes the test legs the inventory certifies.
# The GOENV file is a second source: empty env GOFLAGS does
# not override GOENV GOFLAGS, GOENV=off + GOFLAGS= empty
# does. Pin both, exported, so env, GOENV file and
# command-line make GOFLAGS=/GOENV= are neutralised for
# every recipe (hermetic go config; no GOFLAGS/GOENV use in
# CI/scripts/docs/install.sh). Residual: install.sh mirror,
# GOENV-reliant hosts (private GOPROXY in
# GOENV) fail closed red, never green.
# rc25_makefile_test.go guards every source.
override GOFLAGS :=
override GOENV := off
export GOFLAGS GOENV
# P0 (maketarget840, gotoolchain838 class): the pins above
# still left the build target itself to the environment.
# Probe on main a17f3ec0 (x86_64): GOARCH=arm64 make build
# exited 0 green producing an aarch64 orion/oriond/
# orion-seccomp triple that cannot execute on the host
# (exec format error) — a deploy pair certified by a green
# gate, dead on arrival; vet/test legs reshape to the
# foreign arch's build tags likewise. GOOS=windows is
# red/by-design (syscall constants undefined), linux cross
# is the false-green shape. Pin both empty, exported
# (empty resolves to the native target; GOENV=off above
# closes the GOENV-file source), so env and command-line
# make GOOS=/GOARCH= are neutralised for every recipe.
# Residual: install.sh + ci.yml mirrors; direct
# cross-compile outside make (operator seam, unchanged).
# rc25_makefile_test.go guards every source.
override GOOS :=
override GOARCH :=
export GOOS GOARCH
# P0 (makeldprov812, makeprov811 residual): these parse-time
# captures feed LDFLAGS -X Commit/BuildDate below and were
# unvalidated — a wrapper git/date exiting 0 with
# ---/not-a-date, empty, whitespace-only or invisible-only
# output baked blank/fake provenance into the built
# binaries, internal/version printed it, and check-version
# (version field only) stayed green. Each capture now
# validates inside the same $(shell) (the raw value is
# never re-embedded in a second shell): COMMIT is the
# git rev-parse --short shape (7-40 lower-hex) or the
# intentional unknown fallback (version then falls back
# to the embedded vcs.revision), DATE is exact
# YYYY-MM-DDTHH:MM:SSZ or unknown (version omits it).
# Genuine values byte-identical; gitless/dateless hosts
# and GO-free goals keep working. Residual: forged
# shape-valid values, explicit COMMIT=/DATE= override,
# TAG_VERSION/RELEASE_TAG captures, install.sh mirror.
# expr match-length (not shell case: its ')' would
# terminate make's $(shell ...) parse; absent expr also
# fails closed to unknown). rc25_makefile_test.go guards
# both captures.
# P0 (makedaterange817, cidaterange816 Makefile mirror):
# DATE digit shape alone accepted 9999-99-99T99:99:99Z
# into ldflags BuildDate, green. DATE now also guards
# range-valid month 01-12, day 01-31, hour 00-23,
# minute/second 00-59 (grep -Eq fail-closed, length
# pinned against multiline first-line-valid values);
# genuine date byte-identical. Residual: range-valid
# forged date, install.sh mirror, explicit DATE=
# override. (Feb-31/leap/year-0000 closed by
# makedatecal821 below.)
# P0 (makedatecal821, cidatecal820 Makefile mirror): DATE
# range-valid alone accepted 2026-02-31, non-leap
# 2026-02-29, 2026-04-31 and 0000-01-01 into ldflags
# BuildDate, green. DATE now also guards calendar-valid
# year >= 1, 30-day months, Feb leap rule 4/100/400
# (awk fail-closed — absent awk degrades DATE to unknown,
# never a fake date; length pinned as before); genuine
# date byte-identical. Residual: calendar-valid forged
# date, install.sh mirror, explicit DATE= override.
COMMIT := $(shell c=$$(git rev-parse --short HEAD 2>/dev/null || echo unknown); n=$$(expr "$$c" : '[0-9a-f]*$$' 2>/dev/null); if [ "$$n" = "$${#c}" ] && [ "$$n" -ge 7 ] && [ "$$n" -le 40 ]; then echo "$$c"; else echo unknown; fi)
DATE := $(shell d=$$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null); if [ "$${#d}" = 20 ] && printf '%s' "$$d" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' 2>/dev/null && printf '%s' "$$d" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' 2>/dev/null; then echo "$$d"; else echo unknown; fi)
# Version source of truth: the exact-match git tag (v0.2.0-rc11 -> 0.2.0-rc11),
# set via -ldflags -X. When HEAD is not exactly on a tag (an untagged
# commit between releases) TAG_VERSION is empty and no -X is passed,
# so the binary reports the source default in internal/version
# (the release this tree is working towards) — never "dev" and never
# a stale tag. See F-A6-P2-16: Version used to be a const stuck at
# rc9 while the tag was rc10, because ldflags cannot override a const.
# P0 (maketagver819, makeldprov812 residual; install.sh mirror
# instldprov813): TAG_VERSION/RELEASE_TAG captures were
# unvalidated, so a wrapper git exiting 0 with
# describe=not-a-version published `orion not-a-version`, baked
# -X version.Version=not-a-version into build ldflags, and
# check-version compared against the same unvalidated
# RELEASE_VERSION — all green. TAG_VERSION is now the exact
# release shape or empty (no -X, source default), RELEASE_TAG
# exact v+shape or empty (check-version/check-changelog fail
# closed); grep -c pins single-line so a multiline
# first-line-valid value cannot slip the grep anchor. Genuine
# v0.2.0-rc25 byte-identical. Residual: shape-valid forged
# tag, explicit TAG_VERSION=/RELEASE_TAG= override.
# rc25_makefile_test.go guards both captures.
TAG_VERSION := $(shell t=$$(git describe --tags --exact-match 2>/dev/null | sed -E 's/^v//'); if [ "$$(printf '%s' "$$t" | grep -c .)" = 1 ] && printf '%s' "$$t" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' 2>/dev/null; then echo "$$t"; fi)
# P0 (makeverdef824, maketagver819 residual): VERSION_DEFAULT
# was the last unvalidated provenance capture — greedy sed
# extracted the LAST quoted string on the `var Version` line,
# no shape check, no single-line pin, so valid Go
# `var Version = "0.2.0-rc25" // pinned "not-a-version"` made
# `make version` publish `orion not-a-version` exit 0 while the
# binary reports 0.2.0-rc25. Now extracts the FIRST quoted
# string and is exact-shape-or-unknown (single-line pinned,
# maketagver819 pattern; absent grep/sed degrades to unknown,
# never a fake version). Genuine default byte-identical.
# Residual: install.sh echo mirror, shape-valid wrong default
# (explicit override closed by makerelovr832 below).
# rc25_makefile_test.go guards the capture.
VERSION_DEFAULT := $(shell t=$$(grep -E '^var Version' internal/version/version.go 2>/dev/null | sed -E 's/^[^"]*"([^"]+)".*/\1/' 2>/dev/null); if [ "$$(printf '%s' "$$t" | grep -c .)" = 1 ] && printf '%s' "$$t" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' 2>/dev/null; then echo "$$t"; else echo unknown; fi)
# P0 (makeldovr830, makeldprov812/makedatecal821/
# maketagver819 residual): the capture guards above
# validate git/date output, but a command-line assignment
# overrides `:=` entirely, so explicit COMMIT=/DATE=/
# TAG_VERSION= bypassed every guard and baked verbatim
# into LDFLAGS -X below (probe-verified on main 6ea7c06a:
# COMMIT=not-a-commit DATE=garbage TAG_VERSION=
# not-a-version published green; DATE=2026-02-31 likewise).
# Post-validate the ldflags provenance trio regardless of
# source (override, so command-line values are checked
# too; BIN_DIR/GOFMT pattern): COMMIT exact 7-40 lower-hex
# or unknown, DATE exact calendar-valid
# YYYY-MM-DDTHH:MM:SSZ or unknown (makedatecal821 grep+awk
# shape), TAG_VERSION exact release shape or empty (no
# -X, source default); grep -c pins single-line. Genuine
# explicit values honoured byte-identical; absent
# grep/awk degrades to unknown/empty, never fake.
# Residual: shape-valid forged values, install.sh mirror
# (RELEASE_TAG=/VERSION_DEFAULT=/EFFECTIVE_VERSION=/LDFLAGS=
# override closed by makerelovr832 below).
# rc25_makefile_test.go guards the trio.
ifeq ($(shell c='$(COMMIT)'; if [ "$$(printf '%s' "$$c" | grep -c .)" = 1 ] && printf '%s' "$$c" | grep -Eq '^([0-9a-f]{7,40}|unknown)$$' 2>/dev/null; then echo ok; fi),)
override COMMIT := unknown
endif
ifeq ($(shell d='$(DATE)'; if [ "$$d" = unknown ] || { [ "$${#d}" = 20 ] && printf '%s' "$$d" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' 2>/dev/null && printf '%s' "$$d" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' 2>/dev/null; }; then echo ok; fi),)
override DATE := unknown
endif
ifeq ($(shell t='$(TAG_VERSION)'; if [ -z "$$t" ] || { [ "$$(printf '%s' "$$t" | grep -c .)" = 1 ] && printf '%s' "$$t" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' 2>/dev/null; }; then echo ok; fi),)
override TAG_VERSION :=
endif
# P0 (makerelovr832, makeldovr830 residual): VERSION_DEFAULT/
# EFFECTIVE_VERSION/LDFLAGS stayed plain `:=`, so explicit
# VERSION_DEFAULT=not-a-version / EFFECTIVE_VERSION=not-a-version
# published `orion not-a-version` exit 0 and LDFLAGS=-X ...Version=
# 9.9.9-fake baked fake provenance (probe on main 97348d6c).
# Post-validate VERSION_DEFAULT exact-shape-or-unknown and
# re-derive EFFECTIVE_VERSION/LDFLAGS with override from the
# validated values, ignoring any command-line value; genuine
# VERSION_DEFAULT honoured byte-identical, no LDFLAGS= use in
# CI/docs/scripts. Residual: shape-valid forged values,
# install.sh mirror (GOFLAGS=-ldflags closed by
# makegoflags834 above).
# rc25_makefile_test.go guards the legs.
ifeq ($(shell t='$(VERSION_DEFAULT)'; if [ "$$(printf '%s' "$$t" | grep -c .)" = 1 ] && printf '%s' "$$t" | grep -Eq '^([0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?|unknown)$$' 2>/dev/null; then echo ok; fi),)
override VERSION_DEFAULT := unknown
endif
override EFFECTIVE_VERSION := $(if $(TAG_VERSION),$(TAG_VERSION),$(VERSION_DEFAULT))
override LDFLAGS := -X $(VERSION_PKG).Commit=$(COMMIT) -X $(VERSION_PKG).BuildDate=$(DATE) $(if $(TAG_VERSION),-X $(VERSION_PKG).Version=$(TAG_VERSION))

BIN_DIR ?= bin
# P0 (makebindir793, gofmtfb756 empty-variable class):
# `?=` kept an explicitly empty or whitespace-only
# BIN_DIR (unset script variable), so build expanded
# `-o $(BIN_DIR)/orion` to `-o /orion` — as root the
# pair + seccomp launcher landed at the filesystem
# root, make exited 0 green, and bin/ kept a stale or
# absent pair; clean expanded to bare `rm -rf` and
# never removed bin/. Derive bin whenever BIN_DIR is
# empty (override, so a command-line BIN_DIR= derives
# too); an explicit non-empty BIN_DIR is honoured.
# rc25_makefile_test.go guards every shape.
ifeq ($(strip $(BIN_DIR)),)
override BIN_DIR := bin
endif

.PHONY: build install test ci race vulncheck tmp-preflight vet fmt version clean release-check check-version check-version-fallback check-changelog check-readme-counts golden

# Release gate (Audit 7, F-A7-P2-7; Audit 8, F-A8-P2-4). The
# version-vs-tag check used to be a doc-only checklist item in
# CHANGELOG.md, and the rc10 binary reported rc9 because of it.
# `make release-check` automates the mechanically checkable parts:
# `orion version` == the exact-match git tag, CHANGELOG.md has a
# heading for the tag, and the doc test counts (README banner +
# ## Tests, docs/quick-start.md ## Tests) match the suite
# (check-readme-counts runs the full suite itself, with TMPDIR=/tmp —
# the sandbox tests assume TMPDIR is under /tmp; see Audit 7 §1.1).
# It also builds orion WITHOUT ldflags and asserts the plain build
# reports the release this tree is working towards (the top
# `## [x.y.z]` heading of CHANGELOG.md) — the fallback in
# internal/version/version.go. The fallback is the version of the
# release in preparation, so it is compared against the top
# CHANGELOG heading, not the git tag: between tags the fallback is
# already the next release (rc13 while HEAD is still tagged rc12),
# and a tag comparison would fail for that whole window — which is
# exactly when the bump lands and exactly how the rc11 fallback
# survived the rc12 tag unnoticed. At gate time the top heading IS
# the tag (check-changelog enforces a heading for the tag), so the
# two comparisons coincide. It does NOT check: -race, gofmt, go
# vet, or the live DeepSeek proof — those stay manual checklist
# items in CHANGELOG.md. check-version always runs the
# freshly built $(BIN_DIR)/orion (checkbin836 below).
RELEASE_TAG := $(shell t=$$(git describe --tags --exact-match 2>/dev/null); if [ "$$(printf '%s' "$$t" | grep -c .)" = 1 ] && printf '%s' "$$t" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' 2>/dev/null; then echo "$$t"; fi)
# P0 (makerelovr832, makeldovr830 residual): RELEASE_TAG/
# RELEASE_VERSION stayed plain `:=`, so RELEASE_TAG=9.9.9 (no v)
# passed check-version on untagged HEAD and RELEASE_VERSION=
# could rescue a junk tag (probe on main 97348d6c). Post-validate
# RELEASE_TAG exact v+shape-or-empty (check-version/check-changelog
# then fail closed) and re-derive RELEASE_VERSION with override.
# Residual: shape-valid forged RELEASE_TAG (same class as
# shape-valid COMMIT=) (CHECK_BIN seam closed by
# checkbin836 below).
# rc25_makefile_test.go guards the legs.
ifeq ($(shell t='$(RELEASE_TAG)'; if [ -z "$$t" ] || { [ "$$(printf '%s' "$$t" | grep -c .)" = 1 ] && printf '%s' "$$t" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' 2>/dev/null; }; then echo ok; fi),)
override RELEASE_TAG :=
endif
override RELEASE_VERSION := $(RELEASE_TAG:v%=%)
# P0 (checkbin836, makegoflags834/makerelovr832 residual):
# CHECK_BIN ?= $(BIN_DIR)/orion let check-version certify a
# binary release-check never built — probe on main ed2d7499:
# stale bin/orion failed by default, but CHECK_BIN=fake-orion
# (command-line and environment) printing the exact tag line
# + HEAD commit passed green. Re-derive with override from
# BIN_DIR (makerelovr832 pattern) so env/command-line values
# are ignored; no CHECK_BIN use in CI/docs/scripts. Residual:
# BIN_DIR pointing elsewhere (build writes there too, so
# release-check stays consistent; standalone check-version
# is not the full gate), shape-valid forged version line.
# rc25_makefile_test.go guards the leg.
override CHECK_BIN := $(BIN_DIR)/orion

release-check: build check-version check-version-fallback check-changelog check-readme-counts
	@echo "release-check: PASS — orion version matches $(RELEASE_TAG), plain build reports the fallback release, CHANGELOG has the tag heading, doc counts match the suite"

# P0 (makeverstat772): both version legs extracted the
# version through `version | awk`, and recipes run /bin/sh
# (no pipefail), so the pipeline status was awk's and the
# binary's own exit status was discarded — a binary
# printing the correct `orion <version>` line and then
# exiting nonzero (panic after print, broken wrapper,
# half-installed pair) passed the release gate green, the
# fmtgate721 discarded-status class on the release-truth
# side. Each leg now captures the raw output and its
# status separately and fails naming the nonzero status
# before comparing; the $2 parse runs on the captured
# output, whose failure still mismatches and fails.
# Comparisons and PASS lines unchanged.
# rc25_makefile_test.go guards both legs.
# P0 (makechkver828, instsanver827 Makefile mirror residual):
# check-version compared only field $2, so a stale binary from
# another commit carrying the tag version, any program printing
# the right second field, or a correct line plus junk passed
# release-check green (probe: notorion/deadbee/multiline all
# exit 0). It now also fails on non-single-line output,
# field1 != orion, and (COMMIT known) a commit token that
# neither equals COMMIT nor extends it with lower-hex only
# (full vcs.revision fallback), length <= 40. Built date not
# bound: standalone check-version re-derives DATE at parse
# time, legitimately unlike the build-time date. Residual:
# explicit COMMIT= override, shape-valid forged extension.
# rc25_makefile_test.go guards the leg.
check-version:
	@perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace bin/orion by name; chmod 0755 or 1777 the repo dir (makebuildperm789)"; exit 1;; esac
	@test -n "$(RELEASE_TAG)" || { echo "release-check: FAIL — HEAD is not exactly on a git tag (git describe --tags --exact-match failed); tag the commit before release-check"; exit 1; }
	@bin="$(CHECK_BIN)"; case "$$bin" in /*) ;; *) bin="./$$bin";; esac; \
	test -x "$$bin" || { echo "release-check: FAIL — no executable binary at $$bin (run make build first)"; exit 1; }; \
	raw="$$($$bin version)"; vstatus=$$?; \
	test $$vstatus -eq 0 || { echo "release-check: FAIL — $$bin version exited $$vstatus (output: '$$raw'); a binary that cannot report its version cleanly is not releasable; do not push"; exit 1; }; \
	lines="$$(printf '%s\n' "$$raw" | grep -c .)"; \
	test "$$lines" = 1 || { echo "release-check: FAIL — $$bin version printed $$lines lines (output: '$$raw'), expected one 'orion <version> ...' line; do not push"; exit 1; }; \
	prog="$$(printf '%s\n' "$$raw" | awk '{print $$1}')"; \
	test "$$prog" = orion || { echo "release-check: FAIL — $$bin version reports '$$raw', not an 'orion <version> ...' line; do not push"; exit 1; }; \
	got="$$(printf '%s\n' "$$raw" | awk '{print $$2}')"; \
	test "$$got" = "$(RELEASE_VERSION)" || { echo "release-check: FAIL — orion version reports '$$got' but the tag is '$(RELEASE_TAG)' (expected '$(RELEASE_VERSION)'); do not push"; exit 1; }; \
	commit_tok="$$(printf '%s\n' "$$raw" | awk '{for(i=1;i<NF;i++) if($$i=="commit"){print $$(i+1); exit}}')"; \
	if [ "$(COMMIT)" != unknown ]; then case "$$commit_tok" in "$(COMMIT)"*) rest="$${commit_tok#$(COMMIT)}"; case "$$rest" in *[!0-9a-f]*) echo "release-check: FAIL — orion version reports commit '$$commit_tok' but HEAD is '$(COMMIT)' (stale pair or ldflags drift); do not push"; exit 1;; esac; test "$${#commit_tok}" -le 40 || { echo "release-check: FAIL — orion version reports commit '$$commit_tok' but HEAD is '$(COMMIT)' (stale pair or ldflags drift); do not push"; exit 1; };; *) echo "release-check: FAIL — orion version reports '$$raw' without commit '$(COMMIT)' (stale pair or ldflags drift); do not push"; exit 1;; esac; fi; \
	echo "release-check: orion version '$$got' matches tag '$(RELEASE_TAG)'"

# check-version-fallback (Audit 8, F-A8-P2-4): the fallback in
# internal/version/version.go was still 0.2.0-rc11 at the rc12 tag,
# so a plain `go build` binary misreported the version — and
# release-check never saw it, because it only ever ran the
# Makefile-built (ldflags) binary. This builds orion with NO ldflags
# and asserts the binary reports the release this tree is working
# towards: the version in the top `## [x.y.z]` heading of
# CHANGELOG.md. It must FAIL on a stale fallback (e.g. fallback
# rc11 under an rc13 heading) and PASS once the fallback is bumped.
# (Do NOT put `#` comment lines inside the recipe below: a comment
# line has no trailing backslash, so it splits the backslash-
# continued recipe into two shells and the second shell loses $tmp.)
check-version-fallback:
	@tmp="$$(mktemp -d)"; \
	trap 'rm -rf "$$tmp"' EXIT INT TERM; \
	$(GO) build -trimpath -o "$$tmp/orion-plain" ./cmd/orion || { echo "release-check: FAIL — plain build without ldflags failed"; exit 1; }; \
	raw="$$("$$tmp/orion-plain" version)"; vstatus=$$?; \
	test $$vstatus -eq 0 || { echo "release-check: FAIL — plain build version exited $$vstatus (output: '$$raw'); a binary that cannot report its version cleanly is not releasable; do not push"; exit 1; }; \
	got="$$(printf '%s\n' "$$raw" | awk '{print $$2}')"; \
	want="$$(sed -n 's/^## \[\([0-9][^]]*\)\].*/\1/p' CHANGELOG.md | head -1)"; \
	test -n "$$want" || { echo "release-check: FAIL — no '## [x.y.z]' heading found in CHANGELOG.md"; exit 1; }; \
	test "$$got" = "$$want" || { echo "release-check: FAIL — plain build (no ldflags) reports '$$got' but the top CHANGELOG heading is '[$$want]'; bump the fallback in internal/version/version.go to $$want; do not push"; exit 1; }; \
	echo "release-check: plain build (no ldflags) reports '$$got', matching the top CHANGELOG heading '[$$want]'"

check-changelog:
	@test -n "$(RELEASE_TAG)" || { echo "release-check: FAIL — HEAD is not exactly on a git tag; tag the commit before release-check"; exit 1; }
	@grep -q "^## \[$(RELEASE_VERSION)\]" CHANGELOG.md || { echo "release-check: FAIL — CHANGELOG.md has no '## [$(RELEASE_VERSION)]' heading for the tag; retitle the [Unreleased] section first"; exit 1; }
	@echo "release-check: CHANGELOG.md has a '## [$(RELEASE_VERSION)]' heading"

# check-readme-counts parses the doc counts (README banner, README
# ## Tests, docs/quick-start.md ## Tests — the quick-start statement
# went stale unpinned in round 13) with grep -o (no `.*`,
# so a greedy prefix cannot split a thousands-separated number — an
# earlier sed form parsed "1,105" as "5") and reduces them to bare
# digits with awk, which always ends the line with a newline: the
# tr/sed form left no trailing newline, so the appended counts
# ran together into one unterminated line and POSIX `read` refused
# it (n=0). EVERY match of each statement shape is compared, never
# head -1: a second stale statement must not hide behind a correct
# first one (fix round 1). The digit reduction is awk gsub per
# line, NOT tr -cs '0-9' ' ': tr also turns the newline between
# two grep -o matches into a space, collapsing every match into
# one line whose later fields awk never prints — first-match
# evasion through the back door, proven by mutation probe. Only
# the environment-independent numbers are compared — total, fail, and the package pair (green/total,
# counted from the `ok` / `? [no test files]` lines of the -v log).
# The pass/skip split is deliberately NOT compared: it varies by
# host (the disabled-endpoint tests skip on the laptop while pprof
# is live, ollama presence flips its smoke test), so comparing it
# against the docs' reference split made release-check unpassable
# outside the reference environment (fix round 1). The docs' split
# itself stays pinned by TestReadmeCounts' known-skip set.
# (Do NOT put `#` comment lines inside the recipe below:
# a comment line has no trailing backslash, so it splits the
# backslash-continued recipe into two shells and the second shell
# loses $tmp.)
check-readme-counts:
	@tmp="$$(mktemp -d)"; \
	if ! TMPDIR=/tmp $(GO) test -count=1 -v ./... >"$$tmp/test-v.log" 2>&1; then echo "release-check: FAIL — test suite did not pass; log kept at $$tmp/test-v.log"; tail -20 "$$tmp/test-v.log"; exit 1; fi; \
	pass=$$(grep -c '^--- PASS: ' "$$tmp/test-v.log" || true); \
	fail=$$(grep -c '^--- FAIL: ' "$$tmp/test-v.log" || true); \
	skip=$$(grep -c '^--- SKIP: ' "$$tmp/test-v.log" || true); \
	total=$$((pass + fail + skip)); \
	green=$$(grep -c '^ok[[:space:]]' "$$tmp/test-v.log" || true); \
	notest=$$(grep -c '^?[[:space:]]' "$$tmp/test-v.log" || true); \
	pkgs=$$((green + notest)); \
	echo "release-check: suite counted $$total total ($$pass pass, $$fail fail, $$skip skip), $$green/$$pkgs packages"; \
	grep -o '([0-9][0-9,]* tests total — [0-9][0-9,]* pass, [0-9][0-9,]* fail, [0-9][0-9,]* skip in the reference environment; [0-9][0-9]*/[0-9][0-9]* packages)' README.md | awk '{gsub(/,/,""); gsub(/[^0-9]+/," "); print $$1, $$3, $$5, $$6}' > "$$tmp/banner-counts.txt"; \
	grep -o '[0-9][0-9]*/[0-9][0-9]* packages, [0-9][0-9,]* tests total ([0-9][0-9,]* passing, [0-9][0-9,]* failing, [0-9][0-9,]* skipped in the reference environment)' README.md | awk '{gsub(/,/,""); gsub(/[^0-9]+/," "); print $$3, $$5, $$1, $$2}' > "$$tmp/readme-counts.txt"; \
	grep -o '[0-9][0-9]*/[0-9][0-9]* packages, [0-9][0-9,]* tests total ([0-9][0-9,]* passing, [0-9][0-9,]* failing, [0-9][0-9,]* skipped in the reference environment)' docs/quick-start.md | awk '{gsub(/,/,""); gsub(/[^0-9]+/," "); print $$3, $$5, $$1, $$2}' > "$$tmp/quick-counts.txt"; \
	nb=$$(grep -c . "$$tmp/banner-counts.txt" || true); nr=$$(grep -c . "$$tmp/readme-counts.txt" || true); nq=$$(grep -c . "$$tmp/quick-counts.txt" || true); \
	ok=1; \
	cat "$$tmp/banner-counts.txt" "$$tmp/readme-counts.txt" "$$tmp/quick-counts.txt" > "$$tmp/doc-counts.txt" || ok=0; \
	n=0; \
	while read -r rtotal rfail rgreen rpkgs; do \
		n=$$((n + 1)); \
		if [ "$$rtotal" != "$$total" ] || [ "$$rfail" != "$$fail" ] || [ "$$rgreen" != "$$green" ] || [ "$$rpkgs" != "$$pkgs" ]; then \
			echo "release-check: FAIL — doc count #$$n (README banner, README ## Tests, quick-start ## Tests; every match checked) says $$rtotal total, $$rfail fail, $$rgreen/$$rpkgs packages but the suite counted $$total total, $$fail fail, $$green/$$pkgs packages; update README.md and docs/quick-start.md first"; \
			ok=0; \
		fi; \
	done < "$$tmp/doc-counts.txt"; \
	if [ "$$nb" -lt 1 ] || [ "$$nr" -lt 1 ] || [ "$$nq" -lt 1 ]; then echo "release-check: FAIL — could not parse every doc test count (banner $$nb, README ## Tests $$nr, quick-start ## Tests $$nq); a statement format changed"; ok=0; fi; \
	test "$$ok" = 1 || exit 1; \
	rm -rf "$$tmp"; \
	echo "release-check: doc test counts match the suite ($$total total, $$fail fail, $$green/$$pkgs packages; $$n statements checked, pass/skip split $$pass/$$skip on this host not compared — environment-dependent)"

# P0 (makebuildperm789, makeparperm785/ciparperm788 residual):
# build and check-version bind the cwd mode like the evidence
# gates. In a world-writable non-sticky repo dir anyone can
# rename-replace bin/orion after build writes the release pair,
# and check-version then executes the planted binary printing
# the correct version line — release gate green on bytes nobody
# built, and the replaced pair is what deploys. Both recipes
# first refuse that cwd; sticky 1777 and 0775/0755 unchanged.
# rc25_makefile_test.go guards both recipes.
build:
	@perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace bin/orion by name; chmod 0755 or 1777 the repo dir (makebuildperm789)"; exit 1;; esac
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/orion ./cmd/orion
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/oriond ./cmd/oriond
	# The seccomp launcher MUST be built by the normal build:
	# code_exec/MCP confinement is always on and an opted-in
	# shell_exec sandbox fails closed (F-A3-1) without
	# orion-seccomp, so a build that forgets the launcher ships
	# broken confinement. CGO_ENABLED=0
	# keeps it static, so it runs inside the chroot (see
	# internal/sandbox/seccomp.go).
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/orion-seccomp ./internal/sandbox/cmd/launcher

install:
	./install.sh

# test/CI S3 (census entry 8): make test runs the suite the way
# CI does — TMPDIR pinned to /tmp (sandbox tests assume TMPDIR
# under /tmp; a TMPDIR under $HOME is fail-by-design for direct
# `go test`, I5, and is never fixed by weakening the sandbox),
# display variables unset (reference env; helpers also clear
# them), and CI's -timeout 20m. make ci below mirrors ci.yml
# gate-for-gate (go-ci: one definition, two callers). S4: both
# carry CI's -shuffle=on -count=1, so order dependence and
# cached-PASS replay surface locally the same way they do in CI.
# P0 (makeinv707): make test also mirrors CI's SHA-bound failure
# inventory (ciinv696) — -json is instrumentation only, gate
# flags unchanged; the inventory renders via tools/testinventory
# bound to HEAD into test-inventory.md and is printed, and the
# recipe exits with the test status (an inventory-tool failure
# on a green run also fails, matching CI). A local reproduction
# of a red job is therefore classified evidence, not raw text.
# Trade-off: suite output appears as the inventory at the end,
# not streamed live — same as the CI job.
# P0 (makeinvfail718): mirror ciinvfail714 locally — a
# testinventory render failure (exit 2, stderr only) used to
# leave an EMPTY test/race inventory here, in the make ci test
# leg and in make race, with the error lost and inv_status
# masked on a red suite. All three legs now capture inventory
# stderr (test/race-inventory.err) and, when the rendered
# inventory is empty, write the fallback SHA-bound inventory
# (commit, unknown outside a checkout, never fabricated;
# toolchain; UTC time; suite/race + inventory exit statuses;
# inventory error text; never raw events) before printing.
# Exit semantics and gate commands/flags unchanged.
# P0 (makefence735, cifence734 residual): every local
# inventory that embeds a raw gate log (ci format/vet/build
# logs, vuln scan log, test/ci-test/race fallback error text)
# rendered it between fixed ``` fences. The log is
# repo-controlled text (gofmt lists paths; vet/build/
# govulncheck quote paths and identifiers; the fallback
# embeds testinventory stderr), so one ``` line in it closed
# the fence and forged markdown -- up to a fake inventory
# heading/exit-status -- in the SHA-bound local inventory,
# diverging from the CI evidence cifence734 fixed. Logs now
# render as indented code blocks (sed prefix), which no log
# line can terminate. Gate commands, statuses, provenance,
# inventory names and exit semantics unchanged.
# rc25_makefile_test.go guards every inventory render.
# P0 (makeinvpub746, cipub743 local residual): every local
# inventory block write discarded its status, so green gates
# with an unwritable inventory path exited 0 / printed PASS
# with zero retained SHA-bound evidence. All seven writes
# (test/ci-test/race fallbacks, ci format/vet/build,
# vulncheck) now fold failure into the target status
# (ci: status, gates still all run; test/race/vulncheck:
# inv_status, gate status wins when red), mirroring cipub743.
# Gate commands, inventory content/names unchanged.
# rc25_makefile_test.go guards every inventory write.
# P0 (makecat754, makeinvpub746 sibling residual): the seven
# inventory PRINTS (cat *-inventory.md in test, ci x4, race,
# vulncheck) still discarded their status, so a green gate
# whose print failed (stdout ENOSPC/broken pipe under
# `make ci > log`, unreadable evidence) exited 0 / printed
# PASS with the SHA-bound evidence never shown. Prints now
# fold into the same status the writes fold into.
# check-readme-counts likewise discarded its doc-counts cat:
# a failed cat left zero statements checked yet PASSed
# (nb/nr/nq count the source files, not the cat result);
# ok is initialised before the cat and folds its failure.
# Gate commands, inventory content/names unchanged.
# rc25_makefile_test.go guards every inventory print.
# P0 (makeblock763, ciblock762 Makefile residual): the seven
# inventory blocks were brace groups, whose exit status is
# only their last command (the sed render), so header/
# provenance echo failures under set +e were discarded and a
# green gate with a full disk mid-block exited 0 with a
# truncated headerless SHA-bound inventory. Each block is now
# a plain ( set -e; ... ) subshell whose status is captured
# into block_status and folded into the same status the write
# folded into; the ( set -e; ... ) > file || status=1 form
# does not work (errexit is suppressed inside an AND-OR list,
# dash and bash both). Gate commands, inventory content/names
# unchanged. rc25_makefile_test.go guards every block.
# P0 (makesub770, cisub768 Makefile residual): provenance
# lines embedded $$($(GO) version) / $$(date ...) inside
# echo, and a failing substitution does not fail echo --
# errexit in the makeblock763 subshell never fires, so a
# green gate published a SHA-bound inventory with blank
# toolchain/time provenance and exited 0. Each block now
# captures toolchain and timestamp as standalone
# assignments (a failed substitution exits the subshell
# nonzero, so the block_status fold fires) and echoes the
# variables; inventory bytes on success are unchanged.
# Commit keeps its intentional unknown fallback. Gate
# commands, statuses and names unchanged.
# rc25_makefile_test.go guards every capture and echo.
# P0 (makecommit803, makeprov795 class): the commit line
# was the one provenance field never captured -- it embedded
# $$(git rev-parse HEAD ... || echo unknown) inside echo, and
# the fallback fires only on nonzero exit, so a git exiting
# 0 printing ---/empty/invisible/whitespace published
# near-blank commit provenance in the SHA-bound inventory
# and the green gate exited 0. Each block now captures
# commit, maps any capture with no ASCII alphanumeric to
# the intentional unknown fallback (never a fabricated SHA,
# gate exit semantics unchanged), and echoes the variable;
# inventory bytes on success are unchanged for a real SHA.
# rc25_makefile_test.go guards every block.
# P0 (makesha808, cisha807 Makefile mirror): the
# any-alnum case accepted commit=a / deadbeef /
# uppercase-40, publishing a "SHA-bound" inventory
# whose commit line was not a SHA. Each block now
# requires exactly 40 lower-hex, else the intentional
# unknown fallback (local, no GITHUB_SHA; never a
# fabricated SHA, gate semantics unchanged); bytes
# for a real SHA unchanged.
# P0 (makeprov811, ciprov810 Makefile mirror): toolchain/
# timestamp guards required only one ASCII alnum, so a
# wrapper go/date exiting 0 with a/unknown/not-a-date
# published fake provenance in the SHA-bound inventory,
# green. Each block now guards the exact genuine shape
# (go version go...; YYYY-MM-DDTHH:MM:SSZ) under the
# same set -e; inventory bytes on success unchanged.
# rc25_makefile_test.go guards every block.
# P0 (maketool815, citool814 Makefile mirror): that
# toolchain guard was still prefix-only
# ("go version go"*), so a wrapper go exiting 0 with
# `go version go`, `go version goevil` or version-less
# output published fake toolchain provenance in the
# SHA-bound inventory, green. Each block now guards the
# exact genuine shape (release or devel, with os/arch)
# under the same set -e, POSIX sh via grep -Eq
# (fail-closed); inventory bytes on a genuine toolchain
# unchanged. Residual: shape-valid forged version.
# rc25_makefile_test.go guards every block and executes
# each guard line.
# P0 (makedaterange817, cidaterange816 Makefile mirror):
# the checked/scanned timestamp guard was digit-shape
# only, so a wrapper date exiting 0 with
# 9999-99-99T99:99:99Z published an impossible timestamp
# in the SHA-bound inventory, green. Each block now
# guards range-valid month 01-12, day 01-31, hour
# 00-23, minute/second 00-59 under the same set -e,
# POSIX sh via grep -Eq (fail-closed, length pinned
# against multiline first-line-valid values); inventory
# bytes on a genuine date unchanged. Residual:
# range-valid forged date, install.sh date mirror.
# rc25_makefile_test.go guards every block and executes
# each guard line. (Feb-31/leap/year-0000 closed by
# makedatecal821 below.)
# P0 (makedatecal821, cidatecal820 Makefile mirror): the
# checked/scanned guard was range-valid only, so a wrapper
# date exiting 0 with 2026-02-31, non-leap 2026-02-29,
# 2026-04-31 or 0000-01-01 published an impossible
# timestamp in the SHA-bound inventory, green. Each block
# now also guards calendar-valid year >= 1, 30-day months,
# Feb leap rule 4/100/400 under the same set -e, POSIX sh
# via awk (fail-closed, length pinned as before);
# inventory bytes on a genuine date unchanged. Residual:
# calendar-valid forged date, install.sh date mirror.
# rc25_makefile_test.go guards every block and executes
# each guard line.
# P0 (makelink780, cilink779 Makefile mirror): every gate
# recipe below (test, ci, race, vulncheck, golden, fmt)
# writes its log/inventory with a shell redirect, which
# follows a pre-existing symlink at that path. A planted
# format.log -> /dev/null discards the gofmt listing, so
# the -s checks read empty and the gate exits 0 over
# unformatted files; the same link at *-inventory.md
# publishes blank SHA-bound evidence green, and at
# test/race-events.json renders an empty-events inventory
# over an unclassified suite (ciinvfail714/cipub743
# class, path-identity side). Each recipe removes its
# output paths before writing them — test/ci-test/race
# again after the suite, before rendering, since repo
# code executes in between — so redirects always create
# real files; a planted directory still fails the
# redirect and folds red via the existing status folds.
# Gate commands, statuses, names and exit semantics
# unchanged. rc25_makefile_test.go guards every removal.
# P0 (makeparperm785, invparperm784/makelink780 residual):
# makelink780 removes planted output symlinks, but no gate
# recipe bound the cwd mode. In a world-writable non-sticky
# repo dir anyone can rename-replace format.log,
# *-inventory.md or *-events.json between the rm/redirect
# and the -s/cat/grep read, forging clean SHA-bound
# evidence green. Each gate recipe (test, ci, race,
# vulncheck, golden, fmt) first refuses that cwd (other-
# write without sticky in `ls -ld .`, fail-closed when
# unreadable); sticky 1777 and 0775/0755 are unchanged.
# Gate commands, statuses, names unchanged.
# rc25_makefile_test.go guards every recipe.
test:
	@set +e; \
	perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the repo dir (makeparperm785)"; exit 1;; esac; \
	rm -f test-events.json test-inventory.md test-inventory.err; \
	env -u DISPLAY -u WAYLAND_DISPLAY TMPDIR=/tmp $(GO) test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json; \
	status=$$?; \
	rm -f test-inventory.md test-inventory.err; \
	$(GO) run ./tools/testinventory -sha "$$(git rev-parse HEAD)" test-events.json > test-inventory.md 2> test-inventory.err; \
	inv_status=$$?; \
	if [ ! -s test-inventory.md ]; then \
	( set -e; \
	toolchain=$$($(GO) version); \
	printf '%s' "$$toolchain" | grep -Eq '^go version (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \
	checked=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	[ "$${#checked}" -eq 20 ] && printf '%s' "$$checked" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' "$$checked" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \
	echo "# test failure inventory (render failed)"; \
	echo; \
	commit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \
	case "$$commit" in *[!0-9a-f]*) commit=unknown;; esac; [ "$${#commit}" -eq 40 ] || commit=unknown; \
	echo "- commit: $$commit"; \
	echo "- toolchain: $$toolchain"; \
	echo "- checked (UTC): $$checked"; \
	echo "- test exit status: $$status"; \
	echo "- inventory exit status: $$inv_status"; \
	echo; \
	echo "testinventory produced no inventory; this result is unclassified (makeinvfail718). Inventory error:"; \
	echo; \
	sed 's/^/    /' test-inventory.err; \
	) > test-inventory.md; block_status=$$?; \
	if [ $$block_status -ne 0 ]; then inv_status=1; fi; \
	fi; \
	cat test-inventory.md || inv_status=1; \
	if [ $$status -ne 0 ]; then exit $$status; fi; \
	exit $$inv_status

# test/CI S6 (census entry 10, D8): /tmp capacity preflight.
# The suite writes through ~984 TempDir sites onto what is a
# 512M tmpfs on the VM; a full /tmp used to surface mid-suite
# as a testlog-write failure after PASS lines, attributable
# to nothing. make ci now fails FIRST with a named harness
# error when free space is under the floor (256MiB = half the
# censused tmpfs; a floor, not a measured suite footprint).
# Override with ORION_TMP_MIN_FREE_KB. This is a local harness
# gate, not a ci.yml gate: in CI an ENOSPC failure is excluded
# from the flake count only on the verbatim log line (I3).
ORION_TMP_MIN_FREE_KB ?= 262144
# P0 (tmpfloor751): the floor was never validated — an
# explicitly empty, non-numeric, or negative
# ORION_TMP_MIN_FREE_KB (the unset-script-variable shape; an
# empty environment variable survives ?= because GNU make
# imports it as defined) made the -lt test builtin error
# inside the if, which read as false and fell through to
# "preflight ok" exit 0: the ENOSPC gate silently disabled,
# and make ci depends on it. Floor and df reading are now
# digits-only checked before comparing (a >15-digit floor
# cannot fit the shell integer test and is red by
# construction, never an overflowed false ok); anything else
# is the named harness FAIL. Default and valid overrides
# unchanged. rc25_makefile_test.go guards every floor shape.
tmp-preflight:
	@free_kb=$$(df -Pk /tmp | awk 'NR==2 {print $$4}'); \
	floor="$(ORION_TMP_MIN_FREE_KB)"; \
	case "$$floor" in ''|*[!0-9]*) echo "harness: /tmp ENOSPC preflight FAIL — ORION_TMP_MIN_FREE_KB '$$floor' is not a non-negative integer KiB floor; refusing to run with the ENOSPC gate disabled (tmpfloor751)"; exit 1;; esac; \
	case "$$free_kb" in ''|*[!0-9]*) echo "harness: /tmp ENOSPC preflight FAIL — could not read free space on /tmp (df -Pk /tmp gave '$$free_kb')"; exit 1;; esac; \
	if [ "$${#floor}" -gt 15 ] || [ "$$free_kb" -lt "$$floor" ]; then echo "harness: /tmp ENOSPC preflight FAIL — /tmp has $$free_kb KiB free, need at least $$floor KiB (census entry 10: 512M tmpfs fills mid-suite); free space or set ORION_TMP_MIN_FREE_KB"; exit 1; fi; \
	echo "harness: /tmp preflight ok — $$free_kb KiB free (floor $$floor KiB)"

# P0 (makecisplit709): make ci gates are independent, mirroring
# the split CI jobs (cisplit694/civetsplit708). Four sequential
# recipes let make stop at the first failure, so a local gofmt
# failure suppressed vet, build and test — the same blackout
# upgrade/audit/CI.md P0 recorded for 15 CI runs, and RELEASE.md
# P0.1 requires independent formatting/build/vet/suite results.
# One recipe now runs every gate, collects each status under a
# named header, and exits nonzero if any gate failed. The test
# leg also mirrors make test's SHA-bound inventory (makeinv707):
# -json is instrumentation only, gate flags unchanged, and an
# inventory-tool failure on a green suite fails the target.
# race/vulncheck stay separate targets (Atlas's owed decision,
# cimirror703 — not taken here).
# P0 (makegateinv715): the gofmt/vet/build legs mirror the CI
# jobs' SHA-bound inventories too (cigateinv710), same shape as
# make vulncheck (makevulninv712): capture the gate output, head
# format/vet/build-inventory.md with commit (unknown outside a
# checkout, never a fabricated SHA), toolchain, UTC check time
# and the exact exit status, print it, and fail the target if
# any gate failed. They were the last local P0.1 legs still
# raw-only, so a local reproduction of a red format/vet/build
# job left no classifiable evidence. The gofmt leg also stops
# discarding gofmt's exit status: it captured only stdout, so a
# syntax-error file (gofmt exit 2, error on stderr, empty
# stdout) passed the local gofmt gate green on an unparseable
# tree — gofmt's own nonzero status now wins, else 1 when files
# are listed, else 0, same semantics as the CI format job.
# Gate commands unchanged. The test leg's render-failure
# fallback is makeinvfail718 (see make test above).
ci: tmp-preflight
	@status=0; \
	perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the repo dir (makeparperm785)"; exit 1;; esac; \
	echo "== gofmt"; \
	rm -f format.log format-inventory.md; \
	$(GOFMT) -l . > format.log 2>&1; \
	gofmt_status=$$?; \
	if [ $$gofmt_status -ne 0 ]; then fstatus=$$gofmt_status; elif [ -s format.log ]; then fstatus=1; else fstatus=0; fi; \
	( set -e; \
	toolchain=$$($(GO) version); \
	printf '%s' "$$toolchain" | grep -Eq '^go version (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \
	checked=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	[ "$${#checked}" -eq 20 ] && printf '%s' "$$checked" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' "$$checked" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \
	echo "# gofmt inventory"; \
	echo; \
	commit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \
	case "$$commit" in *[!0-9a-f]*) commit=unknown;; esac; [ "$${#commit}" -eq 40 ] || commit=unknown; \
	echo "- commit: $$commit"; \
	echo "- toolchain: $$toolchain"; \
	echo "- checked (UTC): $$checked"; \
	echo "- exit status: $$fstatus"; \
	echo; \
	sed 's/^/    /' format.log; \
	) > format-inventory.md; block_status=$$?; \
	if [ $$block_status -ne 0 ]; then status=1; fi; \
	cat format-inventory.md || status=1; \
	if [ $$fstatus -ne 0 ]; then status=1; fi; \
	echo "== vet"; \
	rm -f vet.log vet-inventory.md; \
	$(GO) vet ./... > vet.log 2>&1; \
	vstatus=$$?; \
	( set -e; \
	toolchain=$$($(GO) version); \
	printf '%s' "$$toolchain" | grep -Eq '^go version (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \
	checked=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	[ "$${#checked}" -eq 20 ] && printf '%s' "$$checked" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' "$$checked" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \
	echo "# go vet inventory"; \
	echo; \
	commit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \
	case "$$commit" in *[!0-9a-f]*) commit=unknown;; esac; [ "$${#commit}" -eq 40 ] || commit=unknown; \
	echo "- commit: $$commit"; \
	echo "- toolchain: $$toolchain"; \
	echo "- checked (UTC): $$checked"; \
	echo "- exit status: $$vstatus"; \
	echo; \
	sed 's/^/    /' vet.log; \
	) > vet-inventory.md; block_status=$$?; \
	if [ $$block_status -ne 0 ]; then status=1; fi; \
	cat vet-inventory.md || status=1; \
	if [ $$vstatus -ne 0 ]; then status=1; fi; \
	echo "== build"; \
	rm -f build.log build-inventory.md; \
	$(GO) build ./... > build.log 2>&1; \
	bstatus=$$?; \
	( set -e; \
	toolchain=$$($(GO) version); \
	printf '%s' "$$toolchain" | grep -Eq '^go version (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \
	checked=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	[ "$${#checked}" -eq 20 ] && printf '%s' "$$checked" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' "$$checked" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \
	echo "# go build inventory"; \
	echo; \
	commit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \
	case "$$commit" in *[!0-9a-f]*) commit=unknown;; esac; [ "$${#commit}" -eq 40 ] || commit=unknown; \
	echo "- commit: $$commit"; \
	echo "- toolchain: $$toolchain"; \
	echo "- checked (UTC): $$checked"; \
	echo "- exit status: $$bstatus"; \
	echo; \
	sed 's/^/    /' build.log; \
	) > build-inventory.md; block_status=$$?; \
	if [ $$block_status -ne 0 ]; then status=1; fi; \
	cat build-inventory.md || status=1; \
	if [ $$bstatus -ne 0 ]; then status=1; fi; \
	echo "== test"; \
	rm -f test-events.json test-inventory.md test-inventory.err; \
	env -u DISPLAY -u WAYLAND_DISPLAY TMPDIR=/tmp $(GO) test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json; \
	tstatus=$$?; \
	rm -f test-inventory.md test-inventory.err; \
	$(GO) run ./tools/testinventory -sha "$$(git rev-parse HEAD)" test-events.json > test-inventory.md 2> test-inventory.err; \
	inv_status=$$?; \
	if [ ! -s test-inventory.md ]; then \
	( set -e; \
	toolchain=$$($(GO) version); \
	printf '%s' "$$toolchain" | grep -Eq '^go version (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \
	checked=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	[ "$${#checked}" -eq 20 ] && printf '%s' "$$checked" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' "$$checked" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \
	echo "# test failure inventory (render failed)"; \
	echo; \
	commit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \
	case "$$commit" in *[!0-9a-f]*) commit=unknown;; esac; [ "$${#commit}" -eq 40 ] || commit=unknown; \
	echo "- commit: $$commit"; \
	echo "- toolchain: $$toolchain"; \
	echo "- checked (UTC): $$checked"; \
	echo "- test exit status: $$tstatus"; \
	echo "- inventory exit status: $$inv_status"; \
	echo; \
	echo "testinventory produced no inventory; this result is unclassified (makeinvfail718). Inventory error:"; \
	echo; \
	sed 's/^/    /' test-inventory.err; \
	) > test-inventory.md; block_status=$$?; \
	if [ $$block_status -ne 0 ]; then status=1; fi; \
	fi; \
	cat test-inventory.md || status=1; \
	if [ $$tstatus -ne 0 ] || [ $$inv_status -ne 0 ]; then status=1; fi; \
	if [ $$status -ne 0 ]; then echo "make ci: FAIL — one or more gates failed (every gate ran; see above)"; exit 1; fi; \
	echo "make ci: PASS — gofmt, vet, build, test"

# P0 (cimirror703): local mirrors of the ciracevuln702 CI jobs
# (RELEASE.md P0.1 independent race + vulnerability results), so
# a red job is reproducible before push with the same gate
# flags and the same pinned scanner instead of first seen in
# Actions. race carries make test's reference env plus
# CGO_ENABLED=1 (the detector requires cgo; CI sets it
# explicitly too) and no -shuffle, matching the CI job.
# vulncheck uses the go run form of the same pinned scanner
# version CI installs, so nothing lands in GOPATH/bin; it
# needs network for the module and the vulnerability database.
# Neither target is a make ci dependency yet: folding a long
# race run plus a network scan into every local ci is Atlas's
# owed decision (ciracevuln702 status), not taken here.
# P0 (makeinv707): race mirrors the CI race job's SHA-bound
# inventory too (ciraceinv704), same shape as make test above:
# -json instrumentation only, race-inventory.md bound to HEAD,
# exit with the race status. Render-failure fallback:
# makeinvfail718 (see make test above).
race:
	@set +e; \
	perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the repo dir (makeparperm785)"; exit 1;; esac; \
	rm -f race-events.json race-inventory.md race-inventory.err; \
	env -u DISPLAY -u WAYLAND_DISPLAY TMPDIR=/tmp CGO_ENABLED=1 $(GO) test -race -count=1 -timeout 75m -json ./... > race-events.json; \
	status=$$?; \
	rm -f race-inventory.md race-inventory.err; \
	$(GO) run ./tools/testinventory -sha "$$(git rev-parse HEAD)" race-events.json > race-inventory.md 2> race-inventory.err; \
	inv_status=$$?; \
	if [ ! -s race-inventory.md ]; then \
	( set -e; \
	toolchain=$$($(GO) version); \
	printf '%s' "$$toolchain" | grep -Eq '^go version (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \
	checked=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	[ "$${#checked}" -eq 20 ] && printf '%s' "$$checked" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' "$$checked" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \
	echo "# race failure inventory (render failed)"; \
	echo; \
	commit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \
	case "$$commit" in *[!0-9a-f]*) commit=unknown;; esac; [ "$${#commit}" -eq 40 ] || commit=unknown; \
	echo "- commit: $$commit"; \
	echo "- toolchain: $$toolchain"; \
	echo "- checked (UTC): $$checked"; \
	echo "- race exit status: $$status"; \
	echo "- inventory exit status: $$inv_status"; \
	echo; \
	echo "testinventory produced no inventory; this result is unclassified (makeinvfail718). Inventory error:"; \
	echo; \
	sed 's/^/    /' race-inventory.err; \
	) > race-inventory.md; block_status=$$?; \
	if [ $$block_status -ne 0 ]; then inv_status=1; fi; \
	fi; \
	cat race-inventory.md || inv_status=1; \
	if [ $$status -ne 0 ]; then exit $$status; fi; \
	exit $$inv_status

# P0 (makevulninv712): vulncheck mirrors the CI vuln job's
# SHA-bound inventory too (civulninv706), same shape as make
# test/race above: capture the scan output, head
# vuln-inventory.md with commit (unknown outside a checkout,
# never a fabricated SHA), pinned scanner, toolchain, UTC scan
# time and exit status, print it, and exit with the scan
# status. It was the last local P0.1 mirror still raw-only, so
# a local reproduction of a red vuln job left no classifiable
# evidence (RELEASE.md P0.1 classify each failure, Deployment
# truth #1 exact compiler/scanner). Gate unchanged: same
# pinned scanner, same ./... scope.
vulncheck:
	@set +e; \
	perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the repo dir (makeparperm785)"; exit 1;; esac; \
	rm -f vuln-scan.log vuln-inventory.md; \
	$(GO) run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./... > vuln-scan.log 2>&1; \
	status=$$?; \
	inv_status=0; \
	( set -e; \
	toolchain=$$($(GO) version); \
	printf '%s' "$$toolchain" | grep -Eq '^go version (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel go[0-9]+\.[0-9]+-[0-9a-f]+) [a-z0-9]+/[a-z0-9]+$$' || exit 1; \
	scanned=$$(date -u +%Y-%m-%dT%H:%M:%SZ); \
	[ "$${#scanned}" -eq 20 ] && printf '%s' "$$scanned" | grep -Eq '^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$$' && printf '%s' "$$scanned" | awk -F'[-T:]' '{y=$$1+0;m=$$2+0;d=$$3+0;if(y<1)exit 1;if(m==4||m==6||m==9||m==11){if(d>30)exit 1}else if(m==2){leap=(y%4==0&&(y%100!=0||y%400==0));if(d>(leap?29:28))exit 1}}' || exit 1; \
	echo "# govulncheck inventory"; \
	echo; \
	commit=$$(git rev-parse HEAD 2>/dev/null || echo unknown); \
	case "$$commit" in *[!0-9a-f]*) commit=unknown;; esac; [ "$${#commit}" -eq 40 ] || commit=unknown; \
	echo "- commit: $$commit"; \
	echo "- scanner: golang.org/x/vuln/cmd/govulncheck@v1.11.0"; \
	echo "- toolchain: $$toolchain"; \
	echo "- scanned (UTC): $$scanned"; \
	echo "- exit status: $$status"; \
	echo; \
	sed 's/^/    /' vuln-scan.log; \
	) > vuln-inventory.md; block_status=$$?; \
	if [ $$block_status -ne 0 ]; then inv_status=1; fi; \
	cat vuln-inventory.md || inv_status=1; \
	if [ $$status -ne 0 ]; then exit $$status; fi; \
	exit $$inv_status

# Golden set (M-G1): recorded turn cases, offline scripted provider,
# code-based checks. Non-zero exit on regression.
# P0 (makegolden778): the only -run gate in Makefile/ci.yml,
# and `go test -run TestGoldenSet` exits 0 with "no tests
# to run" when the pattern matches nothing — a rename,
# delete or build-tag slip of TestGoldenSet turned this
# gate green with zero cases executed, the invempty711
# zero-executed class; a t.Skip in the test is the
# invskip713 shape. Capture the run to golden.log with its
# status (no pipe, status never discarded), print it with
# the print failure folded (makecat754), and require the
# top-level PASS line before exiting 0; the go test status
# still wins when red. Gate flags unchanged.
# rc25_makefile_test.go guards every shape.
golden:
	@set +e; \
	perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the repo dir (makeparperm785)"; exit 1;; esac; \
	rm -f golden.log; \
	$(GO) test ./internal/core/ -run TestGoldenSet -count=1 -v > golden.log 2>&1; \
	status=$$?; \
	cat_status=0; \
	cat golden.log || cat_status=1; \
	if [ $$status -ne 0 ]; then exit $$status; fi; \
	if [ $$cat_status -ne 0 ]; then exit 1; fi; \
	grep -q '^--- PASS: TestGoldenSet[[:space:](]' golden.log || { echo "golden: FAIL — no top-level '--- PASS: TestGoldenSet' line in golden.log (renamed/deleted/skipped test? zero golden cases executed is not a pass)"; exit 1; }

vet:
	$(GO) vet ./...

# P0 (fmtgate721): fmt captures gofmt's exit status like the
# make ci leg (makegateinv715) and CI's format job. The old
# `test -z "$$(gofmt -l .)"` discarded the status and captured
# stdout only, so a syntax-error tree (gofmt exit 2, diagnostic
# on stderr, empty stdout) or an absent gofmt passed green.
# $(GOFMT) is the resolved toolchain's sibling gofmt
# (gofmtpin724), same as the make ci leg.
# P0 (makefmtcat776, makecat754 residual): the format.log
# print discarded its status under set +e — the last
# unfolder evidence print after makecat754 folded the
# seven inventory cats. A clean tree whose print failed
# (stdout ENOSPC/broken pipe under `make fmt > log`,
# unreadable format.log) exited 0 claiming a shown
# verdict that never reached the operator. Print failure
# now folds into the verdict; gofmt's own nonzero status
# still wins, else print failure reds, else test ! -s
# unchanged. rc25_makefile_test.go guards the print.
fmt:
	@set +e; \
	perm=$$(ls -ld . 2>/dev/null | awk '{print $$1}'); case "$$perm" in ''|????????w[!t]*) echo "harness: FAIL — gate cwd is world-writable and non-sticky (mode '$$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the repo dir (makeparperm785)"; exit 1;; esac; \
	rm -f format.log; \
	$(GOFMT) -l . > format.log 2>&1; \
	gofmt_status=$$?; \
	cat_status=0; \
	cat format.log || cat_status=1; \
	if [ $$gofmt_status -ne 0 ]; then exit $$gofmt_status; fi; \
	if [ $$cat_status -ne 0 ]; then exit 1; fi; \
	test ! -s format.log

version:
	@echo "orion $(EFFECTIVE_VERSION) commit $(COMMIT) built $(DATE)"

clean:
	rm -rf $(BIN_DIR)
