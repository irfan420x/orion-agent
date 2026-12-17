package tools

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// r343b: handshake-refused status line is endpoint-controlled;
// it must be de-controlled and capped before reaching the model.
func TestBrowserWSHandshake343bRefusedStatusSanitized(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		conn.Read(buf)
		conn.Write([]byte("HTTP/1.1 403 \x1b[31mFAKE\x1b[0m Origin: https://evil.example " +
			strings.Repeat("A", 4000) + "\r\n\r\n"))
		time.Sleep(100 * time.Millisecond)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialCDPWebSocket(ctx, "ws://"+ln.Addr().String()+"/devtools/page/1")
	if err == nil || !strings.Contains(err.Error(), "handshake refused") {
		t.Fatalf("err = %v, want handshake refusal", err)
	}
	if strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("err contains raw ESC: %q", err.Error())
	}
	if len([]rune(err.Error())) > 300 {
		t.Fatalf("err %d runes, want capped: %q", len([]rune(err.Error())), err.Error())
	}
	if !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want status code preserved", err)
	}
}

// Innocent refusal stays byte-identical.
func TestBrowserWSHandshake343bInnocentStatusPinned(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		conn.Read(buf)
		conn.Write([]byte("HTTP/1.1 403 Forbidden\r\n\r\n"))
		time.Sleep(100 * time.Millisecond)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = dialCDPWebSocket(ctx, "ws://"+ln.Addr().String()+"/devtools/page/1")
	if err == nil || err.Error() != "DevTools handshake refused: HTTP/1.1 403 Forbidden" {
		t.Fatalf("err = %v, want byte-identical innocent refusal", err)
	}
}

// Spoofed /json/list scheme/host echoes are capped.
func TestBrowserWSHandshake343bRefusalEchoesCapped(t *testing.T) {
	long := strings.Repeat("a", 4000)
	for _, raw := range []string{
		"ws://" + long + ".example.com:9222/devtools/page/1",
		"ws://127.0.0.1/devtools/page/1", // no port: host echo
	} {
		_, err := dialCDPWebSocket(context.Background(), raw)
		if err == nil {
			t.Fatalf("dial %q: want refusal", raw[:40])
		}
		if len([]rune(err.Error())) > 320 {
			t.Fatalf("dial refusal %d runes, want capped", len([]rune(err.Error())))
		}
	}
}
