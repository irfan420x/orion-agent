package tools

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

// Env-scrub residuals round 4 (r251, on main abe5277e): resid-250
// note's named next census plus direct twins — graphics driver
// load, ImageMagick/Ghostscript/fontconfig config+module load,
// desktop module load, mailcap/TeX program+input substitution,
// notebook startup, Postgres/valgrind config+opts, build/plugin
// code load, data-plugin/runtime load, and wine/audio/session/
// systemd program+daemon names (MAILCAPS, FONTCONFIG_FILE and
// JUPYTER_CONFIG_DIR/PATH probe-verified live; LESS excluded —
// log-file write not reproduced locally). Exact names only:
// near-names and owner residuals (ENV, DISPLAY, JAVA_HOME,
// MAGICK_HOME, WINEPREFIX) stay byte-identical; full mode
// verbatim. Values are fake.
func TestScrubEnvResidual4InjectionVars(t *testing.T) {
	dropped := map[string]string{
		// Graphics drivers.
		"VK_ICD_FILENAMES":            "/tmp/fake-vk-icd-filenames-251",
		"VK_LAYER_PATH":               "/tmp/fake-vk-layer-path-251",
		"VK_ADD_LAYER_PATH":           "/tmp/fake-vk-add-layer-path-251",
		"VK_INSTANCE_LAYERS":          "fake251",
		"LIBGL_DRIVERS_PATH":          "/tmp/fake-libgl-drivers-path-251",
		"LIBVA_DRIVERS_PATH":          "/tmp/fake-libva-drivers-path-251",
		"VDPAU_DRIVER_PATH":           "/tmp/fake-vdpau-driver-path-251",
		"MESA_LOADER_DRIVER_OVERRIDE": "fake251",
		// Image/PS/font.
		"MAGICK_CONFIGURE_PATH":     "/tmp/fake-magick-configure-path-251",
		"MAGICK_CODER_MODULE_PATH":  "/tmp/fake-magick-coder-module-path-251",
		"MAGICK_FILTER_MODULE_PATH": "/tmp/fake-magick-filter-module-path-251",
		"GS_LIB":                    "/tmp/fake-gs-lib-251",
		"FONTCONFIG_FILE":           "/tmp/fake-fontconfig-file-251",
		"FONTCONFIG_PATH":           "/tmp/fake-fontconfig-path-251",
		// Desktop modules.
		"GDK_PIXBUF_MODULE_FILE": "/tmp/fake-gdk-pixbuf-module-file-251",
		"QML2_IMPORT_PATH":       "/tmp/fake-qml2-import-path-251",
		"QML_IMPORT_PATH":        "/tmp/fake-qml-import-path-251",
		// Mail/TeX.
		"MAILCAPS":  "/tmp/fake-mailcaps-251",
		"TEXINPUTS": "/tmp/fake-texinputs-251",
		"BIBINPUTS": "/tmp/fake-bibinputs-251",
		"BSTINPUTS": "/tmp/fake-bstinputs-251",
		"TEXMFHOME": "/tmp/fake-texmfhome-251",
		"TEXMFCNF":  "/tmp/fake-texmfcnf-251",
		// Notebook.
		"IPYTHONDIR":         "/tmp/fake-ipythondir-251",
		"JUPYTER_CONFIG_DIR": "/tmp/fake-jupyter-config-dir-251",
		"JUPYTER_PATH":       "/tmp/fake-jupyter-path-251",
		"JUPYTER_DATA_DIR":   "/tmp/fake-jupyter-data-dir-251",
		// DB/valgrind.
		"PGSERVICEFILE": "/tmp/fake-pgservicefile-251",
		"PGSYSCONFDIR":  "/tmp/fake-pgsysconfdir-251",
		"PGOPTIONS":     "-c search_path=fake251",
		"VALGRIND_OPTS": "--log-file=/tmp/fake-vg-251.log",
		"VALGRIND_LIB":  "/tmp/fake-valgrind-lib-251",
		// Build/plugin.
		"BAZELRC":                  "/tmp/fake-bazelrc-251",
		"CMAKE_PREFIX_PATH":        "/tmp/fake-cmake-prefix-path-251",
		"CMAKE_MODULE_PATH":        "/tmp/fake-cmake-module-path-251",
		"HELM_PLUGINS":             "/tmp/fake-helm-plugins-251",
		"FACTERLIB":                "/tmp/fake-facterlib-251",
		"ANSIBLE_COLLECTIONS_PATH": "/tmp/fake-ansible-collections-path-251",
		"ANSIBLE_ROLES_PATH":       "/tmp/fake-ansible-roles-path-251",
		"ANSIBLE_LIBRARY":          "/tmp/fake-ansible-library-251",
		"ANSIBLE_FILTER_PLUGINS":   "/tmp/fake-ansible-filter-plugins-251",
		"ANSIBLE_CALLBACK_PLUGINS": "/tmp/fake-ansible-callback-plugins-251",
		"ANSIBLE_LOOKUP_PLUGINS":   "/tmp/fake-ansible-lookup-plugins-251",
		// Data-plugin/runtime.
		"GDAL_DRIVER_PATH":   "/tmp/fake-gdal-driver-path-251",
		"HDF5_PLUGIN_PATH":   "/tmp/fake-hdf5-plugin-path-251",
		"NETCDF_PLUGIN_PATH": "/tmp/fake-netcdf-plugin-path-251",
		"MONO_PATH":          "/tmp/fake-mono-path-251",
		// Wine/audio/session/systemd.
		"WINEPATH":                "/tmp/fake-winepath-251",
		"WINELOADER":              "/tmp/fake-wine-251",
		"WINESERVER":              "/tmp/fake-wine-251",
		"ALSA_PLUGIN_DIR":         "/tmp/fake-alsa-plugin-dir-251",
		"SPA_PLUGIN_DIR":          "/tmp/fake-spa-plugin-dir-251",
		"PULSE_SERVER":            "unix:path=/tmp/fake-bus-251",
		"PULSE_COOKIE":            "/tmp/fake-pulse-cookie-251",
		"DBUS_SYSTEM_BUS_ADDRESS": "unix:path=/tmp/fake-bus-251",
		"SYSTEMD_UNIT_PATH":       "/tmp/fake-systemd-unit-path-251",
		"SYSTEMD_SYSVINIT_PATH":   "/tmp/fake-systemd-sysvinit-path-251",
	}
	for name, value := range dropped {
		t.Setenv(name, value)
	}
	kept := map[string]string{
		"VK_ICD_FILENAMES_EXTRA": "/tmp/fake-vk-extra-251",
		"MY_MAILCAPS":            "/tmp/fake-my-mailcap-251",
		"TEXINPUTS_EXTRA":        "/tmp/fake-tex-extra-251",
		"PGOPTIONS_EXTRA":        "fake-pgopt-extra-251",
		"VALGRIND_OPTS_EXTRA":    "fake-vg-extra-251",
		"BAZELRC_EXTRA":          "/tmp/fake-bazel-extra-251",
		"ANSIBLE_LIBRARY_EXTRA":  "/tmp/fake-ansible-extra-251",
		"ENV":                    "production",
		"PATH":                   "/usr/bin:/bin",
		"HOME":                   "/tmp",
		"SHELL":                  "/bin/sh",
		"DISPLAY":                ":0",
		"WAYLAND_DISPLAY":        "wayland-0",
		"XDG_RUNTIME_DIR":        "/tmp/fake-xdg-251",
		"LANG":                   "en_US.UTF-8",
		"TZ":                     "Asia/Singapore",
		"MANPATH":                "/usr/share/man",
		"TERMINFO":               "/usr/share/terminfo",
		"JAVA_HOME":              "/usr/lib/jvm/fake-251",
		"GOROOT":                 "/usr/local/go",
		"RUSTFLAGS":              "-C fake251",
		"CC":                     "cc",
		"MAGICK_HOME":            "/usr/lib/fake-magick-251",
		"GS_FONTPATH":            "/usr/share/fonts",
		"JUPYTER_RUNTIME_DIR":    "/tmp/fake-jupyter-runtime-251",
		"WINEPREFIX":             "/tmp/fake-wineprefix-251",
		"DOCKER_TLS_VERIFY":      "1",
		"SHELLOPTS":              "braceexpand:hashall",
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
	for _, name := range []string{"VK_ICD_FILENAMES", "MAILCAPS", "FONTCONFIG_FILE", "JUPYTER_PATH", "PGOPTIONS", "VALGRIND_OPTS", "BAZELRC", "DBUS_SYSTEM_BUS_ADDRESS"} {
		if !strings.Contains(full, name+"="+dropped[name]) {
			t.Errorf("full mode dropped %s, want verbatim", name)
		}
	}
}
