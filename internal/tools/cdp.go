// Package tools — minimal WebSocket + CDP client for the browser
// tool (P2-8c).
//
// Why hand-rolled: Orion's core is stdlib-only (go.mod has no
// dependencies at all) and the Go standard library has no
// WebSocket client. CDP needs exactly one thing from WebSocket:
// text messages in both directions with fragmentation, ping/pong
// and close — a bounded, testable subset of RFC 6455. The
// alternatives were a new external dependency (breaks the
// stdlib-only rule for one tool) or CDP's HTTP endpoints alone
// (/json/* cannot navigate or evaluate, so insufficient). This
// client is deliberately NOT general-purpose: it dials a loopback
// DevTools endpoint the browser tool just launched, sends masked
// text frames, reassembles fragmented replies, answers pings,
// caps message size, and nothing else (no permessage-deflate, no
// subprotocols, no TLS — the endpoint is 127.0.0.1 by
// construction and the dialer refuses anything else).
package tools

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxCDPMessageBytes caps one reassembled WebSocket message. The
// extraction script caps page text well below this; the cap exists
// so a hostile or broken page/browser cannot make the daemon
// buffer unbounded data through a CDP reply or event.
const maxCDPMessageBytes = 8 << 20

// wsConn is one WebSocket connection to a loopback CDP endpoint.
type wsConn struct {
	conn      net.Conn
	br        *bufio.Reader
	mu        sync.Mutex // serialises frame writes (calls + pongs)
	closeOnce sync.Once
}

// dialCDPWebSocket performs the RFC 6455 opening handshake against
// a ws:// loopback URL (the webSocketDebuggerUrl from /json/list).
// Non-loopback hosts are refused: this client exists only for the
// browser process the tool launched on 127.0.0.1, and a debugger
// URL pointing elsewhere would be a browser (or a spoofed
// /json/list) trying to move the control channel off-machine.
func dialCDPWebSocket(ctx context.Context, rawURL string) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse DevTools websocket URL: %w", err)
	}
	if u.Scheme != "ws" {
		return nil, wsSchemeRefused343b(u.Scheme)
	}
	// Loopback IP literal only: "localhost" is a DNS name whose
	// answer is environment-controlled, and userinfo/query/
	// fragment in a debugger URL are spoofing shapes, never
	// Chromium's (cdpquery1266: a bare trailing '#' parses to an
	// empty Fragment, so the '#' check is on the raw string; a
	// query would be forwarded verbatim via RequestURI).
	host := u.Hostname()
	ip := net.ParseIP(host)
	if u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		strings.Contains(rawURL, "#") || ip == nil || !ip.IsLoopback() {
		return nil, wsHostRefused343b(host)
	}
	if _, port, err := net.SplitHostPort(u.Host); err != nil || port == "" {
		return nil, wsPortRefused343b(u.Host)
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return nil, fmt.Errorf("dial DevTools websocket: %w", err)
	}
	fail := func(err error) (*wsConn, error) {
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
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	} else {
		conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, key)
	br := bufio.NewReader(conn)
	// Bounded handshake: a spoofed/broken endpoint must not make
	// the daemon buffer unbounded header bytes.
	readLine := func(budget *int) (string, error) {
		// ReadSlice fragments: a peer streaming one huge line
		// without a newline is cut at the budget instead of
		// being buffered whole (ReadString allocated it all
		// before the cap was checked).
		var line []byte
		for {
			frag, err := br.ReadSlice('\n')
			if len(frag) > *budget {
				return "", fmt.Errorf("DevTools handshake headers over cap")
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
		return fail(fmt.Errorf("read DevTools handshake: %w", err))
	}
	if !strings.Contains(status, " 101") {
		return fail(wsHandshakeRefused343b(status))
	}
	accept := ""
	for {
		line, err := readLine(&budget)
		if err != nil {
			return fail(fmt.Errorf("read DevTools handshake headers: %w", err))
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
		return fail(fmt.Errorf("DevTools handshake accept mismatch"))
	}
	conn.SetDeadline(time.Time{})
	return &wsConn{conn: conn, br: br}, nil
}

// writeFrame sends one masked client frame (RFC 6455 requires
// client masking). Payloads here are CDP commands — small — but
// all three length forms are implemented and tested via the fake
// server's replies in the other direction.
func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	return c.writeFrameDeadline(opcode, payload, time.Now().Add(10*time.Second))
}

// writeFrameDeadline bounds a blocked socket write: ctx timeout
// alone cannot interrupt a write to a peer that stopped reading,
// so every frame write carries a write deadline (the earlier of
// the caller's ctx deadline and a fixed cap).
func (c *wsConn) writeFrameDeadline(opcode byte, payload []byte, deadline time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeFrameLocked(opcode, payload, deadline)
}

// writeFrameLocked is writeFrameDeadline with c.mu already held
// (r323: close TryLocks so teardown never queues behind a wedged
// writer; see wsConn.close).
func (c *wsConn) writeFrameLocked(opcode byte, payload []byte, deadline time.Time) error {
	c.conn.SetWriteDeadline(deadline)
	defer c.conn.SetWriteDeadline(time.Time{})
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
	if len(masked) == 0 {
		// Empty payload (close frame): the header already
		// carried the mask; a zero-byte Write is a no-op on
		// TCP but blocks on synchronous transports (r323).
		return nil
	}
	_, err := c.conn.Write(masked)
	return err
}

// readMessage reads one complete text message, reassembling
// fragments and answering pings inline (a ping may arrive between
// fragments). Binary frames and oversized messages are errors:
// CDP speaks JSON text only.
//
// r337: fragmentation state is enforced. Text and continuation
// used to be treated identically, so a continuation-first frame
// was accepted as a complete message and a new text frame
// mid-fragment concatenated two distinct messages into garbled
// JSON — a Fetch.requestPaused event merged into a reply was
// lost unseen (poison + continue) and the pending call hung to
// its timeout. Both are RFC 6455 protocol errors; returning one
// here takes readLoop's terminal deadErr path, which drains
// pending calls honestly instead. Control frames may still
// interleave between fragments.
func (c *wsConn) readMessage() ([]byte, error) {
	var msg []byte
	fragmented := false
	for {
		fin, opcode, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch opcode {
		case 0x9: // ping -> pong with the same payload
			if err := c.writeFrame(0xA, payload); err != nil {
				return nil, err
			}
		case 0xA: // pong: nothing to do
		case 0x8: // close
			return nil, io.EOF
		case 0x1: // text: only outside an open fragment
			if fragmented {
				return nil, fmt.Errorf("DevTools text frame inside fragmented message")
			}
			msg = append(msg, payload...)
			if len(msg) > maxCDPMessageBytes {
				return nil, fmt.Errorf("DevTools message over %d byte cap", maxCDPMessageBytes)
			}
			if fin {
				return msg, nil
			}
			fragmented = true
		case 0x0: // continuation: only inside an open fragment
			if !fragmented {
				return nil, fmt.Errorf("DevTools continuation frame without fragmented message")
			}
			msg = append(msg, payload...)
			if len(msg) > maxCDPMessageBytes {
				return nil, fmt.Errorf("DevTools message over %d byte cap", maxCDPMessageBytes)
			}
			if fin {
				return msg, nil
			}
		default:
			return nil, fmt.Errorf("unexpected DevTools frame opcode %d", opcode)
		}
	}
}

func (c *wsConn) readFrame() (fin bool, opcode byte, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	opcode = hdr[0] & 0x0f
	if hdr[0]&0x70 != 0 {
		return false, 0, nil, fmt.Errorf("DevTools frame with RSV bits set")
	}
	if opcode >= 0x8 && !fin {
		return false, 0, nil, fmt.Errorf("fragmented DevTools control frame")
	}
	masked := hdr[1]&0x80 != 0
	if masked {
		// RFC 6455: servers must not mask. A masking peer is not
		// a DevTools endpoint.
		return false, 0, nil, fmt.Errorf("masked DevTools server frame")
	}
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
	if length > maxCDPMessageBytes {
		return false, 0, nil, fmt.Errorf("DevTools frame over %d byte cap", maxCDPMessageBytes)
	}
	if opcode >= 0x8 && length > 125 {
		return false, 0, nil, fmt.Errorf("oversized DevTools control frame")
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

// close is idempotent: teardown paths (connect failure, action
// end, deferred cleanup) may race or repeat, and a second close
// frame on a dead socket must never be written.
//
// r323: the close frame carries a real 1s deadline and close
// never queues on the write mutex. Before, SetWriteDeadline(1s)
// was overwritten by writeFrame's own 10s deadline, and a writer
// already blocked holding mu against a wedged peer (stopped
// reading) stalled close() behind it for up to 10s — before
// conn.Close(), the one action that unblocks that writer. Now:
// TryLock; free means the close frame goes out under 1s,
// contended means the peer is wedged and the frame would not be
// read anyway, so skip it and close the conn at once (the
// blocked writer errors out). Innocent idle close unchanged.
func (c *wsConn) close() {
	c.closeOnce.Do(func() {
		if c.mu.TryLock() {
			_ = c.writeFrameLocked(0x8, nil, time.Now().Add(time.Second))
			c.mu.Unlock()
		}
		c.conn.Close()
	})
}

// cdpClient multiplexes CDP commands and events over one wsConn:
// a reader goroutine routes replies to waiting calls by id and
// events to the handler. The handler runs on its own goroutine
// per event (Fetch.requestPaused handling resolves DNS, which
// must never stall the reader).
type cdpClient struct {
	ws      *wsConn
	mu      sync.Mutex
	nextID  int
	pending map[int]chan cdpReply
	onEvent func(method string, params json.RawMessage, sessionID string)
	// onEventSync, when set, is offered every event on the
	// reader goroutine before async dispatch (r365): returning
	// true handles it inline, in wire order. Only for cheap,
	// non-blocking, order-sensitive recorders — the handler
	// must never call back into the client (reply routing is
	// this goroutine; it would deadlock), resolve DNS, or
	// block. Async handlers lose wire order (goroutine per
	// event), which let a redirect 301 overwrite the final
	// 200 in mainDocStatus300 (browser_redirectorder365).
	onEventSync func(method string, params json.RawMessage, sessionID string) bool
	done        chan struct{}
	// closing/inflight/cond are the deterministic teardown state
	// machine (guarded by mu): quiesceEvents sets closing and
	// waits for inflight handlers to reach zero before the
	// caller removes interception (removing an intercept
	// releases blocked requests — a private request must be
	// failed first, not released). Events dispatched while
	// closing are still tracked and their handlers fail the
	// blocked request fast (isClosing), never dropped unseen.
	// A sync.WaitGroup could not express this: Add racing Wait
	// at counter zero is undefined, and a bounded Wait that
	// expired proceeded to removal anyway.
	closing  bool
	poisoned bool
	// poisonCount546 counts poison() calls (r546): teardown
	// honours the approved-public verdict-fail exemption only
	// when every poison is accounted for by that class.
	poisons546 int
	// deadErr is the terminal reader error, set under mu before
	// pending is drained (r321): a call registering after the
	// reader died sees it and fails fast instead of hanging to
	// the caller timeout; registering before the drain gets the
	// error through its reply channel. Same mutex = no window.
	deadErr   error
	inflight  int
	cond      *sync.Cond
	closeOnce sync.Once
	// onOverflow, when set, turns an event that arrives while
	// maxInflightEvents handlers are already running into a
	// fire-and-forget command (fail the blocked request)
	// instead of spawning another goroutine or dropping the
	// event (a dropped paused request is released unguarded
	// at teardown).
	onOverflow func(method string, params json.RawMessage) (string, any, bool)
}

// maxInflightEvents bounds concurrent event-handler goroutines.
// Intercept verdicts additionally take the guard's 32-slot DNS
// semaphore; excess handlers fail their request immediately, so
// 64 is ample headroom without unbounded spawn under a flood.
const maxInflightEvents = 64

type cdpReply struct {
	result json.RawMessage
	err    error
}

func newCDPClient(ws *wsConn, onEvent func(method string, params json.RawMessage, sessionID string)) *cdpClient {
	c := &cdpClient{
		ws:      ws,
		pending: map[int]chan cdpReply{},
		onEvent: onEvent,
		done:    make(chan struct{}),
	}
	c.cond = sync.NewCond(&c.mu)
	go c.readLoop()
	return c
}

func (c *cdpClient) readLoop() {
	defer close(c.done)
	for {
		raw, err := c.ws.readMessage()
		if err != nil {
			c.mu.Lock()
			c.deadErr = fmt.Errorf("DevTools connection lost: %w", err)
			for id, ch := range c.pending {
				ch <- cdpReply{err: c.deadErr}
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		// CDP and WebDriver BiDi share the id/method/params/result
		// envelope; they differ in errors (CDP: error{code,message};
		// BiDi: type:"error", error:"<code>", message:"...") and
		// events (BiDi adds type:"event"). One client serves both.
		var msg struct {
			ID        int             `json:"id"`
			SessionID string          `json:"sessionId"`
			Type      string          `json:"type"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			Result    json.RawMessage `json:"result"`
			Error     json.RawMessage `json:"error"`
			Message   string          `json:"message"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			// A garbled message may have been a blocked-request
			// event: poison teardown rather than dropping it
			// unseen (removal would release that request).
			c.poison()
			continue
		}
		if msg.Method != "" {
			c.dispatchEventSession(msg.Method, msg.Params, msg.SessionID)
			continue
		}
		c.mu.Lock()
		ch, ok := c.pending[msg.ID]
		if ok {
			delete(c.pending, msg.ID)
		}
		c.mu.Unlock()
		if !ok {
			continue
		}
		if len(msg.Error) > 0 && string(msg.Error) != "null" {
			var cdpErr struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			if json.Unmarshal(msg.Error, &cdpErr) == nil && cdpErr.Message != "" {
				// r341b: browser-supplied code/message are
				// sanitized+capped before reaching the model
				// result (browser_protoerr341b.go).
				ch <- cdpReply{err: cdpProtocolError341b(cdpErr.Code, cdpErr.Message)}
			} else {
				var code string
				_ = json.Unmarshal(msg.Error, &code)
				ch <- cdpReply{err: bidiProtocolError341b(code, msg.Message)}
			}
		} else {
			ch <- cdpReply{result: msg.Result}
		}
	}
}

// call sends one CDP command and waits for its reply or ctx.
func (c *cdpClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.callWithSession(ctx, "", method, params)
}

// deadError321 reports the terminal reader error if the
// connection is already dead (r321), nil while alive. Caller
// must hold mu. done is checked too: it closes as readLoop
// returns, covering any path that ends the reader.
func (c *cdpClient) deadError321() error {
	if c.deadErr != nil {
		return c.deadErr
	}
	select {
	case <-c.done:
		return fmt.Errorf("DevTools connection lost: reader exited")
	default:
		return nil
	}
}

func (c *cdpClient) callWithSession(ctx context.Context, sessionID, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if err := c.deadError321(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	c.nextID++
	id := c.nextID
	ch := make(chan cdpReply, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	frame := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		frame["sessionId"] = sessionID
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := c.ws.writeFrameDeadline(0x1, payload, deadline); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("send %s: %w", method, err)
	}
	select {
	case reply := <-ch:
		return reply.result, reply.err
	case <-c.done:
		// Reader died while waiting (r321): prefer a reply
		// that already landed, else fail connection-lost now
		// instead of burning the caller timeout.
		select {
		case reply := <-ch:
			return reply.result, reply.err
		default:
		}
		c.mu.Lock()
		delete(c.pending, id)
		err := c.deadError321()
		c.mu.Unlock()
		if err == nil {
			err = fmt.Errorf("DevTools connection lost: reader exited")
		}
		return nil, err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

// sendOnly writes one command frame without awaiting a reply
// (the reply, if any, carries an id with no pending entry and
// is ignored by the reader). Used to fail blocked requests
// when handler capacity is exhausted: awaiting a reply on the
// reader goroutine would deadlock reply routing.
func (c *cdpClient) sendOnly(method string, params any) bool {
	return c.sendOnlySession("", method, params)
}

func (c *cdpClient) sendOnlySession(sessionID, method string, params any) bool {
	if c.ws == nil {
		return false
	}
	c.mu.Lock()
	if c.deadError321() != nil {
		// Dead conn (r321): a verdict written into it was never
		// delivered — report false so overflow poisons teardown
		// instead of claiming the request was failed.
		c.mu.Unlock()
		return false
	}
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	frame := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		frame["sessionId"] = sessionID
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		return false
	}
	return c.ws.writeFrameDeadline(0x1, payload, time.Now().Add(2*time.Second)) == nil
}

// poison marks the client as having an intercept event whose
// verdict cannot be proven delivered. quiesceEvents then
// reports false and teardown must not remove interception
// (which would release the blocked request); it neutralises
// the tab instead. Fail-closed by construction.
func (c *cdpClient) poison() {
	c.mu.Lock()
	c.poisoned = true
	c.poisons546++
	if c.cond != nil {
		c.cond.Broadcast()
	}
	c.mu.Unlock()
}

// poisonCount546 reports how many times poison() fired (r546).
func (c *cdpClient) poisonCount546() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.poisons546
}

// idle546 reports whether every dispatched event handler has
// finished (r546 poison accounting is complete only then).
func (c *cdpClient) idle546() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inflight == 0
}

func (c *cdpClient) isPoisoned() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.poisoned
}

// dispatchEvent runs one event handler on its own goroutine
// (verdicts resolve DNS; the reader must keep routing replies),
// tracked in inflight from before the goroutine starts until it
// finishes — including during teardown, so quiesceEvents can
// never observe idle while a verdict is still to be delivered.
func (c *cdpClient) dispatchEvent(method string, params json.RawMessage) {
	c.dispatchEventSession(method, params, "")
}

func (c *cdpClient) dispatchEventSession(method string, params json.RawMessage, sessionID string) {
	// r365: sync recorders first, inline on the reader, so
	// their state follows wire order; they owe no verdict, so
	// they are not inflight-tracked and never overflow-dropped.
	if c.onEventSync != nil && c.onEventSync(method, params, sessionID) {
		return
	}
	if c.onEvent == nil {
		return
	}
	c.mu.Lock()
	if c.inflight >= maxInflightEvents {
		overflow := c.onOverflow
		c.mu.Unlock()
		handled := false
		if overflow != nil {
			if cmd, params, ok := overflow(method, params); ok {
				handled = c.sendOnlySession(sessionID, cmd, params)
			}
		}
		if !handled && overflowPoisons338(method) {
			// Blocked request / dialog / paused target with no
			// verdict: teardown must not release it unseen.
			c.poison()
		}
		return
	}
	c.inflight++
	c.mu.Unlock()
	go func() {
		defer func() {
			c.mu.Lock()
			c.inflight--
			if c.cond != nil {
				c.cond.Broadcast()
			}
			c.mu.Unlock()
		}()
		c.onEvent(method, params, sessionID)
	}()
}

// isClosing reports whether teardown has begun: intercept
// handlers must then fail blocked requests immediately instead
// of resolving DNS, so their verdict lands before removal.
func (c *cdpClient) isClosing() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closing
}

// quiesceEvents begins teardown and waits (bounded) until every
// in-flight event handler has finished. It returns false on
// timeout: the caller must then NOT remove interception (that
// would release blocked requests whose verdicts never landed)
// and should disconnect only. Idempotent and safe to repeat.
func (c *cdpClient) quiesceEvents(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cond == nil {
		c.cond = sync.NewCond(&c.mu)
	}
	c.closing = true
	for c.inflight > 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		timer := time.AfterFunc(remaining, func() {
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		})
		c.cond.Wait()
		timer.Stop()
	}
	return !c.poisoned
}

// waitInflightEvents332 waits (bounded) until every in-flight
// event handler has finished, WITHOUT beginning teardown
// (closing stays false, unlike quiesceEvents). r332: evidence
// drains at action-result time must not race a handler that is
// still recording its evidence after its verdict RPC returns.
// Returns false on timeout; the caller proceeds regardless
// (bounded, never hangs a result on a stuck handler).
func (c *cdpClient) waitInflightEvents332(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cond == nil {
		c.cond = sync.NewCond(&c.mu)
	}
	for c.inflight > 0 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return false
		}
		timer := time.AfterFunc(remaining, func() {
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		})
		c.cond.Wait()
		timer.Stop()
	}
	return true
}

// close disconnects, idempotently. Callers that must deliver
// intercept verdicts first quiesceEvents before calling this.
func (c *cdpClient) close() {
	c.closeOnce.Do(func() { c.ws.close() })
}

// validateDebuggerWSURL checks a webSocketDebuggerUrl from a
// /json/list reply against the port we actually dialled: loopback
// IP literal, exact port, no userinfo/query/fragment
// (cdpquery1266: bare '#' checked on the raw string — it parses
// to an empty Fragment). A spoofed list reply must not move the
// control channel to another local service's websocket.
func validateDebuggerWSURL(raw string, wantPort int) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("parse DevTools websocket URL: %w", err)
	}
	ip := net.ParseIP(u.Hostname())
	port, _ := strconv.Atoi(u.Port())
	if u.Scheme != "ws" || u.User != nil || u.ForceQuery ||
		u.RawQuery != "" || strings.Contains(raw, "#") ||
		ip == nil || !ip.IsLoopback() || port != wantPort {
		return fmt.Errorf("refusing DevTools websocket %q: want ws://127.0.0.1:%d/... from the configured endpoint", raw, wantPort)
	}
	return nil
}
