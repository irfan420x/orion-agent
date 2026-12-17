package tools

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// r321: a call started after the reader died must fail fast with
// connection-lost, not burn the full caller timeout (30s session
// budget) and return a bare ctx error. The peer drains writes so
// the frame write itself succeeds into the dead conn — the hang
// being pinned is the reply wait, not the write.
func TestCDPCallAfterReaderDeathFailsFast321(t *testing.T) {
	clientEnd, peerEnd := net.Pipe()
	defer peerEnd.Close()
	go io.Copy(io.Discard, peerEnd)
	ws := &wsConn{conn: clientEnd, br: bufio.NewReader(clientEnd)}
	c := &cdpClient{ws: ws, pending: map[int]chan cdpReply{}, done: make(chan struct{})}
	close(c.done) // reader exited (browser crash / socket drop)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := c.call(ctx, "script.evaluate", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("call after reader death err = %v, want connection lost", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("call after reader death took %v, want fail-fast", elapsed)
	}
	if c.sendOnly("network.failRequest", map[string]any{"request": "x"}) {
		t.Fatal("sendOnly on dead conn reported delivered")
	}
	c.mu.Lock()
	leaked := len(c.pending)
	c.mu.Unlock()
	if leaked != 0 {
		t.Fatalf("pending leaked %d entries after dead call", leaked)
	}
}

// Live conn still round-trips: dead-state checks must not break
// the normal reply path.
func TestCDPCallLiveConnStillRoundTrips321(t *testing.T) {
	clientEnd, peerEnd := net.Pipe()
	defer peerEnd.Close()
	go func() {
		// Read one masked client frame, reply unmasked text.
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(peerEnd, hdr); err != nil {
			return
		}
		length := int(hdr[1] & 0x7f)
		switch length {
		case 126:
			ext := make([]byte, 2)
			io.ReadFull(peerEnd, ext)
			length = int(binary.BigEndian.Uint16(ext))
		case 127:
			ext := make([]byte, 8)
			io.ReadFull(peerEnd, ext)
			length = int(binary.BigEndian.Uint64(ext))
		}
		io.CopyN(io.Discard, peerEnd, int64(4+length)) // mask + payload
		reply := []byte(`{"id":1,"result":{"ok":true}}`)
		frame := []byte{0x81, byte(len(reply))}
		peerEnd.Write(append(frame, reply...))
	}()
	ws := &wsConn{conn: clientEnd, br: bufio.NewReader(clientEnd)}
	c := newCDPClient(ws, nil)
	// No c.close(): wsConn.close writes a close frame the peer
	// no longer reads. peerEnd.Close (deferred) ends readLoop.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := c.call(ctx, "session.status", map[string]any{})
	if err != nil || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("live call = %s, %v", raw, err)
	}
}
