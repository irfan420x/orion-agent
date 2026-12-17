package tools

import (
	"strings"
	"testing"
)

// Env-scrub DYLD/env family residuals (r230, stacked on r229):
// loader search-path and interpreter-startup variable NAMES
// whose plain values turn a child into code execution or
// library/module hijack — DYLD_INSERT_LIBRARIES (dyld preload),
// DYLD_LIBRARY_PATH / DYLD_FALLBACK_LIBRARY_PATH / LD_LIBRARY_PATH
// (loader search-path hijack), PYTHONSTARTUP, RUBYOPT, RUBYLIB,
// PERL5OPT, PERL5LIB, and the JVM option vars JAVA_TOOL_OPTIONS,
// _JAVA_OPTIONS, JDK_JAVA_OPTIONS (-javaagent). Exact names only:
// innocent near-names stay byte-identical, and ENV=production is
// kept (owner/Atlas decision, flagged residual). Every value
// below is fake.
func TestScrubEnvDyldFamilyInjectionVars(t *testing.T) {
	dropped := map[string]string{
		"DYLD_INSERT_LIBRARIES":      "/tmp/fake-inject-230.dylib",
		"DYLD_LIBRARY_PATH":          "/tmp/fake-dyldlib-230",
		"DYLD_FALLBACK_LIBRARY_PATH": "/tmp/fake-dyldfb-230",
		"LD_LIBRARY_PATH":            "/tmp/fake-ldlib-230",
		"PYTHONSTARTUP":              "/tmp/fake-pystart-230.py",
		"RUBYOPT":                    "-r/tmp/fake-rubyopt-230.rb",
		"RUBYLIB":                    "/tmp/fake-rubylib-230",
		"PERL5OPT":                   "-MFake230",
		"PERL5LIB":                   "/tmp/fake-perllib-230",
		"JAVA_TOOL_OPTIONS":          "-javaagent:/tmp/fake-agent-230.jar",
		"_JAVA_OPTIONS":              "-javaagent:/tmp/fake-agent2-230.jar",
		"JDK_JAVA_OPTIONS":           "-javaagent:/tmp/fake-agent3-230.jar",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"MY_RUBYOPT":              "fake-my-rubyopt-230",
		"RUBYOPT_FILE":            "/tmp/fake-rubyoptfile-230",
		"DYLD_LIBRARY_PATH_EXTRA": "/tmp/fake-dyldextra-230",
		"JAVA_TOOL_OPTIONS_FILE":  "/tmp/fake-jtofile-230",
		"ENV":                     "production",
		"PATH":                    "/usr/bin:/bin",
		"HOME":                    "/tmp",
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
			t.Errorf("scrubEnv kept DYLD-family variable %s", name)
		}
	}
	for name, value := range kept {
		if !strings.Contains(joined, name+"="+value) {
			t.Errorf("scrubEnv dropped innocent %s=%s", name, value)
		}
	}
}
