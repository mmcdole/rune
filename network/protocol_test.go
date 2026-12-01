package network

import (
	"bytes"
	"fmt"
	"testing"
)

type readPartition struct {
	name   string
	chunks [][]byte
}

func readPartitions(wire []byte) []readPartition {
	partitions := []readPartition{{name: "unsplit", chunks: [][]byte{wire}}}
	for cut := 1; cut < len(wire); cut++ {
		partitions = append(partitions, readPartition{
			name:   fmt.Sprintf("cut_%d", cut),
			chunks: [][]byte{wire[:cut], wire[cut:]},
		})
	}
	bytewise := make([][]byte, len(wire))
	for i := range wire {
		bytewise[i] = wire[i : i+1]
	}
	return append(partitions, readPartition{name: "bytewise", chunks: bytewise})
}

func TestGMCPFrameRequiresNegotiation(t *testing.T) {
	protocol := NewProtocol(80, 24)
	if _, err := protocol.GMCPFrame("Core.Hello", "{}"); err == nil {
		t.Fatal("GMCPFrame succeeded before negotiation")
	}
}

// TestGMCPSplit verifies package/payload separation.
func TestGMCPSplit(t *testing.T) {
	cases := []struct {
		in, pkg, payload string
	}{
		{`Char.Vitals {"hp":10}`, "Char.Vitals", `{"hp":10}`},
		{"Core.Ping", "Core.Ping", ""},
		{"  Room.Info   {}  ", "Room.Info", "{}"},
		{"", "", ""},
	}
	for _, c := range cases {
		pkg, payload := splitGMCP([]byte(c.in))
		if pkg != c.pkg || payload != c.payload {
			t.Errorf("splitGMCP(%q) = (%q, %q), want (%q, %q)", c.in, pkg, payload, c.pkg, c.payload)
		}
	}
}

func TestProtocolEmitsGMCPEnabledOncePerActivation(t *testing.T) {
	p := NewProtocol(80, 24)
	batch := EventBatch{events: []telnetEvent{
		{kind: telnetEventNegotiation, command: cmdWILL, option: optGMCP},
		{kind: telnetEventNegotiation, command: cmdDO, option: optGMCP},
		{kind: telnetEventNegotiation, command: cmdWONT, option: optGMCP},
		{kind: telnetEventNegotiation, command: cmdDONT, option: optGMCP},
		{kind: telnetEventNegotiation, command: cmdWILL, option: optGMCP},
	}}

	enabled := 0
	p.Process(batch, func(effect Effect) bool {
		if effect.Kind == EffectGMCPEnabled {
			enabled++
		}
		return true
	})
	if enabled != 2 {
		t.Fatalf("enabled effects = %d, want one per activation epoch", enabled)
	}
}

func TestProtocolTracksGMCPDirectionsIndependently(t *testing.T) {
	p := NewProtocol(80, 24)
	events := []telnetEvent{
		{kind: telnetEventNegotiation, command: cmdWILL, option: optGMCP},
		{kind: telnetEventNegotiation, command: cmdDO, option: optGMCP},
		{kind: telnetEventNegotiation, command: cmdWONT, option: optGMCP},
	}
	enabled := 0
	p.Process(EventBatch{events: events}, func(effect Effect) bool {
		if effect.Kind == EffectGMCPEnabled {
			enabled++
		}
		return true
	})
	if enabled != 1 {
		t.Fatalf("enabled effects = %d, want one false-to-true transition", enabled)
	}
	if !p.GMCPActive() {
		t.Fatal("WONT disabled GMCP while the local DO direction remained active")
	}

	p.Process(EventBatch{events: []telnetEvent{
		{kind: telnetEventNegotiation, command: cmdDONT, option: optGMCP},
	}}, func(Effect) bool { return true })
	if p.GMCPActive() {
		t.Fatal("GMCP remained active after both directions were disabled")
	}
}

func TestProtocolLocalEchoFollowsOnlyRemoteEchoDirection(t *testing.T) {
	p := NewProtocol(80, 24)
	emit := func(Effect) bool { return true }

	p.Process(EventBatch{events: []telnetEvent{
		{kind: telnetEventNegotiation, command: cmdWILL, option: optEcho},
	}}, emit)
	if p.LocalEchoEnabled() {
		t.Fatal("local echo remained enabled after server WILL ECHO")
	}

	// DO/DONT concern our side of the option. They cannot change whether the
	// remote server is echoing our input.
	p.Process(EventBatch{events: []telnetEvent{
		{kind: telnetEventNegotiation, command: cmdDO, option: optEcho},
		{kind: telnetEventNegotiation, command: cmdDONT, option: optEcho},
	}}, emit)
	if p.LocalEchoEnabled() {
		t.Fatal("local echo followed the orthogonal local ECHO direction")
	}

	p.Process(EventBatch{events: []telnetEvent{
		{kind: telnetEventNegotiation, command: cmdWONT, option: optEcho},
	}}, emit)
	if !p.LocalEchoEnabled() {
		t.Fatal("local echo remained disabled after server WONT ECHO")
	}
}

func TestProtocolUsesBatchSecurityForIdentityReplies(t *testing.T) {
	p := NewProtocol(80, 24)
	request := telnetEvent{kind: telnetEventSubnegotiation, option: optTTYPE, data: []byte{cmdSEND}}
	var frames [][]byte
	p.Process(EventBatch{secure: true, events: []telnetEvent{request, request, request}}, func(effect Effect) bool {
		if effect.Kind == EffectSendFrame {
			frames = append(frames, effect.Data)
		}
		return true
	})
	if len(frames) != 3 {
		t.Fatalf("identity replies = %d, want three", len(frames))
	}
	want := []byte("MTTS 2831") // Rune's advertised capabilities, including MTTS TLS.
	if !bytes.Contains(frames[2], want) {
		t.Fatalf("TLS MTTS reply = %q, want TLS capability bit", frames[2])
	}
}

func TestProtocolStopsWhenEmitterRejectsAnEffect(t *testing.T) {
	p := NewProtocol(80, 24)
	batch := EventBatch{events: []telnetEvent{
		{kind: telnetEventData, data: []byte("first")},
		{kind: telnetEventIAC, command: cmdGA},
		{kind: telnetEventData, data: []byte("second")},
	}}

	var got []Effect
	ok := p.Process(batch, func(effect Effect) bool {
		got = append(got, effect)
		return false
	})
	if ok {
		t.Fatal("Process reported success after the emitter rejected an effect")
	}
	if len(got) != 1 || got[0].Kind != EffectServerData || string(got[0].Data) != "first" {
		t.Fatalf("effects before stop = %+v, want only the first server-data effect", got)
	}
}

func TestProtocolRecordMarksDoNotDependOnReadSplits(t *testing.T) {
	tests := []struct {
		name    string
		command byte
	}{
		{name: "GA", command: cmdGA},
		{name: "EOR", command: cmdEOR},
	}

	for _, tt := range tests {
		wire := append([]byte("Username:"), cmdIAC, tt.command)
		for _, partition := range readPartitions(wire) {
			t.Run(tt.name+"/"+partition.name, func(t *testing.T) {
				parser := newParser(compatibilityTable{})
				protocol := NewProtocol(80, 24)
				var text bytes.Buffer
				boundaries := 0

				for _, chunk := range partition.chunks {
					ok := protocol.Process(parser.Receive(chunk), func(effect Effect) bool {
						switch effect.Kind {
						case EffectServerData:
							if boundaries != 0 {
								t.Fatalf("server data %q arrived after prompt boundary", effect.Data)
							}
							text.Write(effect.Data)
						case EffectPromptBoundary:
							boundaries++
							if got := text.String(); got != "Username:" {
								t.Fatalf("text before mark = %q, want Username:", got)
							}
						default:
							t.Fatalf("unexpected effect %+v", effect)
						}
						return true
					})
					if !ok {
						t.Fatal("Process stopped")
					}
				}

				if got := text.String(); got != "Username:" {
					t.Fatalf("server text = %q, want Username:", got)
				}
				if boundaries != 1 {
					t.Fatalf("prompt boundaries = %d, want one", boundaries)
				}
			})
		}
	}
}

func TestProtocolGMCPWireOrderDoesNotDependOnReadSplits(t *testing.T) {
	wire := append([]byte{cmdIAC, cmdWILL, optGMCP},
		subnegFrame(optGMCP, []byte(`Char.Vitals {"hp":100}`))...)
	wire = append(wire, cmdIAC, cmdWONT, optGMCP)

	want := []Effect{
		{Kind: EffectSendFrame, Data: []byte{cmdIAC, cmdDO, optGMCP}},
		{Kind: EffectGMCPEnabled},
		{Kind: EffectSendFrame, Data: subnegFrame(optGMCP, []byte(`Core.Hello {}`))},
		{Kind: EffectGMCPMessage, Package: "Char.Vitals", Payload: `{"hp":100}`},
		{Kind: EffectSendFrame, Data: subnegFrame(optGMCP, []byte(`Char.Response {}`))},
		{Kind: EffectSendFrame, Data: []byte{cmdIAC, cmdDONT, optGMCP}},
	}
	run := func(t *testing.T, chunks ...[]byte) {
		t.Helper()
		parser := NewParser()
		protocol := NewProtocol(80, 24)
		var got []Effect
		for _, chunk := range chunks {
			if !protocol.Process(parser.Receive(chunk), func(effect Effect) bool {
				got = append(got, effect)
				if effect.Kind == EffectGMCPEnabled {
					frame, err := protocol.GMCPFrame("Core.Hello", "{}")
					if err != nil {
						t.Fatal(err)
					}
					if len(frame) == 0 {
						t.Fatal("empty GMCP frame")
					}
					got = append(got, Effect{Kind: EffectSendFrame, Data: frame})
				}
				if effect.Kind == EffectGMCPMessage {
					frame, err := protocol.GMCPFrame("Char.Response", "{}")
					if err != nil {
						t.Fatal(err)
					}
					got = append(got, Effect{Kind: EffectSendFrame, Data: frame})
				}
				return true
			}) {
				t.Fatal("Process stopped")
			}
		}
		if len(got) != len(want) {
			t.Fatalf("effects = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i].Kind != want[i].Kind || got[i].Package != want[i].Package || got[i].Payload != want[i].Payload || !bytes.Equal(got[i].Data, want[i].Data) {
				t.Fatalf("effect %d = %+v, want %+v", i, got[i], want[i])
			}
		}
		if protocol.GMCPActive() {
			t.Fatal("GMCP remained active after WONT")
		}
	}

	for _, partition := range readPartitions(wire) {
		t.Run(partition.name, func(t *testing.T) {
			run(t, partition.chunks...)
		})
	}
}
