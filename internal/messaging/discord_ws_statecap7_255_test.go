package messaging

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// statecap7 r255: discord gateway handshake reads must be byte-
// bounded like the CDP twin (16KiB budget), not ReadString-unbounded.

func discordHandshakeServer(t *testing.T, respond func(net.Conn, string)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		br := bufio.NewReader(conn)
		key := ""
		for {
			line, err := br.ReadString('\n')
			if err != nil || line == "\r\n" || line == "\n" {
				break
			}
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Key") {
				key = strings.TrimSpace(v)
			}
		}
		respond(conn, key)
	}()
	return "ws://" + ln.Addr().String() + "/gateway"
}

func TestStatecap7DiscordHandshakeHugeStatusLineRefused(t *testing.T) {
	url := discordHandshakeServer(t, func(conn net.Conn, key string) {
		fmt.Fprintf(conn, "HTTP/1.1 500 %s\r\n\r\n", strings.Repeat("A", 1<<20))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := dialDiscordWebSocket(ctx, url)
	if err == nil {
		t.Fatal("huge handshake status accepted, want refusal")
	}
	if len(err.Error()) > 20<<10 {
		t.Errorf("handshake error echoes %d bytes, want bounded", len(err.Error()))
	}
}

func TestStatecap7DiscordHandshakeInnocentExact(t *testing.T) {
	url := discordHandshakeServer(t, func(conn net.Conn, key string) {
		sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(sum[:])
		fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
		time.Sleep(100 * time.Millisecond)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := dialDiscordWebSocket(ctx, url)
	if err != nil {
		t.Fatalf("innocent handshake refused: %v", err)
	}
	c.conn.Close()
}
