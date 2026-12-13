package network

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestSplitAddress(t *testing.T) {
	cases := []struct {
		in       string
		hostport string
		useTLS   bool
		insecure bool
		wantErr  bool
	}{
		{"mud.example.com:4000", "mud.example.com:4000", false, false, false},
		{"telnet://mud.example.com:4000", "mud.example.com:4000", false, false, false},
		{"tcp://mud.example.com:4000", "mud.example.com:4000", false, false, false},
		{"tls://mud.example.com:4000", "mud.example.com:4000", true, false, false},
		{"tls+insecure://mud.example.com:4000", "mud.example.com:4000", true, true, false},
		{"gopher://mud.example.com:4000", "", false, false, true},
	}
	for _, c := range cases {
		hostport, useTLS, insecure, err := splitAddress(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("splitAddress(%q): expected error", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("splitAddress(%q): %v", c.in, err)
			continue
		}
		if hostport != c.hostport || useTLS != c.useTLS || insecure != c.insecure {
			t.Errorf("splitAddress(%q) = (%q, %v, %v), want (%q, %v, %v)",
				c.in, hostport, useTLS, insecure, c.hostport, c.useTLS, c.insecure)
		}
		if got := IsTLSAddress(c.in); got != c.useTLS {
			t.Errorf("IsTLSAddress(%q) = %v, want %v", c.in, got, c.useTLS)
		}
	}
	if IsTLSAddress("gopher://mud.example.com:4000") {
		t.Error("IsTLSAddress(unknown scheme) = true, want false")
	}
}

func TestConnectRejectsSupersededRequest(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			conn.Close()
		}
	}()

	const staleID, currentID = 1, 2
	c := NewTCPClient()
	c.BeginConnect(currentID)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = c.Connect(ctx, ln.Addr().String(), staleID)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stale Connect error = %v, want context.Canceled", err)
	}
	if c.current != nil {
		t.Fatal("stale Connect installed a connection")
	}
}

// selfSignedServer starts a TLS listener with a throwaway self-signed
// certificate that writes greeting to every connection.
func selfSignedServer(t *testing.T, greeting string) net.Listener {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "rune-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				c.Write([]byte(greeting)) // handshake failures surface here; ignored
				c.Close()
			}(conn)
		}
	}()
	return ln
}

func TestTLSConnectInsecure(t *testing.T) {
	ln := selfSignedServer(t, "hello\r\n")

	c := NewTCPClient()
	defer c.Disconnect()
	c.BeginConnect(1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Connect(ctx, "tls+insecure://"+ln.Addr().String(), 1); err != nil {
		t.Fatalf("connect: %v", err)
	}
	driven := driveProtocol(t, c, 1, 0, 0)

	if got := dataThrough(t, driven, "hello\r\n", "TLS greeting"); got != "hello\r\n" {
		t.Fatalf("got data %q, want %q", got, "hello\r\n")
	}
}

func TestTLSVerificationRejectsSelfSigned(t *testing.T) {
	ln := selfSignedServer(t, "hello\r\n")

	c := NewTCPClient()
	c.BeginConnect(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Connect(ctx, "tls://"+ln.Addr().String(), 1); err == nil {
		c.Disconnect()
		t.Fatal("expected certificate verification failure for tls:// against self-signed cert")
	}
}

// --- Protocol loopback helpers ---

// telnetServer starts a plain TCP listener that runs script on the
// first accepted connection. Returns the address to dial.
func telnetServer(t *testing.T, script func(t *testing.T, conn net.Conn)) string {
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
		script(t, conn)
	}()
	return ln.Addr().String()
}

// protocolClient drives Protocol synchronously over a real TCPClient and keeps
// application effects observable to a test.
type protocolClient struct {
	*TCPClient
	connectionID uint64
	protocol     *Protocol
	effects      chan Effect
	disconnected chan struct{}
}

func driveProtocol(t *testing.T, client *TCPClient, connectionID uint64, width, height int) *protocolClient {
	t.Helper()
	driven := &protocolClient{
		TCPClient:    client,
		connectionID: connectionID,
		protocol:     NewProtocol(width, height),
		effects:      make(chan Effect, 256),
		disconnected: make(chan struct{}),
	}
	go func() {
		for inbound := range client.Inbound() {
			if inbound.ConnectionID != connectionID {
				continue
			}
			if inbound.Kind == InboundConnected {
				continue
			}
			if inbound.Kind == InboundDisconnect {
				close(driven.disconnected)
				return
			}
			ok := driven.protocol.Process(inbound.Batch, func(effect Effect) bool {
				if effect.Kind == EffectSendFrame {
					if err := client.SendFrame(connectionID, effect.Data); err != nil {
						return false
					}
				}
				driven.effects <- effect
				return true
			})
			if !ok {
				return
			}
		}
	}()
	return driven
}

func connectLoopbackSize(t *testing.T, addr string, width, height int) *protocolClient {
	t.Helper()
	c := NewTCPClient()
	t.Cleanup(c.Disconnect)
	c.BeginConnect(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Connect(ctx, addr, 1); err != nil {
		t.Fatalf("connect: %v", err)
	}
	return driveProtocol(t, c, 1, width, height)
}

func connectLoopback(t *testing.T, addr string) *protocolClient {
	t.Helper()
	return connectLoopbackSize(t, addr, 0, 0)
}

// expectBytes reads from conn until want appears in the stream (or
// times out). Returns everything read.
func expectBytes(t *testing.T, conn net.Conn, want []byte, what string) []byte {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer conn.SetReadDeadline(time.Time{})

	var got []byte
	buf := make([]byte, 512)
	for !bytes.Contains(got, want) {
		n, err := conn.Read(buf)
		if n > 0 {
			got = append(got, buf[:n]...)
		}
		if err != nil {
			t.Fatalf("%s: wanted %v in stream, got %v (read error: %v)", what, want, got, err)
		}
	}
	return got
}

var (
	errDropped = errors.New("connection dropped")
	errTimeout = errors.New("timed out")
)

// next returns the next effect, errDropped once the connection has dropped
// and every effect before the drop has been returned, or errTimeout. The
// driver queues effects before it closes disconnected, but a select with
// both ready picks either, so the drop is reported only once the queue is
// empty.
func (c *protocolClient) next(deadline <-chan time.Time) (Effect, error) {
	select {
	case effect := <-c.effects:
		return effect, nil
	case <-c.disconnected:
		select {
		case effect := <-c.effects:
			return effect, nil
		default:
			return Effect{}, errDropped
		}
	case <-deadline:
		return Effect{}, errTimeout
	}
}

// nextEffect waits for the next protocol effect of the given kind.
func nextEffect(t *testing.T, c *protocolClient, kind EffectKind, what string) Effect {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		effect, err := c.next(deadline)
		if err != nil {
			t.Fatalf("%s: %v waiting for effect kind %d", what, err, kind)
		}
		if effect.Kind == kind {
			return effect
		}
	}
}

// dataThrough collects application-data events until want appears. Network
// deliberately exposes Telnet data rather than socket-read boundaries, so
// loopback tests compare the reconstructed stream instead of individual reads.
func dataThrough(t *testing.T, c *protocolClient, want, what string) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	var got bytes.Buffer
	for {
		effect, err := c.next(deadline)
		if err != nil {
			t.Fatalf("%s: %v waiting for %q in data %q", what, err, want, got.String())
		}
		if effect.Kind == EffectServerData {
			got.Write(effect.Data)
			if bytes.Contains(got.Bytes(), []byte(want)) {
				return got.String()
			}
		}
	}
}

// blockedWriteConn makes a socket write observable and keeps it blocked until
// release is called. It lets concurrency tests avoid relying on kernel buffer
// sizes.
type blockedWriteConn struct {
	writeStarted chan struct{}
	writeRelease chan struct{}
	startOnce    sync.Once
	releaseOnce  sync.Once
}

func newBlockedWriteConn() *blockedWriteConn {
	return &blockedWriteConn{
		writeStarted: make(chan struct{}),
		writeRelease: make(chan struct{}),
	}
}

func (c *blockedWriteConn) Read([]byte) (int, error) { return 0, net.ErrClosed }

func (c *blockedWriteConn) Write(p []byte) (int, error) {
	c.startOnce.Do(func() { close(c.writeStarted) })
	<-c.writeRelease
	return len(p), nil
}

func (c *blockedWriteConn) Close() error {
	c.release()
	return nil
}

func (c *blockedWriteConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *blockedWriteConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *blockedWriteConn) SetDeadline(time.Time) error      { return nil }
func (c *blockedWriteConn) SetReadDeadline(time.Time) error  { return nil }
func (c *blockedWriteConn) SetWriteDeadline(time.Time) error { return nil }

func (c *blockedWriteConn) release() {
	c.releaseOnce.Do(func() { close(c.writeRelease) })
}

// --- Identity negotiation over a real socket ---

func TestIdentityNegotiationLoopback(t *testing.T) {
	done := make(chan struct{})
	addr := telnetServer(t, func(t *testing.T, conn net.Conn) {
		defer close(done)

		// TTYPE: DO -> WILL, SEND -> IS RUNE
		conn.Write([]byte{cmdIAC, cmdDO, optTTYPE})
		expectBytes(t, conn, []byte{cmdIAC, cmdWILL, optTTYPE}, "WILL TTYPE")
		conn.Write(subnegFrame(optTTYPE, []byte{cmdSEND}))
		wantTTYPE := subnegFrame(optTTYPE, append([]byte{cmdIS}, []byte("RUNE")...))
		expectBytes(t, conn, wantTTYPE, "TTYPE IS RUNE")

		// NAWS: DO -> WILL + size report (set before connect)
		conn.Write([]byte{cmdIAC, cmdDO, optNAWS})
		expectBytes(t, conn, subnegFrame(optNAWS, []byte{0, 100, 0, 30}), "NAWS 100x30")

		// CHARSET: server WILL, then REQUEST -> ACCEPTED UTF-8
		conn.Write([]byte{cmdIAC, cmdWILL, optCharset})
		expectBytes(t, conn, []byte{cmdIAC, cmdDO, optCharset}, "DO CHARSET")
		conn.Write(subnegFrame(optCharset, append([]byte{charsetRequest}, []byte(";UTF-8")...)))
		wantCharset := subnegFrame(optCharset, append([]byte{charsetAccepted}, []byte("UTF-8")...))
		expectBytes(t, conn, wantCharset, "CHARSET ACCEPTED UTF-8")

		// NEW-ENVIRON: DO -> WILL, SEND CLIENT_NAME -> IS ... RUNE
		conn.Write([]byte{cmdIAC, cmdDO, optNewEnviron})
		expectBytes(t, conn, []byte{cmdIAC, cmdWILL, optNewEnviron}, "WILL NEW-ENVIRON")
		req := append([]byte{environSEND, environVAR}, []byte("CLIENT_NAME")...)
		conn.Write(subnegFrame(optNewEnviron, req))
		var reply []byte
		reply = append(reply, environIS, environVAR)
		reply = append(reply, []byte("CLIENT_NAME")...)
		reply = append(reply, environVALUE)
		reply = append(reply, []byte("RUNE")...)
		expectBytes(t, conn, subnegFrame(optNewEnviron, reply), "NEW-ENVIRON IS CLIENT_NAME")
	})

	connectLoopbackSize(t, addr, 100, 30)

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("server script did not complete")
	}
}

// --- MCCP2 ---

// TestMCCP2DecompressAndResume verifies the full MCCP2 lifecycle:
// negotiation, decompression of the zlib stream, and a clean stream
// end resuming plain telnet without losing the bytes that follow.
func TestMCCP2DecompressAndResume(t *testing.T) {
	addr := telnetServer(t, func(t *testing.T, conn net.Conn) {
		conn.Write([]byte{cmdIAC, cmdWILL, optMCCP2})
		expectBytes(t, conn, []byte{cmdIAC, cmdDO, optMCCP2}, "DO MCCP2")

		// Compression marker + complete zlib stream + plain trailer,
		// all in one burst - exercises the byte-exact handoff.
		var payload bytes.Buffer
		payload.Write([]byte{cmdIAC, cmdSB, optMCCP2, cmdIAC, cmdSE})
		zw := zlib.NewWriter(&payload)
		zw.Write([]byte("compressed one\r\ncompressed two\r\n"))
		zw.Close() // Z_STREAM_END: compression over
		payload.Write([]byte("plain after stream\r\n"))
		conn.Write(payload.Bytes())

		// Keep the connection open until the test finishes reading
		buf := make([]byte, 1)
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		conn.Read(buf)
	})

	c := connectLoopback(t, addr)

	want := "compressed one\r\ncompressed two\r\nplain after stream\r\n"
	if got := dataThrough(t, c, "plain after stream\r\n", "MCCP stream and trailer"); got != want {
		t.Fatalf("got data %q, want %q", got, want)
	}
}

// Exercise readLoop with explicit read boundaries: separate TCP writes do not
// guarantee separate reads. The loopback test above covers actual socket wiring.
func TestMCCP2ReadChunkingPreservesDataAndPlainTrailer(t *testing.T) {
	const compressed = "compressed one\r\ncompressed two\r\n"
	const trailer = "plain after stream\r\n"
	var wire bytes.Buffer
	wire.Write([]byte{cmdIAC, cmdSB, optMCCP2, cmdIAC, cmdSE})
	zw := zlib.NewWriter(&wire)
	if _, err := zw.Write([]byte(compressed)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	wire.WriteString(trailer)

	type readCase struct {
		name   string
		chunks [][]byte
	}
	cases := []readCase{{name: "unsplit", chunks: [][]byte{wire.Bytes()}}}
	var singleBytes [][]byte
	for split := 1; split < wire.Len(); split++ {
		cases = append(cases, readCase{fmt.Sprintf("split-%d", split), [][]byte{wire.Bytes()[:split], wire.Bytes()[split:]}})
	}
	for i := range wire.Len() {
		singleBytes = append(singleBytes, wire.Bytes()[i:i+1])
	}
	cases = append(cases, readCase{"one-byte-at-a-time", singleBytes})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var readers []io.Reader
			for _, chunk := range tc.chunks {
				readers = append(readers, bytes.NewReader(chunk))
			}
			// MultiReader returns each chunk separately, including when zlib
			// starts reading the underlying source during activation.
			source := io.MultiReader(readers...)
			conn, peer := net.Pipe()
			defer conn.Close()
			defer peer.Close()
			// Complete WILL/DO before activation, as an MCCP server must.
			parser := NewParser()
			negotiation, _, _ := parser.receive([]byte{cmdIAC, cmdWILL, optMCCP2})
			if len(negotiation) != 2 || negotiation[0].kind != telnetEventSendFrame ||
				!bytes.Equal(negotiation[0].data, []byte{cmdIAC, cmdDO, optMCCP2}) {
				t.Fatalf("MCCP negotiation = %+v, want DO MCCP2", negotiation)
			}
			cx := &connection{
				conn: conn, connectionID: 1, parser: parser,
				raw: source, done: make(chan struct{}),
			}
			// Capacity bounds every byte-sized batch plus connect and EOF, so
			// the real read loop can run synchronously to completion.
			c := &TCPClient{current: cx, inboundChan: make(chan Inbound, wire.Len()+2)}
			c.readLoop(cx, "mud:4000")
			if first := <-c.Inbound(); first.Kind != InboundConnected || first.Address != "mud:4000" {
				t.Fatalf("expected connection before data, got %+v", first)
			}
			close(c.inboundChan)

			var got bytes.Buffer
			disconnects := 0
			for inbound := range c.Inbound() {
				if inbound.ConnectionID != 1 || disconnects != 0 {
					t.Fatalf("unexpected inbound envelope or event after EOF: %+v", inbound)
				}
				if inbound.Kind == InboundDisconnect {
					disconnects++
					continue
				}
				if inbound.Kind != InboundBatch || len(inbound.Batch.events) == 0 {
					t.Fatalf("expected a nonempty data batch: %+v", inbound)
				}
				for _, event := range inbound.Batch.events {
					if event.kind != telnetEventData {
						t.Fatalf("transport-local compression event escaped: %+v", event)
					}
					got.Write(event.data)
				}
			}
			if got.String() != compressed+trailer {
				t.Fatalf("data = %q, want %q", got.String(), compressed+trailer)
			}
			if cx.zr != nil || disconnects != 1 || c.current != nil {
				t.Fatalf("unclean stream end: compressed=%t disconnects=%d current=%p", cx.zr != nil, disconnects, c.current)
			}
		})
	}
}

// TestMCCP2CorruptStreamDisconnects verifies a broken zlib stream is
// treated as a hard connection error (the stream is unrecoverable),
// not a hang or a crash.
func TestMCCP2CorruptStreamDisconnects(t *testing.T) {
	addr := telnetServer(t, func(t *testing.T, conn net.Conn) {
		conn.Write([]byte{cmdIAC, cmdWILL, optMCCP2})
		expectBytes(t, conn, []byte{cmdIAC, cmdDO, optMCCP2}, "DO MCCP2")
		conn.Write([]byte{cmdIAC, cmdSB, optMCCP2, cmdIAC, cmdSE})
		conn.Write([]byte("this is not zlib data"))

		buf := make([]byte, 1)
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		conn.Read(buf)
	})

	c := connectLoopback(t, addr)
	select {
	case <-c.disconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for disconnect on corrupt stream")
	}
}

// When the server closes, the client must close its own socket, not leave it
// half-closed until garbage collection.
func TestServerCloseClosesClientSocket(t *testing.T) {
	clientClosed := make(chan error, 1)
	addr := telnetServer(t, func(t *testing.T, conn net.Conn) {
		conn.(*net.TCPConn).CloseWrite()
		conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err := io.Copy(io.Discard, conn) // returns nil at EOF
		clientClosed <- err
	})

	c := connectLoopback(t, addr)
	select {
	case <-c.disconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for disconnect after server close")
	}
	if err := <-clientClosed; err != nil {
		t.Fatalf("client socket still open after server close: %v", err)
	}
}

func TestBlockedRemoteClose(t *testing.T) {
	for _, action := range []string{"disconnect", "reconnect", "drain"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn, peer := net.Pipe()
				cx := &connection{
					conn:         conn,
					raw:          conn,
					connectionID: 1,
					sendQueue:    make(chan []byte, 1),
					done:         make(chan struct{}),
				}
				c := &TCPClient{current: cx, inboundChan: make(chan Inbound, 1)}
				go c.readLoop(cx, "mud:4000")
				go cx.writeLoop()
				peer.Close()
				// The connected event fills the queue, so EOF cannot be published.
				synctest.Wait()
				if err := c.SendLine(1, "look"); !errors.Is(err, ErrNotConnected) {
					t.Fatalf("send after EOF: %v", err)
				}

				// synctest requires both workers to exit in every case.
				switch action {
				case "disconnect":
					c.Disconnect()
				case "reconnect":
					c.BeginConnect(2)
				case "drain":
					<-c.Inbound()
					if msg := <-c.Inbound(); msg.Kind != InboundDisconnect || msg.ConnectionID != 1 {
						t.Fatalf("expected disconnect after queue drained, got %+v", msg)
					}
				}
			})
		})
	}
}

// --- GMCP ---

func TestGMCPLoopback(t *testing.T) {
	addr := telnetServer(t, func(t *testing.T, conn net.Conn) {
		conn.Write([]byte{cmdIAC, cmdWILL, optGMCP})
		expectBytes(t, conn, []byte{cmdIAC, cmdDO, optGMCP}, "DO GMCP")

		conn.Write(subnegFrame(optGMCP, []byte(`Char.Vitals {"hp":100,"maxhp":200}`)))

		// Then wait for the client's own GMCP message
		want := subnegFrame(optGMCP, []byte(`Core.Hello {"client":"Rune"}`))
		expectBytes(t, conn, want, "client Core.Hello frame")
		conn.Write([]byte("GMCP-send-marker\r\n"))
	})

	c := connectLoopback(t, addr)

	nextEffect(t, c, EffectGMCPEnabled, "GMCP enabled notification")

	out := nextEffect(t, c, EffectGMCPMessage, "GMCP message")
	if out.Package != "Char.Vitals" || out.Payload != `{"hp":100,"maxhp":200}` {
		t.Fatalf("GMCP message = (%q, %q), want (Char.Vitals, json)", out.Package, out.Payload)
	}

	frame, err := c.protocol.GMCPFrame("Core.Hello", `{"client":"Rune"}`)
	if err != nil {
		t.Fatalf("GMCPFrame: %v", err)
	}
	if err := c.SendFrame(c.connectionID, frame); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}
	if got := dataThrough(t, c, "GMCP-send-marker\r\n", "GMCP send marker"); got != "GMCP-send-marker\r\n" {
		t.Fatalf("data after GMCP send = %q", got)
	}
}

// --- Game lines and Telnet prompt boundaries ---

// TestSendEscapesIAC verifies outgoing line data doubles IAC bytes so
// the server reads them as data. Protocol frames stay untouched - the
// negotiation loopback tests pin those byte-exact.
func TestSendEscapesIAC(t *testing.T) {
	done := make(chan struct{})
	addr := telnetServer(t, func(t *testing.T, conn net.Conn) {
		defer close(done)
		expectBytes(t, conn, []byte{'a', 0xFF, 0xFF, 'b', '\r', '\n'}, "escaped line send")
	})

	c := connectLoopback(t, addr)
	if err := c.SendLine(c.connectionID, "a\xffb"); err != nil {
		t.Fatalf("SendLine: %v", err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server never saw the escaped bytes")
	}
}

func TestSendRejectsLineSeparators(t *testing.T) {
	c := NewTCPClient()
	c.current = &connection{connectionID: 9, sendQueue: make(chan []byte, 2), done: make(chan struct{})}
	for _, data := range []string{"north\nlook", "north\rlook"} {
		if err := c.SendLine(9, data); err == nil {
			t.Fatalf("SendLine(%q) succeeded", data)
		}
	}
	if got := len(c.current.sendQueue); got != 0 {
		t.Fatalf("rejected lines queued %d writes", got)
	}
}

func TestSendsStayOnTheIdentifiedConnectionAndOwnFrameBytes(t *testing.T) {
	c := NewTCPClient()
	c.current = &connection{connectionID: 2, sendQueue: make(chan []byte, 2), done: make(chan struct{})}

	if err := c.SendLine(1, "look"); err == nil {
		t.Fatal("stale connection ID sent a game line")
	}
	frame := []byte{cmdIAC, cmdDO, optEOR}
	if err := c.SendFrame(2, frame); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}
	frame[2] = optEcho

	queued := <-c.current.sendQueue
	if want := []byte{cmdIAC, cmdDO, optEOR}; !bytes.Equal(queued, want) {
		t.Fatalf("queued frame = %v, want owned bytes %v", queued, want)
	}
}

func TestPromptBoundariesStayInTheirEventBatch(t *testing.T) {
	for _, tt := range []struct {
		name    string
		command byte
	}{
		{name: "GA", command: cmdGA},
		{name: "EOR", command: cmdEOR},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := &TCPClient{inboundChan: make(chan Inbound, 1)}
			cx := &connection{
				connectionID: 7,
				parser:       NewParser(),
				done:         make(chan struct{}),
			}

			wire := append([]byte("the sun rises\r\nHP:100> "), cmdIAC, tt.command)
			if !c.processIncoming(cx, wire) {
				t.Fatal("processIncoming stopped")
			}
			got := <-c.Inbound()
			if got.Kind != InboundBatch || got.ConnectionID != 7 {
				t.Fatalf("inbound envelope = %+v", got)
			}
			if len(got.Batch.events) != 2 {
				t.Fatalf("events = %+v, want data and mark in one batch", got.Batch.events)
			}
			if event := got.Batch.events[0]; event.kind != telnetEventData || string(event.data) != "the sun rises\r\nHP:100> " {
				t.Fatalf("first event = %+v, want prompt data", event)
			}
			if event := got.Batch.events[1]; event.kind != telnetEventIAC || event.command != tt.command {
				t.Fatalf("second event = %+v, want mark %d", event, tt.command)
			}
		})
	}
}

func TestProcessIncomingOwnsPublishedEventData(t *testing.T) {
	c := &TCPClient{inboundChan: make(chan Inbound, 2)}
	cx := &connection{
		connectionID: 1,
		parser:       NewParser(),
		done:         make(chan struct{}),
	}

	wire := []byte("payload")
	if !c.processIncoming(cx, wire) {
		t.Fatal("processIncoming stopped")
	}
	wire[0] = 'X'
	if !c.processIncoming(cx, []byte("next")) {
		t.Fatal("second processIncoming stopped")
	}

	first := <-c.Inbound()
	if len(first.Batch.events) != 1 || first.Batch.events[0].kind != telnetEventData || string(first.Batch.events[0].data) != "payload" {
		t.Fatalf("first batch = %+v, want owned payload", first.Batch.events)
	}
	first.Batch.events[0].data[1] = 'Y'
	if wire[1] == 'Y' {
		t.Fatal("published data aliases the caller buffer")
	}
}

func TestIncompleteTelnetCommandDoesNotPublishAnEmptyBatch(t *testing.T) {
	c := &TCPClient{inboundChan: make(chan Inbound, 1)}
	cx := &connection{
		connectionID: 4,
		parser:       NewParser(),
		done:         make(chan struct{}),
	}

	if !c.processIncoming(cx, []byte{cmdIAC}) {
		t.Fatal("processIncoming stopped")
	}
	select {
	case inbound := <-c.Inbound():
		t.Fatalf("incomplete command published %+v", inbound)
	default:
	}

	if !c.processIncoming(cx, []byte{cmdGA}) {
		t.Fatal("processIncoming stopped after command completed")
	}
	got := <-c.Inbound()
	if len(got.Batch.events) != 1 || got.Batch.events[0].kind != telnetEventIAC || got.Batch.events[0].command != cmdGA {
		t.Fatalf("completed command batch = %+v", got.Batch.events)
	}
}

func TestDataReadsRemainIncrementalAfterGA(t *testing.T) {
	advance := make(chan struct{})
	addr := telnetServer(t, func(t *testing.T, conn net.Conn) {
		conn.Write(append([]byte("HP:100> "), cmdIAC, cmdGA))
		<-advance
		conn.Write([]byte("User"))
		<-advance
		conn.Write([]byte("name:"))
		<-advance
		conn.Write([]byte(" accepted\r\n"))

		buf := make([]byte, 1)
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		conn.Read(buf)
	})

	c := connectLoopback(t, addr)
	if got := string(nextEffect(t, c, EffectServerData, "data before GA").Data); got != "HP:100> " {
		t.Fatalf("data before GA = %q", got)
	}
	nextEffect(t, c, EffectPromptBoundary, "GA mark")
	advance <- struct{}{}
	if got := string(nextEffect(t, c, EffectServerData, "first data fragment").Data); got != "User" {
		t.Fatalf("first fragment = %q, want User", got)
	}
	advance <- struct{}{}
	if got := string(nextEffect(t, c, EffectServerData, "second data fragment").Data); got != "name:" {
		t.Fatalf("second fragment = %q, want name:", got)
	}
	advance <- struct{}{}
	if got := string(nextEffect(t, c, EffectServerData, "final data fragment").Data); got != " accepted\r\n" {
		t.Fatalf("final fragment = %q, want %q", got, " accepted\r\n")
	}
}

func TestBlockedLineWriteDoesNotStopIncomingParsing(t *testing.T) {
	conn := newBlockedWriteConn()
	t.Cleanup(conn.release)
	c := &TCPClient{inboundChan: make(chan Inbound, 4)}
	cx := &connection{
		conn:      conn,
		parser:    NewParser(),
		sendQueue: make(chan []byte, 1),
		done:      make(chan struct{}),
	}

	writeDone := make(chan bool, 1)
	go func() { writeDone <- cx.write([]byte("look\r\n")) }()
	<-conn.writeStarted

	parseStarted := make(chan struct{})
	parseDone := make(chan bool, 1)
	go func() {
		close(parseStarted)
		parseDone <- c.processIncoming(cx, []byte("write-block-marker\r\n"))
	}()
	<-parseStarted

	select {
	case inbound := <-c.inboundChan:
		if inbound.Kind != InboundBatch || len(inbound.Batch.events) != 1 ||
			inbound.Batch.events[0].kind != telnetEventData ||
			string(inbound.Batch.events[0].data) != "write-block-marker\r\n" {
			t.Fatalf("incoming batch during blocked write = %+v", inbound)
		}
	case <-time.After(time.Second):
		t.Fatal("incoming parsing blocked behind the socket write")
	}

	conn.release()
	if ok := <-writeDone; !ok {
		t.Fatal("write failed after releasing the socket")
	}
	if ok := <-parseDone; !ok {
		t.Fatal("processIncoming stopped during blocked write test")
	}
}

func TestSupersededDialCancelsTLSHandshake(t *testing.T) {
	for _, action := range []string{"reconnect", "disconnect"} {
		t.Run(action, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			c := NewTCPClient()
			defer c.Disconnect()
			c.BeginConnect(1)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			finished := make(chan error, 1)
			go func() { finished <- c.Connect(ctx, "tls+insecure://"+ln.Addr().String(), 1) }()
			if err := ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			peer, err := ln.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			// Wait for the ClientHello, then leave the TLS handshake pending.
			if err := peer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := peer.Read(make([]byte, 4096)); err != nil {
				t.Fatal(err)
			}
			if action == "reconnect" {
				c.BeginConnect(2)
			} else {
				c.Disconnect()
			}
			select {
			case err := <-finished:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Connect error = %v, want cancellation", err)
				}
			case <-time.After(time.Second):
				t.Fatal("superseded dial is still waiting for the TLS handshake")
			}
			if action == "reconnect" {
				if err := c.Connect(ctx, ln.Addr().String(), 2); err != nil {
					t.Fatalf("replacement connection: %v", err)
				}
				replacement, err := ln.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer replacement.Close()
				if err := c.SendLine(2, "hello"); err != nil {
					t.Fatal(err)
				}
				if err := replacement.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				data := make([]byte, len("hello\r\n"))
				if _, err := io.ReadFull(replacement, data); err != nil {
					t.Fatal(err)
				}
				if string(data) != "hello\r\n" {
					t.Fatalf("replacement received %q", data)
				}
			}
		})
	}
}

func TestSupersededDialIsRejectedBeforeNetworkIO(t *testing.T) {
	c := NewTCPClient()
	c.BeginConnect(2)
	// Invalid addresses normally fail during dialing. A stale request should
	// be rejected before address resolution or any network traffic.
	err := c.Connect(context.Background(), "invalid-address", 1)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stale dial = %v, want context.Canceled", err)
	}
}

func TestDialOverride(t *testing.T) {
	cases := []struct {
		name     string
		env      string
		hostport string
		want     string
	}{
		{"unset env passes through", "", "mud.example.com:4000", "mud.example.com:4000"},
		{"no match passes through", "other.example.com:23=127.0.0.1:9", "mud.example.com:4000", "mud.example.com:4000"},
		{"match rewrites", "mud.example.com:4000=127.0.0.1:2101", "mud.example.com:4000", "127.0.0.1:2101"},
		{"port is part of the key", "mud.example.com:4000=127.0.0.1:2101", "mud.example.com:4001", "mud.example.com:4001"},
		{"second pair matches", "a.example.com:1=127.0.0.1:2, mud.example.com:4000=127.0.0.1:2101", "mud.example.com:4000", "127.0.0.1:2101"},
		{"malformed pair ignored", "garbage,mud.example.com:4000=127.0.0.1:2101", "mud.example.com:4000", "127.0.0.1:2101"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RUNE_DIAL_OVERRIDES", tc.env)
			if got := dialOverride(tc.hostport); got != tc.want {
				t.Errorf("dialOverride(%q) = %q, want %q", tc.hostport, got, tc.want)
			}
		})
	}
}

// TestConnectHonorsDialOverride verifies that a canonical address dials the
// configured local endpoint.
func TestConnectHonorsDialOverride(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			conn.Close()
		}
	}()

	t.Setenv("RUNE_DIAL_OVERRIDES", "mud.invalid:4000="+ln.Addr().String())

	c := NewTCPClient()
	c.BeginConnect(1)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.Connect(ctx, "mud.invalid:4000", 1); err != nil {
		t.Fatalf("Connect via override: %v", err)
	}
	defer c.Disconnect()
}
