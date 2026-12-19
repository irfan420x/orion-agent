package messaging

import (
	"strings"
	"testing"
	"unicode/utf16"
)

// utf16split638: Telegram's 4096 limit is UTF-16 code units, not
// runes. Astral-plane runes (most emoji) count 2, so a reply the
// rune cap passes can still be rejected MESSAGE_TOO_LONG.
func utf16Units(s string) int { return len(utf16.Encode([]rune(s))) }

func TestSplitMessageUTF16Units638(t *testing.T) {
	// 3000 emoji = 3000 runes (under the old rune cap, one chunk)
	// but 6000 UTF-16 units: must split, 2048 + 952.
	text := strings.Repeat("😀", 3000)
	chunks := splitMessage(text)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2", len(chunks))
	}
	if got := len([]rune(chunks[0])); got != 2048 {
		t.Errorf("chunk0 = %d emoji, want 2048 (4096 units)", got)
	}
	for i, c := range chunks {
		if u := utf16Units(c); u > MaxMessageLength {
			t.Errorf("chunk %d = %d UTF-16 units, over %d", i, u, MaxMessageLength)
		}
	}
	if strings.Join(chunks, "") != text {
		t.Error("chunks do not reassemble")
	}

	// Mixed: hard cut must land on the unit budget, not rune 4096
	// (4090 a + 6 emoji = 4102 units would still be rejected).
	mixed := strings.Repeat("a", 4090) + strings.Repeat("😀", 10)
	chunks = splitMessage(mixed)
	if len(chunks) != 2 || utf16Units(chunks[0]) != MaxMessageLength {
		t.Fatalf("mixed chunks = %d units0 = %d, want 2 chunks, first exactly %d units",
			len(chunks), utf16Units(chunks[0]), MaxMessageLength)
	}
	if strings.Join(chunks, "") != mixed {
		t.Error("mixed chunks do not reassemble")
	}

	// Exactly at the unit cap stays one chunk; one emoji over splits.
	if got := splitMessage(strings.Repeat("😀", 2048)); len(got) != 1 {
		t.Errorf("2048 emoji chunks = %d, want 1", len(got))
	}
	if got := splitMessage(strings.Repeat("😀", 2049)); len(got) != 2 {
		t.Errorf("2049 emoji chunks = %d, want 2", len(got))
	}

	// Innocents pinned: BMP text (ASCII, Bengali) is 1 unit/rune,
	// so existing chunking is byte-identical.
	ascii := splitMessage(strings.Repeat("a", 5000))
	if len(ascii) != 2 || len(ascii[0]) != MaxMessageLength || len(ascii[1]) != 904 {
		t.Errorf("ascii chunks lens = %d/%d, want 4096/904", len(ascii[0]), len(ascii[1]))
	}
	bn := strings.Repeat("বাংলা ", 1000)
	bnChunks := splitMessage(bn)
	if strings.Join(bnChunks, "") != bn {
		t.Error("bengali chunks do not reassemble")
	}
	for i, c := range bnChunks {
		if u := utf16Units(c); u > MaxMessageLength {
			t.Errorf("bengali chunk %d = %d units, over cap", i, u)
		}
	}
}

func TestDisplayLockedUTF16Units638(t *testing.T) {
	s := &replyStreamer{}
	s.buf.WriteString(strings.Repeat("😀", 3000))
	got := s.displayLocked()
	if u := utf16Units(got); u > MaxMessageLength {
		t.Errorf("display = %d UTF-16 units, over %d", u, MaxMessageLength)
	}
	if !strings.HasSuffix(got, "\n…") {
		t.Error("truncated display must keep the ellipsis line")
	}
	// Innocent: short BMP text passes through untouched.
	s2 := &replyStreamer{}
	s2.buf.WriteString("বাংলা উত্তর")
	if got := s2.displayLocked(); got != "বাংলা উত্তর" {
		t.Errorf("display = %q, want untouched", got)
	}
}
