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
func startControlSession(t *testing.T, cfg Config, configure func(*Session)) (*Session, *mockNetwork, *mockUI, *ctl.Client, func()) {
	t.Helper()
	netMock := newMockNetwork()
	uiMock := newMockUI()
	s := New(netMock, uiMock, cfg)
	if configure != nil {
		configure(s)
	}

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

func waitForOutput(t *testing.T, client *ctl.Client, q ctl.OutputQuery, check func([]ctl.Entry) bool) []ctl.Entry {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		entries, err := client.Output(context.Background(), q)
		if err == nil && check(entries) {
			return entries
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for output condition (last: %+v, err: %v)", entries, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestControlEndToEnd(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := shortControlStateDir(t)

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
	}, nil)
	ctx := context.Background()

	// Initially disconnected.
	st, err := client.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.Name != "e2e" || st.Connected || st.TLS || st.ReadOnly {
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
	waitForOutput(t, client, ctl.OutputQuery{HasLast: true, Last: 1}, func(es []ctl.Entry) bool {
		return len(es) == 1 && es[0].Kind == ctl.KindPrompt && es[0].Text == "100hp> "
	})

	// Verify UI did NOT print the gagged line, while IPC output captured it pre-gag.
	printed = uiMock.drainPrinted()
	if contains(printed, "SECRET_GAG") {
		t.Fatalf("gagged line unexpectedly appeared in UI: %v", printed)
	}

	entries, err := client.Output(ctx, ctl.OutputQuery{HasSince: true, Since: sendResp.Seq})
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
	seqBeforePass := entries[3].Seq
	pushServerWire(netMock, []byte{bIAC, bWILL, optEcho})
	pushServerWire(netMock, []byte("Password: "))
	waitForPartial(t, client, "Password: ")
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
	afterPass, err := client.Output(ctx, ctl.OutputQuery{HasSince: true, Since: seqBeforePass})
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
		followDone <- client.Follow(followCtx, ctl.OutputQuery{HasSince: true, Since: passResp.Seq}, func(e ctl.Entry) error {
			gotFollow <- e
			if e.Text == "Stream line 2" {
				followCancel()
			}
			return nil
		})
	}()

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

func TestControlLocalOutputAndSendSeqCursor(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := shortControlStateDir(t)
	initLua := `
rune.command.add("echo42", function()
    rune.echo("answer: 42")
end)
rune.command.add("saylocal", function(args)
    rune.echo("local: " .. args)
end)
`
	if err := os.WriteFile(filepath.Join(cfgDir, "init.lua"), []byte(initLua), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, _, client, _ := startControlSession(t, Config{
		ConfigDir:   cfgDir,
		StateDir:    stateDir,
		ControlName: "local",
	}, nil)
	ctx := context.Background()

	// Single-line command producing synchronous local output: returned seq must
	// let `tail --since <seq>` observe the KindLocal output while excluding the
	// echoed KindSend itself.
	resp, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"/echo42"}})
	if err != nil {
		t.Fatalf("Send /echo42: %v", err)
	}
	entries, err := client.Output(ctx, ctl.OutputQuery{HasSince: true, Since: resp.Seq})
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if len(entries) != 1 || entries[0].Kind != ctl.KindLocal || entries[0].Text != "answer: 42" {
		t.Fatalf("Output after /echo42 = %+v, want single local entry 'answer: 42'", entries)
	}

	// Multi-line send: returned seq precedes line 1 execution so output from
	// BOTH lines is returned by `--since <seq>`.
	resp, err = client.Send(ctx, ctl.SendRequest{Lines: []string{"/saylocal one", "/saylocal two"}})
	if err != nil {
		t.Fatalf("Send multi-line: %v", err)
	}
	entries, err = client.Output(ctx, ctl.OutputQuery{HasSince: true, Since: resp.Seq})
	if err != nil {
		t.Fatalf("Output after multi-line: %v", err)
	}
	var locals []string
	for _, e := range entries {
		if e.Kind == ctl.KindLocal {
			locals = append(locals, e.Text)
		}
	}
	if len(locals) != 2 || locals[0] != "local: one" || locals[1] != "local: two" {
		t.Fatalf("multi-line local outputs = %v (all: %+v), want [local: one, local: two]", locals, entries)
	}
}

func waitForPartial(t *testing.T, client *ctl.Client, want string) {
	t.Helper()
	waitForOutput(t, client, ctl.OutputQuery{HasLast: true, Last: 0}, func(es []ctl.Entry) bool {
		return len(es) == 1 && es[0].Kind == ctl.KindPartial && es[0].Seq == 0 && es[0].Text == want
	})
}

func TestControlPartialLifecycle(t *testing.T) {
	_, netMock, _, client, _ := startControlSession(t, Config{
		ConfigDir:   t.TempDir(),
		StateDir:    shortControlStateDir(t),
		ControlName: "prompt",
	}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"/connect mud.example.com:4000"}}); err != nil {
		t.Fatal(err)
	}
	st := waitForStatus(t, client, func(s ctl.Status) bool { return s.Connected })
	q := ctl.OutputQuery{HasSince: true, Since: st.Seq}
	pushServerWire(netMock, []byte("Hello "))
	waitForPartial(t, client, "Hello ")

	// Subscribe midway through a line. The first update comes from the snapshot.
	live := make(chan ctl.Entry, 16)
	done := make(chan error, 1)
	go func() {
		done <- client.Follow(ctx, q, func(e ctl.Entry) error {
			select {
			case live <- e:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	expect := func(kind, text string, seq uint64) {
		t.Helper()
		select {
		case e := <-live:
			if e.Kind != kind || e.Text != text || e.Seq != seq {
				t.Fatalf("got %+v, want %s %q seq %d", e, kind, text, seq)
			}
		case err := <-done:
			t.Fatalf("follow ended: %v", err)
		case <-ctx.Done():
			t.Fatalf("missing %s %q", kind, text)
		}
	}
	expect(ctl.KindPartial, "Hello ", 0)
	pushServerWire(netMock, []byte("world"))
	expect(ctl.KindPartial, "Hello world", 0)
	pushServerWire(netMock, []byte("\r\n"))
	expect(ctl.KindPartial, "", 0)
	expect(ctl.KindLine, "Hello world", st.Seq+1)

	pushServerWire(netMock, []byte("HP> "))
	expect(ctl.KindPartial, "HP> ", 0)
	pushServerWire(netMock, []byte{bIAC, bGA})
	expect(ctl.KindPartial, "", 0)
	expect(ctl.KindPrompt, "HP> ", st.Seq+2)

	pushServerWire(netMock, []byte("Name: "))
	expect(ctl.KindPartial, "Name: ", 0)
	if _, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"alice"}}); err != nil {
		t.Fatal(err)
	}
	expect(ctl.KindPartial, "", 0)
	expect(ctl.KindPrompt, "Name: ", st.Seq+3)
	expect(ctl.KindSend, "alice", st.Seq+4)
	entries, err := client.Output(ctx, q)
	if err != nil || len(entries) != 4 {
		t.Fatalf("transcript = %+v, err = %v", entries, err)
	}

	pushServerWire(netMock, []byte("Goodbye"))
	expect(ctl.KindPartial, "Goodbye", 0)
	netMock.mu.Lock()
	id := netMock.connectionID
	netMock.mu.Unlock()
	netMock.inbound <- network.Inbound{Kind: network.InboundDisconnect, ConnectionID: id}
	expect(ctl.KindPartial, "", 0)
	expect(ctl.KindPrompt, "Goodbye", st.Seq+5)
}

func TestControlSanitizesOSCAndControls(t *testing.T) {
	stateDir := shortControlStateDir(t)
	_, netMock, _, client, _ := startControlSession(t, Config{
		ConfigDir:   t.TempDir(),
		StateDir:    stateDir,
		ControlName: "san",
	}, nil)
	ctx := context.Background()

	if _, err := client.Send(ctx, ctl.SendRequest{Lines: []string{"/connect mud.example.com:4000"}}); err != nil {
		t.Fatal(err)
	}
	st := waitForStatus(t, client, func(s ctl.Status) bool { return s.Connected })
	baseSeq := st.Seq

	// Send line and prompt containing OSC-52 clipboard sequence, BEL, clear-screen CSI,
	// and a legitimate SGR color code.
	maliciousLine := "\x1b]52;c;cHduZWQ=\a\x1b[2J\x1b[32mSafe\x1b[0m\x07\r\n"
	maliciousPrompt := "\x1b]52;c;YmFk\a\x1b[31mPrompt>\x1b[0m\x07"
	pushServerWire(netMock, []byte(maliciousLine+maliciousPrompt))
	waitForPartial(t, client, "Prompt>")
	pushServerWire(netMock, []byte{bIAC, bGA})

	entries := waitForOutput(t, client, ctl.OutputQuery{HasSince: true, Since: baseSeq}, func(es []ctl.Entry) bool { return len(es) >= 2 && es[1].Kind == ctl.KindPrompt })
	if len(entries) != 2 {
		t.Fatalf("entries = %+v, want 2", entries)
	}
	if entries[0].Text != "Safe" || entries[0].Raw != "\x1b[32mSafe\x1b[0m" {
		t.Errorf("sanitized line = %+v, want text='Safe' raw='\\x1b[32mSafe\\x1b[0m'", entries[0])
	}
	if entries[1].Text != "Prompt>" || entries[1].Raw != "\x1b[31mPrompt>\x1b[0m" {
		t.Errorf("sanitized prompt = %+v, want text='Prompt>' raw='\\x1b[31mPrompt>\\x1b[0m'", entries[1])
	}
}

func TestControlWatchdogTimeoutReturns504(t *testing.T) {
	cfgDir := t.TempDir()
	stateDir := shortControlStateDir(t)
	initLua := `
rune.command.add("hang", function()
    -- Even when pcall catches the watchdog interrupt, finish() must still
    -- surface context.DeadlineExceeded as HTTP 504. Calling a host function
    -- keeps the loop interruptible under both Lunar and LuaJIT watchdogs.
    pcall(function()
        while true do rune._strip_ansi("x") end
    end)
end)
`
	if err := os.WriteFile(filepath.Join(cfgDir, "init.lua"), []byte(initLua), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, _, client, _ := startControlSession(t, Config{
		ConfigDir:   cfgDir,
		StateDir:    stateDir,
		ControlName: "wdog",
	}, func(s *Session) {
		s.engine.CallTimeout = 50 * time.Millisecond
	})

	_, err := client.Send(context.Background(), ctl.SendRequest{Lines: []string{"/hang"}})
	var apiErr *ctl.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusGatewayTimeout {
		t.Fatalf("watchdog Send error = %v, want 504 APIError", err)
	}
}

func TestControlQuitDeliversHTTPReplyCleanly(t *testing.T) {
	stateDir := shortControlStateDir(t)
	_, _, _, client, _ := startControlSession(t, Config{
		ConfigDir:   t.TempDir(),
		StateDir:    stateDir,
		ControlName: "quit",
	}, nil)

	resp, err := client.Send(context.Background(), ctl.SendRequest{Lines: []string{"/quit"}})
	if err != nil {
		t.Fatalf("Send /quit failed: %v", err)
	}
	if resp.Seq == 0 {
		t.Errorf("Send /quit seq = 0, want > 0")
	}
}

func TestControlFollowCancellation(t *testing.T) {
	s, _, _ := bootTestSession(t, Config{ConfigDir: t.TempDir(), ControlName: "test"})
	reply := make(chan ctlFollowReply, 1)
	checkClosed := func(t *testing.T) {
		t.Helper()
		res := <-reply
		select {
		case _, ok := <-res.stream:
			if ok {
				t.Fatal("unexpected output on canceled subscription")
			}
		default:
			t.Fatal("canceled subscription remains open")
		}
	}

	t.Run("before registration", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		s.handleControlFollow(ctlFollowReq{ctx: ctx, reply: reply})
		checkClosed(t)
	})

	t.Run("before reading reply", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s.handleControlFollow(ctlFollowReq{ctx: ctx, reply: reply})
		cancel()
		awaitInternalEvent(t, s)
		checkClosed(t)
	})
}

func TestControlStatusAfterFollowCancellations(t *testing.T) {
	stateDir := shortControlStateDir(t)
	_, _, _, client, _ := startControlSession(t, Config{
		ConfigDir:   t.TempDir(),
		StateDir:    stateDir,
		ControlName: "race",
	}, nil)

	for i := 0; i < 25; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(i%5)*time.Millisecond)
		_ = client.Follow(ctx, ctl.OutputQuery{HasLast: true, Last: 0}, func(e ctl.Entry) error {
			return nil
		})
		cancel()
	}

	if _, err := client.Status(context.Background()); err != nil {
		t.Fatalf("Status after follow cancel storm: %v", err)
	}
}

func TestControlReadOnlyMode(t *testing.T) {
	stateDir := shortControlStateDir(t)
	_, netMock, uiMock, client, _ := startControlSession(t, Config{
		ConfigDir:       t.TempDir(),
		StateDir:        stateDir,
		ControlName:     "ro",
		ControlReadOnly: true,
	}, nil)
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
	}, nil)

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

func TestControlSendCanceledWhileQueued(t *testing.T) {
	s, net, display := newTestSession(t)
	net.connected = true
	s.publishConnection(true, "mud.example:4000")
	backend := ctlBackend{s}
	for _, raw := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := backend.Send(ctx, ctl.SendRequest{Lines: []string{"north"}, Raw: raw})
			done <- err
		}()

		event := <-s.internalEvents
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("raw=%v: send returned %v", raw, err)
		}
		s.handleInternalEvent(event)
		if sent := net.drainSent(); len(sent) != 0 {
			t.Fatalf("raw=%v: canceled command sent %q", raw, sent)
		}
		if contains(display.drainPrinted(), "north") {
			t.Fatalf("raw=%v: canceled command was echoed", raw)
		}
	}
}

func TestControlSendCancellationDuringExecutionKeepsRemainingLines(t *testing.T) {
	s, net, display := newTestSession(t)
	net.connected = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	display.openEditorFn = func(string) (string, bool) {
		cancel()
		return "", false
	}
	reply := make(chan ctlSendReply, 1)
	s.handleControlSend(ctlSendReq{
		ctx:   ctx,
		req:   ctl.SendRequest{Lines: []string{`/lua rune.input.open_editor("")`, "look"}},
		reply: reply,
	})
	if err := (<-reply).err; err != nil {
		t.Fatal(err)
	}
	if sent := net.drainSent(); ctx.Err() == nil || len(sent) != 1 || sent[0] != "look" {
		t.Fatalf("cancellation during execution: ctx=%v, sent=%q", ctx.Err(), sent)
	}
}

func TestControlBatchSkipsConsumedLinesAndStopsAfterDispatchFailure(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	assertSessionLua(t, s.engine, `
		rune.hooks.on("input", function(line)
			if line == "skip" then return false end
			return line .. "!"
		end)
		function rune.input._execute_input_line(line)
			rune.send_raw(line)
			error("failure after send")
		end
	`)
	reply := make(chan ctlSendReply, 1)
	s.handleControlSend(ctlSendReq{
		ctx:   t.Context(),
		req:   ctl.SendRequest{Lines: []string{"skip", "first", "later"}},
		reply: reply,
	})
	if err := (<-reply).err; err == nil || !strings.Contains(err.Error(), "input line 2") {
		t.Fatalf("expected failure on line 2, got %v", err)
	}
	if got := net.drainSent(); len(got) != 1 || got[0] != "first!" {
		t.Fatalf("sent %q", got)
	}
	if len(s.history) != 0 {
		t.Fatalf("IPC added history: %v", s.history)
	}
	if printed := uiMock.drainPrinted(); !contains(printed, "[ipc] >>> first!") || contains(printed, "[ipc] >>> skip") {
		t.Fatalf("unexpected echoes %q", printed)
	}
}
