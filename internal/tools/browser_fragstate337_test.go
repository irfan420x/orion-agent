package tools

// r337 lane A: WS fragmentation state machine. readMessage used to
// treat text (0x1) and continuation (0x0) identically, so a
// continuation-first frame was accepted as a complete message and a
// new text frame mid-fragment merged two distinct CDP messages into
// garbled JSON (paused-request event lost, pending call hung to
// timeout). Both are RFC 6455 protocol errors and must fail fast.

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

type fragFrame337 struct {
	fin     bool
	opcode  byte
	payload string
}

func readMsg337(t *testing.T, frames []fragFrame337) ([]byte, error) {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ws := &wsConn{conn: client, br: bufio.NewReader(client)}
	go func() {
		for _, f := range frames {
			writeServerFrame(server, f.fin, f.opcode, []byte(f.payload))
		}
	}()
	type res struct {
		msg []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		msg, err := ws.readMessage()
		ch <- res{msg, err}
	}()
	select {
	case r := <-ch:
		return r.msg, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("readMessage hung")
		return nil, nil
	}
}

func TestBrowserFragState337ContinuationFirstRefused(t *testing.T) {
	msg, err := readMsg337(t, []fragFrame337{{true, 0x0, `{"id":1}`}})
	if err == nil {
		t.Fatalf("continuation-first accepted as message %q, want protocol error", msg)
	}
	if !strings.Contains(err.Error(), "continuation") {
		t.Fatalf("error %q does not name the continuation violation", err)
	}
}

func TestBrowserFragState337TextMidFragmentRefused(t *testing.T) {
	msg, err := readMsg337(t, []fragFrame337{
		{false, 0x1, `{"method":"Fetch.requestPaused"`},
		{true, 0x1, `{"id":2,"result":{}}`},
	})
	if err == nil {
		t.Fatalf("text mid-fragment merged into %q, want protocol error", msg)
	}
	if !strings.Contains(err.Error(), "fragment") {
		t.Fatalf("error %q does not name the fragment violation", err)
	}
}

func TestBrowserFragState337LegitFragmentStillReassembles(t *testing.T) {
	msg, err := readMsg337(t, []fragFrame337{
		{false, 0x1, `{"id":3,`},
		{false, 0x0, `"result":`},
		{true, 0x0, `{}}`},
	})
	if err != nil {
		t.Fatalf("legit fragmented message refused: %v", err)
	}
	if string(msg) != `{"id":3,"result":{}}` {
		t.Fatalf("reassembled %q", msg)
	}
	// Unfragmented text still works.
	msg, err = readMsg337(t, []fragFrame337{{true, 0x1, `{"id":4}`}})
	if err != nil || string(msg) != `{"id":4}` {
		t.Fatalf("plain text: %q %v", msg, err)
	}
}
