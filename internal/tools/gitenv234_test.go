package tools

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// GIT_* env census (r234): git command/config/repo/transport/trace
// injection names must not reach scrubbed children; innocent GIT_*
// and near-names stay byte-identical; full mode stays verbatim.
// Every value below is fake.
func TestScrubEnvGitInjectionVars(t *testing.T) {
	dropped := map[string]string{
		// Command exec.
		"GIT_SSH":             "/tmp/fake-ssh-234",
		"GIT_SSH_COMMAND":     "fake-ssh-cmd-234",
		"GIT_SSH_VARIANT":     "plink",
		"GIT_ASKPASS":         "/tmp/fake-askpass-234",
		"GIT_PROXY_COMMAND":   "/tmp/fake-proxy-234",
		"GIT_EDITOR":          "fake-editor-234",
		"GIT_SEQUENCE_EDITOR": "fake-seq-editor-234",
		"GIT_PAGER":           "fake-pager-234",
		"GIT_EXTERNAL_DIFF":   "/tmp/fake-diff-234",
		"GIT_EXEC_PATH":       "/tmp/fake-execpath-234",
		"GIT_TEMPLATE_DIR":    "/tmp/fake-template-234",
		// Config injection (incl. numbered family).
		"GIT_CONFIG":            "/tmp/fake-gitconfig-234",
		"GIT_CONFIG_GLOBAL":     "/tmp/fake-global-234",
		"GIT_CONFIG_SYSTEM":     "/tmp/fake-system-234",
		"GIT_CONFIG_NOSYSTEM":   "1",
		"GIT_CONFIG_COUNT":      "1",
		"GIT_CONFIG_KEY_0":      "core.sshCommand",
		"GIT_CONFIG_VALUE_0":    "fake-value-234",
		"GIT_CONFIG_KEY_12":     "credential.helper",
		"GIT_CONFIG_VALUE_12":   "fake-value12-234",
		"GIT_CONFIG_PARAMETERS": "'core.sshCommand=fake-234'",
		// Repo/object hijack.
		"GIT_DIR":                          "/tmp/fake-gitdir-234",
		"GIT_WORK_TREE":                    "/tmp/fake-worktree-234",
		"GIT_COMMON_DIR":                   "/tmp/fake-common-234",
		"GIT_INDEX_FILE":                   "/tmp/fake-index-234",
		"GIT_OBJECT_DIRECTORY":             "/tmp/fake-objects-234",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": "/tmp/fake-altobjects-234",
		"GIT_CEILING_DIRECTORIES":          "/tmp/fake-ceiling-234",
		"GIT_DISCOVERY_ACROSS_FILESYSTEM":  "1",
		"GIT_IMPLICIT_WORK_TREE":           "1",
		"GIT_NAMESPACE":                    "fake-ns-234",
		"GIT_PREFIX":                       "fake-prefix-234/",
		"GIT_QUARANTINE_PATH":              "/tmp/fake-quarantine-234",
		"GIT_REPLACE_REF_BASE":             "refs/fake-234/",
		"GIT_GRAFT_FILE":                   "/tmp/fake-grafts-234",
		"GIT_SHALLOW_FILE":                 "/tmp/fake-shallow-234",
		"GIT_ATTR_SOURCE":                  "fake-treeish-234",
		// Transport/TLS weakening.
		"GIT_ALLOW_PROTOCOL":     "ext",
		"GIT_PROTOCOL":           "version=2",
		"GIT_PROTOCOL_FROM_USER": "1",
		"GIT_SSL_NO_VERIFY":      "1",
		"GIT_SSL_CAINFO":         "/tmp/fake-ca-234.pem",
		"GIT_SSL_CAPATH":         "/tmp/fake-capath-234",
		"GIT_SSL_CERT":           "/tmp/fake-cert-234.pem",
		"GIT_CURL_VERBOSE":       "1",
		// Trace family (file-write / leak).
		"GIT_TRACE":                "/tmp/fake-trace-234.log",
		"GIT_TRACE_PACKET":         "/tmp/fake-tracepacket-234.log",
		"GIT_TRACE_CURL":           "/tmp/fake-tracecurl-234.log",
		"GIT_TRACE_REDACT":         "0",
		"GIT_TRACE2":               "/tmp/fake-trace2-234.log",
		"GIT_TRACE2_EVENT":         "/tmp/fake-trace2event-234.log",
		"GIT_TRACE2_PERF":          "/tmp/fake-trace2perf-234.log",
		"GIT_TRACE2_CONFIG_PARAMS": "1",
		// Already dropped by the AUTH substring leg (AUTHOR) —
		// pinned so nobody "fixes" it into an identity-spoof leg.
		"GIT_AUTHOR_NAME":  "Fake Author 234",
		"GIT_AUTHOR_EMAIL": "fake234@example.invalid",
		"GIT_AUTHOR_DATE":  "2026-01-01T00:00:00+00:00",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"GIT_COMMITTER_NAME":    "Fake Committer 234",
		"GIT_COMMITTER_EMAIL":   "fake234c@example.invalid",
		"GIT_COMMITTER_DATE":    "2026-01-02T00:00:00+00:00",
		"GIT_REFLOG_ACTION":     "fake-action-234",
		"GIT_MERGE_VERBOSITY":   "2",
		"GIT_PROGRESS_DELAY":    "3",
		"GIT_FLUSH":             "1",
		"GIT_LITERAL_PATHSPECS": "1",
		"GIT_NO_LAZY_FETCH":     "1",
		"GIT_TERMINAL_PROMPT":   "0",
		"GIT_DEFAULT_BRANCH":    "main",
		"GIT_DEFAULT_HASH":      "sha1",
		"MY_GIT_DIR":            "/tmp/fake-mygitdir-234",
		"GIT_DIR_EXTRA":         "/tmp/fake-gitdirextra-234",
		"GIT_TRACEY":            "fake-tracey-234",
		"GIT_CONFIG_FILE":       "/tmp/fake-configfile-234",
		"PATH":                  "/usr/bin:/bin",
		"HOME":                  "/tmp",
	}
	for name, value := range kept {
		t.Setenv(name, value)
	}
	env := scrubEnv()
	joined := strings.Join(env, "\n")
	present := make(map[string]bool, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		present[name] = true
	}
	for name := range dropped {
		if present[name] {
			t.Errorf("scrubEnv kept GIT injection variable %s", name)
		}
	}
	for name, value := range kept {
		if !strings.Contains(joined, name+"="+value) {
			t.Errorf("scrubEnv dropped innocent %s=%s", name, value)
		}
	}
	// Full mode: owner's environment verbatim, GIT vars included.
	full := strings.Join(scrubEnvMode(accessmode.Full), "\n")
	for _, name := range []string{"GIT_SSH_COMMAND", "GIT_DIR", "GIT_CONFIG_VALUE_0", "GIT_TRACE"} {
		if !strings.Contains(full, name+"="+dropped[name]) {
			t.Errorf("full mode dropped %s, want verbatim", name)
		}
	}
}
