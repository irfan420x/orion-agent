package tools

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// Env-scrub residuals round 3 (r245, on main 642efad1 which already
// carries r229-r236 incl. envres2's 63 names): the r236 note's named
// next census plus direct twins — JVM/build opts (MAVEN_OPTS twins),
// config/credential substitution, daemon redirect, shell/editor
// startup, editor/merge/pager programs, and transport/session/
// archive names (TAR_OPTIONS and CDPATH probe-verified live;
// RSYNC_*/CURL_HOME/GNUPGHOME from local man pages). SHELLOPTS and
// BASHOPTS were census candidates but probe-disproved (bash ignores
// inherited values, readonly/recomputed) and DOCKER_TLS_VERIFY is
// strengthening, so all three stay. Exact names only: near-names
// and ENV stay byte-identical; full mode verbatim. Values are fake.
func TestScrubEnvResidual3InjectionVars(t *testing.T) {
	dropped := map[string]string{
		// JVM/build opts.
		"GRADLE_OPTS":      "-javaagent:/tmp/fake-agent-245.jar",
		"SBT_OPTS":         "-javaagent:/tmp/fake-agent-245.jar",
		"ANT_OPTS":         "-javaagent:/tmp/fake-agent-245.jar",
		"JAVA_OPTS":        "-javaagent:/tmp/fake-agent-245.jar",
		"LEIN_JVM_OPTS":    "-javaagent:/tmp/fake-agent-245.jar",
		"GROOVY_OPTS":      "-javaagent:/tmp/fake-agent-245.jar",
		"GRADLE_USER_HOME": "/tmp/fake-gradle-home-245",
		// Config/credential substitution.
		"WGETRC":             "/tmp/fake-wgetrc-245",
		"CURL_HOME":          "/tmp/fake-curl-home-245",
		"NETRC":              "/tmp/fake-netrc-245",
		"GNUPGHOME":          "/tmp/fake-gnupg-245",
		"KRB5_CONFIG":        "/tmp/fake-krb5-245.conf",
		"KRB5CCNAME":         "/tmp/fake-krb5cc-245",
		"KRB5_KTNAME":        "/tmp/fake-krb5-245.keytab",
		"LDAPCONF":           "/tmp/fake-ldap-245.conf",
		"LDAPRC":             "/tmp/fake-ldaprc-245",
		"AWS_CONFIG_FILE":    "/tmp/fake-aws-245.conf",
		"AWS_CA_BUNDLE":      "/tmp/fake-aws-ca-245.pem",
		"ANSIBLE_CONFIG":     "/tmp/fake-ansible-245.cfg",
		"TF_CLI_CONFIG_FILE": "/tmp/fake-terraformrc-245",
		// Daemon redirect.
		"DOCKER_HOST":      "tcp://fake-docker-245.invalid:2375",
		"DOCKER_CONTEXT":   "fake-context-245",
		"DOCKER_CERT_PATH": "/tmp/fake-docker-certs-245",
		"COMPOSE_FILE":     "/tmp/fake-compose-245.yml",
		"BUILDKIT_HOST":    "tcp://fake-buildkit-245.invalid:1234",
		// Shell/editor startup.
		"CDPATH":        "/tmp/fake-cdpath-245",
		"INPUTRC":       "/tmp/fake-inputrc-245",
		"HISTFILE":      "/tmp/fake-histfile-245",
		"EMACSLOADPATH": "/tmp/fake-emacs-245",
		"GVIMINIT":      "set fakeopt245",
		"MYVIMRC":       "/tmp/fake-vimrc-245",
		"VIMRUNTIME":    "/tmp/fake-vimruntime-245",
		// Editor/merge/pager programs.
		"FCEDIT":                "fake-editor-245",
		"SVN_EDITOR":            "fake-editor-245",
		"HGEDITOR":              "fake-editor-245",
		"CVSEDITOR":             "fake-editor-245",
		"SYSTEMD_EDITOR":        "fake-editor-245",
		"SUDO_EDITOR":           "fake-editor-245",
		"HGMERGE":               "fake-merge-245",
		"SVN_MERGE":             "fake-merge-245",
		"KUBECTL_EXTERNAL_DIFF": "fake-diff-245",
		"SYSTEMD_PAGER":         "fake-pager-245",
		// Transport/session/archive.
		"RSYNC_CONNECT_PROG":       "fake-connect-245 %H",
		"RSYNC_RSH":                "fake-rsh-245",
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=/tmp/fake-bus-245",
		"PERL5SHELL":               "/tmp/fake-perl-shell-245",
		"TAR_OPTIONS":              "--checkpoint=1 --checkpoint-action=echo=fake245",
		"AWKLIBPATH":               "/tmp/fake-awk-245",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"GRADLE_OPTS_EXTRA":  "/tmp/fake-gradle-extra-245",
		"MY_DOCKER_HOST":     "tcp://fake-my-docker-245.invalid:2375",
		"HISTFILE_EXTRA":     "/tmp/fake-hist-extra-245",
		"TAR_OPTIONS_EXTRA":  "fake-tar-extra-245",
		"SHELLOPTS":          "braceexpand:hashall",
		"BASHOPTS":           "checkwinsize",
		"DOCKER_TLS_VERIFY":  "1",
		"ENV":                "production",
		"PATH":               "/usr/bin:/bin",
		"HOME":               "/tmp",
		"SHELL":              "/bin/sh",
		"BROWSER":            "fake-browser-245",
		"PS1":                "fake-ps1-245 ",
		"GOROOT":             "/usr/local/go",
		"RUSTFLAGS":          "-C fake245",
		"CC":                 "cc",
		"GIT_COMMITTER_NAME": "Fake Committer 245",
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
	for _, name := range []string{"GRADLE_OPTS", "DOCKER_HOST", "HISTFILE", "TAR_OPTIONS", "NETRC", "DBUS_SESSION_BUS_ADDRESS"} {
		if !strings.Contains(full, name+"="+dropped[name]) {
			t.Errorf("full mode dropped %s, want verbatim", name)
		}
	}
}
