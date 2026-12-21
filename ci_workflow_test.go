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
// if-no-files-found: ignore because a vet/build failure before the
// test step legitimately produces no inventory and that red gate
// already fails the workflow — the upload must not add a second,
// misleading failure, nor mask the first.
package orion_test

import (
	"os"
	"path/filepath"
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
		{"        run: |\n" +
			"          unformatted=\"$(gofmt -l .)\"\n" +
			"          if [ -n \"$unformatted\" ]; then\n" +
			"            echo \"gofmt: these files need formatting:\"\n" +
			"            echo \"$unformatted\"\n" +
			"            exit 1\n" +
			"          fi\n",
			"the gofmt step must list unformatted files and fail (exit 1) when any exist"},
		{"      - name: go test\n" +
			"        run: |\n" +
			"          set +e\n" +
			"          go test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json\n" +
			"          status=$?\n" +
			"          go run ./tools/testinventory -sha \"$GITHUB_SHA\" test-events.json > test-inventory.md\n" +
			"          inv_status=$?\n" +
			"          cat test-inventory.md\n" +
			"          cat test-inventory.md >> \"$GITHUB_STEP_SUMMARY\"\n" +
			"          if [ $status -ne 0 ]; then\n" +
			"            exit $status\n" +
			"          fi\n" +
			"          exit $inv_status\n",
			"the test step must run the full suite shuffled and uncached (-shuffle=on -count=1) as a -json event stream, publish the SHA-bound testinventory failure inventory to the job summary even on failure, and exit with the test status (inventory status only on a green suite) (S4/I8, P0-01 ciinv696)"},
		{"      - name: upload test inventory\n" +
			"        if: always()\n" +
			"        uses: actions/upload-artifact@v4\n" +
			"        with:\n" +
			"          name: test-inventory-${{ github.sha }}\n" +
			"          path: test-inventory.md\n" +
			"          if-no-files-found: ignore\n" +
			"          retention-days: 14\n",
			"the SHA-bound inventory must be uploaded as a retained artifact named by exact SHA, inventory file only (never raw test-events.json), even on a red suite (P0 ciartifact700)"},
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
		{"        run: go vet ./...", "CI must run go vet over all packages, as the whole step command"},
		{"        run: go build ./...", "CI must build all packages, as the whole step command"},
		{"          go test -timeout 20m -shuffle=on -count=1 -json ./... > test-events.json", "CI must run the full suite shuffled and uncached with a generous timeout (tools package is slow) as a -json event stream for the SHA-bound inventory, as the whole test command (S4, P0-01 ciinv696)"},
		{"          go run ./tools/testinventory -sha \"$GITHUB_SHA\" test-events.json > test-inventory.md", "CI must render the failure inventory bound to the exact commit SHA (P0-01 ciinv696)"},
	}
	for _, r := range exactLines {
		if !lines[r.line] {
			t.Errorf("ci.yml is missing the exact line %q: %s", r.line, r.why)
		}
	}
	// Action pins keep their version suffix free (a bump is fine)
	// but must start the step line, not appear in a comment.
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

	// P0-01 (cisplit694): formatting and the Go checks are two
	// independent mandatory jobs. In one sequential job a gofmt
	// failure skips vet/build/test, which hid every downstream
	// result for 15 CI runs (upgrade/audit/CI.md). The gofmt
	// step must live in the format job only, vet/build/test in
	// the test job only, and neither job may depend on the
	// other (the `needs:` spelling is forbidden below).
	formatIdx := strings.Index(text, "\n  format:\n")
	testIdx := strings.Index(text, "\n  test:\n")
	if formatIdx < 0 {
		t.Errorf("ci.yml has no `format` job: gofmt must run as its own job so its failure cannot suppress vet/build/test (P0-01)")
	}
	if testIdx < 0 {
		t.Errorf("ci.yml has no `test` job: vet/build/test must run as their own job, independent of formatting (P0-01)")
	}
	if formatIdx >= 0 && testIdx >= 0 {
		var formatSection, testSection string
		if formatIdx < testIdx {
			formatSection, testSection = text[formatIdx:testIdx], text[testIdx:]
		} else {
			testSection, formatSection = text[testIdx:formatIdx], text[formatIdx:]
		}
		if !strings.Contains(formatSection, "unformatted=\"$(gofmt -l .)\"") {
			t.Errorf("ci.yml format job does not contain the gofmt step (P0-01)")
		}
		if strings.Contains(testSection, "gofmt -l") {
			t.Errorf("ci.yml test job contains the gofmt step: a formatting failure would again skip vet/build/test (P0-01)")
		}
		for _, gate := range []string{"run: go vet ./...", "run: go build ./...", "go test -timeout 20m"} {
			if !strings.Contains(testSection, gate) {
				t.Errorf("ci.yml test job is missing %q (P0-01)", gate)
			}
			if strings.Contains(formatSection, gate) {
				t.Errorf("ci.yml format job contains %q: Go checks belong in the independent test job (P0-01)", gate)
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
		{"needs:", "jobs must be independent; a job dependency lets a formatting failure suppress vet/build/test diagnostics again (P0-01)"},
	}
	for _, f := range forbidden {
		if strings.Contains(text, f.needle) {
			t.Errorf("ci.yml contains forbidden %q: %s", f.needle, f.why)
		}
	}
	// No conditional steps except the one pinned upload step: any
	// other `if:` can skip a gate. `if: always()` cannot skip
	// anything — it only forces the inventory upload to run after a
	// red test step — and it must appear exactly once, on that step
	// (exact block above). (The gofmt shell `if [ … ]` is not a
	// YAML `if:` key and does not match.)
	alwaysCount := 0
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "if: always()" {
			alwaysCount++
		} else if strings.HasPrefix(trimmed, "if:") {
			t.Errorf("ci.yml has a conditional step %q: only the pinned inventory upload may be conditional, with if: always() (P0 ciartifact700)", trimmed)
		}
	}
	if alwaysCount != 1 {
		t.Errorf("ci.yml has %d `if: always()` lines, want exactly 1 on the inventory upload step (P0 ciartifact700)", alwaysCount)
	}
}
