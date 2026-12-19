package tools

// r583 mediachain583 executor leg: the navigate already landed on
// the YouTube results page (origin + readable checks in
// browserNavigateChain379b ran first). Extract the first visible
// video href+title in-page with a FIXED script (no model input),
// validate it in Go (same YouTube host class, /watch?v= only),
// navigate the watch URL on the same connection, verify the
// landed title, and return a compact verdict. No snapshot dump,
// no click finder (its exactly-one rule refuses a#video-title by
// construction — Atlas a06ddbaa). Failure is a compact honest
// verdict, never a snapshot fallback.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
)

// browserMediaExtract583Script polls briefly for the first
// visible video result anchor (results render async) and returns
// only its href and title text.
const browserMediaExtract583Script = `/*mediachain583-extract*/ (async () => {
  const deadline = Date.now() + 4000;
  while (Date.now() < deadline) {
    const anchors = document.querySelectorAll("ytd-video-renderer a#video-title, a#video-title");
    for (const a of anchors) {
      const href = a.href || "";
      const r = a.getBoundingClientRect();
      if (href.includes("/watch?v=") && r.width > 0 && r.height > 0) {
        return JSON.stringify({ok: true, href: href, title: (a.getAttribute("title") || a.textContent || "").trim()});
      }
    }
    await new Promise(res => setTimeout(res, 250));
  }
  return JSON.stringify({ok: false, error: "no video result on the results page"});
})()`

// browserMediaTitle583Script reads the landed watch page title.
const browserMediaTitle583Script = `/*mediachain583-title*/ JSON.stringify({title: document.title || "", url: location.href})`

// browserMediaChain583 runs the media leg after the results
// navigate landed and origin/readable checks passed. head is the
// chain verdict prefix from browserNavigateChain379b.
func (t *browserTool) browserMediaChain583(ctx context.Context, conn browserSessionConn, a browserargs.Args, settle func() error, head string) (string, error) {
	raw, err := conn.evaluate(ctx, browserMediaExtract583Script)
	if err != nil {
		return head + "; media chain NOT opened: first-video extract failed; retry the navigate.", nil
	}
	var res struct {
		OK    bool   `json:"ok"`
		Href  string `json:"href"`
		Title string `json:"title"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil || !res.OK {
		reason := "no video result found"
		if err == nil && res.Error != "" {
			reason = sanitizeSessionField(res.Error, 120)
		}
		return head + fmt.Sprintf("; media chain NOT opened: %s; navigate results with a different search_query to retry.", reason), nil
	}
	watch, ok := canonicalWatchURL583(res.Href)
	if !ok {
		return head + "; media chain NOT opened: first result href was not a YouTube watch URL; retry with a different search_query.", nil
	}
	if err := conn.navigate(ctx, watch); err != nil {
		return head + "; media chain NOT opened: watch navigate failed; retry the navigate.", nil
	}
	if err := settle(); err != nil {
		return "", t.sessionError("execution", "%v", err)
	}
	title := sanitizeSessionField(res.Title, 120)
	verified := ""
	if rawTitle, terr := conn.evaluate(ctx, browserMediaTitle583Script); terr == nil {
		var tres struct {
			Title string `json:"title"`
			URL   string `json:"url"`
		}
		if json.Unmarshal([]byte(rawTitle), &tres) == nil {
			landed := strings.TrimSpace(strings.TrimSuffix(tres.Title, " - YouTube"))
			if landed != "" && landed != "YouTube" {
				title = sanitizeSessionField(landed, 120)
				verified = " (title verified on the watch page)"
			}
		}
	}
	if title == "" {
		title = "first video result"
	}
	return head + fmt.Sprintf("; media chain opened first video result %q at %s%s. Answer from this verdict; do not snapshot or click.", title, watch, verified), nil
}

// canonicalWatchURL583 validates an extracted href and rebuilds
// the canonical watch URL from its video id only (no other query
// parameters ride along).
func canonicalWatchURL583(href string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil || u.Scheme != "https" || !browserargs.YouTubeHost583(u.Host) || u.Path != "/watch" {
		return "", false
	}
	v := strings.TrimSpace(u.Query().Get("v"))
	if v == "" || len(v) > 64 {
		return "", false
	}
	return "https://www.youtube.com/watch?v=" + url.QueryEscape(v), true
}
