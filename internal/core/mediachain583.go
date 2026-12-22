package core

// r583 Lane A mediachain583: deterministic media chain (claim
// 3895ff37; Atlas a06ddbaa YouTube FAIL x2, 115923+120099 tok).
// Root cause: mediaplay580 is steer-only, so the play leg stayed
// with the model — snapshot (15k, rides every later prompt) then
// click, whose exactly-one finder refuses a#video-title by
// construction (every result matches). chainforce404/
// chainsynth409 never arm on a gan-chalao turn, so nothing forced
// the chain and the model wandered to the ceiling.
//
// Fix: pure core (strings/regexp/url only — Windows-ready, no OS
// layer) extracts the search query from the owner's own input and
// rewrites the model's first browser navigate/snapshot/click on a
// media-play turn into ONE deterministic chain call (results URL
// + first-video sentinel selector, browserargs.MediaChain583) at
// the same rewrite-before-classify seam as chainsynth409. The
// executor (tools/browser_mediachain583.go) extracts the first
// video href in-page, navigates the watch URL, verifies the
// title and returns a compact verdict — no snapshot dump to the
// model, no click denial path. A watch-URL navigate the model
// makes itself ends the chain (already playing); rewrites are
// bounded so a failing chain cannot loop. Non-media turns and
// non-browser calls are byte-identical.

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/permissions"
)

// mediaChainState583 is the per-turn media chain state, embedded
// in toolTurnState.
type mediaChainState583 struct {
	query    string // owner-derived search query; "" = not armed
	rewrites int
	done     bool   // watch page reached; chain no longer rewrites
	final    string // r623 deterministic final from the chain verdict
}

// mediaStop583 are latin filler/verb/noun/platform tokens removed
// from the owner input to leave the search query.
var mediaStop583 = map[string]bool{
	"ekta": true, "akta": true, "a": true, "an": true, "the": true,
	"some": true, "please": true, "koro": true, "kor": true,
	"gan": true, "song": true, "songs": true, "music": true,
	"video": true, "chalao": true, "chalaw": true, "bajao": true,
	"bajaw": true, "lagao": true, "shunao": true, "shonaw": true,
	"play": true, "youtube": true, "e": true, "te": true,
	"on": true, "in": true, "ta": true, "ti": true,
	// r874 medialisten874: listen-ask filler never searches.
	"ami": true, "shunte": true, "chai": true, "shunbo": true,
	"shunmu": true,
}

// mediaQuery583 derives the YouTube search query from the owner's
// media-play input: strip play verbs, media nouns, platform and
// filler, keep the rest (artist/title words). A bare bangla ask
// searches "bangla song"; a bare play ask searches "song".
func mediaQuery583(input string) string {
	s := strings.ToLower(input)
	for _, bn := range []string{"একটা", "একটি", "গান", "মিউজিক", "ভিডিও",
		"চালাও", "বাজাও", "লাগাও", "শোনাও", "প্লে কর", "ইউটিউব", "এ",
		// r874 medialisten874: listen-ask filler never searches.
		"আমি", "শুনতে", "চাই", "শুনবো", "শুনব"} {
		s = strings.ReplaceAll(s, bn, " ")
	}
	var keep []string
	for _, tok := range strings.Fields(s) {
		tok = strings.Trim(tok, ".,!?\"'()")
		if tok == "" || mediaStop583[tok] {
			continue
		}
		keep = append(keep, tok)
	}
	q := strings.Join(keep, " ")
	switch q {
	case "":
		return "song"
	case "bangla":
		return "bangla song"
	case "বাংলা":
		return "বাংলা গান"
	}
	return q
}

// armMediaChain583 arms the chain on a media-play turn only.
func (s *toolTurnState) armMediaChain583(input string) {
	// r878 spotifyplay878: this chain is YouTube-only; an
	// explicit Spotify ask must never arm it.
	if mediaPlayIntent580(input) && !mediaSpotify878(input) {
		s.mc583.query = mediaQuery583(input)
	}
}

// rewriteMediaChain583 rewrites one model browser call on an
// armed media turn into the deterministic chain call, or returns
// "" to leave the call untouched. The model's own results query
// wins over the extracted query (it may know the exact title).
func (s *toolTurnState) rewriteMediaChain583(toolName, arguments string) string {
	// r623 mediafinal623: rewrite ONCE. A second rewrite is the
	// repeat-navigate loop Atlas saw live; the recorded verdict
	// ends the turn deterministically instead.
	if s.mc583.query == "" || s.mc583.done || s.mc583.rewrites >= 1 {
		return ""
	}
	if permissions.NormalizeToolName(toolName) != "browser" {
		return ""
	}
	a, err := browserargs.Parse([]byte(arguments))
	if err != nil || a.MediaChain583() {
		return ""
	}
	query := s.mc583.query
	switch a.Action {
	case "snapshot", "click":
		// The two denial/dump paths Atlas saw: replace outright.
	case "navigate":
		u, uerr := url.Parse(strings.TrimSpace(a.URL))
		if uerr != nil || !browserargs.YouTubeHost583(u.Host) {
			return "" // model is going elsewhere; not ours to force
		}
		if u.Path == "/watch" {
			s.mc583.done = true // already playing; chain complete
			return ""
		}
		if q := strings.TrimSpace(u.Query().Get("search_query")); q != "" {
			query = q
		}
	default:
		return ""
	}
	s.mc583.rewrites++
	out, err := json.Marshal(map[string]any{
		"action":   "navigate",
		"url":      "https://www.youtube.com/results?search_query=" + url.QueryEscape(query),
		"selector": browserargs.MediaFirstVideoSelector583,
		"wait_ms":  2000,
	})
	if err != nil {
		return ""
	}
	return string(out)
}
