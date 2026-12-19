package messaging

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// fragcap637: readMessage capped reassembled bytes but not frame
// count — endless empty continuations or pings looped forever
// inside one read (pre-Hello there is no heartbeat/deadline).

func fragcapConn(t *testing.T) (*discordWSConn, net.Conn) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	return &discordWSConn{conn: client, br: bufio.NewReader(client)}, server
}

func fragcapFrame(fin bool, opcode byte, payload []byte) []byte {
	b0 := opcode
	if fin {
		b0 |= 0x80
	}
	return append([]byte{b0, byte(len(payload))}, payload...)
}

func fragcapRead(t *testing.T, c *discordWSConn) ([]byte, error) {
	t.Helper()
	type res struct {
		msg []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		msg, err := c.readMessage()
		ch <- res{msg, err}
	}()
	select {
	case r := <-ch:
		return r.msg, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("readMessage did not return within 5s (frame flood not capped)")
		return nil, nil
	}
}

func TestFragcap637EmptyFragmentFloodErrors(t *testing.T) {
	c, server := fragcapConn(t)
	go func() {
		_, _ = server.Write(fragcapFrame(false, 0x1, nil))
		for i := 0; i < 4096; i++ {
			if _, err := server.Write(fragcapFrame(false, 0x0, nil)); err != nil {
				return
			}
		}
	}()
	_, err := fragcapRead(t, c)
	if err == nil || !strings.Contains(err.Error(), "frame") {
		t.Fatalf("empty fragment flood: err = %v, want frame-cap error", err)
	}
}

func TestFragcap637PingFloodErrors(t *testing.T) {
	c, server := fragcapConn(t)
	go func() { _, _ = io.Copy(io.Discard, server) }() // drain pongs
	go func() {
		for i := 0; i < 4096; i++ {
			if _, err := server.Write(fragcapFrame(true, 0x9, nil)); err != nil {
				return
			}
		}
	}()
	_, err := fragcapRead(t, c)
	if err == nil || !strings.Contains(err.Error(), "frame") {
		t.Fatalf("ping flood: err = %v, want frame-cap error", err)
	}
}

func TestFragcap637LegitFragmentedMessageDelivered(t *testing.T) {
	c, server := fragcapConn(t)
	go func() { _, _ = io.Copy(io.Discard, server) }() // drain pong
	go func() {
		_, _ = server.Write(fragcapFrame(false, 0x1, []byte("hel")))
		_, _ = server.Write(fragcapFrame(true, 0x9, []byte("x")))
		_, _ = server.Write(fragcapFrame(true, 0x0, []byte("lo")))
	}()
	msg, err := fragcapRead(t, c)
	if err != nil || string(msg) != "hello" {
		t.Fatalf("legit fragmented message: msg=%q err=%v, want hello", msg, err)
	}
}
