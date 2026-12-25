package core

// sentinelleak1345 (Flag2): the greet1341 escape sentinel
// (directNeedsTools1341) is framework protocol, never user
// text. greet1341 intercepted it only on the completed
// response with an exact-trim match, but streaming chunks
// were forwarded to the caller as they arrived — so the
// Telegram edited message rendered the sentinel (and its
// forming prefixes, split across chunks) live before the
// escape ran. Final-answer variants ("ORION_NEEDS_TOOLS.",
// backticked, lower case), a sentinel repeated on the
// escape step, and sentinel text inside tool-step content
// rendered by PartialSummary leaked the same way.
//
// Fix, deterministic protocol suppression only: every
// streamed step passes through a filter that scrubs
// complete occurrences and holds back any suffix that
// could still become the sentinel; sentinel-only replies
// (tolerant of surrounding punctuation/backticks/case)
// escape on any step, bounded; recorded/final/partial
// text is scrubbed before delivery. Innocent text that
// merely resembles a prefix is delivered byte-identical.

import "strings"

// scrubSentinel1345 removes every occurrence of the
// sentinel, case-insensitively. Text without it is
// returned byte-identical; when a removal leaves doubled
// spaces or empty backticks behind, those are tidied.
func scrubSentinel1345(s string) string {
	token := directNeedsTools1341
	if len(s) < len(token) {
		return s
	}
	var b strings.Builder
	removed := false
	for i := 0; i < len(s); {
		if i+len(token) <= len(s) && strings.EqualFold(s[i:i+len(token)], token) {
			removed = true
			i += len(token)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	if !removed {
		return s
	}
	out := b.String()
	out = strings.ReplaceAll(out, "``", "")
	for strings.Contains(out, "  ") {
		out = strings.ReplaceAll(out, "  ", " ")
	}
	return out
}

// sentinelOnly1345 reports whether content is nothing but
// the sentinel — tolerant of surrounding whitespace,
// backticks/quotes and trailing punctuation, and of a
// stream truncated mid-token ("ORION_NEED" alone). A
// short innocent word that is merely a prefix ("ORION")
// is not sentinel-only.
func sentinelOnly1345(content string) bool {
	t := strings.Trim(content, " \t\r\n`'\"*_")
	t = strings.TrimRight(t, "!.?,।…")
	t = strings.Trim(t, " \t\r\n`'\"*_")
	if t == "" {
		return false
	}
	if strings.EqualFold(t, directNeedsTools1341) {
		return true
	}
	// Truncated mid-token: at least "ORION_" — the
	// underscore makes it protocol, not a word.
	return len(t) >= len("ORION_") && len(t) < len(directNeedsTools1341) &&
		strings.EqualFold(t, directNeedsTools1341[:len(t)])
}

// sentinelStreamFilter1345 sits between provider.Stream
// and the caller's chunk callback for one provider
// attempt. Complete sentinel occurrences are scrubbed
// before anything is emitted; a suffix that is still a
// proper prefix of the sentinel is held back, so the
// edited message never shows the token forming, however
// the provider splits its chunks. flushed counts chunks
// actually delivered (the failover guard: held text has
// not reached the user, so a failed attempt may retry).
type sentinelStreamFilter1345 struct {
	fn      func(chunk string) error
	buf     string
	flushed int
}

func (f *sentinelStreamFilter1345) write(chunk string) error {
	f.buf = scrubSentinel1345(f.buf + chunk)
	hold := sentinelHoldback1345(f.buf)
	emit := f.buf[:len(f.buf)-hold]
	f.buf = f.buf[len(f.buf)-hold:]
	if emit == "" {
		return nil
	}
	f.flushed++
	return f.fn(emit)
}

// flush releases the held suffix at the end of a
// successful step. It is dropped when the step's whole
// content was the sentinel (the escape runs next; the
// user must never see it) or when it is a recognisable
// partial token ("ORION_" or longer — protocol, not a
// word). An innocent short suffix ("o", "ORION") is
// delivered, so joined chunks stay byte-identical.
func (f *sentinelStreamFilter1345) flush(stepContent string) error {
	held := scrubSentinel1345(f.buf)
	f.buf = ""
	if held == "" || sentinelOnly1345(stepContent) {
		return nil
	}
	if len(held) >= len("ORION_") && sentinelHoldback1345(held) == len(held) {
		return nil
	}
	f.flushed++
	return f.fn(held)
}

// sentinelHoldback1345 returns the length of the longest
// suffix of s that is a proper prefix of the sentinel
// (case-insensitive) — the part that must not be emitted
// yet because the next chunk could complete the token.
func sentinelHoldback1345(s string) int {
	max := len(directNeedsTools1341) - 1
	if len(s) < max {
		max = len(s)
	}
	for n := max; n > 0; n-- {
		if strings.EqualFold(s[len(s)-n:], directNeedsTools1341[:n]) {
			return n
		}
	}
	return 0
}
