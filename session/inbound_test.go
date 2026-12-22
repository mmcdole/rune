package session

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mmcdole/rune/network"
)

// --- Connection changes during a batch ---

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
				awaitInbound(t, s)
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
	s.handleNetworkEvent(network.Inbound{Kind: network.InboundBatch, ConnectionID: oldConnection, Batch: staleBatch})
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
	net.connected = true
	net.frameErr = errors.New("send buffer full")
	connectionID := s.connectionID
	wire := append([]byte{bIAC, bWILL, optEcho}, []byte("must not print\r\n")...)
	s.handleNetworkEvent(network.Inbound{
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

// A server can negotiate, say why it is refusing the connection, and hang up
// before Session handles any of it. The reply fails, but the text must show.
func TestServerTextBeforeHangupIsShown(t *testing.T) {
	s, _, uiMock := newTestSession(t)
	assertSessionLua(t, s.engine, `
		fired = {}
		for _, event in ipairs({"disconnecting", "disconnected"}) do
			rune.hooks.on(event, function() fired[#fired + 1] = event end)
		end
	`)
	s.clientState.Connected = true // the mock socket is already closed
	connectionID := s.connectionID
	parser := network.NewParser()
	for _, wire := range [][]byte{
		append([]byte{bIAC, bWILL, optEcho}, "The game is full.\r\n"...),
		[]byte("Try again later.\r\n"),
	} {
		s.handleNetworkEvent(network.Inbound{
			Kind: network.InboundBatch, ConnectionID: connectionID, Batch: parser.Receive(wire),
		})
	}
	s.handleNetworkEvent(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: connectionID})

	printed := uiMock.drainPrinted()
	if !contains(printed, "The game is full.") || !contains(printed, "Try again later.") {
		t.Errorf("server text lost: %q", printed)
	}
	assertSessionLua(t, s.engine, `assert(table.concat(fired, ",") == "disconnected", table.concat(fired, ","))`)
}

// --- Protocol effects and prompt ordering ---

func TestPromptBoundaryInDataBatchOnlyEmitsConfirmedPrompt(t *testing.T) {
	for _, boundary := range []struct {
		name    string
		command byte
	}{
		{name: "GA", command: bGA},
		{name: "EOR", command: bEOR},
	} {
		t.Run(boundary.name, func(t *testing.T) {
			s, _, _ := newTestSession(t)
			if err := s.engine.DoString("observe batch prompt", `
				seen = {}
				rune.hooks.on("prompt", function(line, confirmed)
					seen[#seen + 1] = { text = line:clean(), confirmed = confirmed }
				end)
			`); err != nil {
				t.Fatal(err)
			}

			serverWire(s, append([]byte("HP:100>"), bIAC, boundary.command))

			assertSessionLua(t, s.engine, `
				assert(#seen == 1, "callbacks: " .. #seen)
				assert(seen[1].text == "HP:100>")
				assert(seen[1].confirmed == true)
			`)
		})
	}
}

func TestPromptBoundariesPreservePromptAndTailOrderWithinBatch(t *testing.T) {
	for _, tt := range []struct {
		name           string
		wire           []byte
		wantFlags      string
		wantPrompt     string
		wantBufferTail string
		confirmed      bool
	}{
		{
			name:           "data GA data",
			wire:           append(append([]byte("First>"), bIAC, bGA), []byte("Second>")...),
			wantFlags:      "true, false",
			wantPrompt:     "Second>",
			wantBufferTail: "Second>",
		},
		{
			name:       "data GA data GA",
			wire:       append(append(append([]byte("First>"), bIAC, bGA), []byte("Second>")...), bIAC, bGA),
			wantFlags:  "true, true",
			wantPrompt: "Second>",
			confirmed:  true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, _, uiMock := newTestSession(t)
			if err := s.engine.DoString("observe prompt records", `
				records = {}
				rune.hooks.on("prompt", function(line, confirmed)
					records[#records + 1] = {
						text = line:clean(),
						confirmed = confirmed,
					}
				end)
			`); err != nil {
				t.Fatal(err)
			}

			serverWire(s, tt.wire)

			assertSessionLua(t, s.engine, `
				assert(#records == 2, "records: " .. #records)
				assert(records[1].text == "First>" and records[1].confirmed == true)
				assert(records[2].text == "Second>")
				local flags = tostring(records[1].confirmed) .. ", " ..
					tostring(records[2].confirmed)
				assert(flags == "`+tt.wantFlags+`", "flags: " .. flags)
			`)
			if printed := uiMock.drainPrinted(); !slices.Equal(printed, []string{"First>"}) {
				t.Fatalf("printed = %q, want first confirmed prompt committed once", printed)
			}
			if !s.prompt.active || s.prompt.text != tt.wantPrompt || s.prompt.confirmed != tt.confirmed {
				t.Fatalf("current prompt = %+v, want text %q confirmed=%v", s.prompt, tt.wantPrompt, tt.confirmed)
			}
			if got := s.partialLine.peek(); got != tt.wantBufferTail {
				t.Fatalf("server-line tail = %q, want %q", got, tt.wantBufferTail)
			}
		})
	}
}

func TestBareCRLinePrecedesLaterProtocolEffectsInBatch(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("observe CR and GMCP order", `
		events = {}
		rune.hooks.on("output", function(line)
			if line:clean() == "complete" then events[#events + 1] = "output" end
		end)
		rune.hooks.on("gmcp_enabled", function()
			events[#events + 1] = "gmcp"
		end, { priority = 1 })
	`); err != nil {
		t.Fatal(err)
	}

	serverWire(s, append([]byte("complete\r"), bIAC, bWILL, optGMCP))

	assertSessionLua(t, s.engine, `
		assert(#events == 2, "events: " .. table.concat(events, ","))
		assert(events[1] == "output" and events[2] == "gmcp",
			"wire order: " .. table.concat(events, ","))
	`)
}

// --- Remote disconnects ---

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

	s.handleNetworkEvent(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: connectionID})
	s.handleNetworkEvent(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: connectionID})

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
	s.handleNetworkEvent(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: oldID})
	awaitInbound(t, s)
	newID := s.connectionID
	s.handleNetworkEvent(network.Inbound{Kind: network.InboundDisconnect, ConnectionID: oldID})
	if s.connectionID != newID || !s.clientState.Connected || s.clientState.Address != "next.example:4000" {
		t.Fatalf("stale closure changed reconnected state: id=%d state=%+v", s.connectionID, s.clientState)
	}
	if net.disconnectCalls != 0 {
		t.Fatal("closure handler disconnected the transport")
	}
	assertSessionLua(t, s.engine, `assert(closedCount == 1)`)
}
