// docs_truth_test.go — docs-truth pins: slice A (items 1, 4–15;
// item 16's seccomp pin lives in internal/sandbox) and slice B
// (items 2–3, below); item 17 is fenced. Root cause: hand-copied counts and
// lists in prose drifted from code because nothing failed when
// code moved. Each pin derives the expected truth from a code
// seam — never from the doc it pins — and asserts the doc states
// it, so the next drift fails the suite instead of misleading a
// reader. Written red-first against the pre-fix docs.
package orion_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/app"
	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/cost"
	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// --- Slice A pins ---

// docsTruthNorm collapses whitespace runs so a claim split across
// lines ("only the 15 / core tools") is matched as one phrase.
func docsTruthNorm(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func docsTruthDoc(t *testing.T, rel string) string {
	t.Helper()
	return readDoc(t, installTestRepoRoot(t), rel)
}

func docsTruthWant(t *testing.T, doc, text, needle string) {
	t.Helper()
	if !strings.Contains(docsTruthNorm(text), needle) {
		t.Errorf("%s does not state %q", doc, needle)
	}
}

func docsTruthForbid(t *testing.T, doc, text, needle string) {
	t.Helper()
	if strings.Contains(docsTruthNorm(text), needle) {
		t.Errorf("%s still states stale %q", doc, needle)
	}
}

// Item 1 (D1 banner; the exclusion numeral entered in slice B and
// is asserted exactly by TestDocsTruthChildExclusions below).
func TestDocsTruthGatingNoteBanner(t *testing.T) {
	note := docsTruthDoc(t, filepath.Join("docs", "subagent-gating-note.md"))
	lines := strings.Split(note, "\n")
	if len(lines) > 10 {
		lines = lines[:10]
	}
	head := strings.Join(lines, "\n")
	docsTruthWant(t, "docs/subagent-gating-note.md head", head, "SUPERSEDED")
	docsTruthWant(t, "docs/subagent-gating-note.md head", head, "deny-by-default child gate")
	docsTruthWant(t, "docs/subagent-gating-note.md head", head, "historical")
	docsTruthForbid(t, "docs/subagent-gating-note.md head", head, "children run ungated")
}

// Item 4 (D3: title drops the rc version; counts-pin owns currency).
func TestDocsTruthArchitectureTitle(t *testing.T) {
	arch := docsTruthDoc(t, "ARCHITECTURE.md")
	first := strings.SplitN(arch, "\n", 2)[0]
	if first != "# Orion Architecture" {
		t.Errorf("ARCHITECTURE.md title = %q, want %q (no hand-copied rc version)", first, "# Orion Architecture")
	}
}

// Item 5: core-tool count derived via tools.IsCoreTool over
// permissions.KnownTools().
func TestDocsTruthCoreToolCount(t *testing.T) {
	core := 0
	for _, name := range permissions.KnownTools() {
		if tools.IsCoreTool(name) {
			core++
		}
	}
	if core == 0 {
		t.Fatal("derived core-tool count is 0; seam broken")
	}
	arch := docsTruthDoc(t, "ARCHITECTURE.md")
	docsTruthWant(t, "ARCHITECTURE.md", arch, fmt.Sprintf("%d core tools", core))
	docsTruthForbid(t, "ARCHITECTURE.md", arch, "15 core")
}

// Item 6: both price-version surfaces state cost.TableVersion and
// no other v<date> version.
func TestDocsTruthPriceVersion(t *testing.T) {
	version := regexp.MustCompile(`v20\d\d-\d\d-\d\d`)
	for _, rel := range []string{"ARCHITECTURE.md", "SECURITY.md"} {
		doc := docsTruthDoc(t, rel)
		docsTruthWant(t, rel, doc, "v"+cost.TableVersion)
		for _, found := range version.FindAllString(doc, -1) {
			if found != "v"+cost.TableVersion {
				t.Errorf("%s states price-table version %s, want v%s (cost.TableVersion)", rel, found, cost.TableVersion)
			}
		}
	}
	arch := docsTruthDoc(t, "ARCHITECTURE.md")
	docsTruthWant(t, "ARCHITECTURE.md", arch, "effective "+cost.TableEffective)
}

// Item 7: hooks path matches internal/hooks (<DataDir>/hooks/<Event>/).
func TestDocsTruthHooksPath(t *testing.T) {
	arch := docsTruthDoc(t, "ARCHITECTURE.md")
	docsTruthWant(t, "ARCHITECTURE.md", arch, "<DataDir>/hooks/<Event>/")
	docsTruthForbid(t, "ARCHITECTURE.md", arch, "~/.orion/hooks")
}

// Item 8: menu count and the quick-start name list derived from
// the exported registry with a zero env (handlers never invoked).
func TestDocsTruthMenuCountAndList(t *testing.T) {
	r := messaging.DefaultRegistry(&messaging.CommandEnv{})
	names := make([]string, 0, len(r.BotCommands()))
	for _, c := range r.BotCommands() {
		names = append(names, "/"+c.Name)
	}
	sort.Strings(names)
	found := false
	for _, n := range names {
		if n == "/location" {
			found = true
		}
	}
	if !found {
		t.Fatalf("derived BotCommands %v lacks /location; fixture or registry broken", names)
	}
	for _, rel := range []string{"README.md", filepath.Join("docs", "reference.md"), filepath.Join("docs", "quick-start.md")} {
		doc := docsTruthDoc(t, rel)
		docsTruthWant(t, rel, doc, fmt.Sprintf("%d-command", len(names)))
		docsTruthForbid(t, rel, doc, "22-command")
	}
	quick := docsTruthDoc(t, filepath.Join("docs", "quick-start.md"))
	docsTruthWant(t, "docs/quick-start.md", quick, fmt.Sprintf("offers %d commands", len(names)))
	docsTruthForbid(t, "docs/quick-start.md", quick, "25 commands")
	// The parenthesised list after the count must name exactly the
	// derived set — no missing, extra, or duplicated entry.
	norm := docsTruthNorm(quick)
	start := strings.Index(norm, fmt.Sprintf("offers %d commands (", len(names)))
	if start < 0 {
		t.Fatalf("docs/quick-start.md: menu list not found after the count")
	}
	rest := norm[start:]
	end := strings.Index(rest, ");")
	if end < 0 {
		t.Fatalf("docs/quick-start.md: menu list has no closing \");\"")
	}
	listed := regexp.MustCompile("`(/[a-z0-9_]+)`").FindAllStringSubmatch(rest[:end], -1)
	got := make([]string, 0, len(listed))
	for _, m := range listed {
		got = append(got, m[1])
	}
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("docs/quick-start.md menu list = %v, want derived BotCommands %v", got, names)
	}
}

// Item 9 (D8: example equals the derived default; examples get copied).
func TestDocsTruthMaxStepsExample(t *testing.T) {
	doc := docsTruthDoc(t, filepath.Join("docs", "configuration.md"))
	matches := regexp.MustCompile(`"max_steps":\s*(\d+)`).FindAllStringSubmatch(doc, -1)
	if len(matches) == 0 {
		t.Fatal("docs/configuration.md: no max_steps example found")
	}
	for _, m := range matches {
		got, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("docs/configuration.md max_steps example %q: %v", m[1], err)
		}
		if want := config.Default().MaxSteps; got != want {
			t.Errorf("docs/configuration.md example max_steps = %d, want default %d (config.Default().MaxSteps)", got, want)
		}
	}
}

// Item 10: model-visible budgets derived via tools.CapForTool;
// internal bounds are cited literals (defaultFetchMaxBytes
// internal/tools/web.go:60 = 32 KiB, maxShellOutput
// internal/tools/shell.go:50 = 64 KiB, maxFileRead
// internal/tools/files.go:56 = 1 MiB) because those constants are
// unexported — a change there is a deliberate pin update.
// docs/reference.md's global-ceiling statement is correct and is
// deliberately not pinned here.
func TestDocsTruthSizeCaps(t *testing.T) {
	kib := func(name string) int { return tools.CapForTool(name, 0) / 1024 }
	doc := docsTruthDoc(t, filepath.Join("docs", "configuration.md"))
	for _, name := range []string{"web_fetch", "file_read", "shell_exec"} {
		docsTruthWant(t, "docs/configuration.md", doc, fmt.Sprintf("`%s` %d KiB", name, kib(name)))
	}
	docsTruthWant(t, "docs/configuration.md", doc, "`shell_exec` 64 KiB")
	docsTruthWant(t, "docs/configuration.md", doc, "`file_read` 1 MiB")
	docsTruthForbid(t, "docs/configuration.md", doc, "`web_fetch` 256 KiB")

	caps := docsTruthDoc(t, filepath.Join("internal", "tools", "caps.go"))
	docsTruthForbid(t, "internal/tools/caps.go", caps, "web_fetch 256 KiB")
	docsTruthWant(t, "internal/tools/caps.go", caps, fmt.Sprintf("web_fetch %d KiB", kib("web_fetch")))
	docsTruthForbid(t, "internal/tools/caps.go", caps, "is the default web_fetch already used")
	docsTruthWant(t, "internal/tools/caps.go", caps, "was the default web_fetch")
}

// Item 11 (D4: macOS removed from the platform badge; no macOS
// support claim is made or decided here).
func TestDocsTruthPlatformBadge(t *testing.T) {
	readme := docsTruthDoc(t, "README.md")
	docsTruthForbid(t, "README.md", readme, "macOS")
	docsTruthWant(t, "README.md", readme, `alt="Linux"`)
}

// Item 12 (D5: historical labels verbatim, counts derived).
func TestDocsTruthTokenDocLabels(t *testing.T) {
	core := 0
	for _, name := range permissions.KnownTools() {
		if tools.IsCoreTool(name) {
			core++
		}
	}
	classified := len(permissions.KnownTools())
	for rel, date := range map[string]string{
		filepath.Join("docs", "prompt-cache-discipline.md"):    "2026-12-12",
		filepath.Join("docs", "token-deferral-measurement.md"): "2026-12-11",
	} {
		doc := docsTruthDoc(t, rel)
		lines := strings.Split(doc, "\n")
		if len(lines) > 15 {
			lines = lines[:15]
		}
		head := strings.Join(lines, "\n")
		docsTruthWant(t, rel+" head", head, "Historical measurement ("+date+")")
		docsTruthWant(t, rel+" head", head, "NOT current")
		docsTruthWant(t, rel+" head", head, fmt.Sprintf("Core tools are now %d", core))
		docsTruthWant(t, rel+" head", head, fmt.Sprintf("classified tools %d", classified))
	}
}

// Item 13: quick-start footer wording matches FormatFooter
// (tokens + cache hit, plus the routed model on custom
// aggregator turns; footerdocs534).
func TestDocsTruthFooterWording(t *testing.T) {
	quick := docsTruthDoc(t, filepath.Join("docs", "quick-start.md"))
	docsTruthWant(t, "docs/quick-start.md", quick, "footer shows tokens + cache hit, plus the routed model on custom aggregator turns")
	docsTruthForbid(t, "docs/quick-start.md", quick, "footer (model")
	docsTruthForbid(t, "docs/quick-start.md", quick, "footer names the model")
	docsTruthForbid(t, "docs/quick-start.md", quick, "hide that segment")
}

// Item 14: the SSRF refusal sentence states the
// trusted_egress_cidrs exception next to the claim.
func TestDocsTruthSSRFException(t *testing.T) {
	sec := docsTruthNorm(docsTruthDoc(t, "SECURITY.md"))
	idx := strings.Index(sec, "`web_fetch` refuses non-public targets")
	if idx < 0 {
		t.Fatal("SECURITY.md: SSRF refusal sentence not found")
	}
	window := sec[idx:]
	if len(window) > 600 {
		window = window[:600]
	}
	if !strings.Contains(window, "trusted_egress_cidrs") {
		t.Errorf("SECURITY.md SSRF paragraph omits the trusted_egress_cidrs exception: %.200s", window)
	}
	if !strings.Contains(window, "redirect") {
		t.Errorf("SECURITY.md SSRF paragraph lost the redirect re-check claim: %.200s", window)
	}
}

// Item 15 (D10: README gains the section every pointer names).
// Both wording forms are matched; the \\? is load-bearing because
// raw Go/sh source carries \" escapes.
func TestDocsTruthSandboxHeading(t *testing.T) {
	pointer := regexp.MustCompile(`(?i)see (\\?"Sandbox \(shell_exec\)\\?" in README\.md|README\.md \\?"Sandbox \(shell_exec\)\\?")`)
	total := 0
	for _, rel := range []string{
		filepath.Join("internal", "config", "config.go"),
		filepath.Join("cmd", "oriond", "main.go"),
		"install.sh",
		filepath.Join("internal", "mcp", "sandbox.go"),
		filepath.Join("internal", "tools", "shell.go"),
	} {
		total += len(pointer.FindAllString(docsTruthDoc(t, rel), -1))
	}
	if total == 0 {
		t.Fatal("no item-15 pointers found; pattern or pointer files changed — update the pin, do not drop it")
	}
	t.Logf("item-15 pointers found: %d", total)
	readme := docsTruthDoc(t, "README.md")
	if !regexp.MustCompile(`(?m)^## Sandbox \(shell_exec\)$`).MatchString(readme) {
		t.Errorf("README.md lacks the exact heading %q that %d pointers name", "## Sandbox (shell_exec)", total)
	}
	docsTruthWant(t, "README.md", readme, "SECURITY.md")
	docsTruthWant(t, "README.md", readme, "docs/security.md")
}

// --- Slice B pins ---

// Item 2: SECURITY.md permission-class paragraph + gate.go Class
// godoc summaries. Partition derived from KnownTools()+Classify(),
// never from the doc; every name must appear under its own class
// segment, the stated counts must equal the derived counts, and
// unknown tools must be stated fail-closed, not safe.
func TestDocsTruthClassLists(t *testing.T) {
	byClass := map[permissions.Class][]string{}
	for _, name := range permissions.KnownTools() {
		class := permissions.Classify(name)
		byClass[class] = append(byClass[class], name)
	}
	for _, class := range []permissions.Class{
		permissions.ClassDestructive, permissions.ClassNetwork, permissions.ClassSafe,
	} {
		if len(byClass[class]) == 0 {
			t.Fatalf("derived %s class is empty; KnownTools/Classify seam changed", class)
		}
		sort.Strings(byClass[class])
	}

	sec := docsTruthNorm(docsTruthDoc(t, "SECURITY.md"))
	docsTruthForbid(t, "SECURITY.md", sec, "everything else is **safe**")
	start := strings.Index(sec, "Tools are classified")
	end := strings.Index(sec, "When the model calls a gated tool")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("SECURITY.md permission-gate class paragraph not found")
	}
	para := sec[start:end]
	segments := map[permissions.Class]string{}
	markers := []struct {
		class  permissions.Class
		marker string
	}{
		{permissions.ClassDestructive, "**destructive**"},
		{permissions.ClassNetwork, "**network**"},
		{permissions.ClassSafe, "**safe**"},
	}
	for i, m := range markers {
		at := strings.Index(para, m.marker)
		if at < 0 {
			t.Fatalf("SECURITY.md class paragraph lacks %s segment", m.marker)
		}
		segEnd := len(para)
		if i+1 < len(markers) {
			next := strings.Index(para[at:], markers[i+1].marker)
			if next < 0 {
				t.Fatalf("SECURITY.md class paragraph lacks %s after %s", markers[i+1].marker, m.marker)
			}
			segEnd = at + next
		}
		segments[m.class] = para[at:segEnd]
	}
	for class, names := range byClass {
		seg := segments[class]
		docsTruthWant(t, "SECURITY.md "+class.String()+" segment", seg,
			fmt.Sprintf("(%d)", len(names)))
		for _, name := range names {
			if !strings.Contains(seg, "`"+name+"`") {
				t.Errorf("SECURITY.md %s segment omits `%s` (derived from KnownTools+Classify)", class, name)
			}
		}
		// Exact set, not just presence: an extra or wrong-segment
		// backticked tool name in the paragraph is the same drift
		// class as an omission (review P3, round 207).
		derived := map[string]bool{}
		for _, name := range names {
			derived[name] = true
		}
		for _, tok := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(seg, -1) {
			if !derived[tok[1]] {
				t.Errorf("SECURITY.md %s segment lists `%s`, which Classify does not put in that class", class, tok[1])
			}
		}
	}
	if !strings.Contains(segments[permissions.ClassNetwork], "mcp__<server>__<tool>") {
		t.Errorf("SECURITY.md network segment omits the mcp__ prefix rule")
	}
	docsTruthWant(t, "SECURITY.md class paragraph", para, "fail-closed")
	docsTruthWant(t, "SECURITY.md class paragraph", para, "not safe")
	docsTruthWant(t, "SECURITY.md class paragraph", para, "cannot be registered")

	// Godoc summaries state the derived counts and point at the
	// maps (the maps are the truth; a second hand-copied list in
	// the summary is the drift this slice removes).
	gate := docsTruthDoc(t, filepath.Join("internal", "permissions", "gate.go"))
	godocStart := strings.Index(gate, "// ClassSafe")
	godocEnd := strings.Index(gate, "// String renders the class")
	if godocStart < 0 || godocEnd < 0 || godocEnd <= godocStart {
		t.Fatal("gate.go Class godoc summaries not found")
	}
	godoc := docsTruthNorm(gate[godocStart:godocEnd])
	// Counts bound per class segment: "N tools" anywhere in the
	// block must not satisfy a different class (review P3).
	godocMarkers := []struct {
		class  permissions.Class
		marker string
	}{
		{permissions.ClassSafe, "// ClassSafe"},
		{permissions.ClassDestructive, "// ClassDestructive"},
		{permissions.ClassNetwork, "// ClassNetwork"},
	}
	for i, m := range godocMarkers {
		at := strings.Index(godoc, m.marker)
		if at < 0 {
			t.Fatalf("gate.go Class godoc lacks %s segment", m.marker)
		}
		segEnd := len(godoc)
		if i+1 < len(godocMarkers) {
			next := strings.Index(godoc[at:], godocMarkers[i+1].marker)
			if next < 0 {
				t.Fatalf("gate.go Class godoc lacks %s after %s", godocMarkers[i+1].marker, m.marker)
			}
			segEnd = at + next
		}
		docsTruthWant(t, "gate.go "+m.marker+" godoc", godoc[at:segEnd],
			fmt.Sprintf("%d tools", len(byClass[m.class])))
	}
	docsTruthForbid(t, "gate.go Class godoc", godoc,
		"shell_exec, file_write, file_edit, subagent_spawn.")
	docsTruthForbid(t, "gate.go Class godoc", godoc,
		"content the model then acts on: web_fetch, web_search.")
}

// Item 3 (D2 comment-only): every tool whose comment claims
// child-registry exclusion — gate.go map entries, the gate.go
// networkTools header (image_generate), and the tools-package claim
// files — must actually be in app.ChildExcludedToolNames(); launch
// is not excluded, so no surface may claim exclusion for it (the
// child gate denies it). The gating-note banner numeral must equal
// the derived count.
func TestDocsTruthChildExclusions(t *testing.T) {
	excluded := app.ChildExcludedToolNames()
	if len(excluded) == 0 {
		t.Fatal("ChildExcludedToolNames is empty; export seam changed")
	}
	excludedSet := map[string]bool{}
	known := map[string]bool{}
	for _, name := range permissions.KnownTools() {
		known[name] = true
	}
	for _, name := range excluded {
		if excludedSet[name] {
			t.Errorf("ChildExcludedToolNames lists %q twice", name)
		}
		excludedSet[name] = true
		if !known[name] {
			t.Errorf("excluded tool %q is not a classified known tool", name)
		}
	}

	gate := docsTruthDoc(t, filepath.Join("internal", "permissions", "gate.go"))
	entry := regexp.MustCompile(`^\s*"([a-z_]+)":\s+true,`)
	var comment []string
	claimed := map[string]bool{}
	for _, line := range strings.Split(gate, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			// Strip the comment marker before joining: a claim
			// split across lines ("...and the child" /
			// "// registry excludes it entirely", code_exec)
			// must match as one phrase, not "child // registry
			// excludes" (review P2-2, round 207).
			comment = append(comment, strings.TrimSpace(strings.TrimPrefix(trimmed, "//")))
			continue
		}
		if m := entry.FindStringSubmatch(line); m != nil {
			joined := docsTruthNorm(strings.Join(comment, " "))
			if strings.Contains(joined, "registry excludes") {
				claimed[m[1]] = true
			}
		}
		comment = nil
	}
	if len(claimed) == 0 {
		t.Fatal("no gate.go exclusion claims parsed; parser or comment wording changed — update the pin, do not drop it")
	}
	// Completeness: the known entry-attributed claimants must all
	// parse, so a parser regression fails loud instead of silently
	// checking a subset (the code_exec miss, P2-2).
	for _, want := range []string{"browser", "code_exec", "text_to_speech"} {
		if !claimed[want] {
			t.Errorf("gate.go exclusion claim for %q no longer parses; parser or wording changed — update the pin, do not drop it", want)
		}
	}
	// Every claimant, any class: claimed must be a subset of the
	// derived exclusion set (contract §6.2; non-destructive
	// claimants were previously skipped).
	for name := range claimed {
		if !excludedSet[name] {
			t.Errorf("gate.go comment claims child registry excludes %q, but ChildExcludedToolNames does not list it", name)
		}
	}
	// The one unattributed gate.go claim is the networkTools header
	// claim for image_generate; any further "registry excludes"
	// occurrence is a new claim surface this pin does not attribute
	// and must fail loud.
	if got := strings.Count(docsTruthNorm(gate), "registry excludes"); got != len(claimed)+1 {
		t.Errorf("gate.go has %d \"registry excludes\" claims, pin attributes %d entries + 1 image_generate header; attribute the new claim in this pin", got, len(claimed))
	}
	if !excludedSet["image_generate"] {
		t.Errorf("gate.go networkTools header claims child registry excludes image_generate, but ChildExcludedToolNames does not list it")
	}

	// Claim surfaces in the tools package: each known file's claim
	// is attributed to its tool and must be true; the phrase in any
	// other tools file is an unattributed claim and fails loud
	// (launch.go carried the false claim the gate.go-only pin
	// missed, review P2-1).
	toolClaimFiles := map[string]string{
		"browser.go":        "browser",
		"code_exec.go":      "code_exec",
		"text_to_speech.go": "text_to_speech",
		"launch.go":         "launch",
	}
	toolsDir := filepath.Join(installTestRepoRoot(t), "internal", "tools")
	entries, err := os.ReadDir(toolsDir)
	if err != nil {
		t.Fatalf("read internal/tools: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		body := docsTruthDoc(t, filepath.Join("internal", "tools", name))
		if !strings.Contains(docsTruthNorm(body), "registry excludes") {
			continue
		}
		tool, ok := toolClaimFiles[name]
		if !ok {
			t.Errorf("internal/tools/%s claims child-registry exclusion but is not attributed in this pin; attribute it and verify the claim", name)
			continue
		}
		if !excludedSet[tool] {
			t.Errorf("internal/tools/%s claims child registry excludes %q, but ChildExcludedToolNames does not list it (the child gate denies it instead)", name, tool)
		}
	}
	if excludedSet["launch"] {
		t.Errorf("launch is in ChildExcludedToolNames; D2 was comment-only — if exclusion was chosen deliberately, update this pin and the banner in the same change")
	}
	if claimed["launch"] {
		t.Errorf("gate.go launch comment still claims child-registry exclusion; launch reaches the child registry and the child gate denies it")
	}

	note := docsTruthDoc(t, filepath.Join("docs", "subagent-gating-note.md"))
	lines := strings.Split(note, "\n")
	if len(lines) > 10 {
		lines = lines[:10]
	}
	head := strings.Join(lines, "\n")
	docsTruthWant(t, "docs/subagent-gating-note.md banner", head,
		fmt.Sprintf("%d named registry exclusions", len(excluded)))
}

// r252 docs recount (Lyra r248): ARCHITECTURE.md stated
// "Registry + 22 tools" while 45 built-in tools are classified
// (39 factory-registered + 6 late-registered); nothing pinned
// that number, so it drifted +23 silently. Derive the truth
// from permissions.KnownTools() — never from the doc — and pin
// both ARCHITECTURE.md and SECURITY.md to it.
func TestDocsTruthClassifiedToolCount(t *testing.T) {
	n := len(permissions.KnownTools())
	if n == 0 {
		t.Fatal("derived classified tool count is 0; KnownTools seam broken")
	}
	arch := docsTruthDoc(t, "ARCHITECTURE.md")
	docsTruthWant(t, "ARCHITECTURE.md", arch,
		fmt.Sprintf("Registry + %d classified tools", n))
	docsTruthForbid(t, "ARCHITECTURE.md", arch, "Registry + 22 tools")
	sec := docsTruthDoc(t, "SECURITY.md")
	docsTruthWant(t, "SECURITY.md", sec,
		fmt.Sprintf("(%d built-in tools)", n))
}
