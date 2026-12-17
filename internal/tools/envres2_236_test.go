package tools

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// Env-scrub remaining residuals (r236, on main f90e7244 which already
// carries r229-r235 incl. NODE_PATH/GCONV_PATH/LD_AUDIT, the r233
// libc/interpreter names and the r234 GIT_* family): the non-GIT
// command-exec twins flagged unassessed in r234/r235, shell/editor
// startup names, plugin/module load paths, interpreter/runtime
// residuals (incl. versioned LUA_* forms), TLS/config/secret names,
// and build-tool names that bypass already-dropped ones (GOENV
// re-sets GOFLAGS, CARGO_HOME config re-sets rustc-wrapper,
// MAVEN_OPTS re-adds -javaagent). Exact names only: innocent
// near-names and ENV stay byte-identical; full mode verbatim.
// Every value below is fake.
func TestScrubEnvResidual2InjectionVars(t *testing.T) {
	dropped := map[string]string{
		// Command-exec twins.
		"SSH_ASKPASS":  "/tmp/fake-ssh-askpass-236",
		"SUDO_ASKPASS": "/tmp/fake-sudo-askpass-236",
		"EDITOR":       "fake-editor-236",
		"VISUAL":       "fake-visual-236",
		"PAGER":        "fake-pager-236",
		"MANPAGER":     "fake-manpager-236",
		"LESSOPEN":     "|/tmp/fake-lessopen-236 %s",
		"LESSCLOSE":    "/tmp/fake-lessclose-236 %s %s",
		// Shell/editor startup.
		"PROMPT_COMMAND": "fake-prompt-cmd-236",
		"IFS":            "x",
		"FPATH":          "/tmp/fake-fpath-236",
		"VIMINIT":        "set fakeopt236",
		"EXINIT":         "set fakeopt236",
		// Plugin/module load.
		"GIO_MODULE_DIR":              "/tmp/fake-gio-module-236",
		"GIO_EXTRA_MODULES":           "/tmp/fake-gio-extra-236",
		"GTK_PATH":                    "/tmp/fake-gtk-path-236",
		"GTK_MODULES":                 "fake-gtk-module-236",
		"QT_PLUGIN_PATH":              "/tmp/fake-qt-plugin-236",
		"QT_QPA_PLATFORM_PLUGIN_PATH": "/tmp/fake-qt-qpa-236",
		"GST_PLUGIN_PATH":             "/tmp/fake-gst-plugin-236",
		"GST_PLUGIN_PATH_1_0":         "/tmp/fake-gst-plugin10-236",
		"GST_PLUGIN_SYSTEM_PATH":      "/tmp/fake-gst-system-236",
		"GST_PLUGIN_SYSTEM_PATH_1_0":  "/tmp/fake-gst-system10-236",
		"GST_PLUGIN_SCANNER":          "/tmp/fake-gst-scanner-236",
		"GST_PLUGIN_SCANNER_1_0":      "/tmp/fake-gst-scanner10-236",
		// Interpreter/runtime residuals.
		"TCL_LIBRARY":            "/tmp/fake-tcl-library-236",
		"BUNDLE_GEMFILE":         "/tmp/fake-gemfile-236",
		"ELECTRON_RUN_AS_NODE":   "1",
		"CORECLR_PROFILER_PATH":  "/tmp/fake-profiler-236.so",
		"DOTNET_ADDITIONAL_DEPS": "/tmp/fake-additional-deps-236",
		"DOTNET_SHARED_STORE":    "/tmp/fake-shared-store-236",
		"LUA_INIT_5_2":           "@/tmp/fake-luainit52-236.lua",
		"LUA_PATH_5_2":           "/tmp/fake-luapath52-236/?.lua",
		"LUA_CPATH_5_2":          "/tmp/fake-luacpath52-236/?.so",
		"LUA_INIT_5_3":           "@/tmp/fake-luainit53-236.lua",
		"LUA_PATH_5_3":           "/tmp/fake-luapath53-236/?.lua",
		"LUA_CPATH_5_3":          "/tmp/fake-luacpath53-236/?.so",
		"LUA_INIT_5_4":           "@/tmp/fake-luainit54-236.lua",
		"LUA_PATH_5_4":           "/tmp/fake-luapath54-236/?.lua",
		"LUA_CPATH_5_4":          "/tmp/fake-luacpath54-236/?.so",
		// TLS/config/secret.
		"SSL_CERT_FILE":        "/tmp/fake-ssl-cert-236.pem",
		"SSL_CERT_DIR":         "/tmp/fake-ssl-certdir-236",
		"NODE_EXTRA_CA_CERTS":  "/tmp/fake-node-ca-236.pem",
		"OPENSSL_CONF_INCLUDE": "/tmp/fake-openssl-include-236",
		"KUBECONFIG":           "/tmp/fake-kubeconfig-236",
		"DOCKER_CONFIG":        "/tmp/fake-docker-config-236",
		"HGRCPATH":             "/tmp/fake-hgrc-236",
		"SVN_SSH":              "/tmp/fake-svn-ssh-236",
		"CVS_RSH":              "/tmp/fake-cvs-rsh-236",
		"CVS_SSH":              "/tmp/fake-cvs-ssh-236",
		"MYSQL_PWD":            "fake-mysql-pwd-236",
		"PGPASSFILE":           "/tmp/fake-pgpass-236",
		// Build-tool bypasses.
		"MAKEFLAGS":                           "--eval=fake236",
		"CMAKE_TOOLCHAIN_FILE":                "/tmp/fake-toolchain-236.cmake",
		"GOENV":                               "/tmp/fake-goenv-236",
		"GOWORK":                              "/tmp/fake-go-236.work",
		"GOTOOLCHAIN":                         "go0.0.0-fake236",
		"GOPACKAGESDRIVER":                    "/tmp/fake-gopackagesdriver-236",
		"CARGO_HOME":                          "/tmp/fake-cargo-home-236",
		"CARGO_BUILD_RUSTC_WRAPPER":           "/tmp/fake-cargo-wrapper-236",
		"RUSTC_WORKSPACE_WRAPPER":             "/tmp/fake-workspace-wrapper-236",
		"CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER": "/tmp/fake-cargo-ws-wrapper-236",
		"MAVEN_OPTS":                          "-javaagent:/tmp/fake-agent-236.jar",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"MY_EDITOR":             "fake-my-editor-236",
		"EDITOR_EXTRA":          "fake-editor-extra-236",
		"SSH_ASKPASS_EXTRA":     "/tmp/fake-askpass-extra-236",
		"GST_PLUGIN_PATH_EXTRA": "/tmp/fake-gst-extra-236",
		"LUA_INIT_EXTRA":        "fake-luainit-extra-236",
		"KUBECONFIG_EXTRA":      "/tmp/fake-kubeconfig-extra-236",
		"MAKEFLAGS_EXTRA":       "fake-makeflags-extra-236",
		"CARGO_HOME_EXTRA":      "/tmp/fake-cargo-home-extra-236",
		"ENV":                   "production",
		"PATH":                  "/usr/bin:/bin",
		"HOME":                  "/tmp",
		"SHELL":                 "/bin/sh",
		"BROWSER":               "fake-browser-236",
		"PS1":                   "fake-ps1-236 ",
		"GOROOT":                "/usr/local/go",
		"RUSTFLAGS":             "-C fake236",
		"CC":                    "cc",
		"GIT_COMMITTER_NAME":    "Fake Committer 236",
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
	// Full mode: owner's environment verbatim, residuals included.
	full := strings.Join(scrubEnvMode(accessmode.Full), "\n")
	for _, name := range []string{"SSH_ASKPASS", "EDITOR", "LUA_INIT_5_4", "KUBECONFIG", "MAKEFLAGS", "MYSQL_PWD"} {
		if !strings.Contains(full, name+"="+dropped[name]) {
			t.Errorf("full mode dropped %s, want verbatim", name)
		}
	}
}
