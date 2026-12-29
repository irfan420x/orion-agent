package messaging

import "testing"

// Irfan 2026-12-29: the background notice goes once at session
// start, not on every message. First detached turn in a chat
// acks; later detached turns in the same chat (new updates) do
// not. A different chat still gets its first notice.
func TestBackgroundNoticeOncePerChatSession(t *testing.T) {
	h := newBusyHarnessOpts(t)
	if !h.gw.claimDetachAck(77, 1) {
		t.Fatal("first detached turn in chat: want notice claim true")
	}
	if h.gw.claimDetachAck(77, 2) {
		t.Fatal("second detached turn same chat: want no notice")
	}
	if h.gw.claimDetachAck(77, 3) {
		t.Fatal("third detached turn same chat: want no notice")
	}
	if !h.gw.claimDetachAck(78, 4) {
		t.Fatal("first detached turn in another chat: want notice claim true")
	}
}
