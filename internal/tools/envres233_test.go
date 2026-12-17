package tools

import (
	"strings"
	"testing"
)

// Env-scrub remaining residuals (r233, on main d3bcd8ca which already
// carries r229-r231 incl. NODE_PATH/GCONV_PATH/LD_AUDIT): the same
// injection/hijack class one family over — non-LD_/DYLD_ libc knobs
// (flagged unassessed in r231), shell/interpreter startup and
// load-path names, build-tool code-exec vars, and runtime
// hook/config code-load names. Exact names only: innocent near-names
// and ENV stay byte-identical. Every value below is fake.
func TestScrubEnvResidualInjectionVars(t *testing.T) {
	dropped := map[string]string{
		// libc/glibc knobs.
		"GLIBC_TUNABLES":   "glibc.malloc.check=0",
		"LOCPATH":          "/tmp/fake-locpath-233",
		"NLSPATH":          "/tmp/fake-nlspath-233/%N",
		"HOSTALIASES":      "/tmp/fake-hostaliases-233",
		"RESOLV_HOST_CONF": "/tmp/fake-resolvhost-233",
		"MALLOC_TRACE":     "/tmp/fake-malloctrace-233.log",
		"MALLOC_CHECK_":    "0",
		// Shell startup.
		"ZDOTDIR": "/tmp/fake-zdotdir-233",
		// Interpreter startup/load-path.
		"PYTHONHOME":       "/tmp/fake-pythonhome-233",
		"PYTHONUSERBASE":   "/tmp/fake-pythonuserbase-233",
		"PYTHONBREAKPOINT": "fake_module.fake_hook",
		"GEM_HOME":         "/tmp/fake-gemhome-233",
		"GEM_PATH":         "/tmp/fake-gempath-233",
		"PERLLIB":          "/tmp/fake-perllib-233",
		"PERL5DB":          "BEGIN{require q{/tmp/fake-perl5db-233.pl}}",
		"PHPRC":            "/tmp/fake-phprc-233",
		"PHP_INI_SCAN_DIR": "/tmp/fake-phpiniscan-233",
		"LUA_INIT":         "@/tmp/fake-luainit-233.lua",
		"LUA_PATH":         "/tmp/fake-luapath-233/?.lua",
		"LUA_CPATH":        "/tmp/fake-luacpath-233/?.so",
		"TCLLIBPATH":       "/tmp/fake-tcllibpath-233",
		"R_PROFILE":        "/tmp/fake-rprofile-233",
		"R_PROFILE_USER":   "/tmp/fake-rprofileuser-233",
		"R_ENVIRON":        "/tmp/fake-renviron-233",
		"R_ENVIRON_USER":   "/tmp/fake-renvironuser-233",
		"R_LIBS":           "/tmp/fake-rlibs-233",
		"R_LIBS_USER":      "/tmp/fake-rlibsuser-233",
		"CLASSPATH":        "/tmp/fake-classpath-233.jar",
		// Build-tool code exec.
		"GOFLAGS":       "-toolexec=/tmp/fake-toolexec-233",
		"RUSTC_WRAPPER": "/tmp/fake-rustcwrapper-233",
		// Runtime hooks/config code load.
		"DOTNET_STARTUP_HOOKS":     "/tmp/fake-dotnethook-233.dll",
		"CORECLR_PROFILER":         "{11111111-2222-3333-4444-555555555555}",
		"CORECLR_ENABLE_PROFILING": "1",
		"OPENSSL_CONF":             "/tmp/fake-opensslconf-233.cnf",
		"OPENSSL_ENGINES":          "/tmp/fake-opensslengines-233",
		"OPENSSL_MODULES":          "/tmp/fake-opensslmodules-233",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"MY_GOFLAGS":         "fake-my-goflags-233",
		"GOFLAGS_EXTRA":      "fake-goflagsextra-233",
		"OPENSSL_CONF_EXTRA": "/tmp/fake-opensslconfextra-233",
		"CLASSPATH_EXTRA":    "/tmp/fake-classpathextra-233",
		"ZDOTDIR_EXTRA":      "/tmp/fake-zdotdirextra-233",
		"LUA_INIT_EXTRA":     "fake-luainitextra-233",
		"GOROOT":             "/usr/local/go",
		"ENV":                "production",
		"PATH":               "/usr/bin:/bin",
		"HOME":               "/tmp",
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
			t.Errorf("scrubEnv kept residual injection variable %s", name)
		}
	}
	for name, value := range kept {
		if !strings.Contains(joined, name+"="+value) {
			t.Errorf("scrubEnv dropped innocent %s=%s", name, value)
		}
	}
}
