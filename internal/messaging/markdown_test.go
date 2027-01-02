package messaging

import (
	"strings"
	"testing"
)

func TestMarkdownToTelegramHTML(t *testing.T) {
	got := MarkdownToTelegramHTML("**সকাল:** বৃষ্টি <b>না</b> & `code` [link](https://example.com)\n# Head")
	for _, want := range []string{"<b>সকাল:</b>", "&lt;b&gt;না&lt;/b&gt; &amp;", "<code>code</code>", `<a href="https://example.com">link</a>`, "<b>Head</b>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("got %q, want contains %q", got, want)
		}
	}
	if strings.Contains(got, "**") {
		t.Fatalf("literal ** remains: %q", got)
	}
}

func TestStripMarkdownCLI(t *testing.T) {
	got := StripMarkdown("**সকাল:** `code` [link](https://example.com)\n# Head")
	want := "সকাল: code link (https://example.com)\nHead"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// TestMarkdownHrefQuoteBreak: a quote inside a link URL must not
// break out of the href attribute (attribute injection).
func TestMarkdownHrefQuoteBreak(t *testing.T) {
	got := MarkdownToTelegramHTML(`[x](https://example.com/"onclick="evil)`)
	if strings.Contains(got, `"onclick="`) {
		t.Fatalf("href quote-break: %q", got)
	}
	if !strings.Contains(got, `<a href="https://example.com/%22onclick=%22evil">x</a>`) {
		t.Fatalf("got %q, want quote-encoded href", got)
	}
}

func TestMarkdownLiteralRoundTrip(t *testing.T) {
	for _, v := range []struct{ input, plain, html string }{
		{"`a*b*c`", "a*b*c", "<code>a*b*c</code>"},
		{"2 * 3 * 4", "2 * 3 * 4", "2 * 3 * 4"},
		{"a*b*c", "a*b*c", "a*b*c"},
		{"```sh\n# keep\nx*y*z\n```", "# keep\nx*y*z", "<pre># keep\nx*y*z</pre>"},
		{"**Good** `**literal**`", "Good **literal**", "<b>Good</b> <code>**literal**</code>"},
	} {
		if got := StripMarkdown(v.input); got != v.plain {
			t.Errorf("CLI %q, want %q", got, v.plain)
		}
		if got := MarkdownToTelegramHTML(v.input); got != v.html {
			t.Errorf("HTML %q, want %q", got, v.html)
		}
	}
	for _, marker := range []string{"`", "```\n"} {
		end, tag := "`", "code"
		if len(marker) > 1 {
			end, tag = "\n```", "pre"
		}
		body := strings.Repeat("বাংলা🙂", 1100) + " **literal** & < >"
		text := marker + body + end
		parts := telegramMarkdownParts(text)
		if len(parts) < 2 || len(parts) != len(splitMessage(text)) {
			t.Fatalf("delivery accounting: %d", len(parts))
		}
		var restored strings.Builder
		for _, part := range parts {
			if !strings.HasPrefix(part, "<"+tag+">") || !strings.HasSuffix(part, "</"+tag+">") {
				t.Fatal("unbalanced code")
			}
			restored.WriteString(strings.TrimSuffix(strings.TrimPrefix(part, "<"+tag+">"), "</"+tag+">"))
		}
		if restored.String() != escapeHTML(body) {
			t.Error("literal lost across a chunk boundary")
		}
	}
}
