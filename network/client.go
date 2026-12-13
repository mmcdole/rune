package network

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// ErrNotConnected indicates a closed or superseded connection.
var ErrNotConnected = errors.New("not connected")

// TCPClient owns the active TCP connection and publishes deep-copied event
// batches that the receiver may retain.
type TCPClient struct {
	// Stable across connections; blocking publication applies TCP backpressure.
	inboundChan chan Inbound

	mu      sync.Mutex
	current *connection
	// desiredConnectionID gates dials and sends: only work carrying this ID
	// is accepted. BeginConnect sets it to the ID Session issued; Disconnect
	// bumps it so no pending dial can match.
	desiredConnectionID uint64
	cancelDial          context.CancelFunc // protected by mu; safe to call after completion
}

// connection owns the state and workers for one TCP connection.
type connection struct {
	conn         net.Conn
	connectionID uint64
	parser       *Parser

	// Read sources for MCCP2. raw is the underlying byte source - a
	// byte-exact bufio.Reader once compression has run, so a clean zlib
	// stream end resumes plain telnet without losing bytes. zr is the zlib
	// stream over raw while compression is active, and nil otherwise.
	// Only readLoop touches these after Connect returns.
	raw    io.Reader
	zr     io.ReadCloser
	secure bool

	// writeLoop is the sole socket writer; other goroutines enqueue here.
	sendQueue chan []byte
	closed    bool // protected by TCPClient.mu, rejects sends while reporting EOF

	// Signal to stop internal goroutines
	done      chan struct{}
	closeOnce sync.Once
}

// NewTCPClient creates a new client.
func NewTCPClient() *TCPClient {
	return &TCPClient{
		inboundChan: make(chan Inbound, 256),
	}
}

// BeginConnect records the next connection ID before its asynchronous dial,
// cancelling older dials so they cannot replace it.
func (c *TCPClient) BeginConnect(connectionID uint64) {
	c.mu.Lock()
	c.desiredConnectionID = connectionID
	old := c.detachLocked()
	c.mu.Unlock()
	if old != nil {
		old.close()
	}
}

// Connect dials address and installs it unless connectionID was superseded.
func (c *TCPClient) Connect(ctx context.Context, address string, connectionID uint64) error {
	c.mu.Lock()
	if c.desiredConnectionID != connectionID {
		c.mu.Unlock()
		return context.Canceled
	}
	// Register cancellation before dialing, under the same lock used by
	// BeginConnect and Disconnect, so neither can miss an in-flight dial.
	ctx, cancel := context.WithCancel(ctx)
	if c.cancelDial != nil {
		c.cancelDial()
	}
	c.cancelDial = cancel
	c.mu.Unlock()
	defer cancel()

	hostport, useTLS, insecure, err := splitAddress(address)
	if err != nil {
		return err
	}

	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", dialOverride(hostport))
	if err != nil {
		return err
	}

	if tcpConn, ok := conn.(*net.TCPConn); ok {
		tcpConn.SetKeepAlive(true)
		tcpConn.SetKeepAlivePeriod(30 * time.Second)
	}

	if useTLS {
		host, _, splitErr := net.SplitHostPort(hostport)
		if splitErr != nil {
			host = hostport
		}
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName:         host,
			InsecureSkipVerify: insecure,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return fmt.Errorf("TLS handshake: %w", err)
		}
		conn = tlsConn
	}
	cx := &connection{
		conn:         conn,
		connectionID: connectionID,
		raw:          conn,
		parser:       NewParser(),
		sendQueue:    make(chan []byte, 4096),
		done:         make(chan struct{}),
		secure:       useTLS,
	}

	// Ignore a dial superseded by BeginConnect or Disconnect.
	c.mu.Lock()
	if c.desiredConnectionID != connectionID || ctx.Err() != nil {
		c.mu.Unlock()
		conn.Close()
		return context.Canceled
	}
	old := c.current
	c.current = cx
	c.mu.Unlock()
	if old != nil {
		old.close()
	}
	go c.readLoop(cx, address)
	go cx.writeLoop()

	return nil
}

// Disconnect cancels pending dials and closes the active connection.
func (c *TCPClient) Disconnect() {
	c.mu.Lock()
	c.desiredConnectionID++
	old := c.detachLocked()
	c.mu.Unlock()
	if old != nil {
		old.close()
	}
}

// SendLine queues one game line for the identified connection. Line data is
// text: IAC bytes are doubled so the server reads them as data, and the CRLF
// terminator is appended here, so the write loop handles one uniform byte
// slice.
func (c *TCPClient) SendLine(connectionID uint64, line string) error {
	if strings.ContainsAny(line, "\r\n") {
		return fmt.Errorf("game line cannot contain CR or LF")
	}
	data := []byte(line)
	if bytes.IndexByte(data, cmdIAC) >= 0 {
		data = escapeIAC(data)
	}
	data = append(data, '\r', '\n')
	return c.enqueue(connectionID, data)
}

// SendFrame queues raw Telnet protocol bytes for the identified connection.
func (c *TCPClient) SendFrame(connectionID uint64, frame []byte) error {
	return c.enqueue(connectionID, bytes.Clone(frame))
}

// Inbound delivers connection, data, and disconnect events in order per connection.
func (c *TCPClient) Inbound() <-chan Inbound {
	return c.inboundChan
}

// IsTLSAddress reports whether address uses a TLS scheme (tls:// or
// tls+insecure://).
func IsTLSAddress(address string) bool {
	_, useTLS, _, err := splitAddress(address)
	return err == nil && useTLS
}

// splitAddress separates an optional scheme prefix from host:port.
// Supported schemes: "telnet://" (plain TCP, the default when no
// scheme is given), "tls://" (TLS with certificate verification), and
// "tls+insecure://" (TLS without verification - many MUDs run
// self-signed certificates).
func splitAddress(address string) (hostport string, useTLS, insecure bool, err error) {
	scheme, rest, found := strings.Cut(address, "://")
	if !found {
		return address, false, false, nil
	}
	switch scheme {
	case "telnet", "tcp":
		return rest, false, false, nil
	case "tls":
		return rest, true, false, nil
	case "tls+insecure":
		return rest, true, true, nil
	default:
		return "", false, false, fmt.Errorf("unknown scheme %q (use telnet://, tls:// or tls+insecure://)", scheme)
	}
}

// dialOverride maps a canonical host:port to an alternate dial target via
// RUNE_DIAL_OVERRIDES, a comma-separated list of canonical=actual pairs
// (e.g. "mud.example.com:4000=127.0.0.1:4000"). The override changes only
// where the TCP connection goes: the canonical address remains the
// connection's identity for display, reconnect state, and TLS SNI. It is a
// development seam - demo recordings and tests stand up a local scripted
// server under a real-looking address - and is unset in normal use.
func dialOverride(hostport string) string {
	overrides := os.Getenv("RUNE_DIAL_OVERRIDES")
	if overrides == "" {
		return hostport
	}
	for _, pair := range strings.Split(overrides, ",") {
		canonical, actual, found := strings.Cut(strings.TrimSpace(pair), "=")
		if found && canonical == hostport {
			return actual
		}
	}
	return hostport
}

// detachLocked cancels any pending dial and detaches the active connection
// for the caller to close after unlocking. c.mu must be held.
func (c *TCPClient) detachLocked() *connection {
	if c.cancelDial != nil {
		c.cancelDial()
		c.cancelDial = nil
	}
	old := c.current
	c.current = nil
	return old
}

// enqueue hands owned bytes to the identified connection's write loop.
// Validation and enqueue share the lock, so a reconnect cannot redirect stale
// Session work to the new socket.
func (c *TCPClient) enqueue(connectionID uint64, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cx := c.current
	if cx == nil || cx.connectionID != connectionID || cx.closed {
		return ErrNotConnected
	}
	select {
	case cx.sendQueue <- data:
		return nil
	default:
		return fmt.Errorf("send buffer full (network stalled?)")
	}
}

// A single publisher orders connection, data and EOF. A full queue pauses reads.
func (c *TCPClient) readLoop(cx *connection, address string) {
	if !c.publish(cx, Inbound{Kind: InboundConnected, Address: address}) {
		return
	}

	buf := make([]byte, 4096)

	for {
		n, err := cx.source().Read(buf)

		if n > 0 && !c.processIncoming(cx, buf[:n]) {
			return
		}

		if err != nil {
			// A clean zlib stream end is not a connection error: MCCP
			// may terminate and the server resumes plain telnet. The
			// byte-exact raw reader still holds any bytes that
			// followed the compressed stream.
			if cx.zr != nil && err == io.EOF {
				cx.zr.Close()
				cx.zr = nil
				continue
			}

			c.remoteClose(cx)
			return
		}
	}
}

// Keep the connection reachable so Disconnect or BeginConnect can cancel
// the final notification if the inbound queue is full.
func (c *TCPClient) remoteClose(cx *connection) {
	c.mu.Lock()
	if c.current != cx {
		c.mu.Unlock()
		return
	}
	cx.closed = true
	c.mu.Unlock()

	cx.conn.Close()
	c.publish(cx, Inbound{Kind: InboundDisconnect})
	cx.shutdown()

	c.mu.Lock()
	if c.current == cx {
		c.current = nil
	}
	c.mu.Unlock()
}

// processIncoming publishes any Session-facing events from one parser call as
// one owned batch, then activates transport-local MCCP decompression if the
// parser stopped at an MCCP2 subnegotiation boundary.
func (c *TCPClient) processIncoming(cx *connection, data []byte) bool {
	events, mccpRest, startMCCP := cx.parser.receive(data)
	if len(events) > 0 {
		for i := range events {
			events[i].data = bytes.Clone(events[i].data)
		}
		batch := EventBatch{secure: cx.secure, events: events}
		if !c.publish(cx, Inbound{Kind: InboundBatch, Batch: batch}) {
			return false
		}
	}

	if startMCCP {
		if err := cx.startDecompression(mccpRest); err != nil {
			// The stream is unrecoverable without valid zlib data -
			// close the socket; readLoop's error path reports the
			// disconnect.
			cx.conn.Close()
			return true // let readLoop observe the read error
		}
	}
	return true
}

// publish sends one message tagged with cx's connection ID. It reports
// whether the connection is still alive to keep reading.
func (c *TCPClient) publish(cx *connection, msg Inbound) bool {
	msg.ConnectionID = cx.connectionID
	select {
	case c.inboundChan <- msg:
		return true
	case <-cx.done:
		return false
	}
}

// startDecompression switches the read path to a zlib stream, seeded
// with any compressed bytes that arrived in the activating read. The
// underlying source becomes a byte-exact bufio.Reader, so zlib never
// over-reads and a clean stream end can resume plain telnet.
func (cx *connection) startDecompression(remaining []byte) error {
	if cx.zr != nil {
		return nil
	}
	src := bufio.NewReader(io.MultiReader(bytes.NewReader(remaining), cx.raw))
	zr, err := zlib.NewReader(src)
	if err != nil {
		return err
	}
	cx.raw = src
	cx.zr = zr
	return nil
}

// source is what readLoop consumes: the zlib stream while MCCP2 is active,
// otherwise the raw byte source.
func (cx *connection) source() io.Reader {
	if cx.zr != nil {
		return cx.zr
	}
	return cx.raw
}

// writeLoop handles outgoing data for the connection.
// It is the sole writer to the socket, so write deadlines cannot race.
func (cx *connection) writeLoop() {
	for {
		select {
		case <-cx.done:
			return
		case data := <-cx.sendQueue:
			if !cx.write(data) {
				return
			}
		}
	}
}

// write sends one queued message. On failure it closes the socket so readLoop
// observes the error and reports the disconnect.
func (cx *connection) write(data []byte) bool {
	cx.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := cx.conn.Write(data)
	cx.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		cx.conn.Close()
		return false
	}
	return true
}

// close cleanly shuts down the connection resources
func (cx *connection) close() {
	cx.conn.Close()
	cx.shutdown()
}

func (cx *connection) shutdown() {
	cx.closeOnce.Do(func() {
		close(cx.done)
	})
}
