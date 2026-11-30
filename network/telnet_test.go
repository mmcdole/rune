package network

import (
	"bytes"
	"reflect"
	"testing"
)

// TestParserHandlesSplitDoNegotiation verifies that an incomplete command is
// retained until its option byte arrives in a later parser call.
func TestParserHandlesSplitDoNegotiation(t *testing.T) {
	parser := NewParser()

	// First chunk ends mid-command: IAC DO (missing option) - should emit nothing.
	events, _, _ := parser.receive([]byte{cmdIAC, cmdDO})
	if len(events) != 0 {
		t.Fatalf("expected no events yet, got %v", events)
	}

	// Second chunk provides the option byte; we should reply WILL SGA.
	events, _, _ = parser.receive([]byte{optSGA})
	var reply []byte
	for _, ev := range events {
		if ev.kind == telnetEventSendFrame {
			reply = ev.data
			break
		}
	}
	if reply == nil {
		t.Fatalf("expected a negotiation reply, got none")
	}
	expected := []byte{cmdIAC, cmdWILL, optSGA}
	if !bytes.Equal(reply, expected) {
		t.Fatalf("unexpected reply: want %v got %v", expected, reply)
	}
}

func TestDefaultCompatibilityNegotiationPolicy(t *testing.T) {
	groups := []struct {
		name       string
		command    byte
		options    []byte
		reply      byte
		eventCount int
	}{
		{
			name:       "accept server options",
			command:    cmdWILL,
			options:    []byte{optMCCP2, optGMCP, optEcho, optSGA, optEOR},
			reply:      cmdDO,
			eventCount: 2,
		},
		{
			name:       "accept client options",
			command:    cmdDO,
			options:    []byte{optTTYPE, optNAWS, optCharset, optNewEnviron},
			reply:      cmdWILL,
			eventCount: 2,
		},
		{
			name:       "refuse unimplemented server options",
			command:    cmdWILL,
			options:    []byte{optMCCP3, optMSSP, optZMP, optLinemode},
			reply:      cmdDONT,
			eventCount: 1,
		},
		{
			name:       "refuse unimplemented client options",
			command:    cmdDO,
			options:    []byte{optMCCP3, optMSSP, optZMP, optLinemode},
			reply:      cmdWONT,
			eventCount: 1,
		},
		{
			name:       "refuse unsupported direction",
			command:    cmdDO,
			options:    []byte{optEcho, optEOR},
			reply:      cmdWONT,
			eventCount: 1,
		},
	}

	for _, group := range groups {
		t.Run(group.name, func(t *testing.T) {
			for _, option := range group.options {
				parser := NewParser()
				events, _, _ := parser.receive([]byte{cmdIAC, group.command, option})
				if len(events) != group.eventCount {
					t.Fatalf("option %d produced %d events, want %d: %+v", option, len(events), group.eventCount, events)
				}
				want := []byte{cmdIAC, group.reply, option}
				assertReply(t, events, want, group.name, option)
			}
		})
	}
}

func assertReply(t *testing.T, events []telnetEvent, want []byte, cmd string, opt byte) {
	t.Helper()
	for _, ev := range events {
		if ev.kind == telnetEventSendFrame {
			if !bytes.Equal(ev.data, want) {
				t.Errorf("%s %d: want reply %v, got %v", cmd, opt, want, ev.data)
			}
			return
		}
	}
	t.Errorf("%s %d: expected a negotiation reply, got none", cmd, opt)
}

func TestParserStopsAtMCCPActivation(t *testing.T) {
	for _, tc := range []struct {
		name      string
		prefix    []byte
		remainder []byte
	}{
		{name: "compressed bytes", remainder: []byte("compressed bytes")},
		{name: "empty remainder", remainder: nil},
		{name: "prefix and telnet-like compressed bytes", prefix: []byte("plain"), remainder: []byte{cmdIAC, cmdGA, 'x'}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			table := compatibilityTable{}
			table[optMCCP2] = compatibilityEntry{Remote: true, RemoteState: true}
			parser := newParser(table)
			wire := append(append([]byte(nil), tc.prefix...), subnegFrame(optMCCP2, nil)...)
			wire = append(wire, tc.remainder...)

			events, mccpRest, startMCCP := parser.receive(wire)
			if len(tc.prefix) == 0 {
				if len(events) != 0 {
					t.Fatalf("events = %+v, want none", events)
				}
			} else {
				if len(events) != 1 || events[0].kind != telnetEventData || !bytes.Equal(events[0].data, tc.prefix) {
					t.Fatalf("events = %+v, want prefix %q", events, tc.prefix)
				}
			}
			if !startMCCP || !bytes.Equal(mccpRest, tc.remainder) {
				t.Fatalf("startMCCP=%v mccpRest=%q, want true %q", startMCCP, mccpRest, tc.remainder)
			}
		})
	}
}

// An unsolicited compression subnegotiation must not switch the read path or
// swallow the plaintext that follows it: MCCP3 (client->server compression)
// stays refused outright, and MCCP2 splits the stream only once negotiated.
func TestUnsolicitedMCCPSubnegotiationDoesNotSwallowFollowingText(t *testing.T) {
	for _, opt := range []byte{optMCCP2, optMCCP3} {
		parser := NewParser()
		wire := append(subnegFrame(opt, nil), []byte("plain text")...)

		events, mccpRest, startMCCP := parser.receive(wire)
		if startMCCP || len(mccpRest) != 0 {
			t.Fatalf("option %d: unsolicited MCCP activated compression: startMCCP=%v mccpRest=%q", opt, startMCCP, mccpRest)
		}
		if len(events) != 1 || events[0].kind != telnetEventData ||
			string(events[0].data) != "plain text" {
			t.Fatalf("option %d: events = %+v, want only the plaintext data", opt, events)
		}
	}
}

func TestSubnegSeparateReceives(t *testing.T) {
	table := compatibilityTable{}
	table[optGMCP] = compatibilityEntry{Local: true, LocalState: true}
	parser := newParser(table)

	// Receive start of subnegotiation
	events, _, _ := parser.receive(append(
		[]byte{cmdIAC, cmdSB, optGMCP},
		[]byte("Option.Data { some: json, data: in, here: ! }")...,
	))
	if len(events) != 0 {
		t.Errorf("Expected 0 events for incomplete subneg, got %d", len(events))
	}

	// Receive more data
	events, _, _ = parser.receive([]byte("More.Data { some: json, data: in, here: ! }"))
	if len(events) != 0 {
		t.Errorf("Expected 0 events for still incomplete subneg, got %d", len(events))
	}

	// Complete first subneg and start second
	events, _, _ = parser.receive(append(
		append([]byte{cmdIAC, cmdSE}, cmdIAC, cmdSB, optGMCP),
		[]byte("Option.Data { some: json, data: in, here: ! }")...,
	))
	if len(events) != 1 || events[0].kind != telnetEventSubnegotiation {
		t.Errorf("Expected 1 Subnegotiation event, got %d events", len(events))
	}

	// Complete second subneg
	events, _, _ = parser.receive(append(
		[]byte("More.Data { some: json, data: in, here: ! }"),
		cmdIAC, cmdSE,
	))
	if len(events) != 1 || events[0].kind != telnetEventSubnegotiation {
		t.Errorf("Expected 1 Subnegotiation event, got %d events", len(events))
	}
}

func TestSubnegotiationTreatsBareSEAsPayload(t *testing.T) {
	table := compatibilityTable{}
	table[optGMCP] = compatibilityEntry{Local: true, LocalState: true}
	parser := newParser(table)

	// A bare SE byte is data; only the two-byte IAC SE sequence ends the frame.
	waveEmoji := []byte{0xF0, 0x9F, 0x91, 0x8B}
	gmcpMsg := append(append(
		[]byte{cmdIAC, cmdSB, optGMCP},
		waveEmoji...,
	), cmdIAC, cmdSE)

	events, _, _ := parser.receive(gmcpMsg)
	if len(events) != 1 {
		t.Fatalf("Expected 1 event, got %d", len(events))
	}
	if events[0].kind != telnetEventSubnegotiation {
		t.Errorf("Expected Subnegotiation, got %v", events[0].kind)
	}
	if events[0].option != optGMCP {
		t.Errorf("Expected GMCP option, got %d", events[0].option)
	}
	if !bytes.Equal(events[0].data, waveEmoji) {
		t.Errorf("Expected wave emoji bytes, got %v", events[0].data)
	}
}

// IAC IAC inside a subnegotiation is one escaped 255 byte, so an SE right
// after it is payload; only a following IAC SE ends the frame, even when the
// escape is split across reads.
func TestSubnegotiationEscapedIACBeforeSE(t *testing.T) {
	table := compatibilityTable{}
	table[optGMCP] = compatibilityEntry{Local: true, LocalState: true}
	wire := []byte{cmdIAC, cmdSB, optGMCP, 'a', cmdIAC, cmdIAC, cmdSE, 'b', cmdIAC, cmdSE, 'c'}

	for split := range len(wire) + 1 {
		parser := newParser(table)
		first, _, _ := parser.receive(wire[:split])
		second, _, _ := parser.receive(wire[split:])
		events := append(first, second...)
		if len(events) != 2 ||
			events[0].kind != telnetEventSubnegotiation ||
			!bytes.Equal(events[0].data, []byte{'a', cmdIAC, cmdSE, 'b'}) ||
			events[1].kind != telnetEventData || string(events[1].data) != "c" {
			t.Fatalf("split %d: events = %+v", split, events)
		}
	}
}

// A subnegotiation past maxSubnegotiation is skipped through its IAC SE
// without buffering, and none of its payload becomes game text.
func TestOversizedSubnegotiationIsDiscarded(t *testing.T) {
	table := compatibilityTable{}
	table[optGMCP] = compatibilityEntry{Local: true, LocalState: true}
	parser := newParser(table)

	parser.receive([]byte{cmdIAC, cmdSB, optGMCP})
	chunk := bytes.Repeat([]byte("x"), 4096)
	for range maxSubnegotiation/len(chunk) + 2 {
		if events, _, _ := parser.receive(chunk); len(events) != 0 {
			t.Fatalf("oversized subnegotiation produced events %+v", events)
		}
	}
	if len(parser.buffer) != 0 {
		t.Fatalf("parser still buffers %d bytes past the cap", len(parser.buffer))
	}

	events, _, _ := parser.receive(append([]byte("tail"), append([]byte{cmdIAC, cmdSE}, "You are back.\r\n"...)...))
	if len(events) != 1 || events[0].kind != telnetEventData || string(events[0].data) != "You are back.\r\n" {
		t.Fatalf("events after discard = %+v", events)
	}
}

func TestIACEscaping(t *testing.T) {
	tests := []struct {
		name    string
		data    []byte
		escaped []byte
	}{
		{
			name: "telnet-shaped data",
			data: []byte{cmdIAC, cmdSB, optGMCP, cmdIAC, 205, 202, cmdIAC, cmdSE},
			escaped: []byte{
				cmdIAC, cmdIAC, cmdSB, optGMCP, cmdIAC, cmdIAC, 205, 202, cmdIAC, cmdIAC, cmdSE,
			},
		},
		{
			name:    "adjacent IAC before data",
			data:    []byte{cmdIAC, cmdIAC, 228},
			escaped: []byte{cmdIAC, cmdIAC, cmdIAC, cmdIAC, 228},
		},
		{
			name:    "adjacent IAC after data",
			data:    []byte{228, cmdIAC, cmdIAC},
			escaped: []byte{228, cmdIAC, cmdIAC, cmdIAC, cmdIAC},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			escaped := escapeIAC(tt.data)
			if !bytes.Equal(escaped, tt.escaped) {
				t.Fatalf("escapeIAC(%v) = %v, want %v", tt.data, escaped, tt.escaped)
			}
			if got := unescapeIAC(escaped); !bytes.Equal(got, tt.data) {
				t.Fatalf("unescapeIAC(escapeIAC(%v)) = %v", tt.data, got)
			}
		})
	}
}

func TestParserHandlesMalformedStreams(t *testing.T) {
	// Each case is a valid incremental parser state even when the byte stream is
	// incomplete or nonsensical. The contract is that parsing remains safe.
	tests := []struct {
		name    string
		entries map[byte]compatibilityEntry
		wire    []byte
	}{
		{
			name: "IAC option in unfinished subnegotiation",
			entries: map[byte]compatibilityEntry{
				cmdIAC: {Local: true, LocalState: true},
			},
			wire: []byte{cmdIAC, cmdSB, cmdIAC, cmdSE},
		},
		{
			name: "repeated escaped IAC before truncated command",
			entries: map[byte]compatibilityEntry{
				cmdIAC: {Remote: true, LocalState: true, RemoteState: true},
			},
			wire: []byte{255, 255, 255, 255, 255, 254, 255, 0},
		},
		{name: "data before unfinished subnegotiation", wire: []byte{45, 255, 250, 255}},
		{
			name:    "DO supported NUL option",
			entries: map[byte]compatibilityEntry{0: {Local: true}},
			wire:    []byte{255, 253, 0},
		},
		{name: "escaped IAC before bare SE", wire: []byte{255, 250, 255, 255, 240, 250}},
		{name: "SE after IAC option with trailing data", wire: []byte{255, 250, 255, 240, 0}},
		{name: "bare SE before malformed subnegotiation", wire: []byte{240, 255, 250, 255, 240, 0}},
		{name: "lone IAC", wire: []byte{255}},
		{name: "WONT NUL option", wire: []byte{255, 252, 0}},
		{name: "data and escaped IAC before DONT", wire: []byte{254, 255, 255, 255, 254, 0}},
		{
			name: "DO IAC option",
			entries: map[byte]compatibilityEntry{
				cmdIAC: {Remote: true, LocalState: true, RemoteState: true},
			},
			wire: []byte{255, 253, 255},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			table := compatibilityTable{}
			for option, entry := range tt.entries {
				table[option] = entry
			}
			newParser(table).receive(tt.wire)
		})
	}
}

func TestNegotiationWILL(t *testing.T) {
	parser := newParser(compatibilityTable{})
	parser.options.supportRemote(optEcho)

	// Receive WILL ECHO - should respond with DO ECHO
	events, _, _ := parser.receive([]byte{cmdIAC, cmdWILL, optEcho})

	// Should get SendFrame (DO) and Negotiation event
	if len(events) != 2 {
		t.Fatalf("Expected 2 events, got %d: %+v", len(events), events)
	}
	if events[0].kind != telnetEventSendFrame {
		t.Errorf("First event should be SendFrame, got %v", events[0].kind)
	}
	if !bytes.Equal(events[0].data, []byte{cmdIAC, cmdDO, optEcho}) {
		t.Errorf("Expected IAC DO ECHO, got %v", events[0].data)
	}
	if events[1].kind != telnetEventNegotiation {
		t.Errorf("Second event should be Negotiation, got %v", events[1].kind)
	}

	// Check state
	entry := parser.options[optEcho]
	if !entry.RemoteState {
		t.Error("RemoteState should be true after WILL")
	}
}

func TestNegotiationDO(t *testing.T) {
	parser := newParser(compatibilityTable{})
	parser.options.supportLocal(optNAWS)

	// Receive DO NAWS - should respond with WILL NAWS
	events, _, _ := parser.receive([]byte{cmdIAC, cmdDO, optNAWS})

	if len(events) != 2 {
		t.Fatalf("Expected 2 events, got %d: %+v", len(events), events)
	}
	if !bytes.Equal(events[0].data, []byte{cmdIAC, cmdWILL, optNAWS}) {
		t.Errorf("Expected IAC WILL NAWS, got %v", events[0].data)
	}

	// Check state
	entry := parser.options[optNAWS]
	if !entry.LocalState {
		t.Error("LocalState should be true after accepted DO")
	}
	if entry.RemoteState {
		t.Error("RemoteState must stay false: the server never sent WILL")
	}
}

func TestDoubleIACInData(t *testing.T) {
	tests := []struct {
		name string
		wire []byte
		want []byte
	}{
		{
			name: "middle of data",
			wire: append(append([]byte("Hello"), cmdIAC, cmdIAC), []byte("World")...),
			want: append(append([]byte("Hello"), cmdIAC), []byte("World")...),
		},
		{
			name: "three byte input is not negotiation",
			wire: []byte{cmdIAC, cmdIAC, optEcho},
			want: []byte{cmdIAC, optEcho},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser := newParser(compatibilityTable{})
			events, _, _ := parser.receive(tt.wire)
			if len(events) != 1 {
				t.Fatalf("events = %+v, want one data event", events)
			}
			if events[0].kind != telnetEventData {
				t.Fatalf("event kind = %v, want Data", events[0].kind)
			}
			if !bytes.Equal(events[0].data, tt.want) {
				t.Errorf("data = %v, want %v", events[0].data, tt.want)
			}
		})
	}
}

func TestDoubleIACSplitAcrossReceives(t *testing.T) {
	parser := newParser(compatibilityTable{})

	events, _, _ := parser.receive(append([]byte("Hello"), cmdIAC))
	if len(events) != 1 || events[0].kind != telnetEventData || string(events[0].data) != "Hello" {
		t.Fatalf("first receive events = %+v, want data Hello", events)
	}

	events, _, _ = parser.receive(append([]byte{cmdIAC}, []byte("World")...))
	want := append([]byte{cmdIAC}, []byte("World")...)
	if len(events) != 1 {
		t.Fatalf("second receive events = %+v, want one data event", events)
	}
	if events[0].kind != telnetEventData {
		t.Fatalf("event kind = %v, want Data", events[0].kind)
	}
	if !bytes.Equal(events[0].data, want) {
		t.Errorf("data = %v, want %v", events[0].data, want)
	}
}

func TestIncompleteIAC(t *testing.T) {
	parser := newParser(compatibilityTable{})

	// Just IAC alone - should buffer and wait for more
	events, _, _ := parser.receive([]byte{cmdIAC})
	if len(events) != 0 {
		t.Errorf("Expected 0 events for lone IAC, got %d", len(events))
	}

	// Complete with GA
	events, _, _ = parser.receive([]byte{cmdGA})
	if len(events) != 1 {
		t.Fatalf("Expected 1 event, got %d", len(events))
	}
	if events[0].kind != telnetEventIAC {
		t.Errorf("Expected IAC event, got %v", events[0].kind)
	}
	if events[0].command != cmdGA {
		t.Errorf("Expected GA command, got %d", events[0].command)
	}
}

// Unused 2-byte Telnet IAC commands exercised by parser-ignore tests.
const (
	cmdNOP byte = 241 // No operation
	cmdDM  byte = 242 // Data mark
	cmdAYT byte = 246 // Are you there
)

func TestNOPCommand(t *testing.T) {
	parser := newParser(compatibilityTable{})

	if events, _, _ := parser.receive([]byte{cmdIAC, cmdNOP}); len(events) != 0 {
		t.Fatalf("expected NOP to produce no events, got %+v", events)
	}
}

func TestStandaloneIACCommandsPreserveFollowingData(t *testing.T) {
	tests := []struct {
		name    string
		command byte
		want    []telnetEvent
	}{
		{"GA", cmdGA, []telnetEvent{{kind: telnetEventIAC, command: cmdGA}}},
		{"EOR", cmdEOR, []telnetEvent{{kind: telnetEventIAC, command: cmdEOR}}},
		{"NOP", cmdNOP, nil},
		{"DM", cmdDM, nil},
		{"AYT", cmdAYT, nil},
		{"stray SE", cmdSE, nil},
	}

	for _, tt := range tests {
		for _, split := range []bool{false, true} {
			name := tt.name + "/same chunk"
			if split {
				name = tt.name + "/split chunks"
			}
			t.Run(name, func(t *testing.T) {
				parser := NewParser()
				first := []byte{cmdIAC, tt.command}
				if !split {
					first = append(first, 'X')
				}
				got, _, _ := parser.receive(first)
				want := tt.want
				if !split {
					want = append(append([]telnetEvent(nil), want...), telnetEvent{kind: telnetEventData, data: []byte{'X'}})
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("first receive() = %+v, want %+v", got, want)
				}
				if split {
					got, _, _ = parser.receive([]byte{'X'})
					want = []telnetEvent{{kind: telnetEventData, data: []byte{'X'}}}
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("second receive() = %+v, want %+v", got, want)
					}
				}
			})
		}
	}
}
