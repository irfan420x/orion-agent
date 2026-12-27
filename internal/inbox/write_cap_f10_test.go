package inbox

// F10 (stability FIX-PLAN): the inbox write cap matches the 8MiB
// read cap, JSON envelope included. Boundary -1/= /+1: accepted
// rows are readable, a rejected append changes no count.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func f10Item(t *testing.T, target int) Item {
	t.Helper()
	item := Item{
		UpdateID:   1,
		Kind:       KindText,
		Text:       "x",
		ReceivedAt: time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC),
		Status:     StatusQueued,
	}
	base, err := json.MarshalIndent([]Item{item}, "", " ")
	if err != nil {
		t.Fatalf("marshal base: %v", err)
	}
	// writeLocked appends one newline to the indented JSON.
	item.Text = strings.Repeat("a", target-(len(base)+1-1))
	data, err := json.MarshalIndent([]Item{item}, "", " ")
	if err != nil || len(data)+1 != target {
		t.Fatalf("fixture = %d bytes (err %v), want %d", len(data)+1, err, target)
	}
	return item
}

func TestF10InboxWriteCapBoundary(t *testing.T) {
	for _, delta := range []int{-1, 0, 1} {
		t.Run(fmt.Sprintf("delta%+d", delta), func(t *testing.T) {
			s := NewAt(t.TempDir())
			added, err := s.Append(f10Item(t, maxInboxBytes+delta))
			if delta > 0 {
				if err == nil || added {
					t.Fatalf("Append one byte over cap: added=%v err=%v, want explicit rejection", added, err)
				}
				items, lerr := s.Load()
				if lerr != nil || len(items) != 0 {
					t.Fatalf("Load after rejection = %d items, %v; want count unchanged at 0", len(items), lerr)
				}
				return
			}
			if err != nil || !added {
				t.Fatalf("Append at cap%+d: added=%v err=%v", delta, added, err)
			}
			items, lerr := s.Load()
			if lerr != nil || len(items) != 1 || items[0].UpdateID != 1 {
				t.Fatalf("accepted inbox row not readable: %d items, %v", len(items), lerr)
			}
		})
	}
}

func TestF10InboxRejectedAppendKeepsExistingRows(t *testing.T) {
	s := NewAt(t.TempDir())
	small := f10Item(t, 1024)
	if added, err := s.Append(small); err != nil || !added {
		t.Fatalf("Append small: added=%v err=%v", added, err)
	}
	big := f10Item(t, maxInboxBytes+1)
	big.UpdateID = 2
	if added, err := s.Append(big); err == nil || added {
		t.Fatalf("Append oversize second row: added=%v err=%v, want rejection", added, err)
	}
	items, err := s.Load()
	if err != nil || len(items) != 1 || items[0].UpdateID != 1 {
		t.Fatalf("rows after rejection = %v, %v; want only the first row", items, err)
	}
}
