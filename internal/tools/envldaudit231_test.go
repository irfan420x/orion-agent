package tools

import (
	"strings"
	"testing"
)

// Env-scrub LD_AUDIT/dynamic-linker residuals (r231, stacked on
// r230): the documented ld.so(8)/dyld(1) environment names r229/r230
// did not cover — LD_AUDIT (loads named ELF objects into every
// child), search-path/image overrides, debug/profile output-to-file
// vars, and binding/protection weakenings — plus the r230-flagged
// GCONV_PATH (iconv module load) and NODE_PATH (module hijack).
// Exact names only: innocent near-names stay byte-identical.
// Every value below is fake.
func TestScrubEnvLdAuditLinkerResidualVars(t *testing.T) {
	dropped := map[string]string{
		"LD_AOUT_LIBRARY_PATH":          "/tmp/fake-aoutlib-231",
		"LD_AOUT_PRELOAD":               "/tmp/fake-aoutpre-231.so",
		"LD_ASSUME_KERNEL":              "2.6.32",
		"LD_AUDIT":                      "/tmp/fake-audit-231.so",
		"LD_BIND_NOT":                   "1",
		"LD_BIND_NOW":                   "1",
		"LD_DEBUG":                      "all",
		"LD_DEBUG_OUTPUT":               "/tmp/fake-lddebug-231.log",
		"LD_DYNAMIC_WEAK":               "1",
		"LD_HWCAP_MASK":                 "0",
		"LD_KEEPDIR":                    "1",
		"LD_NOWARN":                     "1",
		"LD_ORIGIN_PATH":                "/tmp/fake-origin-231",
		"LD_POINTER_GUARD":              "0",
		"LD_PROFILE":                    "/tmp/fake-profile-231.so",
		"LD_PROFILE_OUTPUT":             "/tmp/fake-ldprof-231",
		"LD_SHOW_AUXV":                  "1",
		"LD_TRACE_LOADED_OBJECTS":       "1",
		"LD_USE_LOAD_BIAS":              "1",
		"LD_VERBOSE":                    "1",
		"LD_WARN":                       "1",
		"DYLD_BIND_AT_LAUNCH":           "1",
		"DYLD_FALLBACK_FRAMEWORK_PATH":  "/tmp/fake-dyldfbframe-231",
		"DYLD_FORCE_FLAT_NAMESPACE":     "1",
		"DYLD_FRAMEWORK_PATH":           "/tmp/fake-dyldframe-231",
		"DYLD_IMAGE_SUFFIX":             "_fake231",
		"DYLD_PRINT_APIS":               "1",
		"DYLD_PRINT_BINDINGS":           "1",
		"DYLD_PRINT_ENV":                "1",
		"DYLD_PRINT_INITIALIZERS":       "1",
		"DYLD_PRINT_LIBRARIES":          "1",
		"DYLD_PRINT_LOADERS":            "1",
		"DYLD_PRINT_SEARCHING":          "1",
		"DYLD_PRINT_SEGMENTS":           "1",
		"DYLD_PRINT_TO_FILE":            "/tmp/fake-dyldprint-231.log",
		"DYLD_ROOT_PATH":                "/tmp/fake-dyldroot-231",
		"DYLD_SHARED_CACHE_DIR":         "/tmp/fake-dyldcache-231",
		"DYLD_SHARED_REGION":            "private",
		"DYLD_VERSIONED_FRAMEWORK_PATH": "/tmp/fake-dyldvframe-231",
		"DYLD_VERSIONED_LIBRARY_PATH":   "/tmp/fake-dyldvlib-231",
		"GCONV_PATH":                    "/tmp/fake-gconv-231",
		"NODE_PATH":                     "/tmp/fake-nodepath-231",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"LD_AUDIT_FILE":             "/tmp/fake-auditfile-231",
		"MY_LD_AUDIT":               "fake-my-ldaudit-231",
		"DYLD_FRAMEWORK_PATH_EXTRA": "/tmp/fake-dyldframeextra-231",
		"GCONV_PATH_EXTRA":          "/tmp/fake-gconvextra-231",
		"NODE_PATH_EXTRA":           "/tmp/fake-nodepathextra-231",
		"GOLD_PATH":                 "/tmp/fake-gold-231",
		"DYLD_LIBRARY_PATH_EXTRA":   "/tmp/fake-dyldextra-231",
		"ENV":                       "production",
		"PATH":                      "/usr/bin:/bin",
		"HOME":                      "/tmp",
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
			t.Errorf("scrubEnv kept linker-residual variable %s", name)
		}
	}
	for name, value := range kept {
		if !strings.Contains(joined, name+"="+value) {
			t.Errorf("scrubEnv dropped innocent %s=%s", name, value)
		}
	}
}
