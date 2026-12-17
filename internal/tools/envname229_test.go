package tools

import (
	"strings"
	"testing"
)

// Env-scrub name-leg (census r228, P2): credential-bearing and
// code-injection variable NAMES that matched no name-leg rule —
// DB_PASS (PASS was only a proxy-leg marker), LD_PRELOAD,
// NODE_OPTIONS, PYTHONPATH, BASH_ENV — reached every child with
// an opaque/plain value. Innocent near-names must stay
// byte-identical: PASS is a whole-component rule, the injection
// vars are exact names. Every value below is fake.
func TestScrubEnvNameLegPassAndInjectionVars(t *testing.T) {
	dropped := map[string]string{
		"DB_PASS":      "fake-db-pass-229",
		"MYSQL_PASS":   "fake-mysql-pass-229",
		"PASS":         "fake-bare-pass-229",
		"LD_PRELOAD":   "/tmp/fake-inject-229.so",
		"NODE_OPTIONS": "--require /tmp/fake-inject-229.js",
		"PYTHONPATH":   "/tmp/fake-pypath-229",
		"BASH_ENV":     "/tmp/fake-bashenv-229.sh",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"COMPASS_HEADING":   "north-229",
		"PASSPORT_NO":       "fake-passport-229",
		"BYPASS_MODE":       "on-229",
		"PYTHONPATH_EXTRA":  "/tmp/fake-extra-229",
		"NODE_OPTIONS_FILE": "/tmp/fake-nodeopts-229",
		"MY_BASH_ENV":       "fake-my-bash-env-229",
		"PATH":              "/usr/bin:/bin",
		"HOME":              "/tmp",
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
	for name, value := range dropped {
		if present[name] || strings.Contains(joined, value) {
			t.Errorf("scrubEnv kept name-leg variable %s", name)
		}
	}
	for name, value := range kept {
		if !strings.Contains(joined, name+"="+value) {
			t.Errorf("scrubEnv dropped innocent %s=%s", name, value)
		}
	}
}
