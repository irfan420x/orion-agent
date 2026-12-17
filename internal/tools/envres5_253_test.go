package tools

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// Env-scrub residuals round 5 (r253, on main bfb54085): envres4
// note's named next census plus direct twins — config/plugin/
// script load, program vars, daemon/session redirect, and plain
// PASSPHRASE secrets no substring leg catches (GSETTINGS_SCHEMA_DIR,
// BROWSER and TMUX_TMPDIR probe-verified live). Exact names only:
// near-names and owner residuals (ENV, DISPLAY, JAVA_HOME,
// TERMINAL, DATABASE_URL) stay byte-identical; full mode
// verbatim. Values are fake.
func TestScrubEnvResidual5InjectionVars(t *testing.T) {
	dropped := map[string]string{
		// Config/plugin/script load.
		"SALT_CONFIG_DIR":             "/tmp/fake-salt-config-dir-253",
		"PUPPET_CONFDIR":              "/tmp/fake-puppet-confdir-253",
		"PUPPET_CODEDIR":              "/tmp/fake-puppet-codedir-253",
		"GSETTINGS_SCHEMA_DIR":        "/tmp/fake-gsettings-schema-dir-253",
		"GTK_EXE_PREFIX":              "/tmp/fake-gtk-exe-prefix-253",
		"GTK_DATA_PREFIX":             "/tmp/fake-gtk-data-prefix-253",
		"GTK_IM_MODULE_FILE":          "/tmp/fake-gtk-im-module-file-253",
		"ALSA_CONFIG_PATH":            "/tmp/fake-alsa-config-path-253",
		"PIPEWIRE_CONFIG_DIR":         "/tmp/fake-pipewire-config-dir-253",
		"PIPEWIRE_MODULE_DIR":         "/tmp/fake-pipewire-module-dir-253",
		"WIREPLUMBER_CONFIG_DIR":      "/tmp/fake-wireplumber-config-dir-253",
		"HELM_CONFIG_HOME":            "/tmp/fake-helm-config-home-253",
		"HELM_DATA_HOME":              "/tmp/fake-helm-data-home-253",
		"TEXMFVAR":                    "/tmp/fake-texmfvar-253",
		"TEXMFCONFIG":                 "/tmp/fake-texmfconfig-253",
		"GEMRC":                       "/tmp/fake-gemrc-253",
		"BUNDLE_PATH":                 "/tmp/fake-bundle-path-253",
		"VAGRANT_HOME":                "/tmp/fake-vagrant-home-253",
		"AZURE_CONFIG_DIR":            "/tmp/fake-azure-config-dir-253",
		"CLOUDSDK_CONFIG":             "/tmp/fake-cloudsdk-config-253",
		"DBT_PROFILES_DIR":            "/tmp/fake-dbt-profiles-dir-253",
		"AIRFLOW_HOME":                "/tmp/fake-airflow-home-253",
		"AIRFLOW_CONFIG":              "/tmp/fake-airflow-config-253",
		"SPARK_CONF_DIR":              "/tmp/fake-spark-conf-dir-253",
		"HADOOP_CONF_DIR":             "/tmp/fake-hadoop-conf-dir-253",
		"YARN_CONF_DIR":               "/tmp/fake-yarn-conf-dir-253",
		"HIVE_CONF_DIR":               "/tmp/fake-hive-conf-dir-253",
		"BLENDER_USER_SCRIPTS":        "/tmp/fake-blender-user-scripts-253",
		"BLENDER_SYSTEM_SCRIPTS":      "/tmp/fake-blender-system-scripts-253",
		"MPV_HOME":                    "/tmp/fake-mpv-home-253",
		"MPLAYER_HOME":                "/tmp/fake-mplayer-home-253",
		"VLC_PLUGIN_PATH":             "/tmp/fake-vlc-plugin-path-253",
		"LYNX_CFG":                    "/tmp/fake-lynx-cfg-253",
		"SCREENRC":                    "/tmp/fake-screenrc-253",
		"ZELLIJ_CONFIG_DIR":           "/tmp/fake-zellij-config-dir-253",
		"KITTY_CONFIG_DIRECTORY":      "/tmp/fake-kitty-config-directory-253",
		"WEZTERM_CONFIG_FILE":         "/tmp/fake-wezterm-config-file-253",
		"STARSHIP_CONFIG":             "/tmp/fake-starship-config-253",
		"COMPOSER_HOME":               "/tmp/fake-composer-home-253",
		"GUILE_LOAD_PATH":             "/tmp/fake-guile-load-path-253",
		"GUILE_LOAD_COMPILED_PATH":    "/tmp/fake-guile-load-compiled-path-253",
		"CL_SOURCE_REGISTRY":          "/tmp/fake-cl-source-registry-253",
		"RCLONE_CONFIG":               "/tmp/fake-rclone-config-253",
		"SVN_CONFIG_DIR":              "/tmp/fake-svn-config-dir-253",
		"GNUTLS_SYSTEM_PRIORITY_FILE": "/tmp/fake-gnutls-system-priority-file-253",
		"SOFTHSM2_CONF":               "/tmp/fake-softhsm2-conf-253",
		"P4CONFIG":                    "/tmp/fake-p4config-253",
		// Program vars.
		"P4EDITOR":    "/tmp/fake-p4editor-253",
		"P4MERGE":     "/tmp/fake-p4merge-253",
		"P4DIFF":      "/tmp/fake-p4diff-253",
		"MYSQL_PAGER": "/tmp/fake-mysql-pager-253",
		"PSQL_PAGER":  "/tmp/fake-psql-pager-253",
		"BAT_PAGER":   "/tmp/fake-bat-pager-253",
		"BORG_RSH":    "/tmp/fake-borg-rsh-253",
		// Daemon/session redirect.
		"VAULT_ADDR":        "fake253.invalid:1",
		"NOMAD_ADDR":        "fake253.invalid:1",
		"CONSUL_HTTP_ADDR":  "fake253.invalid:1",
		"ETCDCTL_ENDPOINTS": "fake253.invalid:1",
		"CUPS_SERVER":       "fake253.invalid:1",
		"P4PORT":            "fake253.invalid:1",
		"BORG_REPO":         "/tmp/fake-borg-repo-253",
		"RESTIC_REPOSITORY": "/tmp/fake-restic-repository-253",
		"TMUX_TMPDIR":       "/tmp/fake-tmux-tmpdir-253",
		// Plain secrets (PASSPHRASE matches no substring leg).
		"BORG_PASSPHRASE":  "fake-passphrase-253",
		"GNUPG_PASSPHRASE": "fake-passphrase-253",
		"SSH_PASSPHRASE":   "fake-passphrase-253",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"BROWSER":            "fake-browser-253",
		"BROWSER_EXTRA":      "/tmp/fake-browser-extra-253",
		"MY_BROWSER":         "/tmp/fake-my-browser-253",
		"VAULT_ADDR_EXTRA":   "/tmp/fake-vault-addr-extra-253",
		"GEMRC_EXTRA":        "/tmp/fake-gemrc-extra-253",
		"SCREENRC_EXTRA":     "/tmp/fake-screenrc-extra-253",
		"AIRFLOW_HOME_EXTRA": "/tmp/fake-airflow-home-extra-253",
		"ENV":                "production",
		"PATH":               "/usr/bin:/bin",
		"HOME":               "/tmp",
		"SHELL":              "/bin/sh",
		"DISPLAY":            ":0",
		"JAVA_HOME":          "/usr/lib/jvm/fake-253",
		"GOROOT":             "/usr/local/go",
		"RUSTFLAGS":          "-C fake253",
		"CC":                 "cc",
		"TERMINAL":           "fake-term-253",
		"DATABASE_URL":       "postgres://fake253.invalid/db",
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
	for _, name := range []string{"GSETTINGS_SCHEMA_DIR", "TMUX_TMPDIR", "BORG_RSH", "BORG_PASSPHRASE", "WEZTERM_CONFIG_FILE", "AIRFLOW_HOME", "VAULT_ADDR", "SCREENRC"} {
		if !strings.Contains(full, name+"="+dropped[name]) {
			t.Errorf("full mode dropped %s, want verbatim", name)
		}
	}
}
