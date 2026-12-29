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
