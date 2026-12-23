// Package messaging — minimal WebSocket client for the Discord
// gateway (M-E1, P2-13).
//
// Why hand-rolled: Orion's core is stdlib-only (go.mod has no
// dependencies at all) and the Go standard library has no
// WebSocket client. The browser tool's CDP client
// (internal/tools/cdp.go) proved the bounded RFC 6455 subset —
// masked text frames, fragmentation reassembly, ping/pong, size
// cap — but it is loopback-only by construction and lives in
// tools, which messaging cannot reuse without inverting the
// layering. Discord needs the same subset plus wss:// (TLS) and
// the close CODE (4004 auth-failed must stop the reconnect loop,
// 4000 must resume), so this is a sibling implementation, not a
// copy: same frame discipline, different trust boundary. The
// gateway URL comes from Discord's own /gateway/bot response (or
// the resume_gateway_url of a Ready), never from message content,
// and only ws/wss schemes are dialled.
package messaging

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// maxDiscordMessageBytes caps one reassembled gateway message.
// MESSAGE_CREATE payloads are small (2000-rune content plus
// metadata); the cap exists so a broken or hostile endpoint
// cannot make the daemon buffer unbounded data.
const maxDiscordMessageBytes = 1 << 20

// maxDiscordMessageFrames caps frames (data + control) consumed
// by one readMessage (fragcap637). The byte cap alone never
// triggers on endless empty continuations or a ping flood, and
// the pre-Hello read has no heartbeat or read deadline to break
// the loop. A legit gateway message is one frame; 1024 still
// allows a full-cap message in 1KiB fragments.
const maxDiscordMessageFrames = 1024

// discordCloseError is a gateway close frame: the code decides
// fatal vs resumable in the reconnect loop.
type discordCloseError struct {
	code   int
	reason string
}

func (e *discordCloseError) Error() string {
	if e.reason != "" {
		return fmt.Sprintf("discord gateway closed: code %d (%s)", e.code, e.reason)
	}
	return fmt.Sprintf("discord gateway closed: code %d", e.code)
}

// discordWSConn is one WebSocket connection to the Discord
// gateway.
type discordWSConn struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex // serialises frame writes (identify/heartbeat/pong)
}

// dialDiscordWebSocket performs the RFC 6455 opening handshake
// against a ws:// or wss:// URL. The dial and handshake are
// bounded by ctx and a 15s ceiling, whichever ends first.
func dialDiscordWebSocket(ctx context.Context, rawURL string) (*discordWSConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("discord: parse gateway URL: %w", err)
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, fmt.Errorf("discord: gateway URL scheme %q, want ws or wss", u.Scheme)
	}
	// Empty hostname would dial localhost (host stays ":port"),
	// and userinfo/fragment are spoofing shapes Discord never
	// sends — the CDP twin refuses both. Fixed error, no URL
	// part echoed: a userinfo secret must not ride this error
	// into the reconnect log (discordgw1260).
	if u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, fmt.Errorf("discord: gateway URL refused: empty host, userinfo and fragment are not allowed")
	}
	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "wss" {
			host = net.JoinHostPort(u.Hostname(), "443")
		} else {
			host = net.JoinHostPort(u.Hostname(), "80")
		}
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	if u.Scheme == "wss" {
		td := &tls.Dialer{NetDialer: &dialer, Config: &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}}
		conn, err = td.DialContext(ctx, "tcp", host)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, fmt.Errorf("discord: dial gateway: %w", err)
	}
	fail := func(err error) (*discordWSConn, error) {
		conn.Close()
		return nil, err
	}
	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		return fail(err)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	path := u.RequestURI()
	if path == "" {
		path = "/"
	}
	deadline := time.Now().Add(15 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, key); err != nil {
		return fail(fmt.Errorf("discord: write gateway handshake: %w", err))
	}
	br := bufio.NewReader(conn)
	// Bounded handshake (statecap7 r255, CDP twin in
	// internal/tools/cdp.go): the deadline bounds time, not bytes —
	// a fast peer streaming one huge line was buffered whole by
	// ReadString and echoed in the refusal error. ReadSlice
	// fragments cut at a 16KiB total budget instead.
	readLine := func(budget *int) (string, error) {
		var line []byte
		for {
			frag, err := br.ReadSlice('\n')
			if len(frag) > *budget {
				return "", fmt.Errorf("discord: gateway handshake headers over cap")
			}
			*budget -= len(frag)
			line = append(line, frag...)
			if err == bufio.ErrBufferFull {
				continue
			}
			return string(line), err
		}
	}
	budget := 16 << 10
	status, err := readLine(&budget)
	if err != nil {
		return fail(fmt.Errorf("discord: read gateway handshake: %w", err))
	}
	if !strings.Contains(status, " 101") {
		return fail(fmt.Errorf("discord: gateway handshake refused: %s", strings.TrimSpace(status)))
	}
	accept := ""
	for {
		line, err := readLine(&budget)
		if err != nil {
			return fail(fmt.Errorf("discord: read gateway handshake headers: %w", err))
		}
		if line == "\r\n" || line == "\n" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Accept") {
			accept = strings.TrimSpace(v)
		}
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if want := base64.StdEncoding.EncodeToString(sum[:]); accept != want {
		return fail(errors.New("discord: gateway handshake accept mismatch"))
	}
	_ = conn.SetDeadline(time.Time{})
	return &discordWSConn{conn: conn, br: br}, nil
}

// writeFrame sends one masked client frame (RFC 6455 requires
// client masking).
func (c *discordWSConn) writeFrame(opcode byte, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	hdr := []byte{0x80 | opcode}
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, ext[:]...)
	}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, len(payload))
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	if _, err := c.conn.Write(hdr); err != nil {
		return err
	}
	_, err := c.conn.Write(masked)
	return err
}

func (c *discordWSConn) writeText(payload []byte) error {
	return c.writeFrame(0x1, payload)
}

// readMessage reads one complete text message, reassembling
// fragments and answering pings inline. A close frame returns
// *discordCloseError with the server's code.
func (c *discordWSConn) readMessage() ([]byte, error) {
	var msg []byte
	frames := 0
	for {
		frames++
		if frames > maxDiscordMessageFrames {
			return nil, fmt.Errorf("discord: gateway message over %d frame cap", maxDiscordMessageFrames)
		}
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch opcode {
		case 0x9: // ping -> pong, same payload
			if err := c.writeFrame(0xA, payload); err != nil {
				return nil, err
			}
		case 0xA: // pong: nothing to do
		case 0x8: // close
			ce := &discordCloseError{code: 1005} // no status received
			if len(payload) >= 2 {
				ce.code = int(binary.BigEndian.Uint16(payload[:2]))
				ce.reason = strings.TrimSpace(string(payload[2:]))
			}
			return nil, ce
		case 0x1, 0x0: // text / continuation
			msg = append(msg, payload...)
			if len(msg) > maxDiscordMessageBytes {
				return nil, fmt.Errorf("discord: gateway message over %d byte cap", maxDiscordMessageBytes)
			}
			if fin {
				return msg, nil
			}
		default:
			return nil, fmt.Errorf("discord: unexpected gateway frame opcode %d", opcode)
		}
	}
}

func (c *discordWSConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	opcode = hdr[0] & 0x0f
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > maxDiscordMessageBytes {
		return false, 0, nil, fmt.Errorf("discord: gateway frame over %d byte cap", maxDiscordMessageBytes)
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, mask[:]); err != nil {
			return false, 0, nil, err
		}
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, opcode, payload, nil
}

// close sends a best-effort close frame and drops the socket.
// A non-1000 code matters on Discord: closing with 1000/1001
// invalidates the session (no resume), so reconnect paths that
// want to resume close with 4000.
func (c *discordWSConn) close(code int) {
	_ = c.conn.SetWriteDeadline(time.Now().Add(time.Second))
	var p [2]byte
	binary.BigEndian.PutUint16(p[:], uint16(code))
	_ = c.writeFrame(0x8, p[:])
	c.conn.Close()
}
