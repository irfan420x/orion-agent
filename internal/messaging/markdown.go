package messaging

import (
	"regexp"
	"strings"
)

// Markdown rendering per surface (Irfan 2026-12-29: ** was literal
// on Telegram). Telegram finals convert to HTML parse_mode with
// plain fallback on parse error; CLI strips markers. The control
// UI has no chat surface (location page only), nothing to render.

var (
	mdBoldRe   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdItalicRe = regexp.MustCompile(`\*([^*\n]+)\*`)
	mdCodeRe   = regexp.MustCompile("`([^`\n]+)`")
	mdLinkRe   = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^)\s]+)\)`)
	mdHeadRe   = regexp.MustCompile(`(?m)^#{1,6}\s+(.+)$`)
)

// MarkdownToTelegramHTML converts common model markdown to the
// Telegram HTML subset. Text is escaped first, so model HTML can
// never inject tags; only the converter's own tags appear.
func MarkdownToTelegramHTML(s string) string {
	var out []string
	inFence := false
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			if inFence {
				out = append(out, "</pre>")
			} else {
				out = append(out, "<pre>")
			}
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, escapeHTML(line))
			continue
		}
		line = mdHeadRe.ReplaceAllString(line, "**$1**")
		line = escapeHTML(line)
		line = mdCodeRe.ReplaceAllString(line, "<code>$1</code>")
		line = mdBoldRe.ReplaceAllString(line, "<b>$1</b>")
		line = mdItalicRe.ReplaceAllString(line, "<i>$1</i>")
		line = mdLinkRe.ReplaceAllStringFunc(line, func(m string) string {
			sub := mdLinkRe.FindStringSubmatch(m)
			// escapeHTML does not escape quotes; a quote in the
			// URL would break out of href. Percent-encode it.
			href := strings.ReplaceAll(sub[2], `"`, "%22")
			return `<a href="` + href + `">` + sub[1] + `</a>`
		})
		out = append(out, line)
	}
	if inFence {
		out = append(out, "</pre>")
	}
	return strings.Join(out, "\n")
}

// StripMarkdown renders markdown as plain terminal text (CLI):
// markers removed, link text kept with its URL, code kept.
func StripMarkdown(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		line = mdHeadRe.ReplaceAllString(line, "$1")
		line = mdLinkRe.ReplaceAllString(line, "$1 ($2)")
		line = mdBoldRe.ReplaceAllString(line, "$1")
		line = mdItalicRe.ReplaceAllString(line, "$1")
		line = mdCodeRe.ReplaceAllString(line, "$1")
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
