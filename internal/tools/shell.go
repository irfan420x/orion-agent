// Package tools — shell_exec tool.
//
// Runs a shell command via /bin/sh -c under a context timeout, after
// consulting the canonical security denylist (security.IsBlockedCommand).
// Output is capped; the exit code is reported in the result string.
//
// The child does NOT inherit the agent's secrets in any mode: the
// environment is scrubbed before exec. In full access (main user) the
// child keeps the owner's session environment, but secret-named and
// secret-shaped variables still drop (egress852; see scrubEnvMode).
package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/launchargs"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/security"
)

// The factory for this file's tool (framework auto-discovery).
func init() {
	RegisterFactory("shell_exec", func(deps ToolDeps) (Tool, error) {
		return &shellExecTool{sandboxCfg: deps.SandboxCfg, mode: deps.AccessMode}, nil
	})
}

const (
	defaultShellTimeout = 30
	maxShellTimeout     = 120
	// maxShellOutput is the capture self-bound at the default
	// configured cap: 4x shell_exec's 16 KiB per-tool cap, so
	// the registry's head/tail truncation (not this head-only
	// bound) decides what the model sees. The live bound
	// scales with the configured cap (shellExecTool.outputLimit).
	maxShellOutput = 64 * 1024 // 64KB
)

// scrubEnv returns the process environment with secrets removed, for
// the shell child: anything that looks like a credential never reaches
// a command the model asked to run.
//
// Proxy variables get special treatment (P2-O6): a proxy URL often
// carries credentials (https://user:password@proxy:8080), and the
// plain host:port form is needed for egress to work at all, so proxy
// variables are stripped ONLY when they carry credentials — either
// the name says so (PROXY_USER, PROXY_PASSWORD, ...) or the value
// has userinfo before the host. A credential-less proxy (plain
// http://proxy:8080, or a NO_PROXY host list) is kept, so proxied
// egress keeps working.
//
// The scrub is two-legged (Audit 6, F-A6-P2-20): name-based (the
// rules above — a variable whose NAME looks like a credential is
// dropped) AND value-shape-based (a variable whose VALUE looks
// like a known secret shape is dropped, whatever its name is —
// MY_NOTE=sk-... must not reach a child just because the name is
// innocuous). The value patterns are the well-known provider
// prefixes from the secret scanner (security/scanner.go), kept as
// a focused list on purpose: a generic high-entropy detector
// would also drop legitimate long values (base64 config blobs,
// document IDs), so only shapes that are secrets by construction
// are matched. Dropping is strictly redacting: no variable the
// old scrub kept is newly kept, and a dropped variable is gone
// entirely — no partial secret can leak through a surrounding
// value.
//
// One more value shape is a secret by construction (audit
// P1-3/P2-5): a URL whose userinfo carries a password
// (scheme://user:password@host), under ANY variable name —
// SERVICE_URL / DATABASE_URL leaked through the old proxy-only
// check, which only fired when the name contained PROXY. A
// user-only userinfo (https://user@host) or a credential-less
// URL is kept: no password, no credential.
//
// The same holds for a credential in a URL query/fragment
// parameter (F-24, security seams plan e6f9c34f):
// SERVICE_URL=https://host/path?api_key=... under an innocuous
// name passed every leg above. The shared detector
// (security.ValueCarriesURLQueryCredential) matches exact
// credential parameter names only, so an innocent URL
// (?q=hello&page=2, ?monkey=banana) is kept byte-identical.
//
// The name leg also covers the short credential spelling and
// the code-injection names (census r228): PASS as a whole
// underscore-separated component (DB_PASS, MYSQL_PASS, PASS —
// but not COMPASS_HEADING or PASSPORT_NO, so the rule is
// component-exact, not substring), and the exact loader/startup
// names LD_PRELOAD, NODE_OPTIONS, PYTHONPATH and BASH_ENV,
// which turn a plain child into code execution or module
// hijack. Exact names only: PYTHONPATH_EXTRA and MY_BASH_ENV
// are ordinary variables and stay.
//
// The DYLD/env family residuals (r230) are the same class one
// family over: DYLD_INSERT_LIBRARIES (dyld preload, LD_PRELOAD's
// twin), the loader search-path overrides DYLD_LIBRARY_PATH,
// DYLD_FALLBACK_LIBRARY_PATH and LD_LIBRARY_PATH (library
// hijack), the interpreter startup/load-path names PYTHONSTARTUP,
// RUBYOPT, RUBYLIB, PERL5OPT and PERL5LIB, and the JVM option
// vars JAVA_TOOL_OPTIONS, _JAVA_OPTIONS and JDK_JAVA_OPTIONS
// (-javaagent code execution). Exact names only: MY_RUBYOPT and
// RUBYOPT_FILE stay, and ENV is deliberately kept — ENV=production
// is common, dropping it is an owner decision, not a scrub rule.
//
// The LD_AUDIT residuals (r231) close the dynamic-linker census:
// every remaining documented ld.so(8)/dyld(1) name is dropped, not
// just the famous preload/search-path ones — LD_AUDIT loads named
// ELF objects into every child, the DYLD framework/versioned/root/
// image-suffix names override which libraries load, LD_DEBUG_OUTPUT,
// LD_PROFILE_OUTPUT and DYLD_PRINT_TO_FILE make the linker write to
// a named file, the DYLD_PRINT_*/LD_VERBOSE/LD_SHOW_AUXV family
// leaks load layout, and LD_POINTER_GUARD=0 / LD_DYNAMIC_WEAK /
// binding vars weaken or alter loading semantics. GCONV_PATH
// (iconv module load) and NODE_PATH (Node module hijack), flagged
// in r230, ride along. Still exact names only: LD_AUDIT_FILE,
// MY_LD_AUDIT and DYLD_FRAMEWORK_PATH_EXTRA stay byte-identical.
// The exact-name leg is one auditable set (scrubExactEnvNames).
//
// The remaining residuals (r233, restored r235 after the gitenv
// promotion replaced this block instead of unioning with it) are
// the same class one family over: non-LD_/DYLD_ libc knobs
// (GLIBC_TUNABLES weakening, LOCPATH/NLSPATH catalog load,
// HOSTALIASES/RESOLV_HOST_CONF resolver override, MALLOC_TRACE
// file write, MALLOC_CHECK_), ZDOTDIR (zsh startup dir, BASH_ENV's
// twin), interpreter startup/load-path names (PYTHONHOME/
// PYTHONUSERBASE/PYTHONBREAKPOINT, GEM_HOME/GEM_PATH,
// PERLLIB/PERL5DB, PHPRC/PHP_INI_SCAN_DIR, LUA_INIT/LUA_PATH/
// LUA_CPATH, TCLLIBPATH, the R_PROFILE/R_ENVIRON/R_LIBS family,
// CLASSPATH), build-tool code-exec vars (GOFLAGS -toolexec,
// RUSTC_WRAPPER), and runtime hook/config code-load names
// (DOTNET_STARTUP_HOOKS, CORECLR_PROFILER family,
// OPENSSL_CONF/ENGINES/MODULES). Exact names only: MY_GOFLAGS,
// GOFLAGS_EXTRA and ENV stay. GOROOT, RUSTFLAGS and CC/CXX are
// deliberately left — owner/Atlas decision, build-breakage risk.
//
// The GIT_* family (r234) is the same class for any child that
// runs git: GIT_SSH/GIT_SSH_COMMAND/GIT_ASKPASS/GIT_PROXY_COMMAND/
// GIT_EDITOR/GIT_SEQUENCE_EDITOR/GIT_PAGER/GIT_EXTERNAL_DIFF are
// programs git launches, GIT_EXEC_PATH is where git loads its
// subcommands from, GIT_TEMPLATE_DIR plants hooks, the
// GIT_CONFIG* names substitute or inject configuration (which can
// itself carry core.sshCommand/credential.helper/core.hooksPath),
// GIT_DIR/GIT_WORK_TREE/GIT_INDEX_FILE/GIT_OBJECT_DIRECTORY and
// kin redirect git at an attacker repo/object store,
// GIT_ALLOW_PROTOCOL overrides protocol.allow (ext:: is command
// execution), GIT_SSL_NO_VERIFY/CAINFO/CAPATH/CERT weaken or
// redirect TLS trust, and GIT_TRACE* values are file paths git
// appends trace (GIT_TRACE_CURL: full transport dump) to. Exact
// names, plus a prefix leg for the two families an exact map
// cannot enumerate: numbered GIT_CONFIG_KEY_<n>/VALUE_<n> and
// GIT_TRACE/GIT_TRACE_*/GIT_TRACE2*. Innocent GIT_* (committer
// identity, reflog action, pathspec/flush/progress knobs) and
// near-names (GIT_DIR_EXTRA, GIT_TRACEY) stay byte-identical;
// GIT_AUTHOR_* already falls to the AUTH substring leg.
//
// The r236 residuals are the non-GIT twins and bypasses of the
// families above: SSH_ASKPASS/SUDO_ASKPASS/EDITOR/VISUAL/PAGER/
// MANPAGER/LESSOPEN/LESSCLOSE are programs other tools launch,
// PROMPT_COMMAND/IFS/FPATH/VIMINIT/EXINIT are shell/editor startup
// code (ENV still stays — owner decision), the GIO/GTK/QT/GST
// plugin paths load native modules (GST_PLUGIN_SCANNER is a helper
// program), TCL_LIBRARY/BUNDLE_GEMFILE/ELECTRON_RUN_AS_NODE/
// CORECLR_PROFILER_PATH/DOTNET_ADDITIONAL_DEPS/DOTNET_SHARED_STORE
// and the versioned LUA_INIT_5_x/LUA_PATH_5_x/LUA_CPATH_5_x forms
// (which take priority over the dropped unversioned names) load
// interpreter/runtime code, SSL_CERT_FILE/SSL_CERT_DIR/
// NODE_EXTRA_CA_CERTS override TLS trust, OPENSSL_CONF_INCLUDE/
// KUBECONFIG/DOCKER_CONFIG/HGRCPATH substitute config that itself
// names programs (exec credential plugin, credential helpers,
// extensions), SVN_SSH/CVS_RSH/CVS_SSH are transport programs,
// MYSQL_PWD is a plain password no substring leg catches and
// PGPASSFILE names the password file, and MAKEFLAGS/
// CMAKE_TOOLCHAIN_FILE/GOENV/GOWORK/GOTOOLCHAIN/GOPACKAGESDRIVER/
// CARGO_HOME/the CARGO_BUILD_RUSTC*_WRAPPER and
// RUSTC_WORKSPACE_WRAPPER names/MAVEN_OPTS are build-tool code
// execution or bypasses of dropped names (GOENV re-sets GOFLAGS,
// CARGO_HOME config re-sets rustc-wrapper, MAVEN_OPTS re-adds
// -javaagent). Exact names only: MY_EDITOR, EDITOR_EXTRA,
// GST_PLUGIN_PATH_EXTRA and ENV stay byte-identical; GOROOT,
// RUSTFLAGS, CC/CXX and SHELL remain owner/Atlas decisions.
//
// The r245 residuals are the r236 note's named next census plus
// direct twins: GRADLE_OPTS/SBT_OPTS/ANT_OPTS/JAVA_OPTS/
// LEIN_JVM_OPTS/GROOVY_OPTS re-add -javaagent like MAVEN_OPTS and
// GRADLE_USER_HOME carries init.d scripts, WGETRC/CURL_HOME/
// GNUPGHOME/KRB5_*/LDAPCONF/LDAPRC/AWS_CONFIG_FILE (credential_
// process)/ANSIBLE_CONFIG/TF_CLI_CONFIG_FILE substitute config that
// itself names programs or credential files (NETRC/KRB5CCNAME/
// KRB5_KTNAME are the credential files, AWS_CA_BUNDLE the TLS
// trust), DOCKER_HOST/DOCKER_CONTEXT/DOCKER_CERT_PATH/COMPOSE_FILE/
// BUILDKIT_HOST redirect the daemon a child talks to, CDPATH
// hijacks cd, INPUTRC/HISTFILE/EMACSLOADPATH/GVIMINIT/MYVIMRC/
// VIMRUNTIME are shell/editor startup or history paths, the
// FCEDIT/SVN_EDITOR/HGEDITOR/CVSEDITOR/SYSTEMD_EDITOR/SUDO_EDITOR/
// HGMERGE/SVN_MERGE/KUBECTL_EXTERNAL_DIFF/SYSTEMD_PAGER names are
// programs other tools launch, and RSYNC_CONNECT_PROG/RSYNC_RSH/
// PERL5SHELL are transport/shell programs, DBUS_SESSION_BUS_ADDRESS
// hijacks the session bus, TAR_OPTIONS is command execution
// (--checkpoint-action) and AWKLIBPATH loads gawk extensions.
// SHELLOPTS/BASHOPTS stay: probe-verified bash ignores inherited
// values (readonly, recomputed). DOCKER_TLS_VERIFY stays: presence
// enables verification. Exact names only: GRADLE_OPTS_EXTRA,
// MY_DOCKER_HOST, HISTFILE_EXTRA, TAR_OPTIONS_EXTRA and ENV stay.
//
// The r251 residuals are resid-250's named next census plus
// direct twins: VK_*/LIBGL/LIBVA/VDPAU/MESA driver names load
// graphics .so drivers, MAGICK_CONFIGURE_PATH substitutes
// delegates.xml (programs) and the MAGICK_*_MODULE_PATH/GS_LIB/
// FONTCONFIG_* names substitute module/config load,
// GDK_PIXBUF_MODULE_FILE/QML*_IMPORT_PATH load desktop modules,
// MAILCAPS names viewer programs and the TEXINPUTS/TEXMF names
// substitute TeX input, IPYTHONDIR/JUPYTER_* substitute notebook
// startup/config/kernelspecs, PGSERVICEFILE/PGSYSCONFDIR/
// PGOPTIONS substitute Postgres config/session GUCs and
// VALGRIND_OPTS/VALGRIND_LIB carry file-write options and tool
// load, BAZELRC (--run_under)/CMAKE_PREFIX_PATH/
// CMAKE_MODULE_PATH/HELM_PLUGINS/FACTERLIB/ANSIBLE_*_PATH(S)/
// ANSIBLE_LIBRARY load build/plugin code, GDAL/HDF5/NETCDF
// plugin paths and MONO_PATH load native/assembly code, and
// WINEPATH/WINELOADER/WINESERVER/ALSA_PLUGIN_DIR/SPA_PLUGIN_DIR/
// PULSE_SERVER/PULSE_COOKIE/DBUS_SYSTEM_BUS_ADDRESS/
// SYSTEMD_UNIT_PATH/SYSTEMD_SYSVINIT_PATH are programs, plugin
// load, daemon redirect or unit load. LESS stays: its log-file
// write was not reproduced locally. Exact names only:
// VK_ICD_FILENAMES_EXTRA, MY_MAILCAPS, TEXINPUTS_EXTRA,
// PGOPTIONS_EXTRA, VALGRIND_OPTS_EXTRA, BAZELRC_EXTRA,
// ANSIBLE_LIBRARY_EXTRA and ENV/DISPLAY/JAVA_HOME/MAGICK_HOME/
// WINEPREFIX stay byte-identical.
//
// The r250 residuals (restored r253: envres4 stale-base
// promotion 07b7c1c7 dropped all 49 legs; envres250 test was
// red on main) are envres3's named next census plus direct
// twins: CPATH/C_INCLUDE_PATH/CPLUS_INCLUDE_PATH/OBJC_INCLUDE_PATH/
// LIBRARY_PATH/GCC_EXEC_PREFIX/COMPILER_PATH and PKG_CONFIG_PATH/
// PKG_CONFIG_LIBDIR hijack header/library/tool lookup (CPATH and
// LIBRARY_PATH probe-verified), ASAN/UBSAN/MSAN/TSAN/LSAN_OPTIONS
// carry log_path file writes and external_symbolizer_path programs
// (UBSAN log_path probe-verified), MAKEFILES/GNUMAKEFLAGS (make
// 4.4+)/CONFIG_SITE/CONFIG_SHELL are build startup code
// (MAKEFILES $(shell) probe-verified), the ERL_*/ELIXIR_ERL_OPTIONS/
// MIX_HOME, GHC_*/CABAL_*/STACK_YAML, JULIA_LOAD_PATH/
// JULIA_DEPOT_PATH/JULIA_PROJECT, NIX_CONFIG/NIX_PATH/NIX_CONF_DIR/
// NIX_REMOTE/NIX_SSL_CERT_FILE/NIX_USER_CONF_FILES and
// CAML_LD_LIBRARY_PATH/OCAMLPATH/PLTCOLLECTS/GUIX_LOAD_PATH names
// are language load-path/config/daemon substitution, and
// NODE_REPL_EXTERNAL_MODULE plus NPM_CONFIG_SCRIPT_SHELL/
// USERCONFIG/GLOBALCONFIG/CAFILE/STRICT_SSL and PIP_CONFIG_FILE
// are module load or config that itself names programs/TLS trust
// (node REPL module and npm script-shell/userconfig
// probe-verified). Exact names only: CPATH_EXTRA, MY_CPATH,
// ASAN_OPTIONS_EXTRA, NPM_CONFIG_LOGLEVEL, NPM_CONFIG_REGISTRY
// (registry mirrors stay owner residuals), PIP_INDEX_URL, GOPROXY
// and ENV stay byte-identical.
//
// The r253 residuals are the r251 note's named next census plus
// direct twins: SALT/PUPPET/GSETTINGS/GTK/ALSA/PIPEWIRE/HELM/
// TEXMF/GEMRC/BUNDLE/VAGRANT/AZURE/CLOUDSDK/DBT/AIRFLOW/SPARK/
// HADOOP/YARN/HIVE/BLENDER/MPV/VLC/LYNX/SCREEN/ZELLIJ/KITTY/
// WEZTERM/STARSHIP/COMPOSER/GUILE/CL_SOURCE_REGISTRY/RCLONE/
// SVN/GNUTLS/SOFTHSM2/P4 config names substitute configuration
// that itself names programs, credentials or plugin/script load
// (WEZTERM_CONFIG_FILE is Lua code, AIRFLOW_HOME and VAGRANT_HOME
// and COMPOSER_HOME carry plugins, LYNX_CFG names downloader/
// printer programs, SCREENRC is startup commands), P4EDITOR/
// P4MERGE/P4DIFF/MYSQL_PAGER/
// PSQL_PAGER/BAT_PAGER/BORG_RSH are programs other tools launch,
// VAULT_ADDR/NOMAD_ADDR/CONSUL_HTTP_ADDR/ETCDCTL_ENDPOINTS/
// CUPS_SERVER/P4PORT/BORG_REPO/RESTIC_REPOSITORY/TMUX_TMPDIR
// redirect the daemon/session a child talks to, and
// BORG_PASSPHRASE/GNUPG_PASSPHRASE/SSH_PASSPHRASE are plain
// secrets no substring leg catches (PASSPHRASE is not a PASS
// component). Exact names only: BROWSER_EXTRA, MY_BROWSER,
// VAULT_ADDR_EXTRA, GEMRC_EXTRA, SCREENRC_EXTRA,
// AIRFLOW_HOME_EXTRA and ENV/DISPLAY/JAVA_HOME/TERMINAL/
// BROWSER/DATABASE_URL stay byte-identical (BROWSER kept by
// r236/r245 kept-legs; xdg-open exec probe in r253 note,
// Atlas decision).
//
// Two AUTH-named variables get a conscious decision, not the
// substring rule's accident. XAUTHORITY is preserved: it is a
// path to the X cookie file, not a credential, and a GUI child
// (launched app, desktop helper) cannot open the display when
// the path is non-default (GDM's /run/user/<uid>/xauth_*) if it
// is dropped — the cookie file itself is same-user readable at
// the default path anyway. The exception is name-leg only: the
// value legs below still apply. SSH_AUTH_SOCK is dropped (and
// GPG_AGENT_INFO with it): the socket path is not itself a
// credential, but it is live access to an agent signing oracle
// for every loaded key, and no child Orion starts — least of
// all a browser rendering untrusted content — needs to sign as
// the owner. A launched terminal losing agent access is the
// accepted cost of that secure default; the owner's own desktop
// terminal keeps its agent untouched.
//
// Full access (P0-7, r215) is the owner's explicit main-user
// mode: shell_exec/code_exec get the owner's session environment
// (scrubEnvMode) — SSH_AUTH_SOCK, GPG_AGENT_INFO and session vars
// exactly as the owner's terminal has them. Secret-named and
// secret-shaped variables still drop in full (egress852, P0
// finding 4): a model-driven shell can exfiltrate its environment
// over the network before output redaction ever sees it, so
// redaction alone is not the credential guard. Launched apps
// (launch child, real-browser fallback, Full-gated Firefox
// autolaunch) also get the verbatim env in full (r305 recipe).
// Every other child keeps the scrub even in full, by named
// exception: the headless browser renders untrusted content,
// desktop helpers/TTS and launch's internal query helpers are
// Orion internals (r314), and hooks/MCP are external processes
// (ScrubEnv). Default, zero
// and bogus modes take the historical scrub byte-identically.
// scrubExactEnvNames is the exact-name drop leg: agent signing
// oracles, loader/startup code-injection and hijack names
// (r229/r230), and the full documented ld.so/dyld residual census
// plus GCONV_PATH/NODE_PATH (r231), the libc/interpreter/
// build-tool/runtime-hook residuals (r233), the GIT_* family
// (r234), the non-GIT twins/plugin/config/build bypass
// residuals (r236) and the JVM-opts/config/daemon/startup/
// transport residuals (r245) the driver/module/config/
// notebook/build-plugin/daemon residuals (r251) and the
// config/plugin/program/daemon/passphrase residuals (r253). Exact names only — near-names such as
// LD_AUDIT_FILE or MY_RUBYOPT are ordinary variables.
var scrubExactEnvNames = map[string]bool{
	"SSH_AUTH_SOCK":  true,
	"GPG_AGENT_INFO": true,
	// r229 loader/startup names.
	"LD_PRELOAD":   true,
	"NODE_OPTIONS": true,
	"PYTHONPATH":   true,
	"BASH_ENV":     true,
	// r230 DYLD/env family.
	"DYLD_INSERT_LIBRARIES":      true,
	"DYLD_LIBRARY_PATH":          true,
	"DYLD_FALLBACK_LIBRARY_PATH": true,
	"LD_LIBRARY_PATH":            true,
	"PYTHONSTARTUP":              true,
	"RUBYOPT":                    true,
	"RUBYLIB":                    true,
	"PERL5OPT":                   true,
	"PERL5LIB":                   true,
	"JAVA_TOOL_OPTIONS":          true,
	"_JAVA_OPTIONS":              true,
	"JDK_JAVA_OPTIONS":           true,
	// r231 ld.so residuals.
	"LD_AOUT_LIBRARY_PATH":    true,
	"LD_AOUT_PRELOAD":         true,
	"LD_ASSUME_KERNEL":        true,
	"LD_AUDIT":                true,
	"LD_BIND_NOT":             true,
	"LD_BIND_NOW":             true,
	"LD_DEBUG":                true,
	"LD_DEBUG_OUTPUT":         true,
	"LD_DYNAMIC_WEAK":         true,
	"LD_HWCAP_MASK":           true,
	"LD_KEEPDIR":              true,
	"LD_NOWARN":               true,
	"LD_ORIGIN_PATH":          true,
	"LD_POINTER_GUARD":        true,
	"LD_PROFILE":              true,
	"LD_PROFILE_OUTPUT":       true,
	"LD_SHOW_AUXV":            true,
	"LD_TRACE_LOADED_OBJECTS": true,
	"LD_USE_LOAD_BIAS":        true,
	"LD_VERBOSE":              true,
	"LD_WARN":                 true,
	// r231 dyld residuals.
	"DYLD_BIND_AT_LAUNCH":           true,
	"DYLD_FALLBACK_FRAMEWORK_PATH":  true,
	"DYLD_FORCE_FLAT_NAMESPACE":     true,
	"DYLD_FRAMEWORK_PATH":           true,
	"DYLD_IMAGE_SUFFIX":             true,
	"DYLD_PRINT_APIS":               true,
	"DYLD_PRINT_BINDINGS":           true,
	"DYLD_PRINT_ENV":                true,
	"DYLD_PRINT_INITIALIZERS":       true,
	"DYLD_PRINT_LIBRARIES":          true,
	"DYLD_PRINT_LOADERS":            true,
	"DYLD_PRINT_SEARCHING":          true,
	"DYLD_PRINT_SEGMENTS":           true,
	"DYLD_PRINT_TO_FILE":            true,
	"DYLD_ROOT_PATH":                true,
	"DYLD_SHARED_CACHE_DIR":         true,
	"DYLD_SHARED_REGION":            true,
	"DYLD_VERSIONED_FRAMEWORK_PATH": true,
	"DYLD_VERSIONED_LIBRARY_PATH":   true,
	// r231 flagged companions.
	"GCONV_PATH": true,
	"NODE_PATH":  true,
	// r233 libc/glibc knobs (restored r235).
	"GLIBC_TUNABLES":   true,
	"LOCPATH":          true,
	"NLSPATH":          true,
	"HOSTALIASES":      true,
	"RESOLV_HOST_CONF": true,
	"MALLOC_TRACE":     true,
	"MALLOC_CHECK_":    true,
	// r233 shell startup.
	"ZDOTDIR": true,
	// r233 interpreter startup/load-path.
	"PYTHONHOME":       true,
	"PYTHONUSERBASE":   true,
	"PYTHONBREAKPOINT": true,
	"GEM_HOME":         true,
	"GEM_PATH":         true,
	"PERLLIB":          true,
	"PERL5DB":          true,
	"PHPRC":            true,
	"PHP_INI_SCAN_DIR": true,
	"LUA_INIT":         true,
	"LUA_PATH":         true,
	"LUA_CPATH":        true,
	"TCLLIBPATH":       true,
	"R_PROFILE":        true,
	"R_PROFILE_USER":   true,
	"R_ENVIRON":        true,
	"R_ENVIRON_USER":   true,
	"R_LIBS":           true,
	"R_LIBS_USER":      true,
	"CLASSPATH":        true,
	// r233 build-tool code exec.
	"GOFLAGS":       true,
	"RUSTC_WRAPPER": true,
	// r233 runtime hooks/config code load.
	"DOTNET_STARTUP_HOOKS":     true,
	"CORECLR_PROFILER":         true,
	"CORECLR_ENABLE_PROFILING": true,
	"OPENSSL_CONF":             true,
	"OPENSSL_ENGINES":          true,
	"OPENSSL_MODULES":          true,
	// r234 GIT_* command exec.
	"GIT_SSH":             true,
	"GIT_SSH_COMMAND":     true,
	"GIT_SSH_VARIANT":     true,
	"GIT_ASKPASS":         true,
	"GIT_PROXY_COMMAND":   true,
	"GIT_EDITOR":          true,
	"GIT_SEQUENCE_EDITOR": true,
	"GIT_PAGER":           true,
	"GIT_EXTERNAL_DIFF":   true,
	"GIT_EXEC_PATH":       true,
	"GIT_TEMPLATE_DIR":    true,
	// r234 GIT_* config injection (numbered KEY_/VALUE_ below).
	"GIT_CONFIG":            true,
	"GIT_CONFIG_GLOBAL":     true,
	"GIT_CONFIG_SYSTEM":     true,
	"GIT_CONFIG_NOSYSTEM":   true,
	"GIT_CONFIG_COUNT":      true,
	"GIT_CONFIG_PARAMETERS": true,
	// r234 GIT_* repo/object hijack.
	"GIT_DIR":                          true,
	"GIT_WORK_TREE":                    true,
	"GIT_COMMON_DIR":                   true,
	"GIT_INDEX_FILE":                   true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_CEILING_DIRECTORIES":          true,
	"GIT_DISCOVERY_ACROSS_FILESYSTEM":  true,
	"GIT_IMPLICIT_WORK_TREE":           true,
	"GIT_NAMESPACE":                    true,
	"GIT_PREFIX":                       true,
	"GIT_QUARANTINE_PATH":              true,
	"GIT_REPLACE_REF_BASE":             true,
	"GIT_GRAFT_FILE":                   true,
	"GIT_SHALLOW_FILE":                 true,
	"GIT_ATTR_SOURCE":                  true,
	// r234 GIT_* transport/TLS weakening.
	"GIT_ALLOW_PROTOCOL":     true,
	"GIT_PROTOCOL":           true,
	"GIT_PROTOCOL_FROM_USER": true,
	"GIT_SSL_NO_VERIFY":      true,
	"GIT_SSL_CAINFO":         true,
	"GIT_SSL_CAPATH":         true,
	"GIT_SSL_CERT":           true,
	"GIT_CURL_VERBOSE":       true,
	// r236 command-exec twins.
	"SSH_ASKPASS":  true,
	"SUDO_ASKPASS": true,
	"EDITOR":       true,
	"VISUAL":       true,
	"PAGER":        true,
	"MANPAGER":     true,
	"LESSOPEN":     true,
	"LESSCLOSE":    true,
	// r236 shell/editor startup (ENV stays — owner decision).
	"PROMPT_COMMAND": true,
	"IFS":            true,
	"FPATH":          true,
	"VIMINIT":        true,
	"EXINIT":         true,
	// r236 plugin/module load.
	"GIO_MODULE_DIR":              true,
	"GIO_EXTRA_MODULES":           true,
	"GTK_PATH":                    true,
	"GTK_MODULES":                 true,
	"QT_PLUGIN_PATH":              true,
	"QT_QPA_PLATFORM_PLUGIN_PATH": true,
	"GST_PLUGIN_PATH":             true,
	"GST_PLUGIN_PATH_1_0":         true,
	"GST_PLUGIN_SYSTEM_PATH":      true,
	"GST_PLUGIN_SYSTEM_PATH_1_0":  true,
	"GST_PLUGIN_SCANNER":          true,
	"GST_PLUGIN_SCANNER_1_0":      true,
	// r236 interpreter/runtime residuals.
	"TCL_LIBRARY":            true,
	"BUNDLE_GEMFILE":         true,
	"ELECTRON_RUN_AS_NODE":   true,
	"CORECLR_PROFILER_PATH":  true,
	"DOTNET_ADDITIONAL_DEPS": true,
	"DOTNET_SHARED_STORE":    true,
	"LUA_INIT_5_2":           true,
	"LUA_PATH_5_2":           true,
	"LUA_CPATH_5_2":          true,
	"LUA_INIT_5_3":           true,
	"LUA_PATH_5_3":           true,
	"LUA_CPATH_5_3":          true,
	"LUA_INIT_5_4":           true,
	"LUA_PATH_5_4":           true,
	"LUA_CPATH_5_4":          true,
	// r236 TLS trust / config code load / secret names.
	"SSL_CERT_FILE":        true,
	"SSL_CERT_DIR":         true,
	"NODE_EXTRA_CA_CERTS":  true,
	"OPENSSL_CONF_INCLUDE": true,
	"KUBECONFIG":           true,
	"DOCKER_CONFIG":        true,
	"HGRCPATH":             true,
	"SVN_SSH":              true,
	"CVS_RSH":              true,
	"CVS_SSH":              true,
	"MYSQL_PWD":            true,
	"PGPASSFILE":           true,
	// r236 build-tool code exec / bypasses of dropped names.
	"MAKEFLAGS":                           true,
	"CMAKE_TOOLCHAIN_FILE":                true,
	"GOENV":                               true,
	"GOWORK":                              true,
	"GOTOOLCHAIN":                         true,
	"GOPACKAGESDRIVER":                    true,
	"CARGO_HOME":                          true,
	"CARGO_BUILD_RUSTC_WRAPPER":           true,
	"RUSTC_WORKSPACE_WRAPPER":             true,
	"CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER": true,
	"MAVEN_OPTS":                          true,
	// r245 JVM/build opts (MAVEN_OPTS twins).
	"GRADLE_OPTS":      true,
	"SBT_OPTS":         true,
	"ANT_OPTS":         true,
	"JAVA_OPTS":        true,
	"LEIN_JVM_OPTS":    true,
	"GROOVY_OPTS":      true,
	"GRADLE_USER_HOME": true,
	// r245 config/credential substitution.
	"WGETRC":             true,
	"CURL_HOME":          true,
	"NETRC":              true,
	"GNUPGHOME":          true,
	"KRB5_CONFIG":        true,
	"KRB5CCNAME":         true,
	"KRB5_KTNAME":        true,
	"LDAPCONF":           true,
	"LDAPRC":             true,
	"AWS_CONFIG_FILE":    true,
	"AWS_CA_BUNDLE":      true,
	"ANSIBLE_CONFIG":     true,
	"TF_CLI_CONFIG_FILE": true,
	// r245 daemon redirect (DOCKER_TLS_VERIFY stays: strengthening).
	"DOCKER_HOST":      true,
	"DOCKER_CONTEXT":   true,
	"DOCKER_CERT_PATH": true,
	"COMPOSE_FILE":     true,
	"BUILDKIT_HOST":    true,
	// r245 shell/editor startup (SHELLOPTS/BASHOPTS stay: bash
	// ignores inherited values, probe-verified).
	"CDPATH":        true,
	"INPUTRC":       true,
	"HISTFILE":      true,
	"EMACSLOADPATH": true,
	"GVIMINIT":      true,
	"MYVIMRC":       true,
	"VIMRUNTIME":    true,
	// r245 editor/merge/pager programs.
	"FCEDIT":                true,
	"SVN_EDITOR":            true,
	"HGEDITOR":              true,
	"CVSEDITOR":             true,
	"SYSTEMD_EDITOR":        true,
	"SUDO_EDITOR":           true,
	"HGMERGE":               true,
	"SVN_MERGE":             true,
	"KUBECTL_EXTERNAL_DIFF": true,
	"SYSTEMD_PAGER":         true,
	// r245 transport/session/archive.
	"RSYNC_CONNECT_PROG":       true,
	"RSYNC_RSH":                true,
	"DBUS_SESSION_BUS_ADDRESS": true,
	"PERL5SHELL":               true,
	"TAR_OPTIONS":              true,
	"AWKLIBPATH":               true,
	// r251 graphics driver load.
	"VK_ICD_FILENAMES":            true,
	"VK_LAYER_PATH":               true,
	"VK_ADD_LAYER_PATH":           true,
	"VK_INSTANCE_LAYERS":          true,
	"LIBGL_DRIVERS_PATH":          true,
	"LIBVA_DRIVERS_PATH":          true,
	"VDPAU_DRIVER_PATH":           true,
	"MESA_LOADER_DRIVER_OVERRIDE": true,
	// r251 image/PS/font config+module load.
	"MAGICK_CONFIGURE_PATH":     true,
	"MAGICK_CODER_MODULE_PATH":  true,
	"MAGICK_FILTER_MODULE_PATH": true,
	"GS_LIB":                    true,
	"FONTCONFIG_FILE":           true,
	"FONTCONFIG_PATH":           true,
	// r251 desktop module load.
	"GDK_PIXBUF_MODULE_FILE": true,
	"QML2_IMPORT_PATH":       true,
	"QML_IMPORT_PATH":        true,
	// r251 mail/TeX program+input substitution.
	"MAILCAPS":  true,
	"TEXINPUTS": true,
	"BIBINPUTS": true,
	"BSTINPUTS": true,
	"TEXMFHOME": true,
	"TEXMFCNF":  true,
	// r251 notebook startup/config.
	"IPYTHONDIR":         true,
	"JUPYTER_CONFIG_DIR": true,
	"JUPYTER_PATH":       true,
	"JUPYTER_DATA_DIR":   true,
	// r251 DB/valgrind config+opts.
	"PGSERVICEFILE": true,
	"PGSYSCONFDIR":  true,
	"PGOPTIONS":     true,
	"VALGRIND_OPTS": true,
	"VALGRIND_LIB":  true,
	// r251 build/plugin code load.
	"BAZELRC":                  true,
	"CMAKE_PREFIX_PATH":        true,
	"CMAKE_MODULE_PATH":        true,
	"HELM_PLUGINS":             true,
	"FACTERLIB":                true,
	"ANSIBLE_COLLECTIONS_PATH": true,
	"ANSIBLE_ROLES_PATH":       true,
	"ANSIBLE_LIBRARY":          true,
	"ANSIBLE_FILTER_PLUGINS":   true,
	"ANSIBLE_CALLBACK_PLUGINS": true,
	"ANSIBLE_LOOKUP_PLUGINS":   true,
	// r251 data-plugin/runtime load.
	"GDAL_DRIVER_PATH":   true,
	"HDF5_PLUGIN_PATH":   true,
	"NETCDF_PLUGIN_PATH": true,
	"MONO_PATH":          true,
	// r251 wine/audio/session/systemd programs+daemons.
	"WINEPATH":                true,
	"WINELOADER":              true,
	"WINESERVER":              true,
	"ALSA_PLUGIN_DIR":         true,
	"SPA_PLUGIN_DIR":          true,
	"PULSE_SERVER":            true,
	"PULSE_COOKIE":            true,
	"DBUS_SYSTEM_BUS_ADDRESS": true,
	"SYSTEMD_UNIT_PATH":       true,
	"SYSTEMD_SYSVINIT_PATH":   true,
	// r250 compiler (restored r253, dropped by 07b7c1c7)/pkg-config paths.
	"CPATH":              true,
	"C_INCLUDE_PATH":     true,
	"CPLUS_INCLUDE_PATH": true,
	"OBJC_INCLUDE_PATH":  true,
	"LIBRARY_PATH":       true,
	"GCC_EXEC_PREFIX":    true,
	"COMPILER_PATH":      true,
	"PKG_CONFIG_PATH":    true,
	"PKG_CONFIG_LIBDIR":  true,
	// r250 sanitizer options (log_path/external_symbolizer_path).
	"ASAN_OPTIONS":  true,
	"UBSAN_OPTIONS": true,
	"MSAN_OPTIONS":  true,
	"TSAN_OPTIONS":  true,
	"LSAN_OPTIONS":  true,
	// r250 build startup (GNUMAKEFLAGS is make 4.4+).
	"MAKEFILES":    true,
	"GNUMAKEFLAGS": true,
	"CONFIG_SITE":  true,
	"CONFIG_SHELL": true,
	// r250 Erlang/Elixir load path/config.
	"ERL_FLAGS":          true,
	"ERL_AFLAGS":         true,
	"ERL_ZFLAGS":         true,
	"ERL_LIBS":           true,
	"ELIXIR_ERL_OPTIONS": true,
	"MIX_HOME":           true,
	// r250 Haskell config/load path.
	"GHC_ENVIRONMENT":  true,
	"GHC_PACKAGE_PATH": true,
	"CABAL_CONFIG":     true,
	"CABAL_DIR":        true,
	"STACK_YAML":       true,
	// r250 Julia load path/project.
	"JULIA_LOAD_PATH":  true,
	"JULIA_DEPOT_PATH": true,
	"JULIA_PROJECT":    true,
	// r250 Nix config/daemon/TLS (NIX_REMOTE daemon redirect).
	"NIX_CONFIG":          true,
	"NIX_PATH":            true,
	"NIX_CONF_DIR":        true,
	"NIX_REMOTE":          true,
	"NIX_SSL_CERT_FILE":   true,
	"NIX_USER_CONF_FILES": true,
	// r250 Node/npm/pip module/config (registry stays owner).
	"NODE_REPL_EXTERNAL_MODULE": true,
	"NPM_CONFIG_SCRIPT_SHELL":   true,
	"NPM_CONFIG_USERCONFIG":     true,
	"NPM_CONFIG_GLOBALCONFIG":   true,
	"NPM_CONFIG_CAFILE":         true,
	"NPM_CONFIG_STRICT_SSL":     true,
	"PIP_CONFIG_FILE":           true,
	// r250 OCaml/Racket/Guix load paths.
	"CAML_LD_LIBRARY_PATH": true,
	"OCAMLPATH":            true,
	"PLTCOLLECTS":          true,
	"GUIX_LOAD_PATH":       true,
	// r253 config/plugin/script load.
	"SALT_CONFIG_DIR":             true,
	"PUPPET_CONFDIR":              true,
	"PUPPET_CODEDIR":              true,
	"GSETTINGS_SCHEMA_DIR":        true,
	"GTK_EXE_PREFIX":              true,
	"GTK_DATA_PREFIX":             true,
	"GTK_IM_MODULE_FILE":          true,
	"ALSA_CONFIG_PATH":            true,
	"PIPEWIRE_CONFIG_DIR":         true,
	"PIPEWIRE_MODULE_DIR":         true,
	"WIREPLUMBER_CONFIG_DIR":      true,
	"HELM_CONFIG_HOME":            true,
	"HELM_DATA_HOME":              true,
	"TEXMFVAR":                    true,
	"TEXMFCONFIG":                 true,
	"GEMRC":                       true,
	"BUNDLE_PATH":                 true,
	"VAGRANT_HOME":                true,
	"AZURE_CONFIG_DIR":            true,
	"CLOUDSDK_CONFIG":             true,
	"DBT_PROFILES_DIR":            true,
	"AIRFLOW_HOME":                true,
	"AIRFLOW_CONFIG":              true,
	"SPARK_CONF_DIR":              true,
	"HADOOP_CONF_DIR":             true,
	"YARN_CONF_DIR":               true,
	"HIVE_CONF_DIR":               true,
	"BLENDER_USER_SCRIPTS":        true,
	"BLENDER_SYSTEM_SCRIPTS":      true,
	"MPV_HOME":                    true,
	"MPLAYER_HOME":                true,
	"VLC_PLUGIN_PATH":             true,
	"LYNX_CFG":                    true,
	"SCREENRC":                    true,
	"ZELLIJ_CONFIG_DIR":           true,
	"KITTY_CONFIG_DIRECTORY":      true,
	"WEZTERM_CONFIG_FILE":         true,
	"STARSHIP_CONFIG":             true,
	"COMPOSER_HOME":               true,
	"GUILE_LOAD_PATH":             true,
	"GUILE_LOAD_COMPILED_PATH":    true,
	"CL_SOURCE_REGISTRY":          true,
	"RCLONE_CONFIG":               true,
	"SVN_CONFIG_DIR":              true,
	"GNUTLS_SYSTEM_PRIORITY_FILE": true,
	"SOFTHSM2_CONF":               true,
	"P4CONFIG":                    true,
	// r253 program vars.
	"P4EDITOR":    true,
	"P4MERGE":     true,
	"P4DIFF":      true,
	"MYSQL_PAGER": true,
	"PSQL_PAGER":  true,
	"BAT_PAGER":   true,
	"BORG_RSH":    true,
	// r253 daemon/session redirect.
	"VAULT_ADDR":        true,
	"NOMAD_ADDR":        true,
	"CONSUL_HTTP_ADDR":  true,
	"ETCDCTL_ENDPOINTS": true,
	"CUPS_SERVER":       true,
	"P4PORT":            true,
	"BORG_REPO":         true,
	"RESTIC_REPOSITORY": true,
	"TMUX_TMPDIR":       true,
	// r253 plain secrets.
	"BORG_PASSPHRASE":  true,
	"GNUPG_PASSPHRASE": true,
	"SSH_PASSPHRASE":   true,
}

// scrubEnvNamePrefix reports whether an upper-cased name belongs
// to a numbered/family drop set an exact map cannot enumerate
// (r234): GIT_CONFIG_KEY_<n>/GIT_CONFIG_VALUE_<n> config
// injection and the GIT_TRACE/GIT_TRACE_*/GIT_TRACE2* trace
// family. Prefix-exact: GIT_TRACEY and GIT_CONFIG_FILE stay.
func scrubEnvNamePrefix(upper string) bool {
	return strings.HasPrefix(upper, "GIT_CONFIG_KEY_") ||
		strings.HasPrefix(upper, "GIT_CONFIG_VALUE_") ||
		upper == "GIT_TRACE" ||
		strings.HasPrefix(upper, "GIT_TRACE_") ||
		strings.HasPrefix(upper, "GIT_TRACE2")
}

func scrubEnv() []string { return scrubEnvMode(accessmode.Default) }

// scrubEnvKeeping is scrubEnv for Orion's own exec sites whose
// documented contract needs specific daemon session variables the
// exact-name legs drop for model-driven shell/code children
// (r254: DBUS_SESSION_BUS_ADDRESS for browser/desktop helpers/
// launch, SSL_CERT_*/FONTCONFIG_* for Chromium). Only the
// exact-name leg is bypassed, only for the listed names; every
// other leg — secret-name substrings, credential proxy, URL
// password, query credential, secret-shaped value — still
// applies, so a secret-shaped value under a kept name drops.
func scrubEnvKeeping(keep ...string) []string {
	return scrubEnvKeepingMode(accessmode.Default, keep...)
}

// scrubEnvKeepingMode is scrubEnvKeeping under an access mode
// (r305): full access returns os.Environ() intact — the owner's
// desktop session env exactly as a manual launch inherits it.
// This verbatim leg is launch-only; model-driven shell/code
// children go through scrubEnvMode, which drops secret legs in
// every mode (egress852).
func scrubEnvKeepingMode(mode accessmode.Mode, keep ...string) []string {
	set := make(map[string]bool, len(keep))
	for _, k := range keep {
		set[strings.ToUpper(k)] = true
	}
	return scrubEnvModeKeep(mode, set, true)
}

// scrubEnvMode is scrubEnv under an access mode (see above):
// full keeps the owner's session/residual variables verbatim but
// still drops the secret-name/value legs below.
func scrubEnvMode(mode accessmode.Mode) []string {
	return scrubEnvModeKeep(mode, nil, false)
}

func scrubEnvModeKeep(mode accessmode.Mode, keep map[string]bool, verbatimFull bool) []string {
	if mode.Full() && verbatimFull {
		return os.Environ()
	}
	out := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		key, value, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(key)
		if !mode.Full() && ((scrubExactEnvNames[upper] && !keep[upper]) || scrubEnvNamePrefix(upper)) {
			continue
		}
		// full2151198: SSH_AUTH_SOCK is exempt from the name-substring
		// leg only (its "AUTH" is the agent socket, not a credential
		// value; XAUTHORITY precedent). Default/zero/bogus still drop
		// it via scrubExactEnvNames above; Full keeps it per the r215
		// owner-session contract. Value legs below still apply.
		if upper != "XAUTHORITY" && upper != "SSH_AUTH_SOCK" && (strings.HasPrefix(upper, "ORION_") ||
			hasPassComponent(upper) ||
			strings.Contains(upper, "API_KEY") ||
			strings.Contains(upper, "TOKEN") ||
			strings.Contains(upper, "SECRET") ||
			strings.Contains(upper, "PASSWORD") ||
			strings.Contains(upper, "PASSWD") ||
			strings.Contains(upper, "KEY") ||
			strings.Contains(upper, "CREDENTIAL") ||
			strings.Contains(upper, "AUTH") ||
			strings.Contains(upper, "BEARER")) {
			continue
		}
		if strings.Contains(upper, "PROXY") && proxyCarriesCredentials(upper, value) {
			continue
		}
		if valueCarriesURLPassword(value) {
			continue
		}
		if security.ValueCarriesURLQueryCredential(value) {
			continue
		}
		if valueLooksLikeSecret(value) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// hasPassComponent reports whether an upper-cased variable name
// carries PASS as a whole underscore-separated component
// (DB_PASS, PASS, PASS_DB). Component-exact on purpose: a
// substring rule would also drop COMPASS_HEADING, PASSPORT_NO
// and BYPASS_MODE, which are not credentials.
func hasPassComponent(upper string) bool {
	for _, part := range strings.Split(upper, "_") {
		if part == "PASS" {
			return true
		}
	}
	return false
}

// secretValuePatterns are secret shapes matched against an
// environment variable's VALUE, whatever the variable is named
// (Audit 6, F-A6-P2-20). Each pattern is a provider prefix that
// identifies a credential by construction, mirroring the
// detectors in security/scanner.go: OpenAI/Anthropic API keys,
// Stripe keys, GitHub tokens, AWS access keys, Slack tokens,
// Telegram bot tokens, JWTs, private-key blocks, and Bearer /
// Basic authorization values. The Bearer/Basic shapes mirror the
// scanner's bearerRe/basicRe with the token floor raised to 12 —
// the scanner's looksLikeToken guard makes 12 its effective
// minimum too — so prose ("Basic training starts…") survives
// while a real credential drops. The match is a substring match —
// a secret embedded in a longer value (a note containing a pasted
// key) still drops the variable.
var secretValuePatterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`(?i)(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{8,}`),
	regexp.MustCompile(`(?:ghp_|gho_|ghu_|ghs_|ghr_)[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}`),
	regexp.MustCompile(`xox[baprse]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\b\d{8,10}:[A-Za-z0-9_-]{30,}\b`),
	regexp.MustCompile(`eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._~-]{12,}`),
	regexp.MustCompile(`(?i)Basic\s+[A-Za-z0-9+/]{12,}={0,2}`),
}

// valueLooksLikeSecret reports whether an environment variable
// value contains a known secret shape (see
// secretValuePatterns). It is the value leg of the ScrubEnv
// scrub: a secret-shaped value under an innocuous name is still a
// secret, and must not reach a child process.
func valueLooksLikeSecret(value string) bool {
	for _, re := range secretValuePatterns {
		if re.MatchString(value) {
			return true
		}
	}
	return false
}

// proxyCarriesCredentials reports whether a proxy environment variable
// carries credentials: either the name itself names a credential
// (PROXY_USER, PROXY_PASS, ...) or the value is a proxy URL with
// userinfo (scheme://user[:password]@host). A bare host list
// (NO_PROXY) or a credential-less URL has none.
func proxyCarriesCredentials(upperKey, value string) bool {
	for _, marker := range []string{"USER", "PASS", "TOKEN", "SECRET", "CREDENTIAL", "AUTH"} {
		if strings.Contains(upperKey, marker) {
			return true
		}
	}
	// userinfo is the part between "://" and the first "@" before
	// the first "/" after the scheme. A "@" anywhere else (a path
	// segment, a bare hostname) is not credentials.
	rest := value
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	} else {
		return false
	}
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	return strings.Contains(rest, "@")
}

// valueCarriesURLPassword reports whether value contains a URL
// whose userinfo carries a password: scheme://user:password@host,
// anywhere in the value (a bare URL, or one embedded in a longer
// string). The authority ends at the first '/', '?' or '#'; the
// userinfo is the part before the LAST '@' in the authority (a
// password may itself contain an encoded or literal '@' in
// sloppy configs, and the host follows the last one). A ':'
// inside the userinfo means a password is present — including
// an empty one (user:@host is still a credential slot, and
// dropping is the safe direction). User-only userinfo and
// credential-less URLs return false.
func valueCarriesURLPassword(value string) bool {
	for {
		i := strings.Index(value, "://")
		if i < 0 {
			return false
		}
		rest := value[i+3:]
		authority := rest
		if j := strings.IndexAny(authority, "/?# \t"); j >= 0 {
			authority = authority[:j]
		}
		if at := strings.LastIndex(authority, "@"); at >= 0 &&
			strings.Contains(authority[:at], ":") {
			return true
		}
		// No password in this URL; keep scanning past it — a
		// later URL in the same value may still carry one.
		value = rest
	}
}

// cappedWriter collects output up to limit bytes and discards the
// rest, remembering that it truncated. The old code buffered without
// limit and only capped after Run returned, so a flooding command
// (e.g. `yes`) could exhaust memory before the timeout fired; with
// this writer the buffer never grows past the cap. The command itself
// is left to run to completion (or its timeout): a command that
// produces more than the cap is a truncated success, not an error,
// so legitimate large output still reaches the model with a marker.
// total counts every byte the command produced, including discarded
// ones, so the marker can report the true output size.
//
// cappedWriter is safe for concurrent use (Orion Core-audit P0 #1): one
// writer may be shared between a command's Stdout and Stderr, and
// mu serialises Write against itself and against snapshot. os/exec
// already serialises Write when Stdout and Stderr are the same
// comparable writer (a single pipe and copy goroutine — which is
// also what preserves combined stdout/stderr ordering in shell_exec),
// but the type must not depend on that caller-side guarantee: two
// copy goroutines writing one unsynchronised writer raced on total,
// exceeded, and the buffer itself. Callers must read the result via
// snapshot, never by touching buf/exceeded/total directly — a copy
// goroutine can outlive Run when WaitDelay expires, so an unlocked
// read after Run is still a race.
type cappedWriter struct {
	// mu guards buf, exceeded, and total. limit is set at
	// construction and never mutated.
	mu       sync.Mutex
	buf      *bytes.Buffer
	limit    int
	exceeded bool
	total    int
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.total += len(p)
	if w.exceeded {
		return len(p), nil
	}
	room := w.limit - w.buf.Len()
	if room <= 0 {
		w.exceeded = true
		return len(p), nil
	}
	if len(p) > room {
		w.buf.Write(p[:room])
		w.exceeded = true
		return len(p), nil
	}
	return w.buf.Write(p)
}

// snapshot returns the buffered output, whether it was truncated,
// and the total byte count (including discarded bytes), read under
// the same lock Write holds — the only safe way to read a
// cappedWriter that a copy goroutine may still be writing to.
func (w *cappedWriter) snapshot() (output string, exceeded bool, total int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String(), w.exceeded, w.total
}

// shellExecTool implements "shell_exec". sandboxCfg, when enabled,
// confines the command to the sandbox (see internal/sandbox); the
// denylist check below still runs first, so the sandbox is an
// additional layer, never a replacement for it. Sandboxing is
// OFF by default in production (owner order 2026-12-14): the
// registry gets cfg.Sandbox from config.Load, whose default
// disables it, and only an explicit operator opt-in
// (sandbox.enabled=true, or ORION_SANDBOX=on) turns it on. The
// permission gate and denylist remain the controls when off.
// sandboxRefusalMessage formats the fail-closed refusal when the
// sandbox is enabled but cannot be established (F-A21-4). It names
// the cause and points at the docs — and never presents the
// unsandboxed fallback as the remedy: the only way forward the
// message offers is fixing the host so the sandbox can be
// established. When the probe itself failed (unavailable), the
// cause is the Linux user namespace the sandbox needs — an
// unprivileged user without CAP_SYS_ADMIN or unprivileged user
// namespaces enabled cannot create one. When the probe passed but
// setup failed, the cause is in the wrapped setup error, so the
// message stays neutral about it instead of blaming the namespace.
func sandboxRefusalMessage(sandboxErr error, unavailable bool) string {
	if unavailable {
		return fmt.Sprintf("%v; refusing to run unsandboxed (sandbox is enabled). The sandbox needs a Linux user namespace: this host refused to create one — an unprivileged user needs CAP_SYS_ADMIN or unprivileged user namespaces enabled — so the command was not run. See \"Sandbox (shell_exec)\" in README.md.", sandboxErr)
	}
	return fmt.Sprintf("%v; refusing to run unsandboxed (sandbox is enabled). The command was not run. See \"Sandbox (shell_exec)\" in README.md.", sandboxErr)
}

type shellExecTool struct {
	sandboxCfg sandbox.Config
	mode       accessmode.Mode
	// spawn overrides the F-21 spawn task limiter (tests);
	// nil means the production limiter from sandboxCfg.
	spawn *spawnLimiter
	// resultCap is the configured global cap pushed by the
	// registry (resultCapAware); zero means the default. Atomic:
	// a cap push can land while a command is running.
	resultCap atomic.Int64
}

// effectiveSandbox is this tool's sandbox posture after the
// access-mode decision (P0-4, r214): full access runs the
// main-user shell unsandboxed; default keeps cfg as configured.
// See effectiveSandboxConfig.
func (t *shellExecTool) effectiveSandbox() sandbox.Config {
	return effectiveSandboxConfig(t.sandboxCfg, t.mode)
}

// SetResultCapBytes records the configured global cap so the
// capture self-bound scales with it (see outputLimit).
func (t *shellExecTool) SetResultCapBytes(configured int) {
	t.resultCap.Store(int64(clampConfiguredCap(configured)))
}

// outputLimit is the capture self-bound: 4x shell_exec's
// effective per-tool cap, so raising max_tool_result_bytes
// really returns more shell output (head AND tail, via the
// registry truncation) and lowering it captures less. At the
// default cap it is maxShellOutput.
func (t *shellExecTool) outputLimit() int {
	return 4 * CapForTool("shell_exec", int(t.resultCap.Load()))
}

func (t *shellExecTool) Name() string { return "shell_exec" }

// RiskClass declares the tool destructive: it runs shell commands.
func (t *shellExecTool) RiskClass() permissions.Class { return permissions.ClassDestructive }

func (t *shellExecTool) Description() string {
	return "Run shell command (/bin/sh -c); return output + exit code. Downloads/media files: yt-dlp/curl/wget here (no hidden download tool). Destructive/metadata/loopback refused; network/script: fresh approval (heuristic, not containment)."
}

func (t *shellExecTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "Shell command to run.",
				},
				"timeout_seconds": map[string]any{
					"type":        "integer",
					"description": "Timeout in seconds (default 30, max 120).",
					"minimum":     1,
					"maximum":     120,
				},
			},
			"required": []string{"command"},
		},
	}
}

type shellExecArgs struct {
	Command        string `json:"command"`
	TimeoutSeconds *int   `json:"timeout_seconds,omitempty"`
}

// Execute is the text-only view of execute; ExecuteResult adds
// the typed Failed signal: a nonzero exit ran and returned its
// payload, but it is an in-band failure, not a success —
// counting it as success fed the repeat1182 identical-success
// guard a failure loop and its conclude-now stub (path1216:
// yt-dlp exit 127 x4 stubbed as "already gathered and
// verified"). Payload text is unchanged either way. F34: the
// exit code itself also rides typed on ToolResult.ExitCode, so
// core never has to parse the "exit_code: N" text prefix (or a
// number the command printed) to tell a search-no-match 1 from
// a command-missing 127.
func (t *shellExecTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	text, _, err := t.execute(ctx, args)
	return text, err
}

func (t *shellExecTool) ExecuteResult(ctx context.Context, args json.RawMessage) (ToolResult, error) {
	text, exitCode, err := t.execute(ctx, args)
	if err != nil {
		return ToolResult{}, err
	}
	return ToolResult{Text: text, Failed: exitCode != 0, ExitCode: &exitCode}, nil
}

// execute returns the payload text and the process exit code.
// The code is meaningful only when err is nil: every error path
// (invalid args, denial, timeout, spawn failure) returns 0 with
// the error, and ExecuteResult drops it, leaving ExitCode nil.
func (t *shellExecTool) execute(ctx context.Context, args json.RawMessage) (string, int, error) {
	var a shellExecArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("invalid JSON arguments: %w", err)}
	}
	cmdStr := strings.TrimSpace(a.Command)
	if cmdStr == "" {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("command must not be empty")}
	}
	timeout := defaultShellTimeout
	if a.TimeoutSeconds != nil {
		timeout = *a.TimeoutSeconds
	}
	if timeout < 1 || timeout > maxShellTimeout {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("timeout_seconds must be between 1 and %d", maxShellTimeout)}
	}

	// Denylist check first — delegate to the canonical implementation.
	if security.IsBlockedCommandMode(cmdStr, t.mode) {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf("command blocked by security policy")}
	}

	// D2 absolute-refusal re-check (egress slice 3) under the
	// gate: a metadata/loopback destination is refused before
	// spawn even on a nil-gate/direct Execute path. Category
	// only — the destination literal is never echoed.
	if v := security.DetectEgress(cmdStr); v.Absolute {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "denied", Err: fmt.Errorf("destination is in the absolute-refusal set (%s destination) and cannot be approved", v.Category)}
	}

	// D5/D6 identity re-check (egress slices 4-5): detected forms
	// re-resolve + re-scan before spawn; a bound identity that no
	// longer matches denies with no spawn, absent identity denies
	// detected forms, and a child-contained marker runs unbound
	// only under re-verified M1 posture (fallback below voids it).
	scriptIdentityLine, childContained, err := t.verifyEgressIdentity(ctx, cmdStr)
	if err != nil {
		return "", 0, err
	}

	// Never run if the context is already cancelled.
	if err := ctx.Err(); err != nil {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "timeout", Err: fmt.Errorf("context cancelled before execution: %w", err)}
	}

	timeoutCtx, cancel := context.WithTimeout(ctx, timeoutSecondsToDuration(timeout))
	defer cancel()

	// F-21 resource leg: at most 4 concurrent resource-limited
	// spawns across shell_exec+code_exec; excess calls queue
	// here and the queue wait counts against the timeout.
	limiter := spawnLimiterFor(t.sandboxCfg, t.spawn)
	releaseSpawn, err := limiter.acquire(timeoutCtx)
	if err != nil {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "timeout", Err: fmt.Errorf("waiting for a spawn slot (max %d concurrent shell_exec/code_exec): %w", maxConcurrentSpawnLimited, err)}
	}
	defer releaseSpawn()

	cmd := exec.CommandContext(timeoutCtx, "/bin/sh", "-c", cmdStr)
	// The child gets a scrubbed environment: no API keys, tokens, or
	// passwords, so they can never leak into tool output.
	cmd.Env = shellEnv1216(scrubEnvMode(t.mode)) // path1216: ~/.local/bin on PATH (yt-dlp)
	// Run the command in its own process group so a timeout kills the
	// whole tree (e.g. `sleep` spawned by sh), not just the shell.
	// Without this, cmd.Run can block until a grandchild holding the
	// stdout pipe exits, even after the shell itself is dead.
	launchargs.Group(cmd)
	// Sandbox mode (KA default on when bwrap is available,
	// explicit sandbox.enabled wins; see internal/config):
	// confine the command to the namespace
	// chroot. The denylist above has already run, so this is a
	// second layer, not a substitute. Fail-closed by default:
	// when the sandbox is enabled but cannot be established
	// (mechanism unavailable, or setup failed), the command is
	// REFUSED rather than run unsandboxed — an operator who opted
	// into isolation must not silently lose it. Only an explicit
	// opt-in (sandbox.allow_unsandboxed_fallback=true) restores
	// the old warn-and-run behaviour.
	//
	// A missing seccomp filter is a DIFFERENT degradation from a
	// sandbox that cannot be established at all, and it is governed
	// by a different opt-in (sandbox.allow_without_seccomp), never
	// by allow_unsandboxed_fallback: the fallback opt-in covers
	// sandbox-establishment failure, and letting it silently run
	// the command fully unsandboxed when only the filter is
	// missing would be a worse degradation than sandboxed without
	// a filter — and would make the filter opt-in meaningless.
	// So a filter-absence error (sandbox.ErrSeccompUnavailable)
	// is ALWAYS refused here, even with
	// AllowUnsandboxedFallback set; only AllowWithoutSeccomp (or
	// DisableSeccomp) lets a filterless run happen, and that
	// decision is made in Prepare, not here.
	sandboxWarn := ""
	// Access-mode decision (P0-4, r214): in full access the
	// effective config is disabled — the main-user shell runs
	// unsandboxed by explicit owner decision, not by fallback.
	// In default mode effCfg == t.sandboxCfg and this whole
	// branch is byte-identical to the pre-mode behaviour.
	effCfg := t.effectiveSandbox()
	if effCfg.Enabled {
		var sandboxErr error
		unavailable := false
		if !sandbox.Available() {
			unavailable = true
			if availErr := sandbox.AvailabilityError(); availErr != nil {
				sandboxErr = fmt.Errorf("sandbox unavailable: %w", availErr)
			} else {
				sandboxErr = errors.New("sandbox unavailable: unknown reason")
			}
		} else if err := effCfg.Prepare(cmd, cmdStr); err != nil {
			sandboxErr = fmt.Errorf("sandbox setup failed: %w", err)
		}
		if sandboxErr != nil {
			if errors.Is(sandboxErr, sandbox.ErrSeccompUnavailable) {
				// The wrapped error already names the missing
				// launcher, the refusal, and the opt-in; repeat
				// none of it here.
				msg := sandboxErr.Error()
				log.Printf("orion: shell_exec: %s", msg)
				return "", 0, &ToolError{Tool: t.Name(), Kind: "denied", Err: errors.New(msg)}
			}
			if effCfg.AllowUnsandboxedFallback && childContained {
				// Establishment-fallback voids the marker: the
				// empty netns was the control, and an unconfined
				// run has none (contract D6 cell iii).
				msg := fmt.Sprintf("%v; child-contained marker void: refusing detected form without sandbox isolation", sandboxErr)
				log.Printf("orion: shell_exec: %s", msg)
				return "", 0, &ToolError{Tool: t.Name(), Kind: "denied", Err: errors.New(msg)}
			}
			if effCfg.AllowUnsandboxedFallback {
				sandboxWarn = fmt.Sprintf("%v; ran without sandbox isolation — egress/script detection is heuristic friction + disclosure, not containment, and this run had host network/filesystem access", sandboxErr)
				log.Printf("orion: shell_exec: %s", sandboxWarn)
			} else {
				msg := sandboxRefusalMessage(sandboxErr, unavailable)
				log.Printf("orion: shell_exec: %s", msg)
				return "", 0, &ToolError{Tool: t.Name(), Kind: "denied", Err: errors.New(msg)}
			}
		}
	} else if t.mode.Full() {
		// Full access (P0-4, r214): unsandboxed by explicit
		// owner decision — main-user shell with host home and
		// network. Denylist, gate and env scrub already ran;
		// this is not the fallback opt-in and carries no
		// result warning. Log every run so the unconfined
		// state stays visible.
		log.Printf("orion: shell_exec: full access mode; running main-user shell without sandbox isolation — egress/script detection is heuristic friction + disclosure, not containment")
	} else {
		// Sandbox disabled: explicit off, or the KA warn-and-run
		// default when bwrap is missing. Log every unsandboxed
		// run, so the unconfined state is visible in the log, not
		// just in the file. (A zero sandbox.Config in tests hits
		// this branch too; the log line is the same fact: no
		// isolation.)
		log.Printf("orion: shell_exec: sandbox disabled; running command without sandbox isolation — egress/script detection is heuristic friction + disclosure, not containment (enable with `orion sandbox on` to confine shell_exec)")
	}
	// F-21 resource leg: wrap the FINAL command (after sandbox
	// Prepare rewrote it, or the plain /bin/sh on the
	// unsandboxed/fallback paths) with prlimit RLIMIT_NPROC =
	// baseline+budget, ceiling-clamped. prlimit absent / scan
	// failure degrades warn+continue (Atlas 7ddd6e0b); baseline
	// at the ceiling refuses. prlimit execs, so pid/pgid and
	// the Cancel pgid-kill below are unchanged.
	spawnWarn, err := limiter.apply(cmd, t.Name())
	if err != nil {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "denied", Err: err}
	}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	// Bound how long Run may wait for pipe-copying goroutines after kill.
	cmd.WaitDelay = 2 * time.Second
	outputLimit := t.outputLimit()
	var buf bytes.Buffer
	out := &cappedWriter{buf: &buf, limit: outputLimit}
	// One shared writer for both streams: exec gives the child a
	// single pipe for Stdout==Stderr, preserving combined ordering,
	// and cappedWriter's mutex makes the sharing race-free.
	cmd.Stdout = out
	cmd.Stderr = out

	err = cmd.Run()
	output, truncated, total := out.snapshot()
	if len(output) > outputLimit {
		output = output[:outputLimit]
		truncated = true
	}

	// Timeout takes precedence over a plain non-zero exit.
	// Error returns carry the run warnings (P2 r207): a degraded
	// run that times out must still disclose it in the result.
	if timeoutCtx.Err() == context.DeadlineExceeded {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "timeout", Err: withRunWarnings(fmt.Errorf("command timed out after %d seconds", timeout), sandboxWarn, spawnWarn)}
	}
	if ctx.Err() != nil {
		return "", 0, &ToolError{Tool: t.Name(), Kind: "timeout", Err: withRunWarnings(fmt.Errorf("context cancelled during execution: %w", ctx.Err()), sandboxWarn, spawnWarn)}
	}

	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return "", 0, &ToolError{Tool: t.Name(), Kind: "execution", Err: withRunWarnings(fmt.Errorf("failed to run command: %w", err), sandboxWarn, spawnWarn)}
		}
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("exit_code: %d\n", exitCode))
	sb.WriteString("output:\n")
	sb.WriteString(output)
	if truncated {
		// Keep the "[truncated]" marker (existing callers and tests
		// match on it) and add the true output size, which the
		// writer counted even for discarded bytes.
		sb.WriteString(fmt.Sprintf("\n[truncated] (output exceeded %d bytes; total output was %d bytes)", outputLimit, total))
	}
	if sandboxWarn != "" {
		sb.WriteString("\n[warning: " + sandboxWarn + "]")
	}
	if spawnWarn != "" {
		sb.WriteString("\n[warning: " + spawnWarn + "]")
	}
	if scriptIdentityLine != "" {
		sb.WriteString("\n[" + scriptIdentityLine + "]")
	}
	return sb.String(), exitCode, nil
}
