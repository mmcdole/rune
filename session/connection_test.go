package session

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/network"
)

// --- Connection lifecycle ---

func TestConnectingHookSendsOnTheExistingConnection(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	s.clientState.Connected = true
	s.engine.UpdateState(s.clientState)

	if err := s.engine.DoString("hook", `
		rune.hooks.on("connecting", function() rune.send_raw("goodbye") end)
	`); err != nil {
		t.Fatal(err)
	}

	s.connect("mud.example.com:4000")

	if sent := net.drainSent(); !slices.Equal(sent, []string{"goodbye"}) {
		t.Fatalf("connecting hook sent %q, want goodbye on the old connection", sent)
	}
	if s.clientState.Connected {
		t.Fatal("retiring the old socket left clientState.Connected true")
	}
	assertSessionLua(t, s.engine, `assert(rune.state.connected == false, "rune.state.connected still true while dialing")`)
}

func TestDisconnectingHookSendsOnTheLiveConnection(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("hook", `
		localHooks = {}
		rune.hooks.on("disconnecting", function()
			table.insert(localHooks, "disconnecting")
			rune.send_raw("farewell")
		end)
		rune.hooks.on("disconnected", function() table.insert(localHooks, "disconnected") end)
	`); err != nil {
		t.Fatal(err)
	}

	s.disconnect()

	if sent := net.drainSent(); !slices.Equal(sent, []string{"farewell"}) {
		t.Fatalf("disconnecting hook sent %q, want farewell on the live connection", sent)
	}
	if net.disconnectCalls != 1 || net.connected {
		t.Fatalf("local disconnect did not close transport exactly once: calls=%d connected=%v", net.disconnectCalls, net.connected)
	}
	assertSessionLua(t, s.engine, `assert(table.concat(localHooks, ",") == "disconnecting,disconnected")`)
}

// Text the user can see when a connection ends stays in scrollback, however
// the connection ends: the visible partial line is committed once, and the
// next connection starts with an empty overlay.
func TestConnectionEndCommitsVisiblePartialLine(t *testing.T) {
	for _, tt := range []struct {
		name string
		end  func(s *Session)
	}{
		{"server close", func(s *Session) {
			s.handleNetworkEvent(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: s.connectionID})
		}},
		{"disconnect", func(s *Session) { s.disconnect() }},
		{"reconnect", func(s *Session) { s.connect("next.example:4000") }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, net, uiMock := newTestSession(t)
			net.connected = true
			serverData(s, "HP:100 SP:50>")
			uiMock.drainDisplayEvents()

			tt.end(s)

			if events := uiMock.drainDisplayEvents(); !slices.Contains(events, "commit:HP:100 SP:50>") {
				t.Fatalf("visible partial line not committed; display events %q", events)
			}
			if s.prompt.active || s.partialLine.peek() != "" {
				t.Fatalf("old partial line survived: prompt=%+v tail=%q", s.prompt, s.partialLine.peek())
			}
		})
	}
}

func TestSpanReconnectSupersedesConnectionReset(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Session)
	}{
		{"connect", func(s *Session) { s.connect("outer.example:4000") }},
		{"disconnect", (*Session).disconnect},
		{"remote close", func(s *Session) {
			s.handleNetworkEvent(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: s.connectionID})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, net, _ := newTestSession(t)
			net.connected = true
			s.publishConnection(true, "old.example:4000")
			assertSessionLua(t, s.engine, `
				disconnected = 0
				rune.hooks.on("disconnected", function() disconnected = disconnected + 1 end)
				rune.trigger.starts("Story:", function()
					rune.connect("inner.example:4000")
				end, { span = { to = "NEVER", max = 8 } })
			`)
			completeLine(s, "Story: unfinished")
			serverData(s, "HP>")
			tc.change(s)
			s.workers.Wait()
			if got := net.dialed(); !slices.Equal(got, []string{"inner.example:4000"}) {
				t.Fatalf("dialed %v, want only the span's connection", got)
			}
			awaitInbound(t, s)
			if !s.clientState.Connected || s.clientState.Address != "inner.example:4000" {
				t.Fatalf("replacement connection lost: %+v", s.clientState)
			}
			assertSessionLua(t, s.engine, `assert(disconnected == 0, "stale disconnected hook")`)
		})
	}
}

func TestConnectedPrecedesGreetingAndRemoteClose(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	s, _, _ := newTestSession(t)
	s.net = network.NewTCPClient()
	assertSessionLua(t, s.engine, `
		events = {}
		rune.hooks.on("connected", function(addr)
			table.insert(events, "connected")
			address = addr
		end)
		rune.trigger.contains("Welcome", function()
			table.insert(events, "welcome")
			ready = rune.state.connected and rune.state.address == address
		end)
		rune.hooks.on("disconnected", function()
			table.insert(events, "disconnected")
		end)
	`)
	s.connect(listener.Addr().String())
	listener.SetDeadline(time.Now().Add(5 * time.Second))
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_, err = peer.Write([]byte("Welcome\r\n"))
	peer.Close()
	if err != nil {
		t.Fatal(err)
	}

	for awaitInbound(t, s) != network.InboundDisconnect {
	}
	assertSessionLua(t, s.engine, `
		assert(table.concat(events, ",") == "connected,welcome,disconnected", table.concat(events, ","))
		assert(ready)
	`)
}

func TestOnlyCurrentDialReportsFailure(t *testing.T) {
	s, _, display := newTestSession(t)
	s.net = network.NewTCPClient()
	s.connect("first://mud")
	s.workers.Wait()
	s.connect("second://mud")
	awaitSessionEvent(t, s)
	awaitSessionEvent(t, s)

	output := joinedPrinted(display)
	if strings.Contains(output, `unknown scheme "first"`) || !strings.Contains(output, `unknown scheme "second"`) {
		t.Fatalf("expected only the current dial error, got %q", output)
	}
	if s.clientState.Connected || s.clientState.Address != "" {
		t.Fatalf("failed dial left connection state %+v", s.clientState)
	}
}

func TestStaleConnectCompletionCannotReplaceCurrentConnection(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.connectionID = 2
	s.clientState.Connected = true
	s.clientState.Address = "current.example:4000"

	s.handleNetworkEvent(network.Inbound{
		Kind:         network.InboundConnected,
		ConnectionID: 1,
		Address:      "stale.example:4000",
	})

	if !s.clientState.Connected || s.clientState.Address != "current.example:4000" {
		t.Fatalf("stale dial replaced current state: %+v", s.clientState)
	}
}

// --- Sending and prompt completion ---

func TestSuccessfulSendFinishesPartialLineAndFlushesSpan(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("open span", `
		fired = 0
		rune.trigger.starts("Story:", function()
			fired = fired + 1
		end, { span = { to = "NEVER", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Story: unfinished")
	uiMock.drainPrinted()
	serverData(s, "Tundra tells you: meet me at the")
	uiMock.drainPrompts()

	if err := s.send("look"); err != nil {
		t.Fatal(err)
	}

	if printed := uiMock.drainPrinted(); len(printed) != 1 || printed[0] != "Tundra tells you: meet me at the" {
		t.Fatalf("send did not commit partial line: %q", printed)
	}
	if prompts := uiMock.drainPrompts(); len(prompts) != 1 || prompts[0] != "" {
		t.Fatalf("send did not clear overlay: %q", prompts)
	}
	if err := s.engine.DoString("assert", `assert(fired == 1, "send did not flush span")`); err != nil {
		t.Fatal(err)
	}
}

func TestPromptTriggerSendCommitsFinalRewrite(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("prompt action and later rewrite", `
		rune.trigger.exact("Username:", "player", { on = "prompt" })
		rune.hooks.on("prompt", function(line)
			if line:clean() == "Username:" then
				return "Final login prompt"
			end
		end, { priority = 200 })
	`); err != nil {
		t.Fatal(err)
	}

	serverData(s, "Username:")

	if sent := net.drainSent(); len(sent) != 1 || sent[0] != "player" {
		t.Fatalf("prompt action sent %q, want player", sent)
	}
	if printed := uiMock.drainPrinted(); len(printed) != 1 || printed[0] != "Final login prompt" {
		t.Fatalf("send committed %q, want final prompt rewrite", printed)
	}
	if s.prompt.active || s.partialLine.peek() != "" {
		t.Fatalf("trigger send left partial line: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
	}
}

func TestMultipleSendsDuringPromptUpdateFinishOnce(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("multiple prompt sends", `
		rune.hooks.on("prompt", function(line)
			if line:clean() == "Choose:" then
				rune.send("one")
				rune.send("two")
				return "Final choice:"
			end
		end)
	`); err != nil {
		t.Fatal(err)
	}

	serverData(s, "Choose:")
	if sent := net.drainSent(); !slices.Equal(sent, []string{"one", "two"}) {
		t.Fatalf("sent = %q", sent)
	}
	if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"Final choice:"}) {
		t.Fatalf("committed prompts = %q, want one final prompt", printed)
	}
}

func TestSendFromConfirmedPromptSpanFlushCommitsOnce(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("span sends before confirmed prompt hook", `
		rune.trigger.starts("Story:", function()
			rune.send("save")
		end, { span = { to = "NEVER", max = 8 } })
		rune.hooks.on("prompt", function(line, confirmed)
			if confirmed then return "Final HP>" end
		end, { priority = 200 })
	`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Story: unfinished")
	uiMock.drainPrinted()
	serverData(s, "HP>")
	uiMock.drainPrinted()
	serverGA(s)

	if sent := net.drainSent(); !slices.Equal(sent, []string{"save"}) {
		t.Fatalf("span action sent = %q", sent)
	}
	if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"Final HP>"}) {
		t.Fatalf("confirmed prompt commits = %q, want one final rewrite", printed)
	}
}

func TestConfirmedPromptSpanConnectionChangeStopsPromptDispatch(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("disconnect while closing prompt span", `
		prompt_hooks = 0
		rune.trigger.starts("Story:", function()
			rune.disconnect()
		end, { span = { to = "NEVER", max = 8 } })
		rune.hooks.on("prompt", function()
			prompt_hooks = prompt_hooks + 1
		end, { priority = 200 })
	`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Story: unfinished")
	serverWire(s, append([]byte("HP>"), bIAC, bGA))

	if net.connected {
		t.Fatal("span action did not disconnect")
	}
	assertSessionLua(t, s.engine, `
		assert(prompt_hooks == 0,
			"old prompt hooks ran after the span changed connections")
	`)
}

func TestOutputTriggerSendProcessesAndCommitsLaterTailInSameData(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("send from output then rewrite prompt", `
		rune.trigger.exact("Fire", "look")
		rune.hooks.on("prompt", function(line)
			if line:clean() == "HP>" then return "Final HP>" end
		end, { priority = 200 })
	`); err != nil {
		t.Fatal(err)
	}

	serverData(s, "Fire\r\nHP>")
	if sent := net.drainSent(); !slices.Equal(sent, []string{"look"}) {
		t.Fatalf("sent = %q", sent)
	}
	if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"Fire", "Final HP>"}) {
		t.Fatalf("printed = %q, want line then final prompt", printed)
	}
	if s.prompt.active || s.partialLine.peek() != "" {
		t.Fatalf("deferred send left partial line: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
	}
}

func TestFailedSendLeavesPartialLineOpen(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	serverData(s, "User")
	uiMock.drainPrompts()
	if err := s.send("player"); err == nil {
		t.Fatal("send while disconnected succeeded")
	}
	serverData(s, "name:")
	if prompts := uiMock.drainPrompts(); !slices.Equal(prompts, []string{"Username:"}) {
		t.Fatalf("partial line after failed send = %q", prompts)
	}
	if printed := uiMock.drainPrinted(); len(printed) != 0 {
		t.Fatalf("failed send committed partial line: %q", printed)
	}
}

func TestGMCPSendDoesNotFinishPartialLine(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	serverNegotiatesGMCP(s)
	net.drainGMCPSent()
	serverData(s, "User")
	uiMock.drainPrompts()

	if err := s.gmcpSend("Core.Hello", `{}`); err != nil {
		t.Fatal(err)
	}
	serverData(s, "name:")

	if prompts := uiMock.drainPrompts(); !slices.Equal(prompts, []string{"Username:"}) {
		t.Fatalf("GMCP send changed partial line: %q", prompts)
	}
	if printed := uiMock.drainPrinted(); len(printed) != 0 {
		t.Fatalf("GMCP send committed partial line: %q", printed)
	}
}

func TestSuccessfulSendWithoutPartialLineDoesNotFlushOpenSpan(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("open span", `
		fired = 0
		got_text = nil
		rune.trigger.starts("Story:", function(matches, ctx)
			fired = fired + 1
			got_text = ctx.text
		end, { span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Story: unfinished")
	if err := s.send("look"); err != nil {
		t.Fatal(err)
	}
	if err := s.engine.DoString("assert", `assert(fired == 0, "unrelated send flushed span")`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "continuation END")
	if err := s.engine.DoString("assert", `
		assert(fired == 1, "span did not finish")
		assert(got_text == "Story: unfinished continuation END",
			"span was truncated: " .. tostring(got_text))
	`); err != nil {
		t.Fatal(err)
	}
}

// --- Local submission boundaries ---

func TestSubmissionClosesSpanWithoutPrintingGaggedPartialLine(t *testing.T) {
	s, _, uiMock := newTestSession(t)

	if err := s.engine.DoString("span and prompt gag", `
		fired = 0
		rune.trigger.starts("Story:", function(matches, ctx)
			fired = fired + 1
		end, { span = { to = "NEVER", max = 8 } })
		rune.trigger.exact("Password:", nil, { on = "prompt", gag = true })
	`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Story: unfinished")
	uiMock.drainPrinted()
	serverData(s, "Password:")
	if prompts := uiMock.drainPrompts(); len(prompts) == 0 || prompts[len(prompts)-1] != "" {
		t.Fatalf("gagged partial should leave an empty overlay, got %q", prompts)
	}

	userInput(s, "/help")
	if err := s.engine.DoString("assert", `assert(fired == 1, "submission did not flush span")`); err != nil {
		t.Fatal(err)
	}
	if contains(uiMock.drainPrinted(), "Password:") {
		t.Fatal("gagged partial was committed to scrollback")
	}
}

func TestLocalSubmissionCommitsPartialLineAndFlushesSpan(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("open span", `
		fired = 0
		got_text = nil
		rune.trigger.starts("Story:", function(matches, ctx)
			fired = fired + 1
			got_text = ctx.text
		end, { span = { to = "END$", max = 8 } })
	`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "Story: unfinished")
	uiMock.drainPrinted()
	serverData(s, "Username:")
	uiMock.drainPrompts()

	userInput(s, "/help")
	if sent := net.drainSent(); len(sent) != 0 {
		t.Fatalf("local command unexpectedly reached network: %q", sent)
	}
	if !contains(uiMock.drainPrinted(), "Username:") {
		t.Fatal("local command did not commit partial line")
	}
	if err := s.engine.DoString("assert", `assert(fired == 1, "local command did not flush span")`); err != nil {
		t.Fatal(err)
	}

	completeLine(s, "continuation END")
	if err := s.engine.DoString("assert", `
		assert(fired == 1, "old span fired twice")
	`); err != nil {
		t.Fatal(err)
	}
}

// --- GMCP ---

// TestGMCPEnabledTriggersHandshake verifies the enabled notification
// reaches Lua and the Core.Hello handshake goes back out through the
// network layer.
func TestGMCPEnabledTriggersHandshake(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("subscribe", `rune.gmcp.subscribe("Char")`); err != nil {
		t.Fatal(err)
	}

	serverNegotiatesGMCP(s)

	sent := net.drainGMCPSent()
	if len(sent) != 2 {
		t.Fatalf("expected Core.Hello + Core.Supports.Set, got %v", sent)
	}
	if sent[0].Package != "Core.Hello" || !strings.Contains(sent[0].Data, `"client":"Rune"`) {
		t.Errorf("Core.Hello = %+v", sent[0])
	}
	if sent[1].Package != "Core.Supports.Set" || sent[1].Data != `["Char 1"]` {
		t.Errorf("Core.Supports.Set = %+v", sent[1])
	}

	if err := s.engine.DoString("check", `assert(rune.gmcp.is_enabled())`); err != nil {
		t.Error(err)
	}
}

func TestGMCPBatchEffectsStayInWireOrderAcrossLuaCallbacks(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("ordered GMCP callbacks", `
		rune.gmcp.subscribe("Char")
		rune.gmcp.on("Char.Vitals", function()
			rune.gmcp.send("Core.Ping", { sequence = 1 })
		end)
	`); err != nil {
		t.Fatal(err)
	}

	doGMCP := []byte{bIAC, bDO, optGMCP}
	dontGMCP := []byte{bIAC, bDONT, optGMCP}
	wire := append([]byte{bIAC, bWILL, optGMCP, bIAC, bSB, optGMCP}, []byte(`Char.Vitals {"hp":10}`)...)
	wire = append(wire, bIAC, bSE, bIAC, bWONT, optGMCP)
	serverWire(s, wire)

	if s.protocol.GMCPActive() {
		t.Fatal("GMCP remained active after trailing WONT")
	}
	frames := net.drainFrames()
	if len(frames) != 5 {
		t.Fatalf("frames = %d, want DO, Hello, Supports, handler send, DONT: % x", len(frames), frames)
	}
	if !bytes.Equal(frames[0], doGMCP) || !bytes.Equal(frames[4], dontGMCP) {
		t.Fatalf("negotiation frames out of order: % x", frames)
	}
	gmcp := net.drainGMCPSent()
	if len(gmcp) != 3 || gmcp[0].Package != "Core.Hello" || gmcp[1].Package != "Core.Supports.Set" || gmcp[2].Package != "Core.Ping" {
		t.Fatalf("GMCP callback sends out of order: %+v", gmcp)
	}
}

// TestGMCPStateSurvivesReloadMidConnection verifies that connection-scoped
// protocol state remains authoritative while /reload replaces the Lua VM.
func TestGMCPStateSurvivesReloadMidConnection(t *testing.T) {
	dir := t.TempDir()
	writeInit := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "init.lua"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeInit(`rune.gmcp.subscribe("Char")`)
	s, net, uiMock := bootTestSession(t, Config{ConfigDir: dir})
	uiMock.drainPrinted()

	// Server negotiates GMCP on the live connection.
	net.connected = true
	serverNegotiatesGMCP(s)

	sent := net.drainGMCPSent()
	if len(sent) < 2 || sent[0].Package != "Core.Hello" {
		t.Fatalf("handshake must send Core.Hello then supports, got %v", sent)
	}
	if last := sent[len(sent)-1]; last.Package != "Core.Supports.Set" || last.Data != `["Char 1"]` {
		t.Fatalf("initial supports = %v", sent)
	}

	// User edits init.lua (adds a package) and reloads mid-connection.
	writeInit(strings.Join([]string{
		`rune.gmcp.subscribe("Char")`,
		`rune.gmcp.subscribe("Room")`,
		`rune.echo("RELOAD-GMCP-UP=" .. tostring(rune.gmcp.is_enabled()))`,
	}, "\n"))
	reloadNow(s)

	// is_enabled() must stay truthful in the reloaded VM.
	if printed := uiMock.drainPrinted(); !contains(printed, "RELOAD-GMCP-UP=true") {
		t.Errorf("is_enabled() false after reload on a GMCP-active connection; printed: %v", printed)
	}

	// The subscription change must reach the server immediately - and
	// Core.Hello must NOT be re-sent (once per connection, per spec).
	sent = net.drainGMCPSent()
	var lastSupports string
	for _, msg := range sent {
		if msg.Package == "Core.Hello" {
			t.Errorf("Core.Hello re-sent on reload: %v", sent)
		}
		if msg.Package == "Core.Supports.Set" {
			lastSupports = msg.Data
		}
	}
	if lastSupports != `["Char 1","Room 1"]` {
		t.Errorf("subscription change did not reach the server after reload; last supports = %q, sends = %v",
			lastSupports, sent)
	}
}
