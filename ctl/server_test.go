//go:build unix

package ctl

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBackend implements Backend for ctl server/client tests.
type fakeBackend struct {
	mu      sync.Mutex
	status  Status
	buf     *OutputBuffer
	sent    []SendRequest
	sendErr error
}

func newFakeBackend(name string, readOnly bool) *fakeBackend {
	return &fakeBackend{
		status: Status{
			Name:      name,
			PID:       os.Getpid(),
			Connected: true,
			Address:   "tls://mud.example.com:4000",
			TLS:       true,
			ReadOnly:  readOnly,
		},
		buf: NewOutputBuffer(200),
	}
}

func (f *fakeBackend) Status(ctx context.Context) (Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.status
	st.Seq = f.buf.CurrentSeq()
	return st, nil
}

func (f *fakeBackend) Send(ctx context.Context, req SendRequest) (SendResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status.ReadOnly {
		return SendResponse{}, ErrReadOnly
	}
	if f.sendErr != nil {
		return SendResponse{}, f.sendErr
	}
	f.sent = append(f.sent, req)
	for _, line := range req.Lines {
		f.buf.Append(KindSend, line, line, time.Now())
	}
	return SendResponse{Seq: f.buf.CurrentSeq()}, nil
}

func (f *fakeBackend) Output(ctx context.Context, q OutputQuery) ([]Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.Query(q), nil
}

func (f *fakeBackend) Follow(ctx context.Context, q OutputQuery) ([]Entry, <-chan Entry, func(), error) {
	f.mu.Lock()
	backlog, id, ch := f.buf.Subscribe(q)
	f.mu.Unlock()
	return backlog, ch, func() {
		f.mu.Lock()
		f.buf.Unsubscribe(id)
		f.mu.Unlock()
	}, nil
}

func (f *fakeBackend) appendLine(text, raw string) Entry {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.Append(KindLine, text, raw, time.Now())
}

// shortStateDir creates a short temp dir under /tmp so macOS Unix socket paths
// stay well below the 104-byte sun_path limit.
func shortStateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rctl-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestServerSocketPermissionsLifecycleAndStaleVsLive(t *testing.T) {
	stateDir := shortStateDir(t)
	backend := newFakeBackend("prod", false)

	srv, err := Listen(stateDir, "prod", backend)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv.Start()

	// Verify directory permissions 0700 and socket permissions 0600.
	dirInfo, err := os.Stat(SocketDir(stateDir))
	if err != nil {
		t.Fatalf("stat ctl dir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Errorf("ctl dir perm = %o, want 700", perm)
	}
	sockInfo, err := os.Stat(srv.path)
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if perm := sockInfo.Mode().Perm(); perm != 0o600 {
		t.Errorf("socket perm = %o, want 600", perm)
	}

	// Live duplicate must fail with ErrSocketInUse without touching the live socket.
	if _, err := Listen(stateDir, "prod", backend); !errors.Is(err, ErrSocketInUse) {
		t.Fatalf("duplicate Listen error = %v, want ErrSocketInUse", err)
	}

	// Original server is still reachable.
	client, err := NewClientForName(stateDir, "prod")
	if err != nil {
		t.Fatalf("NewClientForName: %v", err)
	}
	ctx := context.Background()
	st, err := client.Status(ctx)
	if err != nil {
		t.Fatalf("Status on original server after duplicate attempt: %v", err)
	}
	if st.Name != "prod" {
		t.Errorf("Status.Name = %q, want prod", st.Name)
	}

	// Closing server unlinks the socket.
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(srv.path); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after Close: %v", err)
	}

	// Simulate a stale socket left behind after a crash: bind, disable unlink, close.
	stalePath, err := SocketPath(stateDir, "prod")
	if err != nil {
		t.Fatal(err)
	}
	rawLn, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatalf("create stale socket: %v", err)
	}
	rawLn.(*net.UnixListener).SetUnlinkOnClose(false)
	rawLn.Close()

	// Listen should detect the stale socket, remove it, and bind cleanly.
	srv2, err := Listen(stateDir, "prod", backend)
	if err != nil {
		t.Fatalf("Listen over stale socket: %v", err)
	}
	defer srv2.Close()
	srv2.Start()

	if _, err := client.Status(ctx); err != nil {
		t.Fatalf("Status after replacing stale socket: %v", err)
	}
}

func TestServerRejectsNonSocketPath(t *testing.T) {
	stateDir := shortStateDir(t)
	if err := os.MkdirAll(SocketDir(stateDir), 0o700); err != nil {
		t.Fatal(err)
	}
	regularFile := filepath.Join(SocketDir(stateDir), "bad.sock")
	if err := os.WriteFile(regularFile, []byte("not a socket"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := Listen(stateDir, "bad", newFakeBackend("bad", false)); err == nil {
		t.Fatal("Listen succeeded over regular file, want error")
	}
	if _, err := os.Stat(regularFile); err != nil {
		t.Fatalf("regular file was unexpectedly removed: %v", err)
	}
}

func TestServerEndpointsAndClient(t *testing.T) {
	stateDir := shortStateDir(t)
	backend := newFakeBackend("mud", false)
	backend.appendLine("Welcome!", "\x1b[32mWelcome!\x1b[0m")
	backend.appendLine("You stand in a clearing.", "You stand in a clearing.")

	srv, err := Listen(stateDir, "mud", backend)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv.Start()
	defer srv.Close()

	ctx := context.Background()
	client, err := NewClientForName(stateDir, "mud")
	if err != nil {
		t.Fatal(err)
	}

	// GET /status
	st, err := client.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Name != "mud" || !st.Connected || !st.TLS || st.ReadOnly || st.Seq != 2 {
		t.Fatalf("unexpected Status: %+v", st)
	}

	// POST /send
	resp, err := client.Send(ctx, SendRequest{Lines: []string{"look", "score"}, Raw: true})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if resp.Seq != 4 {
		t.Fatalf("Send.Seq = %d, want 4", resp.Seq)
	}

	// POST /send empty lines -> 400
	_, err = client.Send(ctx, SendRequest{Lines: nil})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty Send error = %v, want 400 APIError", err)
	}

	// POST /send line with embedded newline -> 400
	_, err = client.Send(ctx, SendRequest{Lines: []string{"bad\nline"}})
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("newline Send error = %v, want 400 APIError", err)
	}

	// POST /send oversized body -> 413 Request Entity Too Large
	oversized := strings.Repeat("x", maxSendBodyBytes+1024)
	_, err = client.Send(ctx, SendRequest{Lines: []string{oversized}})
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized Send error = %v, want 413 APIError", err)
	}

	// POST /send when backend returns ErrNotConnected -> 409
	backend.mu.Lock()
	backend.sendErr = ErrNotConnected
	backend.mu.Unlock()
	_, err = client.Send(ctx, SendRequest{Lines: []string{"look"}, Raw: true})
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("disconnected Send error = %v, want 409 APIError", err)
	}

	// POST /send when backend returns context.DeadlineExceeded (e.g. Lua watchdog) -> 504
	backend.mu.Lock()
	backend.sendErr = fmt.Errorf("input line 1: %w", context.DeadlineExceeded)
	backend.mu.Unlock()
	_, err = client.Send(ctx, SendRequest{Lines: []string{"loop"}})
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("watchdog Send error = %v, want 504 APIError", err)
	}
	backend.mu.Lock()
	backend.sendErr = nil
	backend.mu.Unlock()

	// GET /output snapshot
	entries, err := client.Output(ctx, OutputQuery{HasSince: true, Since: 1})
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	wantSeqs(t, "output since=1", entries, []uint64{2, 3, 4})

	// GET /output?last=2
	entries, err = client.Output(ctx, OutputQuery{HasLast: true, Last: 2})
	if err != nil {
		t.Fatalf("Output last=2: %v", err)
	}
	wantSeqs(t, "output last=2", entries, []uint64{3, 4})

	// GET /output?follow=1 streams backlog then live entries.
	followCtx, followCancel := context.WithCancel(ctx)
	defer followCancel()
	received := make(chan Entry, 8)
	followErr := make(chan error, 1)
	go func() {
		followErr <- client.Follow(followCtx, OutputQuery{HasSince: true, Since: 3}, func(e Entry) error {
			received <- e
			if e.Seq == 6 {
				followCancel()
			}
			return nil
		})
	}()

	// Expect backlog entry 4 first.
	select {
	case e := <-received:
		if e.Seq != 4 {
			t.Fatalf("first follow entry seq = %d, want 4", e.Seq)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for backlog entry")
	}

	// Push live entries 5 and 6.
	backend.appendLine("A goblin attacks!", "\x1b[31mA goblin attacks!\x1b[0m")
	backend.appendLine("You dodge.", "You dodge.")

	for _, wantSeq := range []uint64{5, 6} {
		select {
		case e := <-received:
			if e.Seq != wantSeq {
				t.Fatalf("live follow entry seq = %d, want %d", e.Seq, wantSeq)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for live entry %d", wantSeq)
		}
	}

	select {
	case err := <-followErr:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("Follow returned unexpected error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Follow did not exit after cancel")
	}

	// Verify subscriber was cleaned up on the backend.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		backend.mu.Lock()
		n := backend.buf.subscriberCount()
		backend.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	backend.mu.Lock()
	if n := backend.buf.subscriberCount(); n != 0 {
		t.Errorf("subscriberCount = %d after Follow disconnect, want 0", n)
	}
	backend.mu.Unlock()
}

func TestServerOutputSinceZeroReturnsAllBuffered(t *testing.T) {
	stateDir := shortStateDir(t)
	backend := newFakeBackend("many", false)
	for i := 1; i <= 75; i++ {
		line := fmt.Sprintf("line %d", i)
		backend.appendLine(line, line)
	}

	srv, err := Listen(stateDir, "many", backend)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv.Start()
	defer srv.Close()

	client, err := NewClientForName(stateDir, "many")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Default (neither last nor since) returns DefaultTailLimit (50).
	defEntries, err := client.Output(ctx, OutputQuery{})
	if err != nil {
		t.Fatalf("default Output: %v", err)
	}
	if len(defEntries) != DefaultTailLimit {
		t.Fatalf("default Output len = %d, want %d", len(defEntries), DefaultTailLimit)
	}

	// Explicit since=0 (HasSince=true, HasLast=false) returns all 75 entries.
	allEntries, err := client.Output(ctx, OutputQuery{HasSince: true, Since: 0})
	if err != nil {
		t.Fatalf("since=0 Output: %v", err)
	}
	if len(allEntries) != 75 || allEntries[0].Seq != 1 || allEntries[74].Seq != 75 {
		t.Fatalf("since=0 Output len=%d first=%d last=%d, want 75 [1..75]",
			len(allEntries), allEntries[0].Seq, allEntries[len(allEntries)-1].Seq)
	}
}

func TestFollowLargeEntry(t *testing.T) {
	backend := newFakeBackend("large", false)
	line := strings.Repeat("x", 600*1024)
	want := backend.appendLine(line, line)
	backend.buf.CloseAll() // Replay the backlog, then end the stream.

	srv, err := Listen(shortStateDir(t), "large", backend)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close()

	var got []Entry
	err = NewClient(srv.path).Follow(t.Context(), OutputQuery{}, func(e Entry) error {
		got = append(got, e)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != want {
		t.Fatal("follow did not preserve the large entry")
	}
}

type burstBackend struct{ *fakeBackend }

func (b burstBackend) Follow(ctx context.Context, q OutputQuery) ([]Entry, <-chan Entry, func(), error) {
	backlog, stream, unsub, err := b.fakeBackend.Follow(ctx, q)
	// Fill the live queue before the HTTP handler can drain it.
	b.appendLine("queued", "queued")
	b.appendLine("missed", "missed")
	return backlog, stream, unsub, err
}

func TestFollowReportsSlowReaderAfterQueuedEntries(t *testing.T) {
	backend := burstBackend{newFakeBackend("burst", false)}
	backend.buf.setSubscriberBufferSize(1)
	backend.appendLine("backlog", "backlog")

	srv, err := Listen(shortStateDir(t), "burst", backend)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	defer srv.Close()

	var got []Entry
	err = NewClient(srv.path).Follow(t.Context(), OutputQuery{}, func(e Entry) error {
		got = append(got, e)
		return nil
	})
	wantSeqs(t, "follow", got, []uint64{1, 2})
	if !errors.Is(err, ErrSlowConsumer) {
		t.Fatalf("follow error = %v, want ErrSlowConsumer", err)
	}
}

func TestServerReadOnlyRejectsSend(t *testing.T) {
	stateDir := shortStateDir(t)
	backend := newFakeBackend("ro", true)

	srv, err := Listen(stateDir, "ro", backend)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv.Start()
	defer srv.Close()

	ctx := context.Background()
	client, err := NewClientForName(stateDir, "ro")
	if err != nil {
		t.Fatal(err)
	}

	st, err := client.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.ReadOnly {
		t.Error("Status.ReadOnly = false, want true")
	}

	_, err = client.Send(ctx, SendRequest{Lines: []string{"look"}})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("readonly Send error = %v, want 403 APIError", err)
	}
	if !strings.Contains(apiErr.Message, "read-only") {
		t.Errorf("readonly error message = %q, want read-only", apiErr.Message)
	}
}

func TestListSkipsStaleAndSortsByName(t *testing.T) {
	stateDir := shortStateDir(t)
	ctx := context.Background()

	// Empty / non-existent dir returns empty list without error.
	empty, err := List(ctx, stateDir)
	if err != nil || len(empty) != 0 {
		t.Fatalf("List(missing dir) = (%v, %v), want ([], nil)", empty, err)
	}

	srvB, err := Listen(stateDir, "zeta", newFakeBackend("zeta", true))
	if err != nil {
		t.Fatal(err)
	}
	srvB.Start()
	defer srvB.Close()

	srvA, err := Listen(stateDir, "alpha", newFakeBackend("alpha", false))
	if err != nil {
		t.Fatal(err)
	}
	srvA.Start()
	defer srvA.Close()

	// Add a stale socket that List should silently skip.
	stalePath := filepath.Join(SocketDir(stateDir), "dead.sock")
	rawLn, err := net.Listen("unix", stalePath)
	if err != nil {
		t.Fatal(err)
	}
	rawLn.(*net.UnixListener).SetUnlinkOnClose(false)
	rawLn.Close()

	list, err := List(ctx, stateDir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2 || list[0].Name != "alpha" || list[1].Name != "zeta" {
		t.Fatalf("List = %+v, want [alpha, zeta]", list)
	}
	if list[0].ReadOnly || !list[1].ReadOnly {
		t.Errorf("List readonly flags = [%v, %v], want [false, true]", list[0].ReadOnly, list[1].ReadOnly)
	}
}
