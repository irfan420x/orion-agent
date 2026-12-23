package tools

import "testing"

// portaldecode1237: url.Parse already percent-decodes u.Path once,
// so a portal file literally named "a%20b.png" arrives as
// file:///home/u/a%2520b.png and must resolve to /home/u/a%20b.png.
// A second PathUnescape resolved it to "/home/u/a b.png" — a
// different file, which copyPortalCapture then copies and deletes
// when under home.
func TestPortalURIToPathSingleDecode1237(t *testing.T) {
	for uri, want := range map[string]string{
		"file:///home/u/Pictures/a%2520b.png":        "/home/u/Pictures/a%20b.png",
		"file:///home/u/Pictures/a%252fb.png":        "/home/u/Pictures/a%2fb.png",
		"file:///home/u/Pictures/Screenshot%20x.png": "/home/u/Pictures/Screenshot x.png",
	} {
		path, err := portalURIToPath(uri)
		if err != nil || path != want {
			t.Errorf("portalURIToPath(%q) = %q, %v; want %q", uri, path, err, want)
		}
	}
}
