// ci_workflow_test.go — F-07: pin the minimal GitHub Actions CI
// workflow. The audit found no CI at all: gofmt/vet/build/test ran
// only when a human remembered, so a red tree could land unnoticed.
// This test pins the workflow's contract — triggers, least-privilege
// permissions, Go version sourced from go.mod, and the four gate
// commands — so deleting or weakening a step fails the suite instead
// of silently dropping the gate. It also pins "no secrets": the
// project has zero external dependencies and CI must stay that way.
//
// Fix round 1 (review P2): plain substring pins passed vacuously on
// weakenings that keep the needle — `go test … || true`,
// `continue-on-error: true`, gofmt `exit 1` → `exit 0`, an extra
// `id-token: write`, and `push:` narrowed to a nonexistent branch.
// The pins are therefore anchored: exact full lines for the gate
// commands, contiguous exact blocks for the triggers, permissions
// and the gofmt step, and an explicit forbidden list for the
// weakening spellings. Any of those edits now fails this test.
//
// Test/CI S4: the test step runs `-shuffle=on -count=1` (order
// dependence and cached-PASS replay must surface in CI, census
// entry 6). P0-01 (ciinv696): the suite runs `-json` and the
// SHA-bound failure inventory (tools/testinventory, failinv695) is
// published to the job summary — top-level vs subtest counts,
// named failures, build-fail/no-test packages and shuffle seeds
// (recorded, never pinned, I8) — replacing the awk census that
// mixed subtests into totals, bound counts to no SHA and named no
// failure (upgrade/audit/CI.md). Publishing lives inside the test
// step — a separate step would be skipped exactly when the gate is
// red — and the step exits with the test status, so publishing can
// never mask a failure; an inventory-tool failure on a green suite
// also fails the step, so CI-truth tooling cannot silently die.
// The whole step is pinned as one contiguous exact block:
// weakening any line (dropping shuffle/count/json, swallowing a
// status, unpublishing the inventory, unbinding the SHA) breaks
// it. `-json` is inventory instrumentation only; gate flags mirror
// `make test`/`make ci` (pinned in TestMakefileCIParity).
//
// P0 (ciartifact700): the inventory is also uploaded as a retained
// artifact named by exact SHA, so Vega/Atlas can fetch the exact
// inventory bytes for a promoted commit after summary/log expiry
// (ROADMAP P0: upload artifacts). Only test-inventory.md (already
// published to the summary) is uploaded — never raw
// test-events.json full output. The upload step is the ONE allowed
// conditional (`if: always()`, so a red suite still uploads);
// if-no-files-found: ignore because a checkout/setup failure
// before the test step legitimately produces no inventory and
// that red gate already fails the workflow — the upload must not
// add a second, misleading failure, nor mask the first.
//
// P0 (ciracevuln702): RELEASE.md P0.1 exit evidence requires
// independent formatting, build, vet, shuffled suite, race and
// vulnerability results on an immutable tree. Race and the
// vulnerability scan were not suppressed — they were absent, so
// data races and reachable vulnerabilities were invisible in CI.
// Two more independent mandatory jobs close the list: `race`
// runs the full suite under the race detector (no -shuffle: the
// shuffled suite is already mandatory in the test job, and race
// reproduction wants deterministic order), and `vulncheck` runs
// a version-pinned govulncheck over all packages (an unpinned
// scanner would make results non-reproducible). Neither job is
// advisory: the existing forbidden list (continue-on-error,
// needs:, || true) already bars weakening them. Both will be
// red while base debt / reachable stdlib vulnerabilities on the
// CI toolchain remain — that red is the truthful P0.1 inventory
// to classify base-vs-candidate, not a hidden failure.
//
// P0 (ciraceinv704): the race job's failures were raw log text
// only — no SHA-bound inventory, named failures or retained
// artifact — so a red race job could not be classified
// base-vs-candidate from retained evidence (RELEASE.md P0.1
// "classify each failure"), unlike the test job since
// ciinv696/ciartifact700. The race step now mirrors that proven
// pattern: `-json` stream (instrumentation only; gate flags and
// deterministic order unchanged) into tools/testinventory bound
// to $GITHUB_SHA, published to the job summary inside the step
// and uploaded as race-inventory-<sha> (inventory file only,
// never raw race-events.json). The step exits with the race
// status; an inventory-tool failure on a green race run also
// fails it, so classification tooling cannot silently die.
//
// P0 (civulninv706): the vulncheck job was the last P0.1 job
// whose result was raw log text only — no SHA binding, no
// retained artifact, no recorded provenance (exact toolchain,
// pinned scanner, scan time, exit status; RELEASE.md
// Deployment truth #1). After log expiry a red or green
// vulncheck on a promoted SHA could not be classified
// base-vs-candidate, and a scanner/toolchain change between
// runs was indistinguishable from a code change. The step now
// mirrors the test/race pattern: capture install + scan output
// into vuln-inventory.md headed by commit, scanner, toolchain,
// UTC scan time and exit status, publish it to the job summary
// inside the step, upload it as vuln-inventory-<sha> (inventory
// file only, never raw logs), and exit with the scan status
// (install status if the install failed) so publishing can
// never mask the gate. Gate unchanged: same pinned scanner,
// same ./... scope, mandatory independent job.
//
// P0 (civetsplit708): vet and build still ran as sequential steps
// inside the test job, before the suite step — a vet failure
// skipped build and the shuffled suite with its SHA-bound
// inventory, a build failure skipped the suite. Same suppression
// class cisplit694 fixed for gofmt, one level down, against
// RELEASE.md P0.1's independent formatting/build/vet/suite/race/
// vulnerability results. Vet and build are now their own
// independent mandatory jobs with the same exact gate commands;
// the test job keeps only the suite and its inventory upload, so
// no gate's failure can suppress another gate's evidence.
//
// P0 (cigateinv710): format, vet and build were the last P0.1
// jobs whose results were raw log text only — no SHA binding, no
// retained artifact, no recorded provenance (exact toolchain,
// check time, exit status) — while test/race/vulncheck publish
// SHA-bound inventories (ciinv696/700, ciraceinv704,
// civulninv706). After log expiry a red or green format/vet/
// build on a promoted SHA could not be classified
// base-vs-candidate (RELEASE.md P0.1 "classify each failure"),
// and a toolchain change between runs was indistinguishable
// from a code change. Each step now mirrors the vuln pattern:
// capture the gate output, head the inventory with commit,
// toolchain, UTC check time and exit status, publish it to the
// job summary inside the step, upload it as
// <gate>-inventory-<sha> (inventory file only, never raw logs),
// and exit with the gate status so publishing can never mask
// the gate. Gate commands and scope unchanged: gofmt -l . (any
// listed file, or a gofmt error, fails), go vet ./...,
// go build ./..., mandatory independent jobs.
//
// P0 (ciinvfail714): testinventory exit 2 (bad/oversized event
// line, unreadable events, go run build failure) writes only to
// stderr, so the stdout redirect left an EMPTY inventory that
// was published to the summary and uploaded as the SHA-named
// artifact, with inv_status discarded on a red suite — blank
// retained evidence exactly when classification matters
// (RELEASE.md P0.1). The test/race steps now capture inventory
// stderr and, when the rendered inventory is empty, write a
// fallback SHA-bound inventory (commit, toolchain, UTC time,
// suite/race + inventory exit statuses, inventory error text,
// never raw events) before publishing. Exit semantics and gate
// commands unchanged.
//
// P0 (cipin716): the three third-party actions every job runs
// were referenced by mutable major tags (checkout@v4,
// setup-go@v5, upload-artifact@v4). A moved tag changes the
// code that checks out the tree, installs the toolchain and
// uploads the retained inventories without any commit here,
// so two runs of the same SHA could execute different action
// code and a red/green difference would not be classifiable
// base-vs-candidate (RELEASE.md P0.1 immutable tree; ROADMAP
// P0 "locked exact tooling", "Pin action versions
// appropriately"). Each action is now pinned to the full
// 40-hex commit its major tag resolved to when pinned (no
// upgrade), with a trailing "# vN" comment; a generic guard
// requires EVERY uses: line to carry a 40-hex pin, so a new
// unpinned action or a tag regression fails the suite.
// P0 (cirunpin720): cipin716 pinned the action code, but every
// job still ran on `ubuntu-latest`, a floating alias GitHub
// repoints to a newer Ubuntu release over time. The OS, glibc,
// system compiler (the race job is cgo) and preinstalled tools
// under a fixed commit then change without any commit here, so
// a red/green difference between two runs of the same SHA is
// not classifiable base-vs-candidate (RELEASE.md P0.1 immutable
// tree) — the cipin716 class one layer down. All six jobs now
// pin `ubuntu-24.04`, the release the alias currently resolves
// to (no intended environment change, only freezing it), and a
// generic guard requires every runs-on line to carry exactly
// that label. Honest limit: a release label still receives
// GitHub's weekly image updates; hosted runners offer no image
// digest pin, so this freezes the OS release, not the image.
// P0 (cireup731): upload-artifact v4 artifacts are immutable
// and `overwrite` defaults false — the pinned action fails
// when an artifact of the same name already exists on the run.
// Every inventory name is SHA-bound, so re-running a run (the
// base-vs-candidate / flake classification move) collided with
// attempt 1's artifact: the upload step failed, the job went
// red even on a green gate, and the retained inventory stayed
// the stale first attempt. All six uploads now set
// `overwrite: true` (no failure when absent, so first runs are
// unchanged); a generic guard requires exactly six upload
// steps each carrying it, like the cicred727 checkout guard.
// P0 (cifence734): the format/vet/build/vuln inventories and
// the test/race render-failure fallbacks embedded raw gate
// logs between fixed ``` fences; the log is repo-controlled
// text, so one ``` line in it closed the fence and forged
// markdown (up to a fake heading/exit-status) in the
// SHA-bound summary and retained artifact. Logs now render
// as indented code blocks no log line can terminate; a
// generic guard bars any fixed-fence embed and requires
// exactly the six indented renders.
//
// P0 (cipub743): the inventory write/publish statuses were
// discarded in all six jobs — steps run under `set +e` and
// exited with the gate status unconditionally, so a green
// gate whose inventory block redirect or summary append
// failed (disk full, unwritable path) still exited 0, and
// the upload step's if-no-files-found: ignore swallowed the
// missing file: a green job with zero retained SHA-bound
// evidence, silently. The ciinvfail714 blank-evidence class
// on the write/publish side. Format/vet/build/vulncheck now
// capture the inventory-block status as inv_status, every
// summary append failure folds into inv_status, and the
// step exits with the gate status when red, else inv_status
// (the test/race green-only semantics). A generic guard
// requires exactly six summary publishes, each folding its
// failure into inv_status.
//
// P0 (cifbpub759): cipub743/makecat754 sibling residual —
// the six log-print cats and the test/race render-failure
// fallback inventory writes still discarded their status
// under `set +e` (the Makefile fallbacks were folded by
// makeinvpub746, the Makefile prints by makecat754). A
// failed fallback write leaves a blank/truncated SHA-bound
// inventory whose summary append of an empty file succeeds
// and whose upload ignores missing files: blank retained
// evidence with no signal. A failed log print exits as if
// the evidence had been shown. All eight now fold into
// inv_status; a generic guard requires every inventory
// cat line and both fallback writes to fold.
//
// P0 (ciblock762): cipub743/cifbpub759 fold the inventory
// block status into inv_status, but a brace group's exit
// status is only its last command (the sed render). Under
// `set +e` every header/provenance echo failure inside the
// block is discarded: disk full mid-block with an empty
// gate log (the green-gate shape) leaves sed writing
// nothing and exiting 0, so inv_status=0 and the step
// exits 0 with a truncated headerless inventory appended
// to the summary and uploaded — blank retained evidence
// with no signal. Each block is now a `( set -e; ... )`
// subshell, so the first failed write exits the block
// nonzero and the existing inv_status fold fires. A
// generic guard requires exactly six such subshells and
// no bare brace-group inventory block. Residual:
// `$(go version)` / `$(date ...)` substitution failures
// inside an echo still render blank provenance; the
// Makefile mirror blocks are the named follow-up leg
// (makeblock763).
//
// P0 (cifbor764): ciblock762's two test/race fallback
// blocks closed with `) > X-inventory.md || inv_status=1`,
// putting the subshell in an AND-OR list — where errexit
// is suppressed inside it in dash and bash both. Header/
// provenance echo failures were discarded again, the block
// ran on to sed, and with an empty inventory-error file
// sed exited 0, so the fold never fired and a green gate
// could publish a truncated headerless SHA-bound
// inventory. The fallbacks now close plain, capture
// block_status, and fold it into inv_status (the
// makeblock763 form); the generic guard requires that
// capture-fold and forbids an or-list close on either
// fallback write. Residual: substitution failures inside
// an echo still render blank provenance.
//
// P0 (cisub768): that residual. Provenance lines embedded
// `$(go version)` / `$(date ...)` inside echo, and a
// failing substitution does not fail echo — errexit in
// the ciblock762 subshell never fires, so a green gate
// published a SHA-bound inventory with blank toolchain/
// time provenance and exited 0: retained evidence that
// cannot classify a toolchain change against a code
// change. Each block now captures toolchain and
// timestamp as standalone assignments (a failed
// substitution exits the subshell nonzero, so the
// inv_status fold fires) and echoes the variables;
// inventory bytes on success are unchanged. A generic
// guard forbids substitution inside any inventory echo
// and counts the six captures. Residual: Makefile
// mirror blocks carry the same date-in-echo class —
// the named follow-up leg.
//
// P0 (cilink779): every gate step writes its log and
// inventory with a shell redirect, which follows a
// pre-existing symlink at that path. A committed symlink
// format.log -> /dev/null (checkout plants it; test/race
// repo code can plant inventory links while the suite
// runs) discards the gofmt listing, so the `[ -s
// format.log ]` gate signal reads empty and the format
// job exits 0 over unformatted files; the same link at
// any *-inventory.md sends the SHA-bound inventory to
// /dev/null, cat/summary-append of the link succeed
// empty and the upload ignores it — a green job with
// blank retained evidence, the ciinvfail714/cipub743
// class on the path-identity side (invread738 bound the
// events read path; the write paths were never bound).
// Each step now removes its output paths before writing
// them — test/race again after the suite, before
// rendering, since repo code executes in between — so
// redirects always create real files; a planted
// directory still fails the redirect and folds red.
// Gate commands, statuses, names, uploads and exit
// semantics otherwise unchanged. Residual: Makefile
// mirror writes carry the same class — named follow-up.
//
// P0 (ciparperm788, makeparperm785/cilink779 residual):
// cilink779 removes planted output symlinks in all six
// gate steps and makeparperm785 refuses a world-writable
// non-sticky cwd in every Makefile gate recipe, but no
// ci.yml gate step bound the workspace cwd mode. In a
// world-writable non-sticky workspace (shared/self-hosted
// runner, or repo code under test chmod-ing the cwd
// during the suite) anyone can rename-replace format.log,
// *-events.json or *-inventory.md between the rm/redirect
// and the -s/cat/summary-append/upload read, forging
// clean SHA-bound evidence green — the class
// invparperm784/makeparperm785/depparperm787 closed on
// the other surfaces. Each gate step now refuses that cwd
// up front (fail-closed when unreadable); test/race
// re-check after the suite before rendering, mirroring
// the cilink779 second rm. Sticky 1777 and 0775/0755 are
// unchanged. The contiguous blocks pin adjacency and a
// generic count pin requires exactly eight guards.//
// P0 (ciprov794, Vega cisub768 residual): cisub768 captures
// provenance as standalone assignments, so a *failing*
// substitution folds red — but a substitution exiting 0
// with empty output (broken/wrapper go or date on PATH)
// assigns empty, errexit never fires, and the block
// publishes a SHA-bound inventory with blank toolchain/
// checked provenance, inv_status 0, green gate: the
// cisub768 harm one exit code over. Each block now guards
// both captures non-empty under the same set -e, so empty
// provenance exits the subshell nonzero and folds red;
// inventory bytes on success are unchanged. Residual:
// whitespace-only output still renders near-blank; the
// Makefile mirror empty-output class is the named
// follow-up leg (makeprov795).
//
// P0 (ciws796, ciprov794 residual): test -n passes a
// whitespace-only capture — a wrapper go/date exiting 0
// printing spaces publishes near-blank toolchain/checked
// provenance green, the ciprov794 harm one character
// class over. Each guard is now a case refusing any
// capture with no non-space character (empty included,
// subsuming test -n), no external command, inventory
// bytes on success unchanged. Residual: Makefile mirror
// whitespace class; invisible-format-only output.
//
// P0 (ciinvis798, ciws796 residual): the non-space case
// passes invisible-format-only output — a wrapper go/date
// exiting 0 printing only U+200B/U+FEFF-class runes (or
// NBSP/control-only) publishes near-blank provenance
// green, the ciws796 harm one character class over, same
// Cf class invzwsp790 closed in testinventory. Genuine
// `go version`/ISO-date provenance always contains ASCII
// alphanumerics, so each guard now requires one
// (*[A-Za-z0-9]*), refusing empty/whitespace/invisible/
// control-only captures and subsuming ciws796, no external
// command, inventory bytes on success unchanged. Residual:
// Makefile mirror invisible class; punctuation-only forged
// provenance (visible, different class).
// P0 (ciprov810, cisha807 class): the alnum case
// accepted toolchain=a/unknown and checked=a/unknown/
// not-a-date, publishing fake toolchain/timestamp
// provenance in the SHA-bound inventory, green.
// Genuine values have fixed shape (go version go...;
// YYYY-MM-DDTHH:MM:SSZ); every block now guards
// exactly that. Residual: Makefile mirror blocks.
package orion_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestCIWorkflow(t *testing.T) {
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read .github/workflows/ci.yml: %v (F-07: minimal CI workflow must exist)", err)
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")

	// Contiguous exact blocks: adjacency is part of the pin, so
	// inserting a trigger filter, an extra permission or a weakened
	// gofmt line inside the block breaks it.
	blocks := []struct {
		block string
		why   string
	}{
		{"on:\n  push:\n  pull_request:\n",
			"CI must run on every push and pull request, with no branch/path filter narrowing the triggers"},
		{"permissions:\n  contents: read\n",
			"permissions must be exactly least-privilege contents: read, nothing more"},
		{"  format:\n" +
			"    runs-on: ubuntu-24.04\n" +
			"    timeout-minutes: 10\n" +
			"    steps:\n" +
			"      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262 # v4\n" +
			"        with:\n" +
			"          persist-credentials: false\n" +
			"      - uses: actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff # v5\n" +
			"        with:\n" +
			"          go-version-file: go.mod\n" +
			"          cache: false\n" +
			"      - name: gofmt\n" +
			"        env:\n" +
			"          GOROOT: \"\"\n" +
			"        run: |\n" +
			"          set +e\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f format.log format-inventory.md\n" +
			"          gofmt -l . > format.log 2>&1\n" +
			"          gofmt_status=$?\n" +
			"          if [ $gofmt_status -ne 0 ]; then\n" +
			"            status=$gofmt_status\n" +
			"          elif [ -s format.log ]; then\n" +
			"            status=1\n" +
			"          else\n" +
			"            status=0\n" +
			"          fi\n" +
			"          ( set -e\n" +
			"            toolchain=$(go version)\n" +
			"            [[ $toolchain =~ ^go\\ version\\ (go[0-9]+\\.[0-9]+(\\.[0-9]+)?([a-z]+[0-9]*)?|devel\\ go[0-9]+\\.[0-9]+-[0-9a-f]+)\\ [a-z0-9]+/[a-z0-9]+$ ]] || exit 1\n" +
			"            checked=$(date -u +%Y-%m-%dT%H:%M:%SZ)\n" +
			"            [[ $checked =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${checked:0:4})); m=$((10#${checked:5:2})); d=$((10#${checked:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1\n" +
			"            commit=$GITHUB_SHA\n" +
			"            case \"$commit\" in *[!0-9a-f]*) exit 1;; esac; [ \"${#commit}\" -eq 40 ] || exit 1\n" +
			"            echo \"# gofmt inventory\"\n" +
			"            echo\n" +
			"            echo \"- commit: $commit\"\n" +
			"            echo \"- toolchain: $toolchain\"\n" +
			"            echo \"- checked (UTC): $checked\"\n" +
			"            echo \"- exit status: $status\"\n" +
			"            echo\n" +
			"            sed 's/^/    /' format.log\n" +
			"          ) > format-inventory.md\n" +
			"          inv_status=$?\n" +
			"          cat format-inventory.md || inv_status=1\n" +
			"          cat format-inventory.md >> \"$GITHUB_STEP_SUMMARY\" || inv_status=1\n" +
			"          if [ $status -ne 0 ]; then\n" +
			"            exit $status\n" +
			"          fi\n" +
			"          exit $inv_status\n" +
			"      - name: upload format inventory\n" +
			"        if: always()\n" +
			"        uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4\n" +
			"        with:\n" +
			"          name: format-inventory-${{ github.sha }}\n" +
			"          path: format-inventory.md\n" +
			"          if-no-files-found: ignore\n" +
			"          retention-days: 14\n" +
			"          overwrite: true\n",
			"format must be its own independent mandatory job failing when gofmt lists any file (or errors), publishing the SHA-bound inventory with toolchain/check-time/exit-status provenance to the job summary and as a retained SHA-named artifact even on failure, exiting with the gate status (P0-01 cisplit694, cigateinv710)"},
		{"      - name: go test\n" +
			"        env:\n" +
			"          GOROOT: \"\"\n" +
			"        run: |\n" +
			"          set +e\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f test-events.json test-inventory.md test-inventory.err\n" +
			"          go test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json\n" +
			"          status=$?\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f test-inventory.md test-inventory.err\n" +
			"          go run ./tools/testinventory -sha \"$GITHUB_SHA\" test-events.json > test-inventory.md 2> test-inventory.err\n" +
			"          inv_status=$?\n" +
			"          if [ ! -s test-inventory.md ]; then\n" +
			"            ( set -e\n" +
			"              toolchain=$(go version)\n" +
			"              [[ $toolchain =~ ^go\\ version\\ (go[0-9]+\\.[0-9]+(\\.[0-9]+)?([a-z]+[0-9]*)?|devel\\ go[0-9]+\\.[0-9]+-[0-9a-f]+)\\ [a-z0-9]+/[a-z0-9]+$ ]] || exit 1\n" +
			"              checked=$(date -u +%Y-%m-%dT%H:%M:%SZ)\n" +
			"              [[ $checked =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${checked:0:4})); m=$((10#${checked:5:2})); d=$((10#${checked:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1\n" +
			"              commit=$GITHUB_SHA\n" +
			"              case \"$commit\" in *[!0-9a-f]*) exit 1;; esac; [ \"${#commit}\" -eq 40 ] || exit 1\n" +
			"              echo \"# test failure inventory (render failed)\"\n" +
			"              echo\n" +
			"              echo \"- commit: $commit\"\n" +
			"              echo \"- toolchain: $toolchain\"\n" +
			"              echo \"- checked (UTC): $checked\"\n" +
			"              echo \"- test exit status: $status\"\n" +
			"              echo \"- inventory exit status: $inv_status\"\n" +
			"              echo\n" +
			"              echo \"testinventory produced no inventory; this result is unclassified (ciinvfail714). Inventory error:\"\n" +
			"              echo\n" +
			"              sed 's/^/    /' test-inventory.err\n" +
			"            ) > test-inventory.md\n" +
			"            block_status=$?\n" +
			"            if [ $block_status -ne 0 ]; then\n" +
			"              inv_status=1\n" +
			"            fi\n" +
			"          fi\n" +
			"          cat test-inventory.md || inv_status=1\n" +
			"          cat test-inventory.md >> \"$GITHUB_STEP_SUMMARY\" || inv_status=1\n" +
			"          if [ $status -ne 0 ]; then\n" +
			"            exit $status\n" +
			"          fi\n" +
			"          exit $inv_status\n",
			"the test step must run the full suite shuffled and uncached (-shuffle=on -count=1) as a -json event stream, publish the SHA-bound testinventory failure inventory to the job summary even on failure, and exit with the test status (inventory status only on a green suite) (S4/I8, P0-01 ciinv696)"},
		{"      - name: upload test inventory\n" +
			"        if: always()\n" +
			"        uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4\n" +
			"        with:\n" +
			"          name: test-inventory-${{ github.sha }}\n" +
			"          path: test-inventory.md\n" +
			"          if-no-files-found: ignore\n" +
			"          retention-days: 14\n" +
			"          overwrite: true\n",
			"the SHA-bound inventory must be uploaded as a retained artifact named by exact SHA, inventory file only (never raw test-events.json), even on a red suite (P0 ciartifact700)"},
		{"  vet:\n" +
			"    runs-on: ubuntu-24.04\n" +
			"    timeout-minutes: 10\n" +
			"    steps:\n" +
			"      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262 # v4\n" +
			"        with:\n" +
			"          persist-credentials: false\n" +
			"      - uses: actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff # v5\n" +
			"        with:\n" +
			"          go-version-file: go.mod\n" +
			"          cache: false\n" +
			"      - name: go vet\n" +
			"        env:\n" +
			"          GOROOT: \"\"\n" +
			"        run: |\n" +
			"          set +e\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f vet.log vet-inventory.md\n" +
			"          go vet ./... > vet.log 2>&1\n" +
			"          status=$?\n" +
			"          ( set -e\n" +
			"            toolchain=$(go version)\n" +
			"            [[ $toolchain =~ ^go\\ version\\ (go[0-9]+\\.[0-9]+(\\.[0-9]+)?([a-z]+[0-9]*)?|devel\\ go[0-9]+\\.[0-9]+-[0-9a-f]+)\\ [a-z0-9]+/[a-z0-9]+$ ]] || exit 1\n" +
			"            checked=$(date -u +%Y-%m-%dT%H:%M:%SZ)\n" +
			"            [[ $checked =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${checked:0:4})); m=$((10#${checked:5:2})); d=$((10#${checked:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1\n" +
			"            commit=$GITHUB_SHA\n" +
			"            case \"$commit\" in *[!0-9a-f]*) exit 1;; esac; [ \"${#commit}\" -eq 40 ] || exit 1\n" +
			"            echo \"# go vet inventory\"\n" +
			"            echo\n" +
			"            echo \"- commit: $commit\"\n" +
			"            echo \"- toolchain: $toolchain\"\n" +
			"            echo \"- checked (UTC): $checked\"\n" +
			"            echo \"- exit status: $status\"\n" +
			"            echo\n" +
			"            sed 's/^/    /' vet.log\n" +
			"          ) > vet-inventory.md\n" +
			"          inv_status=$?\n" +
			"          cat vet-inventory.md || inv_status=1\n" +
			"          cat vet-inventory.md >> \"$GITHUB_STEP_SUMMARY\" || inv_status=1\n" +
			"          if [ $status -ne 0 ]; then\n" +
			"            exit $status\n" +
			"          fi\n" +
			"          exit $inv_status\n" +
			"      - name: upload vet inventory\n" +
			"        if: always()\n" +
			"        uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4\n" +
			"        with:\n" +
			"          name: vet-inventory-${{ github.sha }}\n" +
			"          path: vet-inventory.md\n" +
			"          if-no-files-found: ignore\n" +
			"          retention-days: 14\n" +
			"          overwrite: true\n",
			"vet must be its own independent mandatory job with the exact gate command, publishing the SHA-bound inventory with toolchain/check-time/exit-status provenance to the job summary and as a retained SHA-named artifact even on failure, exiting with the gate status, so a vet failure cannot suppress build or the shuffled suite and its evidence stays classifiable (P0 civetsplit708, cigateinv710)"},
		{"  build:\n" +
			"    runs-on: ubuntu-24.04\n" +
			"    timeout-minutes: 10\n" +
			"    steps:\n" +
			"      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262 # v4\n" +
			"        with:\n" +
			"          persist-credentials: false\n" +
			"      - uses: actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff # v5\n" +
			"        with:\n" +
			"          go-version-file: go.mod\n" +
			"          cache: false\n" +
			"      - name: go build\n" +
			"        env:\n" +
			"          GOROOT: \"\"\n" +
			"        run: |\n" +
			"          set +e\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f build.log build-inventory.md\n" +
			"          go build ./... > build.log 2>&1\n" +
			"          status=$?\n" +
			"          ( set -e\n" +
			"            toolchain=$(go version)\n" +
			"            [[ $toolchain =~ ^go\\ version\\ (go[0-9]+\\.[0-9]+(\\.[0-9]+)?([a-z]+[0-9]*)?|devel\\ go[0-9]+\\.[0-9]+-[0-9a-f]+)\\ [a-z0-9]+/[a-z0-9]+$ ]] || exit 1\n" +
			"            checked=$(date -u +%Y-%m-%dT%H:%M:%SZ)\n" +
			"            [[ $checked =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${checked:0:4})); m=$((10#${checked:5:2})); d=$((10#${checked:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1\n" +
			"            commit=$GITHUB_SHA\n" +
			"            case \"$commit\" in *[!0-9a-f]*) exit 1;; esac; [ \"${#commit}\" -eq 40 ] || exit 1\n" +
			"            echo \"# go build inventory\"\n" +
			"            echo\n" +
			"            echo \"- commit: $commit\"\n" +
			"            echo \"- toolchain: $toolchain\"\n" +
			"            echo \"- checked (UTC): $checked\"\n" +
			"            echo \"- exit status: $status\"\n" +
			"            echo\n" +
			"            sed 's/^/    /' build.log\n" +
			"          ) > build-inventory.md\n" +
			"          inv_status=$?\n" +
			"          cat build-inventory.md || inv_status=1\n" +
			"          cat build-inventory.md >> \"$GITHUB_STEP_SUMMARY\" || inv_status=1\n" +
			"          if [ $status -ne 0 ]; then\n" +
			"            exit $status\n" +
			"          fi\n" +
			"          exit $inv_status\n" +
			"      - name: upload build inventory\n" +
			"        if: always()\n" +
			"        uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4\n" +
			"        with:\n" +
			"          name: build-inventory-${{ github.sha }}\n" +
			"          path: build-inventory.md\n" +
			"          if-no-files-found: ignore\n" +
			"          retention-days: 14\n" +
			"          overwrite: true\n",
			"build must be its own independent mandatory job with the exact gate command, publishing the SHA-bound inventory with toolchain/check-time/exit-status provenance to the job summary and as a retained SHA-named artifact even on failure, exiting with the gate status, so a build failure cannot suppress the shuffled suite and its evidence stays classifiable (P0 civetsplit708, cigateinv710)"},
		{"  race:\n" +
			"    runs-on: ubuntu-24.04\n" +
			"    timeout-minutes: 90\n" +
			"    env:\n" +
			"      CGO_ENABLED: \"1\"\n" +
			"    steps:\n" +
			"      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262 # v4\n" +
			"        with:\n" +
			"          persist-credentials: false\n" +
			"      - uses: actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff # v5\n" +
			"        with:\n" +
			"          go-version-file: go.mod\n" +
			"          cache: false\n" +
			"      - name: go test -race\n" +
			"        env:\n" +
			"          GOROOT: \"\"\n" +
			"        run: |\n" +
			"          set +e\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f race-events.json race-inventory.md race-inventory.err\n" +
			"          go test -race -count=1 -timeout 75m -json ./... > race-events.json\n" +
			"          status=$?\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f race-inventory.md race-inventory.err\n" +
			"          go run ./tools/testinventory -sha \"$GITHUB_SHA\" race-events.json > race-inventory.md 2> race-inventory.err\n" +
			"          inv_status=$?\n" +
			"          if [ ! -s race-inventory.md ]; then\n" +
			"            ( set -e\n" +
			"              toolchain=$(go version)\n" +
			"              [[ $toolchain =~ ^go\\ version\\ (go[0-9]+\\.[0-9]+(\\.[0-9]+)?([a-z]+[0-9]*)?|devel\\ go[0-9]+\\.[0-9]+-[0-9a-f]+)\\ [a-z0-9]+/[a-z0-9]+$ ]] || exit 1\n" +
			"              checked=$(date -u +%Y-%m-%dT%H:%M:%SZ)\n" +
			"              [[ $checked =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${checked:0:4})); m=$((10#${checked:5:2})); d=$((10#${checked:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1\n" +
			"              commit=$GITHUB_SHA\n" +
			"              case \"$commit\" in *[!0-9a-f]*) exit 1;; esac; [ \"${#commit}\" -eq 40 ] || exit 1\n" +
			"              echo \"# race failure inventory (render failed)\"\n" +
			"              echo\n" +
			"              echo \"- commit: $commit\"\n" +
			"              echo \"- toolchain: $toolchain\"\n" +
			"              echo \"- checked (UTC): $checked\"\n" +
			"              echo \"- race exit status: $status\"\n" +
			"              echo \"- inventory exit status: $inv_status\"\n" +
			"              echo\n" +
			"              echo \"testinventory produced no inventory; this result is unclassified (ciinvfail714). Inventory error:\"\n" +
			"              echo\n" +
			"              sed 's/^/    /' race-inventory.err\n" +
			"            ) > race-inventory.md\n" +
			"            block_status=$?\n" +
			"            if [ $block_status -ne 0 ]; then\n" +
			"              inv_status=1\n" +
			"            fi\n" +
			"          fi\n" +
			"          cat race-inventory.md || inv_status=1\n" +
			"          cat race-inventory.md >> \"$GITHUB_STEP_SUMMARY\" || inv_status=1\n" +
			"          if [ $status -ne 0 ]; then\n" +
			"            exit $status\n" +
			"          fi\n" +
			"          exit $inv_status\n" +
			"      - name: upload race inventory\n" +
			"        if: always()\n" +
			"        uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4\n" +
			"        with:\n" +
			"          name: race-inventory-${{ github.sha }}\n" +
			"          path: race-inventory.md\n" +
			"          if-no-files-found: ignore\n" +
			"          retention-days: 14\n" +
			"          overwrite: true\n",
			"the race job must be an independent mandatory job running the full suite under the race detector, uncached, with cgo explicitly enabled (the detector requires it) and a timeout sized for race instrumentation, publishing the SHA-bound failure inventory to the job summary and as a retained SHA-named artifact even on failure, exiting with the race status (P0 ciracevuln702, ciraceinv704)"},
		{"  vulncheck:\n" +
			"    runs-on: ubuntu-24.04\n" +
			"    timeout-minutes: 20\n" +
			"    steps:\n" +
			"      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262 # v4\n" +
			"        with:\n" +
			"          persist-credentials: false\n" +
			"      - uses: actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff # v5\n" +
			"        with:\n" +
			"          go-version-file: go.mod\n" +
			"          cache: false\n" +
			"      - name: govulncheck\n" +
			"        env:\n" +
			"          GOROOT: \"\"\n" +
			"        run: |\n" +
			"          set +e\n" +
			"          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n" +
			"          rm -f vuln-install.log vuln-scan.log vuln-inventory.md\n" +
			"          go install golang.org/x/vuln/cmd/govulncheck@v1.11.0 > vuln-install.log 2>&1\n" +
			"          install_status=$?\n" +
			"          if [ $install_status -eq 0 ]; then\n" +
			"            \"$(go env GOPATH)/bin/govulncheck\" ./... > vuln-scan.log 2>&1\n" +
			"            status=$?\n" +
			"          else\n" +
			"            : > vuln-scan.log\n" +
			"            status=$install_status\n" +
			"          fi\n" +
			"          ( set -e\n" +
			"            toolchain=$(go version)\n" +
			"            [[ $toolchain =~ ^go\\ version\\ (go[0-9]+\\.[0-9]+(\\.[0-9]+)?([a-z]+[0-9]*)?|devel\\ go[0-9]+\\.[0-9]+-[0-9a-f]+)\\ [a-z0-9]+/[a-z0-9]+$ ]] || exit 1\n" +
			"            scanned=$(date -u +%Y-%m-%dT%H:%M:%SZ)\n" +
			"            [[ $scanned =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${scanned:0:4})); m=$((10#${scanned:5:2})); d=$((10#${scanned:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1\n" +
			"            commit=$GITHUB_SHA\n" +
			"            case \"$commit\" in *[!0-9a-f]*) exit 1;; esac; [ \"${#commit}\" -eq 40 ] || exit 1\n" +
			"            echo \"# govulncheck inventory\"\n" +
			"            echo\n" +
			"            echo \"- commit: $commit\"\n" +
			"            echo \"- scanner: golang.org/x/vuln/cmd/govulncheck@v1.11.0\"\n" +
			"            echo \"- toolchain: $toolchain\"\n" +
			"            echo \"- scanned (UTC): $scanned\"\n" +
			"            echo \"- exit status: $status\"\n" +
			"            echo\n" +
			"            sed 's/^/    /' vuln-install.log vuln-scan.log\n" +
			"          ) > vuln-inventory.md\n" +
			"          inv_status=$?\n" +
			"          cat vuln-inventory.md || inv_status=1\n" +
			"          cat vuln-inventory.md >> \"$GITHUB_STEP_SUMMARY\" || inv_status=1\n" +
			"          if [ $status -ne 0 ]; then\n" +
			"            exit $status\n" +
			"          fi\n" +
			"          exit $inv_status\n" +
			"      - name: upload vuln inventory\n" +
			"        if: always()\n" +
			"        uses: actions/upload-artifact@ea165f8d65b6e75b540449e92b4886f43607fa02 # v4\n" +
			"        with:\n" +
			"          name: vuln-inventory-${{ github.sha }}\n" +
			"          path: vuln-inventory.md\n" +
			"          if-no-files-found: ignore\n" +
			"          retention-days: 14\n" +
			"          overwrite: true\n",
			"the vulncheck job must be an independent mandatory job running a version-pinned govulncheck over all packages, publishing the SHA-bound inventory with scanner/toolchain/scan-time/exit-status provenance to the job summary and as a retained SHA-named artifact even on failure, exiting with the scan status (install status on install failure) so reachable vulnerabilities fail the workflow with classifiable evidence (P0 ciracevuln702, civulninv706)"},
	}
	for _, b := range blocks {
		if !strings.Contains(text, b.block) {
			t.Errorf("ci.yml is missing the exact block:\n%s%s", b.block, b.why)
		}
	}

	// Exact full lines (anchored both ends): a gate command with
	// anything appended — `|| true`, a narrower package list, a
	// shorter timeout — is a different line and fails the pin.
	lines := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		lines[line] = true
	}
	exactLines := []struct {
		line string
		why  string
	}{
		{"          go-version-file: go.mod", "Go version must come from go.mod so CI cannot drift from the module"},
		{"          go vet ./... > vet.log 2>&1", "CI must run go vet over all packages, captured for the SHA-bound inventory, as the whole gate command (P0 cigateinv710)"},
		{"          go build ./... > build.log 2>&1", "CI must build all packages, captured for the SHA-bound inventory, as the whole gate command (P0 cigateinv710)"},
		{"          go test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json", "CI must run the full suite shuffled and uncached with a generous timeout (tools package is slow) as a -json event stream for the SHA-bound inventory, as the whole test command (S4, P0-01 ciinv696)"},
		{"          go run ./tools/testinventory -sha \"$GITHUB_SHA\" test-events.json > test-inventory.md 2> test-inventory.err", "CI must render the failure inventory bound to the exact commit SHA (P0-01 ciinv696)"},
	}
	for _, r := range exactLines {
		if !lines[r.line] {
			t.Errorf("ci.yml is missing the exact line %q: %s", r.line, r.why)
		}
	}
	// Action pins must start the step line, not appear in a
	// comment (exact pinned spellings are in the blocks above;
	// the generic 40-hex guard is below, P0 cipin716).
	for _, prefix := range []string{"      - uses: actions/checkout@", "      - uses: actions/setup-go@"} {
		found := false
		for line := range lines {
			if strings.HasPrefix(line, prefix) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("ci.yml has no step line starting %q: the workflow must check out the repo and set up Go", prefix)
		}
	}

	// P0 (cipin716): every action reference must be pinned to
	// a full 40-hex commit SHA (optional trailing "# vN"
	// comment). A mutable tag (@v4) lets the action code that
	// checks out the tree, installs the toolchain and uploads
	// the retained inventories change without a commit here,
	// so same-SHA runs stop being classifiable. This guard is
	// generic on purpose: a NEW action added unpinned fails
	// here even though no exact block names it yet.
	pinnedUses := regexp.MustCompile(`^\s*-?\s*uses: [A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+@[0-9a-f]{40}( # v[0-9]+)?$`)
	usesCount := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "uses:") {
			usesCount++
			if !pinnedUses.MatchString(line) {
				t.Errorf("ci.yml action line %q is not pinned to a full 40-hex commit SHA: mutable tags make same-SHA runs execute different action code (P0 cipin716)", line)
			}
		}
	}
	if usesCount == 0 {
		t.Errorf("ci.yml has no uses: lines: the workflow must check out the repo, set up Go and upload inventories (P0 cipin716)")
	}

	// P0 (cirunpin720): every job must run on the pinned runner
	// release, never a floating `-latest` alias. Generic like
	// the cipin716 uses guard: a new job on a floating label
	// fails here even though no exact block names it yet.
	runsOnCount := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "runs-on:") {
			runsOnCount++
			if strings.TrimSpace(line) != "runs-on: ubuntu-24.04" {
				t.Errorf("ci.yml runner line %q is not the pinned ubuntu-24.04 release: a floating runner alias changes the OS/compiler under a fixed SHA and makes results unclassifiable (P0 cirunpin720)", line)
			}
		}
	}
	if runsOnCount != 6 {
		t.Errorf("ci.yml has %d runs-on lines, want exactly 6 (one per P0.1 job) (P0 cirunpin720)", runsOnCount)
	}

	// P0 (ciparperm788): exactly eight gate-cwd mode guards
	// — one up front in each of the six gate steps, plus the
	// post-suite re-check in test/race. Generic like the
	// cirunpin720 guard: dropping or weakening any guard
	// breaks the count even if a block is edited to match.
	if n := strings.Count(text, "          perm=$(ls -ld . 2>/dev/null | awk '{print $1}'); case \"$perm\" in ''|????????w[!t]*) echo \"harness: FAIL — gate cwd is world-writable and non-sticky (mode '$perm'); anyone can replace gate log/inventory evidence by name; chmod 0755 or 1777 the workspace dir (ciparperm788)\"; exit 1;; esac\n"); n != 8 {
		t.Errorf("ci.yml has %d gate-cwd world-writable guards, want exactly 8 (six gate steps + test/race post-suite re-check) (P0 ciparperm788)", n)
	}

	// P0 (cicred727): checkout must not persist the workflow
	// GITHUB_TOKEN into .git/config. Its default does, and
	// every job then executes repo code (go test, go run
	// ./tools/testinventory, govulncheck install) with that
	// credential readable by the code under test, although
	// no step runs git or pushes. Generic like the cipin716
	// guard: a new job whose checkout omits the opt-out
	// fails here even though no exact block names it yet.
	ciLines := strings.Split(text, "\n")
	checkoutCount, persistFalseCount := 0, 0
	for i, line := range ciLines {
		if strings.TrimSpace(line) == "persist-credentials: false" {
			persistFalseCount++
		}
		if strings.Contains(line, "persist-credentials: true") {
			t.Errorf("ci.yml line %q persists the workflow token for the code under test; no step needs git credentials (P0 cicred727)", line)
		}
		if !strings.HasPrefix(line, "      - uses: actions/checkout@") {
			continue
		}
		checkoutCount++
		if i+2 >= len(ciLines) || ciLines[i+1] != "        with:" || ciLines[i+2] != "          persist-credentials: false" {
			t.Errorf("ci.yml checkout step %q is not followed by persist-credentials: false: the workflow token must not persist into .git/config for the code under test (P0 cicred727)", line)
		}
	}
	if checkoutCount != 6 || persistFalseCount != 6 {
		t.Errorf("ci.yml has %d checkout steps and %d persist-credentials: false lines, want exactly 6 each (one per P0.1 job) (P0 cicred727)", checkoutCount, persistFalseCount)
	}

	// P0 (cireup731): every inventory upload must overwrite a
	// same-name artifact. Names are SHA-bound and v4 artifacts
	// are immutable with overwrite defaulting false, so a
	// re-run of the same SHA otherwise fails the upload step
	// (job red on a green gate) and retains attempt 1's stale
	// inventory as the classified evidence. Generic like the
	// cicred727 guard: a new upload step without it fails here.
	uploadCount, overwriteCount := 0, 0
	for _, line := range ciLines {
		if strings.TrimSpace(line) == "overwrite: true" {
			overwriteCount++
		}
		if strings.Contains(line, "overwrite: false") {
			t.Errorf("ci.yml line %q refuses to overwrite a same-name inventory artifact: a re-run then fails the upload and retains the stale first attempt (P0 cireup731)", line)
		}
		if strings.HasPrefix(line, "        uses: actions/upload-artifact@") {
			uploadCount++
		}
	}
	if uploadCount != 6 || overwriteCount != 6 {
		t.Errorf("ci.yml has %d upload-artifact steps and %d overwrite: true lines, want exactly 6 each (one per P0.1 job) (P0 cireup731)", uploadCount, overwriteCount)
	}

	// P0 (cifence734): no inventory may embed a raw gate log
	// between fixed ``` fences. The log is repo-controlled
	// text (gofmt lists paths, vet/build/govulncheck quote
	// paths and identifiers, the render-failure fallback
	// embeds testinventory stderr): one ``` line in it closes
	// the fence and the rest renders as live markdown in the
	// SHA-bound job summary and retained artifact, up to a
	// forged inventory heading/exit-status. Logs render as
	// indented code blocks (sed prefix), which no log line
	// can terminate. Generic like the cicred727 guard: a new
	// inventory step with a fixed fence fails here.
	indentCount := 0
	for _, line := range ciLines {
		if strings.Contains(line, "echo '```'") {
			t.Errorf("ci.yml line %q embeds a raw log behind a fixed fence: a ``` line in the log breaks out and forges markdown in the SHA-bound inventory (P0 cifence734)", line)
		}
		if strings.Contains(line, "sed 's/^/    /'") {
			indentCount++
		}
	}
	if indentCount != 6 {
		t.Errorf("ci.yml has %d indented-log inventory renders, want exactly 6 (format/vet/build/vuln logs + test/race fallback error text) (P0 cifence734)", indentCount)
	}

	// P0 (cipub743): every summary publish must fold its
	// failure into inv_status, which the step exits with on
	// a green gate. A bare append under `set +e` discards
	// the failure, and with the upload ignoring missing
	// files a green job then retains zero SHA-bound
	// evidence, silently. Generic like the cifence734
	// guard: a new job publishing bare fails here.
	summaryCount := 0
	for _, line := range ciLines {
		if !strings.Contains(line, ">> \"$GITHUB_STEP_SUMMARY\"") {
			continue
		}
		summaryCount++
		if !strings.HasSuffix(line, ">> \"$GITHUB_STEP_SUMMARY\" || inv_status=1") {
			t.Errorf("ci.yml summary publish %q discards its failure: a green gate with a failed inventory publish retains zero SHA-bound evidence (P0 cipub743)", line)
		}
	}
	if summaryCount != 6 {
		t.Errorf("ci.yml has %d summary publishes, want exactly 6 (one per P0.1 job) (P0 cipub743)", summaryCount)
	}

	// P0 (cifbpub759): every inventory cat — the six
	// log prints and the six summary publishes — and both
	// test/race render-failure fallback writes must fold
	// failure into inv_status. A bare cat or fallback
	// redirect under `set +e` discards the failure: a
	// failed fallback write leaves blank retained evidence
	// (summary append of an empty file succeeds, upload
	// ignores missing files) and a failed log print exits
	// as if the evidence had been shown. Generic like the
	// cipub743 guard: a new job printing or writing bare
	// fails here.
	//
	// P0 (cifbor764): the fallback fold must NOT be an
	// or-list close (`) > X-inventory.md || inv_status=1`):
	// errexit is suppressed inside a subshell that is part
	// of an AND-OR list (dash and bash), so header echo
	// failures inside the `( set -e; ... )` block are
	// discarded and an empty-error sed exits 0 — the fold
	// never fires. Each fallback instead closes plain and
	// capture-folds block_status into inv_status on the
	// next lines, so the first failed write exits the
	// subshell nonzero and the fold fires.
	catCount, fallbackCount := 0, 0
	for i, line := range ciLines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "cat ") && strings.Contains(trimmed, "-inventory.md") {
			catCount++
			if !strings.HasSuffix(trimmed, "|| inv_status=1") {
				t.Errorf("ci.yml inventory cat %q discards its failure: the step exits as if the SHA-bound evidence had been published/shown (P0 cifbpub759)", line)
			}
		}
		// Fallback writes sit one indent deeper (inside the
		// empty-inventory if) than the four gate inventory
		// blocks, which capture inv_status on the next line.
		if strings.HasPrefix(line, "            ) > ") && strings.Contains(trimmed, "-inventory.md") {
			fallbackCount++
			if strings.Contains(trimmed, "||") {
				t.Errorf("ci.yml fallback inventory write %q closes with an or-list: errexit is suppressed inside the subshell, so header echo failures are discarded and a truncated SHA-bound inventory exits green (P0 cifbor764)", line)
			}
			fold := []string{
				"            block_status=$?",
				"            if [ $block_status -ne 0 ]; then",
				"              inv_status=1",
				"            fi",
			}
			for j, want := range fold {
				if i+1+j >= len(ciLines) || ciLines[i+1+j] != want {
					t.Errorf("ci.yml fallback inventory write %q is not followed by the block_status capture-fold %q: a failed write leaves blank retained SHA-bound evidence with no signal (P0 cifbpub759, cifbor764)", line, want)
					break
				}
			}
		}
	}
	if catCount != 12 {
		t.Errorf("ci.yml has %d inventory cat lines, want exactly 12 (six log prints + six summary publishes) (P0 cifbpub759)", catCount)
	}
	if fallbackCount != 2 {
		t.Errorf("ci.yml has %d fallback inventory writes, want exactly 2 (test + race render-failure fallbacks) (P0 cifbpub759)", fallbackCount)
	}

	// P0 (ciblock762): every inventory block must be a
	// `( set -e; ... )` subshell, never a bare brace group.
	// A brace group's status is its last command (the sed
	// render), so header/provenance echo failures under
	// `set +e` are discarded and an empty-log green gate
	// exits 0 with a truncated headerless inventory. The
	// subshell exits nonzero on the first failed write, so
	// the inv_status capture/fold fires. Generic like the
	// cifbpub759 guard: a new job with a bare brace block
	// fails here.
	subshellCount := 0
	for _, line := range ciLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "( set -e" {
			subshellCount++
		}
		if trimmed == "{" || (strings.HasPrefix(trimmed, "} > ") && strings.Contains(trimmed, "-inventory.md")) {
			t.Errorf("ci.yml inventory block line %q is a bare brace group: its status is only the sed render, so header echo failures exit green with truncated evidence (P0 ciblock762)", line)
		}
	}
	if subshellCount != 6 {
		t.Errorf("ci.yml has %d `( set -e` inventory subshells, want exactly 6 (format/vet/build/vuln blocks + test/race fallbacks) (P0 ciblock762)", subshellCount)
	}

	// P0 (cisub768): provenance must be captured as
	// standalone assignments inside the `( set -e; ... )`
	// block, never as substitution inside echo. A failing
	// `$(go version)` / `$(date ...)` does not fail echo,
	// so errexit never fires and a green gate publishes a
	// SHA-bound inventory with blank toolchain/time
	// provenance, exit 0 — evidence that cannot classify
	// a toolchain change against a code change. A failed
	// assignment substitution exits the subshell nonzero,
	// so the inv_status fold fires. Generic like the
	// ciblock762 guard: a new job echoing a substitution
	// fails here.
	toolchainCaptureCount, dateCaptureCount := 0, 0
	for _, line := range ciLines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "echo ") && strings.Contains(trimmed, "$(") {
			t.Errorf("ci.yml inventory line %q embeds command substitution in echo: a substitution failure renders blank provenance and exits green (P0 cisub768)", line)
		}
		if trimmed == "toolchain=$(go version)" {
			toolchainCaptureCount++
		}
		if trimmed == "checked=$(date -u +%Y-%m-%dT%H:%M:%SZ)" || trimmed == "scanned=$(date -u +%Y-%m-%dT%H:%M:%SZ)" {
			dateCaptureCount++
		}
	}
	if toolchainCaptureCount != 6 || dateCaptureCount != 6 {
		t.Errorf("ci.yml has %d toolchain captures and %d timestamp captures, want exactly 6 each (one per P0.1 job) (P0 cisub768)", toolchainCaptureCount, dateCaptureCount)
	}

	// P0 (ciprov794/ciws796/ciinvis798): a capture exiting
	// 0 with empty, whitespace-only or invisible-format-
	// only output passes errexit (and test -n / the
	// non-space case), publishing blank/near-blank
	// provenance green. Every block must guard both
	// captures with the exact-shape case under its
	// (ciprov810/citool814: junk and version-less/forged toolchain refused)
	// set -e subshell. Generic like the cisub768 guard: a
	// new job capturing provenance without the guard
	// fails here.
	toolchainGuardCount, dateGuardCount := 0, 0
	for _, line := range ciLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == `[[ $toolchain =~ ^go\ version\ (go[0-9]+\.[0-9]+(\.[0-9]+)?([a-z]+[0-9]*)?|devel\ go[0-9]+\.[0-9]+-[0-9a-f]+)\ [a-z0-9]+/[a-z0-9]+$ ]] || exit 1` {
			toolchainGuardCount++
		}
		if trimmed == `[[ $checked =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${checked:0:4})); m=$((10#${checked:5:2})); d=$((10#${checked:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1` || trimmed == `[[ $scanned =~ ^[0-9]{4}-(0[1-9]|1[0-2])-(0[1-9]|[12][0-9]|3[01])T([01][0-9]|2[0-3]):[0-5][0-9]:[0-5][0-9]Z$ ]] && { y=$((10#${scanned:0:4})); m=$((10#${scanned:5:2})); d=$((10#${scanned:8:2})); [ $y -ge 1 ] && case $m in 4|6|9|11) [ $d -le 30 ];; 2) if [ $((y%4)) -eq 0 ] && { [ $((y%100)) -ne 0 ] || [ $((y%400)) -eq 0 ]; }; then [ $d -le 29 ]; else [ $d -le 28 ]; fi;; *) true;; esac; } || exit 1` {
			dateGuardCount++
		}
	}
	if toolchainGuardCount != 6 || dateGuardCount != 6 {
		t.Errorf("ci.yml has %d toolchain exact-shape guards and %d timestamp exact-shape guards, want exactly 6 each (one per P0.1 job): an exit-0 junk or version-less/forged capture (a/unknown/go version go/goevil) renders fake provenance and exits green (P0 ciprov810/citool814/cidaterange816)", toolchainGuardCount, dateGuardCount)
	}

	// P0 (cicommit804, makecommit803 mirror): the commit
	// line was the one provenance field never captured or
	// guarded -- every block echoed $GITHUB_SHA directly,
	// so an empty/punctuation/whitespace/invisible-only
	// value published near-blank commit provenance in the
	// SHA-bound inventory and the green gate exited 0.
	// Each block must capture commit=$GITHUB_SHA and guard
	// it under set -e (fail-red, ciprov794 form: CI SHA is
	// mandatory, no unknown fallback). Generic like the
	// guards above.
	// P0 (cisha807, cicommit804/invsha717 residual): the
	// alphanumeric case accepted commit=a / unknown /
	// deadbeef / uppercase, publishing a "SHA-bound"
	// inventory whose commit line is not a SHA, green.
	// testinventory already refuses non-full-SHA binding
	// (invsha717: exactly 40 lower-hex); every block now
	// guards exactly that shape. Residual: Makefile
	// mirror blocks carry the same any-alnum class.
	commitCaptureCount, commitGuardCount := 0, 0
	for _, line := range ciLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "commit=$GITHUB_SHA" {
			commitCaptureCount++
		}
		if trimmed == `case "$commit" in *[!0-9a-f]*) exit 1;; esac; [ "${#commit}" -eq 40 ] || exit 1` {
			commitGuardCount++
		}
		if strings.Contains(trimmed, `echo "- commit: $GITHUB_SHA"`) {
			t.Errorf("ci.yml inventory line %q echoes $GITHUB_SHA unguarded: a near-blank value renders blank commit provenance and exits green (P0 cicommit804)", line)
		}
	}
	if commitCaptureCount != 6 || commitGuardCount != 6 {
		t.Errorf("ci.yml has %d commit captures and %d commit exact-40-hex guards, want exactly 6 each (one per P0.1 job): a non-SHA commit value renders unbound provenance and exits green (P0 cisha807)", commitCaptureCount, commitGuardCount)
	}

	// P0 (cilink779): every gate step must remove its
	// output paths before writing them, so a planted
	// symlink (committed in the checkout, or planted by
	// test/race repo code mid-run) cannot redirect the
	// log/inventory writes to /dev/null — format.log ->
	// /dev/null empties the `[ -s format.log ]` gate
	// signal and exits green over unformatted files, and
	// *-inventory.md -> /dev/null publishes blank
	// retained evidence green. Exactly eight removals:
	// one at each of the six gate steps, plus test/race
	// again after the suite and before rendering (repo
	// code executes in between). Placement is pinned by
	// the exact blocks above; this guard is generic like
	// the cisub768 guard so a new job writing bare fails.
	rmCount := 0
	for _, line := range ciLines {
		if strings.HasPrefix(strings.TrimSpace(line), "rm -f ") {
			rmCount++
		}
	}
	if rmCount != 8 {
		t.Errorf("ci.yml has %d output-path removals, want exactly 8 (six gate steps + test/race post-suite) (P0 cilink779)", rmCount)
	}

	// P0-01 (cisplit694) + P0 (ciracevuln702, civetsplit708):
	// every P0.1 result — formatting, vet, build, shuffled suite,
	// race, vulnerability — comes from its own independent
	// mandatory job, and its gate command lives only there. In
	// one sequential job a gofmt failure skipped vet/build/test
	// for 15 CI runs (upgrade/audit/CI.md); vet/build steps
	// inside the test job likewise let a vet failure skip build
	// and the suite inventory. Sections are cut at the next job
	// header so job order cannot mask a move, and no job may
	// depend on another (the `needs:` spelling is forbidden
	// below).
	jobNames := []string{"format", "vet", "build", "test", "race", "vulncheck"}
	jobSection := func(name string) string {
		start := strings.Index(text, "\n  "+name+":\n")
		if start < 0 {
			return ""
		}
		rest := text[start+1:]
		end := len(rest)
		for _, other := range jobNames {
			if other == name {
				continue
			}
			if idx := strings.Index(rest, "\n  "+other+":\n"); idx >= 0 && idx < end {
				end = idx
			}
		}
		return rest[:end]
	}
	for _, job := range []struct{ name, gate string }{
		{"format", "gofmt -l . > format.log 2>&1"},
		{"vet", "go vet ./... > vet.log 2>&1"},
		{"build", "go build ./... > build.log 2>&1"},
		{"test", "go test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json"},
		{"race", "go test -race -count=1 -timeout 75m -json ./... > race-events.json"},
		{"vulncheck", "go install golang.org/x/vuln/cmd/govulncheck@v1.11.0"},
	} {
		section := jobSection(job.name)
		if section == "" {
			t.Errorf("ci.yml has no `%s` job: each P0.1 result must come from its own independent mandatory job (P0-01 cisplit694, ciracevuln702, civetsplit708)", job.name)
			continue
		}
		if !strings.Contains(section, job.gate) {
			t.Errorf("ci.yml %s job does not contain its gate %q (P0-01 cisplit694, ciracevuln702, civetsplit708)", job.name, job.gate)
		}
		for _, other := range jobNames {
			if other != job.name && strings.Contains(jobSection(other), job.gate) {
				t.Errorf("ci.yml %s job contains the %s gate %q: a gate inside another job lets that job's earlier failure suppress it (P0-01 cisplit694, ciracevuln702, civetsplit708)", other, job.name, job.gate)
			}
		}
	}

	// Forbidden weakenings, wherever they appear: each one makes a
	// gate advisory or skips it while every pin above still reads
	// present.
	forbidden := []struct {
		needle string
		why    string
	}{
		{"|| true", "a gate command must not swallow its own failure with `|| true`"},
		{"continue-on-error", "no step may be advisory; a red gate must fail the workflow"},
		{"if: false", "no step may be disabled with `if: false`"},
		{": write", "CI must stay read-only; no permission may grant write (contents, id-token, …)"},
		{"write-all", "CI must stay read-only; write-all is not least-privilege"},
		{"read-all", "permissions must be exactly contents: read, not read-all"},
		{"exit 0", "the gofmt step must fail on unformatted files, not exit 0"},
		{"branches:", "triggers must not be narrowed to specific branches"},
		{"paths:", "triggers must not be narrowed to specific paths"},
		{"secrets.", "minimal CI needs no secrets (zero external deps) — keep it secret-free"},
		{"path: test-events.json", "raw full test output must never be uploaded; only the published inventory artifact (P0 ciartifact700)"},
		{"path: race-events.json", "raw full race output must never be uploaded; only the published race inventory artifact (P0 ciraceinv704)"},
		{"path: vuln-scan.log", "raw govulncheck output must never be uploaded; only the published vuln inventory artifact (P0 civulninv706)"},
		{"path: vuln-install.log", "raw scanner install output must never be uploaded; only the published vuln inventory artifact (P0 civulninv706)"},
		{"path: format.log", "raw gofmt output must never be uploaded; only the published format inventory artifact (P0 cigateinv710)"},
		{"path: vet.log", "raw go vet output must never be uploaded; only the published vet inventory artifact (P0 cigateinv710)"},
		{"path: test-inventory.err", "raw testinventory stderr must never be uploaded; only the published test inventory artifact (P0 ciinvfail714)"},
		{"path: race-inventory.err", "raw testinventory stderr must never be uploaded; only the published race inventory artifact (P0 ciinvfail714)"},
		{"path: build.log", "raw go build output must never be uploaded; only the published build inventory artifact (P0 cigateinv710)"},
		{"needs:", "jobs must be independent; a job dependency lets a formatting failure suppress vet/build/test diagnostics again (P0-01)"},
		{"@latest", "the govulncheck scanner version must stay pinned; @latest makes vulnerability results non-reproducible (P0 ciracevuln702)"},
	}
	for _, f := range forbidden {
		if strings.Contains(text, f.needle) {
			t.Errorf("ci.yml contains forbidden %q: %s", f.needle, f.why)
		}
	}
	// No conditional steps except the six pinned upload steps:
	// any other `if:` can skip a gate. `if: always()` cannot skip
	// anything — it only forces an inventory upload to run after a
	// red gate step — and it must appear exactly six times, on
	// those steps (exact blocks above). (The format/vulncheck shell
	// `if [ … ]` is not a YAML `if:` key and does not match.)
	alwaysCount := 0
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "if: always()" {
			alwaysCount++
		} else if strings.HasPrefix(trimmed, "if:") {
			t.Errorf("ci.yml has a conditional step %q: only the pinned inventory uploads may be conditional, with if: always() (P0 ciartifact700, ciraceinv704, civulninv706, cigateinv710)", trimmed)
		}
	}
	if alwaysCount != 6 {
		t.Errorf("ci.yml has %d `if: always()` lines, want exactly 6 on the inventory upload steps (P0 ciartifact700, ciraceinv704, civulninv706, cigateinv710)", alwaysCount)
	}
}

// P0 (citool814, ciprov810 residual): the toolchain guard
// was prefix-only ("go version go"*), so a wrapper go
// exiting 0 with `go version go`, `go version goevil` or
// version-less output published fake toolchain provenance
// in the SHA-bound inventory, green. Every block now
// guards the exact genuine shape (release or devel, with
// os/arch). Behavioural: extract each guard line from
// ci.yml and execute it under bash (the Actions run
// shell) against forged and genuine values. Residual:
// shape-valid forged version; Makefile mirror blocks
// carry the same prefix guard (follow-up after pending
// makeldprov812 promotes); date range-validity.
func TestCIToolchainGuardExactShape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("CI run steps are bash on ubuntu-24.04")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	var guards []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "$toolchain") && strings.Contains(trimmed, "exit 1") {
			guards = append(guards, trimmed)
		}
	}
	if len(guards) != 6 {
		t.Fatalf("ci.yml has %d toolchain guard lines, want exactly 6 (P0 citool814)", len(guards))
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"go version go1.27.4 linux/amd64", true},
		{"go version go1.27 linux/amd64", true},
		{"go version go1.28rc1 linux/amd64", true},
		{"go version devel go1.28-abc1234 linux/amd64", true},
		{"go version go", false},
		{"go version goevil", false},
		{"go version go1", false},
		{"go version go1.27.4", false},
		{"go version go1.27.4 linux/amd64 extra", false},
		{"unknown", false},
		{"", false},
	} {
		for i, guard := range guards {
			cmd := exec.Command("bash", "-c", guard)
			cmd.Env = append(os.Environ(), "toolchain="+tc.value)
			err := cmd.Run()
			if tc.want && err != nil {
				t.Errorf("guard %d rejected genuine toolchain %q: %v (P0 citool814)", i, tc.value, err)
			}
			if !tc.want && err == nil {
				t.Errorf("guard %d accepted forged toolchain %q (P0 citool814)", i, tc.value)
			}
		}
	}
}

// P0 (cidaterange816, citool814/maketool815 date
// range-validity residual): the timestamp guard was
// digit-shape-only, so a wrapper date exiting 0 with
// 9999-99-99T99:99:99Z published an impossible timestamp
// in the SHA-bound inventory, green. Every block's guard
// must accept only range-valid month/day/hour/minute/
// second; genuine date output is unchanged. Residual:
// range-valid forged date, Feb-31/leap, year 0000,
// Makefile/install.sh date mirrors.
func TestCIDateGuardRangeValid(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("CI run steps are bash on ubuntu-24.04")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	var guards []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if (strings.Contains(trimmed, "$checked") || strings.Contains(trimmed, "$scanned")) && strings.Contains(trimmed, "exit 1") {
			guards = append(guards, trimmed)
		}
	}
	if len(guards) != 6 {
		t.Fatalf("ci.yml has %d timestamp guard lines, want exactly 6 (P0 cidaterange816)", len(guards))
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"2026-12-22T04:12:39Z", true},
		{"2026-01-01T00:00:00Z", true},
		{"2026-12-31T23:59:59Z", true},
		{"9999-99-99T99:99:99Z", false},
		{"2026-13-01T00:00:00Z", false},
		{"2026-00-01T00:00:00Z", false},
		{"2026-01-32T00:00:00Z", false},
		{"2026-01-00T00:00:00Z", false},
		{"2026-01-01T24:00:00Z", false},
		{"2026-01-01T00:60:00Z", false},
		{"2026-01-01T00:00:60Z", false},
		{"not-a-date", false},
		{"unknown", false},
		{"", false},
	} {
		for i, guard := range guards {
			cmd := exec.Command("bash", "-c", guard)
			cmd.Env = append(os.Environ(), "checked="+tc.value, "scanned="+tc.value)
			err := cmd.Run()
			if tc.want && err != nil {
				t.Errorf("guard %d rejected genuine timestamp %q: %v (P0 cidaterange816)", i, tc.value, err)
			}
			if !tc.want && err == nil {
				t.Errorf("guard %d accepted impossible timestamp %q (P0 cidaterange816)", i, tc.value)
			}
		}
	}
}

// P0 (cidatecal820, cidaterange816 Feb-31/leap/year-0000
// residual): the timestamp guard was range-valid only, so a
// wrapper date exiting 0 with 2026-02-31, 2026-02-29 in a
// non-leap year, 2026-04-31 or 0000-01-01 published an
// impossible checked/scanned timestamp in the SHA-bound
// inventory, green. Every block's guard must accept only
// calendar-valid dates (year >= 1, 30-day months, Feb leap
// rule 4/100/400); genuine date output is unchanged.
// Residual: calendar-valid forged date, Makefile/install.sh
// date mirrors carry range-valid only.
func TestCIDateGuardCalendarValid(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("CI run steps are bash on ubuntu-24.04")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	var guards []string
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if (strings.Contains(trimmed, "$checked") || strings.Contains(trimmed, "$scanned")) && strings.Contains(trimmed, "exit 1") {
			guards = append(guards, trimmed)
		}
	}
	if len(guards) != 6 {
		t.Fatalf("ci.yml has %d timestamp guard lines, want exactly 6 (P0 cidatecal820)", len(guards))
	}
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"2026-12-22T04:12:39Z", true},
		{"2024-02-29T00:00:00Z", true},
		{"2000-02-29T00:00:00Z", true},
		{"2026-02-28T23:59:59Z", true},
		{"2026-04-30T00:00:00Z", true},
		{"2026-01-31T00:00:00Z", true},
		{"0001-01-01T00:00:00Z", true},
		{"2026-02-31T00:00:00Z", false},
		{"2026-02-30T00:00:00Z", false},
		{"2026-02-29T00:00:00Z", false},
		{"1900-02-29T00:00:00Z", false},
		{"2026-04-31T00:00:00Z", false},
		{"2026-06-31T00:00:00Z", false},
		{"2026-09-31T00:00:00Z", false},
		{"2026-11-31T00:00:00Z", false},
		{"0000-01-01T00:00:00Z", false},
		{"9999-99-99T99:99:99Z", false},
		{"not-a-date", false},
		{"", false},
	} {
		for i, guard := range guards {
			cmd := exec.Command("bash", "-c", guard)
			cmd.Env = append(os.Environ(), "checked="+tc.value, "scanned="+tc.value)
			err := cmd.Run()
			if tc.want && err != nil {
				t.Errorf("guard %d rejected genuine timestamp %q: %v (P0 cidatecal820)", i, tc.value, err)
			}
			if !tc.want && err == nil {
				t.Errorf("guard %d accepted impossible timestamp %q (P0 cidatecal820)", i, tc.value)
			}
		}
	}
}

// P0 (cigoenv843, makegoflags834/gotoolchain838 +
// install.sh 835/839 ci.yml mirror): Makefile and
// install.sh pin GOFLAGS/GOENV/GOTOOLCHAIN/GOWORK, but
// ci.yml pinned none of the four (only env block: race
// CGO_ENABLED). Probe on main a917ffaf (real go1.27.4):
// GOFLAGS=-skip=TestBroken and GOFLAGS=-overlay=<json>
// replacing the failing test file both turned a red
// suite exit 0 false-green; a GOENV file carrying
// GOFLAGS=-skip won over empty env GOFLAGS (still exit
// 0), GOENV=off + GOFLAGS= empty restored exit 1;
// GOTOOLCHAIN=go1.27.5+path with a forged go1.27.5
// first on PATH made the real go tool exec the forged
// binary for go test, exit 0 forged output, while
// GOTOOLCHAIN=local restored the real exit 1; a go.work
// replace swapping a dependency for a clean copy turned
// a failing test exit 0, GOWORK=off restored exit 1
// (on this zero-dependency tree the workspace reshape
// is red/by-design today — the pin closes the
// hermeticity debt, same rationale as Makefile 838).
// The workflow-level env pins the same four values as
// Makefile/install.sh for every job. Union note: the
// citarget842 GOOS/GOARCH leg adds its two lines to the
// same single workflow env block, so this guard allows
// exactly those sibling lines and nothing else there.
// Residual: forged go first on PATH / setup-go itself
// (operator/supply-chain seam); GOENV-reliant runners
// fail closed red, never green.
func TestCIGoEnvHermeticNeverFalseGreen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("CI run steps are bash on ubuntu-24.04")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	text := string(raw)
	pinLines := map[string]bool{
		`  GOFLAGS: ""`:        true,
		`  GOENV: "off"`:       true,
		`  GOTOOLCHAIN: local`: true,
		`  GOWORK: "off"`:      true,
	}
	siblingLines := map[string]bool{
		`  GOOS: linux`:   true,
		`  GOARCH: amd64`: true,
	}

	t.Run("workflow env pins hermetic go config", func(t *testing.T) {
		lines := strings.Split(text, "\n")
		inEnv := false
		seen := map[string]bool{}
		for _, line := range lines {
			if line == "env:" {
				if inEnv || len(seen) > 0 {
					t.Errorf("ci.yml has more than one top-level env block: duplicate env keys are invalid and one pin set would be dropped (P0 cigoenv843)")
				}
				inEnv = true
				continue
			}
			if inEnv {
				if line == "" || !strings.HasPrefix(line, "  ") {
					inEnv = false
					continue
				}
				if pinLines[line] {
					seen[line] = true
				} else if !siblingLines[line] {
					t.Errorf("ci.yml workflow env line %q is not a pinned hermetic value: only the GOFLAGS/GOENV/GOTOOLCHAIN/GOWORK pins (plus citarget842 GOOS/GOARCH) may sit in the workflow env block (P0 cigoenv843)", line)
				}
			}
		}
		for pin := range pinLines {
			if !seen[pin] {
				t.Errorf("ci.yml workflow env block is missing exact pin line %q: GOFLAGS/GOENV/GOTOOLCHAIN/GOWORK must be pinned for every job (P0 cigoenv843)", pin)
			}
		}
	})

	t.Run("no override seam", func(t *testing.T) {
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.Contains(line, "GITHUB_ENV") {
				t.Errorf("ci.yml line %q writes GITHUB_ENV: a later-step env write could override the workflow hermetic pin (P0 cigoenv843)", line)
			}
			for _, name := range []string{"GOFLAGS", "GOENV", "GOTOOLCHAIN", "GOWORK"} {
				if strings.Contains(line, name) && !pinLines[line] {
					t.Errorf("ci.yml non-comment line %q mentions %s outside the workflow pin: job/step env or a run-script assignment would override it (P0 cigoenv843)", line, name)
				}
			}
		}
	})

	t.Run("pin overrides hostile GOENV file", func(t *testing.T) {
		home := t.TempDir()
		goenvDir := filepath.Join(home, ".config", "go")
		if err := os.MkdirAll(goenvDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(goenvDir, "env"), []byte("GOFLAGS=-skip=TestBroken\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// XDG_CONFIG_HOME is pinned into the temp home: go
		// resolves the GOENV file under $XDG_CONFIG_HOME/go/env
		// when set (GitHub runners set it), ignoring $HOME, so
		// without this the hostile file is never read and the
		// leg false-fails on CI (actions1209).
		// Empty env GOFLAGS alone does not override the
		// GOENV file: the hostile value wins. This is why
		// the pin also carries GOENV=off.
		cmd := exec.Command("go", "env", "GOFLAGS")
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Dir(goenvDir), "GOFLAGS=", "GOENV="+filepath.Join(goenvDir, "env"), "GOTOOLCHAIN=local", "GOWORK=off")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go env GOFLAGS with hostile GOENV file: %v", err)
		}
		if got := strings.TrimSpace(string(out)); got != "-skip=TestBroken" {
			t.Errorf("go env GOFLAGS = %q, want -skip=TestBroken from the hostile GOENV file: empty env GOFLAGS must not override it, or the GOENV=off pin leg is unproven (P0 cigoenv843)", got)
		}
		// The full workflow pin neutralises the file.
		cmd = exec.Command("go", "env", "GOFLAGS", "GOENV", "GOTOOLCHAIN", "GOWORK")
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+filepath.Dir(goenvDir), "GOFLAGS=", "GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off")
		out, err = cmd.Output()
		if err != nil {
			t.Fatalf("go env with pin: %v", err)
		}
		// go env prints GOENV empty when it is off, so the
		// pinned output is two empty lines, then local/off.
		if got := strings.TrimRight(string(out), "\n"); got != "\n\nlocal\noff" {
			t.Errorf("go env GOFLAGS/GOENV/GOTOOLCHAIN/GOWORK = %q, want empty/empty(off)/local/off: the workflow pin must override a hostile GOENV file (P0 cigoenv843)", got)
		}
	})
}

// P0 (citarget842, maketarget840/insttarget841 ci.yml
// mirror): Makefile and install.sh pin GOOS/GOARCH, but
// ci.yml pinned neither (only env block: race
// CGO_ENABLED). Probe on main a0c7578f (real go1.27.4):
// a broken linux/amd64-tagged file is red native
// (build/vet exit 1) yet GOARCH=arm64 / GOOS=darwin
// build and GOARCH=arm64 vet exit 0 green (tagged file
// excluded); cross go test is red/by-design (exec format
// error). On the real tree GOOS=darwin/windows swaps
// internal/tools spawnlimit_linux.go (real prlimit leg)
// for the spawnlimit_other.go stub, so CI would certify
// the stub and never compile the Linux leg. Empty
// GOOS/GOARCH (the Makefile/install pin) does NOT
// override a hostile GOENV file and ci.yml does not pin
// GOENV=off, so the workflow pins explicit linux/amd64
// (pinned ubuntu-24.04 x64 runner; fail-closed if the
// runner arch changes). Residual: ci.yml GOFLAGS/GOENV/
// GOTOOLCHAIN/GOWORK mirrors; direct cross-compile
// outside CI (operator seam).
func TestCIGoosGoarchNeverFalseGreen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("CI run steps are bash on ubuntu-24.04")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	text := string(raw)

	t.Run("workflow env pins native target", func(t *testing.T) {
		block := "permissions:\n  contents: read\n\nenv:\n  GOOS: linux\n  GOARCH: amd64\n  GOFLAGS: \"\"\n  GOENV: \"off\"\n  GOTOOLCHAIN: local\n  GOWORK: \"off\"\n\njobs:\n"
		if !strings.Contains(text, block) {
			t.Errorf("ci.yml is missing the exact workflow-level env pin block %q: GOOS/GOARCH must be pinned linux/amd64 for every job (P0 citarget842)", block)
		}
	})

	t.Run("no override seam", func(t *testing.T) {
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.Contains(line, "GITHUB_ENV") {
				t.Errorf("ci.yml line %q writes GITHUB_ENV: a later-step env write could override the workflow GOOS/GOARCH pin (P0 citarget842)", line)
			}
			if (strings.Contains(line, "GOOS") || strings.Contains(line, "GOARCH")) &&
				line != "  GOOS: linux" && line != "  GOARCH: amd64" {
				t.Errorf("ci.yml non-comment line %q mentions GOOS/GOARCH outside the workflow pin: job/step env or a run-script assignment would override it (P0 citarget842)", line)
			}
		}
	})

	t.Run("pin overrides hostile GOENV file", func(t *testing.T) {
		goenv := filepath.Join(t.TempDir(), "goenv")
		if err := os.WriteFile(goenv, []byte("GOOS=darwin\nGOARCH=arm64\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "env", "GOOS", "GOARCH")
		cmd.Env = append(os.Environ(), "GOENV="+goenv, "GOOS=linux", "GOARCH=amd64")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go env with pin: %v", err)
		}
		if got := strings.TrimSpace(string(out)); got != "linux\namd64" {
			t.Errorf("go env GOOS/GOARCH = %q, want linux/amd64: explicit pin must override a hostile GOENV file (P0 citarget842)", got)
		}
	})
}

// P0 (cigoroot847, makegoroot845/instgoroot846 ci.yml
// mirror): Makefile and install.sh pin GOROOT empty so
// the go binary resolves its baked-in root, but ci.yml
// pinned no GOROOT. Probe on main f6af74b1: the
// GOENV-file leg is already dead (GOENV=off pinned
// workflow-wide, cigoenv843) and a forged runner or
// workflow-env GOROOT does not reach the go steps —
// all six jobs run checkout, then setup-go, then the
// go step, and setup-go exports GOROOT via GITHUB_ENV,
// which overrides workflow/job env for later steps.
// That same precedence makes a workflow-env
// GOROOT: "" pin a dead pin: setup-go's export would
// overwrite it before every go invocation. The genuine
// residual is that each go invocation still trusts the
// setup-go-exported GOROOT env value instead of the
// binary's baked-in root. Step-level env beats
// GITHUB_ENV, so each go run step pins GOROOT: ""
// (empty = baked-in root; the GOENV=off workflow pin
// stops a GOENV file refilling it, since empty env
// GOROOT alone loses to a GOENV-file GOROOT — 845
// probe). Real-go probe (go1.27.4): forged env GOROOT
// fails "cannot find GOROOT directory" and a planted
// root would supply std/pkg/tool; GOROOT= GOENV=off
// resolves the baked-in root even with a hostile
// GOENV file. Residual: setup-go itself / forged go
// on PATH (operator/supply-chain seam); GOROOT-reliant
// runners fail closed red, never green.
func TestCIGorootNeverFalseGreen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("CI run steps are bash on ubuntu-24.04")
	}
	repoRoot := installTestRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	text := string(raw)
	steps := []string{"gofmt", "go vet", "go build", "go test", "go test -race", "govulncheck"}

	t.Run("every go step pins empty GOROOT at step level", func(t *testing.T) {
		for _, step := range steps {
			block := "      - name: " + step + "\n" +
				"        env:\n" +
				"          GOROOT: \"\"\n" +
				"        run: |\n"
			if !strings.Contains(text, block) {
				t.Errorf("ci.yml step %q is missing the exact step-level GOROOT pin block %q: step env is the only level that beats setup-go's GITHUB_ENV GOROOT export (P0 cigoroot847)", step, block)
			}
		}
	})

	t.Run("no override seam", func(t *testing.T) {
		pins := 0
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.Contains(line, "GITHUB_ENV") {
				t.Errorf("ci.yml line %q writes GITHUB_ENV: a later-step env write could override the workflow hermetic pins (P0 cigoroot847)", line)
			}
			if strings.Contains(line, "GOROOT") {
				if line != `          GOROOT: ""` {
					t.Errorf("ci.yml non-comment line %q mentions GOROOT outside the step-level pin: a workflow/job env GOROOT is overwritten by setup-go's export (dead pin) and a run-script assignment would reshape the toolchain root (P0 cigoroot847)", line)
				} else {
					pins++
				}
			}
		}
		if pins != len(steps) {
			t.Errorf("ci.yml has %d step-level GOROOT pins, want exactly %d, one per go step (P0 cigoroot847)", pins, len(steps))
		}
	})

	t.Run("pin resolves baked-in root despite hostile GOENV file", func(t *testing.T) {
		home := t.TempDir()
		goenvDir := filepath.Join(home, ".config", "go")
		if err := os.MkdirAll(goenvDir, 0o755); err != nil {
			t.Fatal(err)
		}
		forged := filepath.Join(t.TempDir(), "forged-goroot")
		if err := os.WriteFile(filepath.Join(goenvDir, "env"), []byte("GOROOT="+forged+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		// Without the step pin, an exported forged GOROOT
		// reaches the go tool and reshapes/fails root
		// resolution: this is the seam the pin closes.
		cmd := exec.Command("go", "env", "GOROOT")
		cmd.Env = append(os.Environ(), "HOME="+home, "GOROOT="+forged, "GOENV=off")
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("go env GOROOT with forged exported GOROOT = %q, want failure: the unpinned seam must be proven live (P0 cigoroot847)", strings.TrimSpace(string(out)))
		}
		// Baked-in root, clean environment.
		cmd = exec.Command("go", "env", "GOROOT")
		cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "GOROOT=", "GOENV=off")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go env GOROOT baked-in: %v", err)
		}
		baked := strings.TrimSpace(string(out))
		if baked == "" || baked == forged {
			t.Fatalf("baked-in GOROOT = %q, want a real toolchain root (P0 cigoroot847)", baked)
		}
		// The step pin (GOROOT empty) plus the workflow
		// GOENV=off pin resolves the baked-in root even
		// with the hostile GOENV file in place.
		cmd = exec.Command("go", "env", "GOROOT")
		cmd.Env = append(os.Environ(), "HOME="+home, "GOROOT=", "GOENV=off")
		out, err = cmd.Output()
		if err != nil {
			t.Fatalf("go env GOROOT with pin: %v", err)
		}
		if got := strings.TrimSpace(string(out)); got != baked {
			t.Errorf("go env GOROOT with step pin = %q, want baked-in %q: empty GOROOT + GOENV=off must override a hostile GOENV file (P0 cigoroot847)", got, baked)
		}
	})
}
