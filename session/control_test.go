//go:build unix

package session

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/network"
)

func shortControlStateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rsess-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// startControlSession boots and runs a real Session event loop with a live Unix
// control socket, waiting until the socket answers GET /status.
func startControlSession(t *testing.T, cfg Config) (*Session, *mockNetwork, *mockUI, *ctl.Client, func()) {
	t.Helper()
	netMock := newMockNetwork()
	uiMock := newMockUI()
	s := New(netMock, uiMock, cfg)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Run(ctx)
	}()

	client, err := ctl.NewClientForName(cfg.StateDir, cfg.ControlName)
	if err != nil {
		cancel()
		t.Fatalf("NewClientForName: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := client.Status(ctx); err == nil {
			break
		}
		select {
		case runErr := <-done:
			cancel()
			t.Fatalf("Session.Run exited early: %v", runErr)
		default:
		}
		if time.Now().After(deadline) {
			cancel()
			uiMock.Quit()
			t.Fatal("timed out waiting for control socket to become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}

	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			uiMock.Quit()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Session.Run returned error: %v", err)
				}
			case <-time.After(5 * time.Second):
				cancel()
				t.Error("timed out waiting for Session.Run to shut down")
			}
			cancel()
		})
	}
	t.Cleanup(stop)
	return s, netMock, uiMock, client, stop
}

func pushServerWire(netMock *mockNetwork, wire []byte) {
	netMock.mu.Lock()
	connID := netMock.connectionID
	batch := netMock.parser.Receive(wire)
	netMock.mu.Unlock()
	netMock.inbound <- network.Inbound{
		Kind:         network.InboundBatch,
		ConnectionID: connID,
		Batch:        batch,
	}
}

func waitForStatus(t *testing.T, client *ctl.Client, check func(ctl.Status) bool) ctl.Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := client.Status(context.Background())
		if err == nil && check(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for status condition (last: %+v, err: %v)", st, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestControlEndToEnd(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := shortControlStateDir(t)

	// Install an alias, a gag trigger, and a session log via init.lua so we can
	// verify normal vs raw send, pre-gag capture, and log behavior end-to-end.
	logFile := filepath.Join(stateDir, "session.log")
	initLua := `
rune.alias.exact("k", "kill goblin")
rune.trigger.contains("SECRET_GAG", function() return false end)
rune.log.start([[` + logFile + `]])
`
	if err := os.WriteFile(filepath.Join(cfgDir, "init.lua"), []byte(initLua), 0o600); err != nil {
		t.Fatal(err)
	}

	_, netMock, uiMock, client, stop := startControlSession(t, Config{
		ConfigDir:   cfgDir,
		StateDir:    stateDir,
		ControlName: "e2e",
	})
	ctx := context.Background()

	// Initially disconnected.
	st, err := client.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Name != "e2e" || st.Connected || st.TLS || st.ReadOnly || st.Prompt != "" {
		t.Fatalf("initial status = %+v", st)
	}

	// Raw send while disconnected returns 409 conflict.
	_, err = client.Send(ctx, ctl.SendRequest{Lines: []string{"look"}, Raw: true})
	var apiErr *ctl.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("raw send while disconnected = %v, want 409", err)
	}

	// Connect via normal IPC slash command (tls:// address).
	if _, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"/connect tls://mud.example.com:4000"}}); err != nil {
		t.Fatalf("send /connect: %v", err)
	}
	st = waitForStatus(t, client, func(s ctl.Status) bool { return s.Connected })
	if !st.TLS || st.Address != "tls://mud.example.com:4000" {
		t.Fatalf("connected status = %+v, want TLS=true Address=tls://mud.example.com:4000", st)
	}
	uiMock.drainPrinted()

	// Normal IPC send expands alias "k" -> "kill goblin" and echoes visibly.
	sendResp, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"k"}})
	if err != nil {
		t.Fatalf("send alias: %v", err)
	}
	if got := netMock.drainSent(); len(got) != 1 || got[0] != "kill goblin" {
		t.Fatalf("normal IPC send sent %v, want [kill goblin]", got)
	}
	printed := uiMock.drainPrinted()
	if !contains(printed, "[ipc] >>> k") {
		t.Fatalf("UI printed %v, want visible [ipc] >>> k echo", printed)
	}

	// Raw IPC send bypasses alias expansion ("k" sent literally).
	if _, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"k"}, Raw: true}); err != nil {
		t.Fatalf("send raw: %v", err)
	}
	if got := netMock.drainSent(); len(got) != 1 || got[0] != "k" {
		t.Fatalf("raw IPC send sent %v, want [k]", got)
	}

	// Server sends ANSI line, a Lua-gagged line, and a confirmed prompt.
	pushServerWire(netMock, []byte("\x1b[31mGoblin slashes you!\x1b[0m\r\nSECRET_GAG hidden line\r\n\x1b[32m100hp> \x1b[0m\xff\xf9"))
	st = waitForStatus(t, client, func(s ctl.Status) bool { return s.Prompt == "100hp> " })

	// Verify UI did NOT print the gagged line, while IPC output captured it pre-gag.
	printed = uiMock.drainPrinted()
	if contains(printed, "SECRET_GAG") {
		t.Fatalf("gagged line unexpectedly appeared in UI: %v", printed)
	}

	entries, err := client.Output(ctx, ctl.OutputQuery{Since: sendResp.Seq})
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	// Expect: raw send "k", ANSI line, gagged line, prompt.
	if len(entries) != 4 {
		t.Fatalf("Output since %d len = %d (%+v), want 4", sendResp.Seq, len(entries), entries)
	}
	if entries[0].Kind != ctl.KindSend || entries[0].Text != "k" {
		t.Errorf("entries[0] = %+v, want send k", entries[0])
	}
	if entries[1].Kind != ctl.KindLine || entries[1].Text != "Goblin slashes you!" || entries[1].Raw != "\x1b[31mGoblin slashes you!\x1b[0m" {
		t.Errorf("entries[1] = %+v, want ANSI line", entries[1])
	}
	if entries[2].Kind != ctl.KindLine || entries[2].Text != "SECRET_GAG hidden line" {
		t.Errorf("entries[2] = %+v, want pre-gag line", entries[2])
	}
	if entries[3].Kind != ctl.KindPrompt || entries[3].Text != "100hp> " {
		t.Errorf("entries[3] = %+v, want prompt 100hp> ", entries[3])
	}

	// Hidden/password prompt (server negotiates WILL ECHO): IPC send must NOT
	// echo to UI, write to log, or record in the IPC ring buffer.
	seqBeforePass := st.Seq
	pushServerWire(netMock, []byte{bIAC, bWILL, optEcho})
	pushServerWire(netMock, []byte("Password: "))
	waitForStatus(t, client, func(s ctl.Status) bool { return s.Prompt == "Password: " })
	uiMock.drainPrinted()

	passResp, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"hunter2"}})
	if err != nil {
		t.Fatalf("send during hidden prompt: %v", err)
	}
	if got := netMock.drainSent(); len(got) != 1 || got[0] != "hunter2" {
		t.Fatalf("hidden send sent %v, want [hunter2]", got)
	}
	if printed := uiMock.drainPrinted(); contains(printed, "hunter2") {
		t.Fatalf("password leaked to UI: %v", printed)
	}
	afterPass, err := client.Output(ctx, ctl.OutputQuery{Since: seqBeforePass})
	if err != nil {
		t.Fatalf("Output after pass: %v", err)
	}
	for _, e := range afterPass {
		if strings.Contains(e.Text, "hunter2") || strings.Contains(e.Raw, "hunter2") {
			t.Fatalf("password leaked to IPC ring buffer: %+v", e)
		}
	}

	// Test live Follow streaming starting from passResp.Seq.
	followCtx, followCancel := context.WithCancel(ctx)
	defer followCancel()
	gotFollow := make(chan ctl.Entry, 4)
	followDone := make(chan error, 1)
	go func() {
		followDone <- client.Follow(followCtx, ctl.OutputQuery{Since: passResp.Seq}, func(e ctl.Entry) error {
			gotFollow <- e
			if e.Text == "Stream line 2" {
				followCancel()
			}
			return nil
		})
	}()

	// Allow Follow request to subscribe, then push live lines.
	time.Sleep(50 * time.Millisecond)
	pushServerWire(netMock, []byte("Stream line 1\r\nStream line 2\r\n"))

	for _, want := range []string{"Stream line 1", "Stream line 2"} {
		select {
		case e := <-gotFollow:
			if e.Text != want {
				t.Fatalf("follow got %q, want %q", e.Text, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for follow line %q", want)
		}
	}
	select {
	case <-followDone:
	case <-time.After(3 * time.Second):
		t.Fatal("Follow did not exit on cancel")
	}

	// Shut down session and verify socket is unlinked and log didn't leak password.
	stop()

	sockPath, _ := ctl.SocketPath(stateDir, "e2e")
	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after Session.Run exit: %v", err)
	}
	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read session log: %v", err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, "[ipc] >>> k") {
		t.Errorf("session log missing normal IPC echo:\n%s", logText)
	}
	if strings.Contains(logText, "hunter2") {
		t.Errorf("password leaked into session log:\n%s", logText)
	}
}

func TestControlReadOnlyMode(t *testing.T) {
	stateDir := shortControlStateDir(t)
	_, netMock, uiMock, client, _ := startControlSession(t, Config{
		ConfigDir:       t.TempDir(),
		StateDir:        stateDir,
		ControlName:     "ro",
		ControlReadOnly: true,
	})
	ctx := context.Background()

	st, err := client.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.ReadOnly {
		t.Fatal("Status.ReadOnly = false, want true")
	}

	_, err = client.Send(ctx, ctl.SendRequest{Lines: []string{"look"}})
	var apiErr *ctl.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("readonly send error = %v, want 403", err)
	}
	if got := netMock.drainSent(); len(got) != 0 {
		t.Fatalf("readonly send unexpectedly sent %v", got)
	}
	if printed := uiMock.drainPrinted(); contains(printed, "[ipc]") {
		t.Fatalf("readonly send unexpectedly echoed %v", printed)
	}
}

func TestControlDuplicateLiveNameFailsBeforeUI(t *testing.T) {
	stateDir := shortControlStateDir(t)
	_, _, _, _, _ = startControlSession(t, Config{
		ConfigDir:   t.TempDir(),
		StateDir:    stateDir,
		ControlName: "dup",
	})

	// Second session with the same control name must fail immediately.
	s2 := New(newMockNetwork(), newMockUI(), Config{
		ConfigDir:   t.TempDir(),
		StateDir:    stateDir,
		ControlName: "dup",
	})
	err := s2.Run(context.Background())
	if !errors.Is(err, ctl.ErrSocketInUse) {
		t.Fatalf("duplicate Session.Run error = %v, want ErrSocketInUse", err)
	}
}
