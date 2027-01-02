package messaging

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Recognize literals and formatting on the original text. Never reparse
// generated HTML, a link destination, or the contents of a code span.
var mdSpan = regexp.MustCompile("`([^`\\n]+)`|" +
	`\[([^\]\n]+)\]\((https?://[^)\s]+)\)|\*\*([^*\n]+)\*\*|\*([^*\n]+)\*`)
var mdHeading = regexp.MustCompile(`^#{1,6}[ \t]+`)

func MarkdownToTelegramHTML(text string) string {
	return renderMarkdown(text, []string{text}, true)[0]
}

func StripMarkdown(text string) string {
	return renderMarkdown(text, []string{text}, false)[0]
}

// Retain the original splitMessage boundaries. SentParts from a failed
// delivery must still point to exactly the same unconfirmed source.
func telegramMarkdownParts(text string) []string {
	return renderMarkdown(text, splitMessage(text), true)
}

func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_'
}

// Each emit covers a literal interval in source order. A span that crosses
// a delivery boundary is closed there and reopened in the next chunk.
func renderMarkdown(text string, chunks []string, telegram bool) []string {
	if len(chunks) == 0 {
		return nil
	}
	var b strings.Builder
	out := make([]string, len(chunks))
	part, end := 0, len(chunks[0])
	emit := func(lo, hi int, open, close string) {
		for lo < hi {
			for lo >= end && part+1 < len(chunks) {
				out[part] = b.String()
				b.Reset()
				part++
				end += len(chunks[part])
			}
			next := min(hi, end)
			if next <= lo {
				break
			}
			if telegram {
				b.WriteString(open)
				b.WriteString(escapeHTML(text[lo:next]))
				b.WriteString(close)
			} else {
				b.WriteString(text[lo:next])
			}
			lo = next
		}
	}
	inline := func(start, stop int) {
		line := text[start:stop]
		if h := mdHeading.FindStringIndex(line); h != nil {
			start += h[1]
			line = line[h[1]:]
			if telegram && !strings.ContainsAny(line, "*`[") {
				emit(start, stop, "<b>", "</b>")
				return
			}
		}
		cursor := start
		for _, m := range mdSpan.FindAllStringSubmatchIndex(line, -1) {
			lo, hi := start+m[0], start+m[1]
			var a, z int
			var open, close string
			switch {
			case m[2] >= 0:
				a, z, open, close = m[2], m[3], "<code>", "</code>"
			case m[4] >= 0:
				a, z = m[4], m[5]
				url := strings.ReplaceAll(escapeHTML(line[m[6]:m[7]]), `"`, "%22")
				open, close = `<a href="`+url+`">`, "</a>"
			case m[8] >= 0:
				a, z, open, close = m[8], m[9], "<b>", "</b>"
			default:
				a, z = m[10], m[11]
				prev, _ := utf8.DecodeLastRuneInString(line[:m[0]])
				next, _ := utf8.DecodeRuneInString(line[m[1]:])
				if wordRune(prev) || wordRune(next) || strings.TrimSpace(line[a:z]) != line[a:z] {
					continue
				}
				open, close = "<i>", "</i>"
			}
			emit(cursor, lo, "", "")
			emit(start+a, start+z, open, close)
			if !telegram && m[4] >= 0 {
				b.WriteString(" (")
				b.WriteString(line[m[6]:m[7]])
				b.WriteByte(')')
			}
			cursor = hi
		}
		emit(cursor, stop, "", "")
	}
	// Fence delimiters occupy their own lines. Preserve all interior
	// characters including indentation, shell comments and trailing spaces.
	fenceStart := -1
	written := false
	for start := 0; start <= len(text); {
		stop := strings.IndexByte(text[start:], '\n')
		if stop < 0 {
			stop = len(text)
		} else {
			stop += start
		}
		fence := strings.HasPrefix(strings.TrimSpace(text[start:stop]), "```")
		if fenceStart >= 0 {
			if fence || stop == len(text) {
				finish := stop
				if fence {
					finish = max(fenceStart, start-1)
				}
				if finish > fenceStart {
					if written {
						emit(fenceStart-1, fenceStart, "", "")
					}
					emit(fenceStart, finish, "<pre>", "</pre>")
					written = true
				}
				fenceStart = -1
			}
		} else if fence {
			fenceStart = stop + 1
		} else {
			if written && start > 0 {
				emit(start-1, start, "", "")
			}
			inline(start, stop)
			written = true
		}
		start = stop + 1
	}
	out[part] = b.String()
	if telegram {
		for i, s := range out {
			// A split may leave only a fence delimiter in one source part.
			if strings.TrimSpace(s) == "" {
				out[i] = escapeHTML(chunks[i])
			}
		}
	}
	return out
}
