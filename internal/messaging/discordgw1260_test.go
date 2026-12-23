package messaging

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// discordgw1260: dialDiscordWebSocket checked only the scheme. An
// empty-hostname gateway URL with a port dials localhost (host
// stays ":port"), and userinfo/fragment spoofing shapes were
// silently ignored — the CDP twin refuses all three. Refusal must
// happen before any dial and must not echo URL parts (a userinfo
// secret would otherwise ride the error into the reconnect log).

func discordgw1260Server(t *testing.T) (addr string, contacts *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	contacts = &atomic.Int32{}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			contacts.Add(1)
			go func(conn net.Conn) {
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
				sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
				accept := base64.StdEncoding.EncodeToString(sum[:])
				fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
				time.Sleep(100 * time.Millisecond)
			}(conn)
		}
	}()
	return ln.Addr().String(), contacts
}

func TestDiscordGatewayHostShape1260(t *testing.T) {
	refused := []struct {
		name string
		url  func(addr, port string) string
	}{
		{"empty host", func(addr, port string) string { return "ws://:" + port + "/gateway" }},
		{"userinfo", func(addr, port string) string { return "ws://user:secretmarker1260@" + addr + "/gateway" }},
		{"fragment", func(addr, port string) string { return "ws://" + addr + "/gateway#frag" }},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			addr, contacts := discordgw1260Server(t)
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := dialDiscordWebSocket(ctx, tc.url(addr, port))
			if err == nil {
				c.conn.Close()
				t.Fatalf("gateway URL %s accepted, want refusal before dial", tc.name)
			}
			if !strings.Contains(err.Error(), "gateway URL refused") {
				t.Fatalf("gateway URL %s error %q, want pre-dial refusal", tc.name, err)
			}
			if strings.Contains(err.Error(), "secretmarker1260") {
				t.Fatalf("refusal echoes userinfo secret: %v", err)
			}
			time.Sleep(50 * time.Millisecond)
			if n := contacts.Load(); n != 0 {
				t.Fatalf("refused %s URL still contacted server %d time(s)", tc.name, n)
			}
		})
	}
	t.Run("innocent exact", func(t *testing.T) {
		addr, _ := discordgw1260Server(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, err := dialDiscordWebSocket(ctx, "ws://"+addr+"/gateway")
		if err != nil {
			t.Fatalf("innocent gateway URL refused: %v", err)
		}
		c.conn.Close()
	})
}
