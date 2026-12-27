package browserargs

// F19 media first-video leg, explicit only: a provider-proposed
// navigate to a YouTube results URL carrying exactly the
// first-video selector (and no type value / click text) opens
// the first result: the executor extracts the first video href
// in-page, navigates the watch URL and verifies the title,
// returning a compact verdict with no snapshot. Orion never
// substitutes this shape for a snapshot/click/navigate the
// provider proposed. The selector is a sentinel agreed by the
// tool description, gate (card wording) and executor — it is
// never run through the click finder, whose exactly-one rule
// refuses it by construction (every result matches).

import (
	"net/url"
	"strings"
)

// MediaFirstVideoSelector583 is the sentinel selector for the
// explicit first-video leg.
const MediaFirstVideoSelector583 = "ytd-video-renderer a#video-title"

// YouTubeHost583 reports whether host is a YouTube web host the
// media chain may act on.
func YouTubeHost583(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "youtube.com", "www.youtube.com", "m.youtube.com":
		return true
	}
	return false
}

// MediaChain583 reports whether this call is the explicit
// first-video leg (see file header).
func (a Args) MediaChain583() bool {
	if a.Action != "navigate" || a.Selector != MediaFirstVideoSelector583 ||
		a.Value != "" || a.Text != "" {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(a.URL))
	if err != nil || u.Scheme != "https" || !YouTubeHost583(u.Host) {
		return false
	}
	return u.Path == "/results"
}
