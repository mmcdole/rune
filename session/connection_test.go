package session

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmcdole/rune/network"
)

func TestConnectionChangeDiscardsPartialLineAndRemainingData(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("disconnect on first line", `
		rune.hooks.on("output", function(line)
			if line:clean() == "old one" then rune.disconnect() end
		end, { priority = 1 })
	`); err != nil {
		t.Fatal(err)
	}

	serverData(s, "old one\r\nold two\r\nold tail")
	if s.prompt.active || s.partialLine.peek() != "" {
		t.Fatalf("old connection data survived: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
	}
	if contains(uiMock.drainPrinted(), "old two") {
		t.Fatal("processed data following a connection-changing hook")
	}
	completeLine(s, "new output")
	if printed := uiMock.drainPrinted(); !contains(printed, "new output") {
		t.Fatalf("new output missing: %q", printed)
	}
}

func TestConnectionChangeLaterInBatchCancelsDeferredSendFinish(t *testing.T) {
	for _, tt := range []struct {
		name          string
		change        string
		finishConnect bool
	}{
		{
			name:   "disconnect",
			change: `rune.disconnect()`,
		},
		{
			name:          "reconnect",
			change:        `rune.connect("next.example:4000")`,
			finishConnect: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, net, uiMock := newTestSession(t)
			net.connected = true
			serverNegotiatesGMCP(s)
			net.drainGMCPSent()
			if err := s.engine.DoString("change connection after prompt send", `
				rune.hooks.on("prompt", function(line, confirmed)
					if line:clean() == "Old prompt>" then
						assert(confirmed == true)
						rune.send("answer")
						return "Old prompt rewritten>"
					end
				end)
				rune.gmcp.on("Core.Switch", function()
					`+tt.change+`
				end)
			`); err != nil {
				t.Fatal(err)
			}
			oldConnection := s.connectionID
			uiMock.drainPrinted()
			uiMock.drainDisplayEvents()

			wire := append([]byte("Old prompt>"), bIAC, bGA, bIAC, bSB, optGMCP)
			wire = append(wire, []byte("Core.Switch {}")...)
			wire = append(wire, bIAC, bSE)
			wire = append(wire, []byte("stale data\r\n")...)
			serverWire(s, wire)
			if tt.finishConnect {
				awaitInternalEvent(t, s)
			}

			if sent := net.drainSent(); !slices.Equal(sent, []string{"answer"}) {
				t.Fatalf("accepted sends = %q, want answer", sent)
			}
			if s.connectionID == oldConnection {
				t.Fatal("connection-changing callback did not advance the generation")
			}
			if s.activeBatch != nil || s.prompt.active || s.partialLine.peek() != "" {
				t.Fatalf("old inbound state survived: batch=%+v prompt=%+v tail=%q",
					s.activeBatch, s.prompt, s.partialLine.peek())
			}
			// The prompt was visible when the connection changed, so it is
			// committed once, at the change; the deferred send finish finds
			// nothing left to commit, and data after the change is dropped.
			commits := 0
			for _, event := range uiMock.drainDisplayEvents() {
				if event == "commit:Old prompt rewritten>" {
					commits++
				}
				if strings.Contains(event, "stale data") {
					t.Fatalf("data after the connection change escaped: %q", event)
				}
			}
			if commits != 1 {
				t.Fatalf("old prompt committed %d times, want once at the connection change", commits)
			}

			serverData(s, "New prompt>")
			if !s.prompt.active || s.prompt.text != "New prompt>" || s.partialLine.peek() != "New prompt>" {
				t.Fatalf("new connection tail restored old state: prompt=%+v tail=%q",
					s.prompt, s.partialLine.peek())
			}
			uiMock.drainPrinted()
			completeLine(s, "New line")
			if contains(uiMock.drainPrinted(), "Old prompt rewritten>") {
				t.Fatal("old prompt reached output after the connection change")
			}
		})
	}
}

func TestPromptHookDisconnectDoesNotRestorePreviousPrompt(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("disconnect from prompt", `
		rune.hooks.on("prompt", function()
			rune.disconnect()
		end, { priority = 10 })
	`); err != nil {
		t.Fatal(err)
	}

	serverData(s, "previous Username:")
	if net.connected {
		t.Fatal("prompt hook did not disconnect")
	}
	if s.prompt.active || s.partialLine.peek() != "" {
		t.Fatalf("outer handler restored old partial line: prompt=%+v partial=%q", s.prompt, s.partialLine.peek())
	}
	for _, prompt := range uiMock.drainPrompts() {
		if prompt != "" {
			t.Fatalf("previous prompt overlay was repainted after disconnect: %q", prompt)
		}
	}
}

func TestStaleInboundBatchCannotChangeCurrentConnection(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	oldConnection := s.connectionID
	s.disconnect()
	uiMock.drainPrinted()
	uiMock.drainPrompts()
	serverData(s, "new Username:")
	uiMock.drainPrompts()

	staleBatch := network.NewParser().Receive(append([]byte("old"), bIAC, bGA))
	s.handleInbound(network.Inbound{Kind: network.InboundBatch, ConnectionID: oldConnection, Batch: staleBatch})
	if got := s.partialLine.peek(); got != "new Username:" {
		t.Fatalf("stale facts changed partial line to %q", got)
	}
	if printed := uiMock.drainPrinted(); len(printed) != 0 {
		t.Fatalf("stale facts printed %q", printed)
	}
}

func TestRequiredProtocolReplyFailureDisconnectsAndStopsBatch(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	s.clientState.Connected = true
	connectionID := s.connectionID
	// The mock is deliberately not connected, so queuing the required reply
	// fails before the later server-data effect can run.
	wire := append([]byte{bIAC, bWILL, optEcho}, []byte("must not print\r\n")...)
	s.handleInbound(network.Inbound{
		Kind:         network.InboundBatch,
		ConnectionID: connectionID,
		Batch:        network.NewParser().Receive(wire),
	})

	if s.connectionID == connectionID || s.clientState.Connected {
		t.Fatalf("failed required reply did not disconnect: id=%d state=%+v", s.connectionID, s.clientState)
	}
	if contains(uiMock.drainPrinted(), "must not print") {
		t.Fatal("batch continued after required protocol reply failed")
	}
	if net.connected {
		t.Fatal("network remained connected")
	}
}

func TestInboundDisconnectUpdatesStateAndRunsHook(t *testing.T) {
	s, net, uiMock := newTestSession(t)
	net.connected = true
	s.clientState.Connected = true
	s.clientState.Address = "old.example:4000"
	s.engine.UpdateState(s.clientState)
	serverNegotiatesGMCP(s)
	serverData(s, "unfinished prompt")
	assertSessionLua(t, s.engine, `
		closedHooks = {}
		rune.hooks.on("disconnecting", function() table.insert(closedHooks, "disconnecting") end)
		rune.hooks.on("disconnected", function()
			table.insert(closedHooks, "disconnected")
			connectedAtClose = rune.state.connected
		end)
	`)
	connectionID := s.connectionID
	net.connected = false // The transport has already retired the connection.

	s.handleInbound(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: connectionID})
	s.handleInbound(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: connectionID})

	if s.clientState.Connected || s.clientState.Address != "" || s.connectionID == connectionID {
		t.Errorf("connection state not cleared: id=%d state=%+v", s.connectionID, s.clientState)
	}
	if s.prompt.active || s.partialLine.peek() != "" || s.protocol.GMCPActive() {
		t.Error("connection-scoped prompt or protocol state survived closure")
	}
	if net.disconnectCalls != 0 {
		t.Errorf("remote closure called transport Disconnect %d times", net.disconnectCalls)
	}
	assertSessionLua(t, s.engine, `
		assert(table.concat(closedHooks, ",") == "disconnected")
		assert(connectedAtClose == false)
	`)
	if printed := uiMock.drainPrinted(); !contains(printed, "Disconnected") {
		t.Errorf("expected disconnect notice, got %v", printed)
	}
}

func TestInboundDisconnectHookCanReconnectAndIgnoresStaleClosure(t *testing.T) {
	s, net, _ := newTestSession(t)
	assertSessionLua(t, s.engine, `
		closedCount = 0
		rune.hooks.on("disconnected", function()
			closedCount = closedCount + 1
			rune.connect("next.example:4000")
		end)
	`)
	oldID := s.connectionID
	s.handleInbound(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: oldID})
	select {
	case event := <-s.internalEvents:
		s.handleInternalEvent(event)
	case <-time.After(time.Second):
		t.Fatal("reconnect did not finish")
	}
	newID := s.connectionID
	s.handleInbound(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: oldID})
	if s.connectionID != newID || !s.clientState.Connected || s.clientState.Address != "next.example:4000" {
		t.Fatalf("stale closure changed reconnected state: id=%d state=%+v", s.connectionID, s.clientState)
	}
	if net.disconnectCalls != 0 {
		t.Fatal("closure handler disconnected the transport")
	}
	assertSessionLua(t, s.engine, `assert(closedCount == 1)`)
}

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
			s.handleInbound(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: s.connectionID})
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
			s.handleInbound(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: s.connectionID})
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
			awaitInternalEvent(t, s)
			if !s.clientState.Connected || s.clientState.Address != "inner.example:4000" {
				t.Fatalf("replacement connection lost: %+v", s.clientState)
			}
			assertSessionLua(t, s.engine, `assert(disconnected == 0, "stale disconnected hook")`)
		})
	}
}

func TestStaleConnectCompletionCannotReplaceCurrentConnection(t *testing.T) {
	s, _, _ := newTestSession(t)
	s.connectionID = 2
	s.clientState.Connected = true
	s.clientState.Address = "current.example:4000"

	s.handleInternalEvent(connectFinished{
		connectionID: 1,
		address:      "stale.example:4000",
	})

	if !s.clientState.Connected || s.clientState.Address != "current.example:4000" {
		t.Fatalf("stale dial replaced current state: %+v", s.clientState)
	}
}

// --- GMCP ---

// GMCP handler routing and window-size NAWS reporting are covered end-to-end
// by scenarios. These tests pin Session's handshake and batch-order contract.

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
