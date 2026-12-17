package tools

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"
)

// r323 lane A: wsConn.close must be bounded by its intended 1s,
// not by writeFrame's 10s deadline (which overwrote the 1s one),
// and must not block on the write mutex behind a wedged writer —
// conn.Close() is what unblocks that writer. net.Pipe is
// unbuffered: a peer that never reads wedges every write.

func close323Within(t *testing.T, ws *wsConn, bound time.Duration) time.Duration {
	t.Helper()
	done := make(chan struct{})
	start := time.Now()
	go func() { ws.close(); close(done) }()
	select {
	case <-done:
		return time.Since(start)
	case <-time.After(bound):
		t.Fatalf("wsConn.close did not return within %v (wedged peer)", bound)
		return 0
	}
}

// Innocent path pinned: idle conn, peer reading — the masked
// close frame (opcode 0x8) still goes out, close is idempotent.
func TestCDPClose323InnocentSendsCloseFrame(t *testing.T) {
	clientEnd, peerEnd := net.Pipe()
	defer peerEnd.Close()
	ws := &wsConn{conn: clientEnd, br: bufio.NewReader(clientEnd)}

	frame := make(chan []byte, 1)
	go func() {
		hdr := make([]byte, 2)
		if _, err := io.ReadFull(peerEnd, hdr); err != nil {
			frame <- nil
			return
		}
		rest := make([]byte, 4) // mask, empty payload
		if _, err := io.ReadFull(peerEnd, rest); err != nil {
			frame <- nil
			return
		}
		frame <- hdr
	}()
	close323Within(t, ws, 2*time.Second)
	hdr := <-frame
	if len(hdr) != 2 || hdr[0] != 0x88 || hdr[1] != 0x80 {
		t.Fatalf("close frame header = %v, want [0x88 0x80] (FIN+close, masked, len 0)", hdr)
	}
	// Second close: no-op, returns immediately, sends nothing.
	close323Within(t, ws, time.Second)
}

// Mu free but peer wedged: the close frame write itself must
// give up at ~1s, not writeFrame's 10s.
func TestCDPClose323WedgedPeerBounded(t *testing.T) {
	clientEnd, peerEnd := net.Pipe()
	defer peerEnd.Close() // peer never reads
	ws := &wsConn{conn: clientEnd, br: bufio.NewReader(clientEnd)}
	if elapsed := close323Within(t, ws, 3*time.Second); elapsed > 3*time.Second {
		t.Fatalf("close against wedged peer took %v, want ~1s bound", elapsed)
	}
}

// Writer blocked holding mu against a wedged peer: close must
// not queue behind it on mu; closing the conn unblocks the
// writer with an error.
func TestCDPClose323DoesNotQueueBehindWedgedWriter(t *testing.T) {
	clientEnd, peerEnd := net.Pipe()
	defer peerEnd.Close() // peer never reads
	ws := &wsConn{conn: clientEnd, br: bufio.NewReader(clientEnd)}

	writeErr := make(chan error, 1)
	go func() { writeErr <- ws.writeFrame(0x1, []byte("hello")) }()
	// Wait until the writer holds mu (TryLock starts failing).
	deadline := time.Now().Add(2 * time.Second)
	for {
		if ws.mu.TryLock() {
			ws.mu.Unlock()
			if time.Now().After(deadline) {
				t.Fatal("writer never took the write mutex")
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		break
	}
	close323Within(t, ws, 2*time.Second)
	select {
	case err := <-writeErr:
		if err == nil {
			t.Fatal("wedged writer reported success after close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wedged writer still blocked after close")
	}
}
