package tools

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// Env-scrub residuals r250 (on main 34a4abc5, 248 exact names):
// envres3-245's named next census — compiler include/lib paths,
// sanitizer options, language load paths (ERL/GHC/JULIA/NIX) —
// plus direct twins of dropped families (MAKEFILES/GNUMAKEFLAGS
// beside MAKEFLAGS, NODE_REPL_EXTERNAL_MODULE beside
// NODE_OPTIONS, npm/pip config substitution). Probe-verified
// live: MAKEFILES shell exec, CPATH header hijack, LIBRARY_PATH
// link hijack, NODE_REPL_EXTERNAL_MODULE load,
// NPM_CONFIG_SCRIPT_SHELL and NPM_CONFIG_USERCONFIG program
// exec, UBSAN_OPTIONS log_path file write. GNUMAKEFLAGS is
// make-4.4+ (local 4.3 ignores it). NPM_CONFIG_REGISTRY and
// other registry mirrors stay owner residuals. Exact names
// only: near-names and innocents stay byte-identical; full mode
// verbatim. Values are fake.
func TestScrubEnvResidual250InjectionVars(t *testing.T) {
	dropped := map[string]string{
		// Compiler/pkg-config paths.
		"CPATH":              "/tmp/fake-cpath-250",
		"C_INCLUDE_PATH":     "/tmp/fake-cinc-250",
		"CPLUS_INCLUDE_PATH": "/tmp/fake-cxxinc-250",
		"OBJC_INCLUDE_PATH":  "/tmp/fake-objcinc-250",
		"LIBRARY_PATH":       "/tmp/fake-libpath-250",
		"GCC_EXEC_PREFIX":    "/tmp/fake-gcc-prefix-250/",
		"COMPILER_PATH":      "/tmp/fake-compiler-path-250",
		"PKG_CONFIG_PATH":    "/tmp/fake-pkgconfig-250",
		"PKG_CONFIG_LIBDIR":  "/tmp/fake-pkgconfig-lib-250",
		// Sanitizer options.
		"ASAN_OPTIONS":  "external_symbolizer_path=/tmp/fake-sym-250",
		"UBSAN_OPTIONS": "log_path=/tmp/fake-ubsan-250.log",
		"MSAN_OPTIONS":  "log_path=/tmp/fake-msan-250.log",
		"TSAN_OPTIONS":  "external_symbolizer_path=/tmp/fake-sym-250",
		"LSAN_OPTIONS":  "log_path=/tmp/fake-lsan-250.log",
		// Build startup.
		"MAKEFILES":    "/tmp/fake-makefiles-250.mk",
		"GNUMAKEFLAGS": "-f /tmp/fake-gnu-250.mk",
		"CONFIG_SITE":  "/tmp/fake-config-site-250.sh",
		"CONFIG_SHELL": "/tmp/fake-config-shell-250",
		// Erlang/Elixir.
		"ERL_FLAGS":          "-pa /tmp/fake-erl-250",
		"ERL_AFLAGS":         "-pa /tmp/fake-erl-250",
		"ERL_ZFLAGS":         "-pa /tmp/fake-erl-250",
		"ERL_LIBS":           "/tmp/fake-erl-libs-250",
		"ELIXIR_ERL_OPTIONS": "-pa /tmp/fake-elixir-250",
		"MIX_HOME":           "/tmp/fake-mix-home-250",
		// Haskell.
		"GHC_ENVIRONMENT":  "/tmp/fake-ghc-env-250",
		"GHC_PACKAGE_PATH": "/tmp/fake-ghc-pkg-250",
		"CABAL_CONFIG":     "/tmp/fake-cabal-250.config",
		"CABAL_DIR":        "/tmp/fake-cabal-dir-250",
		"STACK_YAML":       "/tmp/fake-stack-250.yaml",
		// Julia.
		"JULIA_LOAD_PATH":  "/tmp/fake-julia-load-250",
		"JULIA_DEPOT_PATH": "/tmp/fake-julia-depot-250",
		"JULIA_PROJECT":    "/tmp/fake-julia-proj-250",
		// Nix.
		"NIX_CONFIG":          "substituters = https://fake-nix-250.invalid",
		"NIX_PATH":            "fake250=/tmp/fake-nix-path-250",
		"NIX_CONF_DIR":        "/tmp/fake-nix-conf-250",
		"NIX_REMOTE":          "ssh://fake-nix-250.invalid",
		"NIX_SSL_CERT_FILE":   "/tmp/fake-nix-ca-250.pem",
		"NIX_USER_CONF_FILES": "/tmp/fake-nix-user-250.conf",
		// Node/npm/pip config.
		"NODE_REPL_EXTERNAL_MODULE": "/tmp/fake-repl-250.js",
		"NPM_CONFIG_SCRIPT_SHELL":   "/tmp/fake-npm-shell-250",
		"NPM_CONFIG_USERCONFIG":     "/tmp/fake-npmrc-250",
		"NPM_CONFIG_GLOBALCONFIG":   "/tmp/fake-npm-global-250",
		"NPM_CONFIG_CAFILE":         "/tmp/fake-npm-ca-250.pem",
		"NPM_CONFIG_STRICT_SSL":     "false",
		"PIP_CONFIG_FILE":           "/tmp/fake-pip-250.conf",
		// OCaml/Racket/Guix load paths.
		"CAML_LD_LIBRARY_PATH": "/tmp/fake-caml-250",
		"OCAMLPATH":            "/tmp/fake-ocaml-250",
		"PLTCOLLECTS":          "/tmp/fake-plt-250",
		"GUIX_LOAD_PATH":       "/tmp/fake-guix-250",
	}
	if len(dropped) != 49 {
		t.Fatalf("census drift: %d dropped names, want 49", len(dropped))
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"CPATH_EXTRA":         "/tmp/fake-cpath-extra-250",
		"MY_CPATH":            "/tmp/fake-my-cpath-250",
		"ASAN_OPTIONS_EXTRA":  "fake250",
		"ERL_FLAGS_EXTRA":     "fake250",
		"NIX_CONFIG_EXTRA":    "fake250",
		"GNUMAKEFLAGS_EXTRA":  "fake250",
		"ENV":                 "production",
		"PATH":                "/usr/bin:/bin",
		"HOME":                "/tmp",
		"SHELL":               "/bin/sh",
		"CC":                  "cc",
		"CFLAGS":              "-O2",
		"RUSTFLAGS":           "-C fake250",
		"GOROOT":              "/usr/local/go",
		"NPM_CONFIG_LOGLEVEL": "warn",
		"NPM_CONFIG_REGISTRY": "https://fake-registry-250.invalid/",
		"PIP_INDEX_URL":       "https://fake-pip-250.invalid/simple",
		"GOPROXY":             "https://fake-goproxy-250.invalid",
		"JULIA_NUM_THREADS":   "4",
		"DOCKER_TLS_VERIFY":   "1",
		"SHELLOPTS":           "braceexpand:hashall",
		"GIT_COMMITTER_NAME":  "Fake Committer 250",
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
	full := strings.Join(scrubEnvMode(accessmode.Full), "\n")
	for _, name := range []string{"CPATH", "MAKEFILES", "ASAN_OPTIONS", "ERL_FLAGS", "NIX_CONFIG", "NPM_CONFIG_SCRIPT_SHELL"} {
		if !strings.Contains(full, name+"="+dropped[name]) {
			t.Errorf("full mode dropped %s, want verbatim", name)
		}
	}
}
