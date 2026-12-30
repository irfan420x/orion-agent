package tools

// Portal Screenshot backend: org.freedesktop.portal.Screenshot
// (version 2) over the session D-Bus.
//
// Why this backend exists (owner live failure 2026-12-14):
// GNOME denies the org.gnome.Shell.Screenshot D-Bus API that
// gnome-screenshot uses, so on GNOME Wayland the sanctioned
// capture route is the xdg-desktop-portal Screenshot interface.
// The portal may show a consent dialog (implementation-defined;
// interactive=false asks for a plain full-screen capture, no
// area picker) — that dialog is the desktop's own gate, on top
// of Orion's approval + sensitive-window gates, never instead
// of them. This is NOT portal ScreenCast/PipeWire (continuous
// capture, still not vendored — see docs/screenshot-wayland.md):
// Screenshot is the one-shot interface and returns a file URI.
//
// Protocol: Screenshot(parent_window, options) returns a request
// handle object path immediately; the result arrives as a
// Response(response, results) signal on that handle, with
// results["uri"] on success (response 0), 1 = cancelled by the
// user, 2 = ended some other way.
//
// The Response signal is sent UNICAST to the caller's unique bus
// name, so a separate `gdbus monitor` process can never receive it
// (the first implementation did exactly that and timed out live:
// "portal Screenshot response did not arrive"). The exchange runs in
// the embedded Python gi helper portal_screenshot.py on one Gio bus
// connection (the repo already ships Python helpers for KWin/AT-SPI;
// go.mod stays zero-dependency stdlib). The helper prints one JSON
// object {code, uri}; this file parses it and copies the portal's
// file into the chain's raw path.
//
// Everything downstream — decode bounds, crop, scale, encode,
// sensitive check already done, budget already charged — is the
// shared chain pipeline.

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

//go:embed portal_screenshot.py
var portalHelperSource string

const (
	portalDest       = "org.freedesktop.portal.Desktop"
	portalObjectPath = "/org/freedesktop/portal/desktop"
	// portalCaptureTimeout bounds the whole portal exchange.
	// Longer than the CLI backends' 15 s: a consent dialog
	// waits for a human click. Still bounded, and the caller's
	// context (ground's budget, the agent step timeout) cuts
	// it earlier when that is tighter.
	portalCaptureTimeout = 60 * time.Second
	// portalHelperFile is the helper's name under ~/.orion.
	portalHelperFile = "portal-screenshot-helper.py"
)

// portalProbeArgs introspects the portal object; the probe only
// passes when the Screenshot interface is actually offered (a
// gdbus binary with no portal service behind it must fall
// through, not fail the capture).
var portalProbeArgs = []string{
	"introspect", "--session",
	"--dest", portalDest,
	"--object-path", portalObjectPath,
}

func portalProbeCheck(out string) bool {
	return strings.Contains(out, "interface org.freedesktop.portal.Screenshot")
}

// portalHelperResult is the JSON object portal_screenshot.py prints.
type portalHelperResult struct {
	Code  *int   `json:"code"`
	URI   string `json:"uri"`
	Error string `json:"error"`
}

// parsePortalHelperOutput decodes the helper's stdout. A nil code is
// a failure here, never a capture: the helper prints {"code": N} only
// after it has seen a Response.
func parsePortalHelperOutput(out string) (code int, uri string, err error) {
	line := strings.TrimSpace(out)
	if line == "" {
		return 0, "", fmt.Errorf("portal helper produced no output")
	}
	// The helper prints exactly one JSON line; keep the last line in
	// case anything else (gi warnings) landed on stdout first.
	if i := strings.LastIndexByte(line, '\n'); i != -1 {
		line = line[i+1:]
	}
	var r portalHelperResult
	if jerr := json.Unmarshal([]byte(line), &r); jerr != nil {
		return 0, "", fmt.Errorf("portal helper output unparseable: %s", truncateForError(line))
	}
	if r.Error != "" {
		return 0, "", fmt.Errorf("portal Screenshot: %s", r.Error)
	}
	if r.Code == nil {
		return 0, "", fmt.Errorf("portal helper reported no response code")
	}
	return *r.Code, r.URI, nil
}

// defaultPortalCapture runs the portal exchange through the embedded
// Python gi helper and copies the captured PNG into rawPath. It is the
// screenshotTool.portalCapture seam's default; tests stub the seam.
func (t *screenshotTool) defaultPortalCapture(ctx context.Context, rawPath string) error {
	helperPath, err := installEmbeddedHelper(t.homeDir, portalHelperFile, portalHelperSource)
	if err != nil {
		return fmt.Errorf("portal helper install: %w", err)
	}
	timeout := portalCaptureTimeout
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d < timeout {
			timeout = d
		}
	}
	if timeout <= 0 {
		return ctx.Err()
	}
	out, err := runHelperProcess(ctx, "python3",
		[]string{helperPath, strconv.FormatFloat(timeout.Seconds(), 'f', 1, 64)}, timeout+5*time.Second)
	if err != nil {
		return fmt.Errorf("portal helper failed: %w", err)
	}
	code, uri, perr := parsePortalHelperOutput(string(out))
	if perr != nil {
		return perr
	}
	switch code {
	case 0:
		if uri == "" {
			return fmt.Errorf("portal Screenshot succeeded without a uri")
		}
		return t.copyPortalCapture(uri, rawPath)
	case 1:
		return fmt.Errorf("portal Screenshot cancelled (consent dialog declined)")
	default:
		return fmt.Errorf("portal Screenshot ended with response %d", code)
	}
}

// portalURIToPath converts the portal's file:// URI to a local
// path. Anything else — a remote host, another scheme, a NUL — is
// refused: the portal writes a local file, and a URI that says
// otherwise is not a capture we copy.
func portalURIToPath(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", fmt.Errorf("portal Screenshot uri unparseable: %w", err)
	}
	if u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return "", fmt.Errorf("portal Screenshot uri is not a local file: %s", truncateForError(uri))
	}
	// url.Parse already percent-decoded u.Path once; decoding
	// again would resolve a literal "%20" in the portal's file
	// name to a space — a different file, which copyPortalCapture
	// then copies and deletes under home (portaldecode1237).
	path := u.Path
	if path == "" || strings.ContainsRune(path, '\x00') {
		return "", fmt.Errorf("portal Screenshot uri path invalid: %s", truncateForError(uri))
	}
	return filepath.Clean(path), nil
}

// copyPortalCapture copies the portal's file into the chain's raw
// path under the raw-size bound (0600, exclusive — the chain
// removed any previous attempt's file), then removes the portal's
// own copy when it lives under the home dir so no duplicate screen
// copy lingers in ~/Pictures.
func (t *screenshotTool) copyPortalCapture(uri, rawPath string) error {
	src, err := portalURIToPath(uri)
	if err != nil {
		return err
	}
	// statecap30 r279: O_NONBLOCK + fd regular/size check —
	// Stat-then-plain-Open re-resolved the name and blocked
	// forever on a FIFO swap; size now describes the held fd.
	// Symlink-to-regular (portal-named) preserved.
	in, err := filelock.OpenFile(src, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return fmt.Errorf("portal Screenshot file unreadable: %w", err)
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("portal Screenshot file unreadable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("portal Screenshot file is not a regular file; refusing to copy")
	}
	if info.Size() > screenshotMaxRawBytes {
		return fmt.Errorf("%w: portal capture is %d bytes (cap %d bytes)", errScreenshotRawTooLarge, info.Size(), screenshotMaxRawBytes)
	}
	out, err := os.OpenFile(rawPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("cannot write portal capture: %w", err)
	}
	written, copyErr := io.Copy(out, io.LimitReader(in, screenshotMaxRawBytes+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil || written > screenshotMaxRawBytes {
		_ = os.Remove(rawPath)
		if written > screenshotMaxRawBytes {
			return fmt.Errorf("%w: portal capture over %d bytes", errScreenshotRawTooLarge, screenshotMaxRawBytes)
		}
		return fmt.Errorf("cannot copy portal capture: %v", firstErr(copyErr, closeErr))
	}
	if home, herr := t.homeDir(); herr == nil && home != "" && within(src, home) {
		_ = os.Remove(src)
	}
	return nil
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
