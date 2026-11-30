package network

import (
	"bytes"
	"strconv"
	"testing"

	"github.com/mmcdole/rune/version"
)

// mttsPlain is the expected MTTS bitvector for a non-TLS connection:
// ANSI + VT100 + UTF-8 + 256 COLORS + TRUECOLOR + MNES.
const mttsPlain = mttsANSI | mttsVT100 | mttsUTF8 | mtts256Colors | mttsTruecolor | mttsMNES

func ttypeIS(answer string) []byte {
	return subnegFrame(OptTTYPE, append([]byte{CmdIS}, []byte(answer)...))
}

// TestTTYPECycle verifies the MTTS terminal-type cycle: client name,
// then terminal, then "MTTS <bits>" repeated on further SENDs.
func TestTTYPECycle(t *testing.T) {
	h := newHandshake(80, 24)
	send := []byte{CmdSEND}

	want := [][]byte{
		ttypeIS("RUNE"),
		ttypeIS("XTERM"),
		ttypeIS("MTTS " + strconv.Itoa(mttsPlain)),
		ttypeIS("MTTS " + strconv.Itoa(mttsPlain)), // stays on MTTS
	}
	for i, expected := range want {
		frame := h.onSubnegotiation(OptTTYPE, send)
		if !bytes.Equal(frame, expected) {
			t.Fatalf("TTYPE SEND #%d: got %v, want %v", i+1, frame, expected)
		}
	}
}

// TestTTYPEReportsTLSBit verifies the MTTS SSL bit is set only on TLS
// connections - the bits must reflect real capabilities.
func TestTTYPEReportsTLSBit(t *testing.T) {
	h := (func() *handshake { h := newHandshake(80, 24); h.setSecure(true); return h })()
	send := []byte{CmdSEND}

	h.onSubnegotiation(OptTTYPE, send) // name
	h.onSubnegotiation(OptTTYPE, send) // terminal
	frame := h.onSubnegotiation(OptTTYPE, send)

	want := ttypeIS("MTTS " + strconv.Itoa(mttsPlain|mttsTLS))
	if !bytes.Equal(frame, want) {
		t.Fatalf("TLS MTTS: got %v, want %v", frame, want)
	}
}

// TestTTYPEIgnoresNonSend verifies garbage subnegotiations produce no reply.
func TestTTYPEIgnoresNonSend(t *testing.T) {
	h := newHandshake(80, 24)
	if frame := h.onSubnegotiation(OptTTYPE, []byte{CmdIS, 'x'}); frame != nil {
		t.Fatalf("expected no reply to TTYPE IS, got %v", frame)
	}
	if frame := h.onSubnegotiation(OptTTYPE, nil); frame != nil {
		t.Fatalf("expected no reply to empty TTYPE, got %v", frame)
	}
}

// TestNAWSReportsSizeOnDO verifies DO NAWS gets an immediate
// big-endian size report and resizes re-send while active.
func TestNAWSReportsSizeOnDO(t *testing.T) {
	h := newHandshake(120, 40)

	frame := h.onNegotiation(CmdDO, OptNAWS)
	want := subnegFrame(OptNAWS, []byte{0, 120, 0, 40})
	if !bytes.Equal(frame, want) {
		t.Fatalf("DO NAWS: got %v, want %v", frame, want)
	}

	// Resize while active -> immediate report, multi-byte width
	frame = h.setWindowSize(300, 50)
	want = subnegFrame(OptNAWS, []byte{1, 44, 0, 50}) // 300 = 0x012C
	if !bytes.Equal(frame, want) {
		t.Fatalf("resize report: got %v, want %v", frame, want)
	}

	// DONT NAWS -> resizes go quiet
	h.onNegotiation(CmdDONT, OptNAWS)
	if frame := h.setWindowSize(100, 30); frame != nil {
		t.Fatalf("expected no NAWS report after DONT, got %v", frame)
	}
}

// TestNAWSEscapesIACWidth verifies a size byte of 255 is IAC-escaped
// inside the subnegotiation (RFC 1073 + telnet framing).
func TestNAWSEscapesIACWidth(t *testing.T) {
	h := newHandshake(255, 24)
	frame := h.onNegotiation(CmdDO, OptNAWS)

	// Payload [0, 255, 0, 24] -> 255 doubled on the wire
	want := []byte{CmdIAC, CmdSB, OptNAWS, 0, 255, 255, 0, 24, CmdIAC, CmdSE}
	if !bytes.Equal(frame, want) {
		t.Fatalf("IAC width escaping: got %v, want %v", frame, want)
	}
}

// TestNAWSDefaultsWhenSizeUnknown verifies a connection that has never
// seen a resize reports 80x24 instead of 0x0.
func TestNAWSDefaultsWhenSizeUnknown(t *testing.T) {
	h := newHandshake(0, 0)
	frame := h.onNegotiation(CmdDO, OptNAWS)
	want := subnegFrame(OptNAWS, []byte{0, 80, 0, 24})
	if !bytes.Equal(frame, want) {
		t.Fatalf("default size: got %v, want %v", frame, want)
	}
}

// TestCharsetAcceptsUTF8 verifies REQUEST handling: UTF-8 accepted
// (case-insensitively), otherwise rejected, TTABLE prefix skipped.
func TestCharsetAcceptsUTF8(t *testing.T) {
	h := newHandshake(80, 24)
	accepted := subnegFrame(OptCharset, append([]byte{charsetAccepted}, []byte("UTF-8")...))
	rejected := subnegFrame(OptCharset, []byte{charsetRejected})

	cases := []struct {
		name    string
		request []byte
		want    []byte
	}{
		{"utf-8 offered", append([]byte{charsetRequest}, []byte(";UTF-8;ISO-8859-1")...), accepted},
		{"utf-8 lowercase", append([]byte{charsetRequest}, []byte(";utf-8")...), accepted},
		{"no utf-8", append([]byte{charsetRequest}, []byte(";ISO-8859-1;CP437")...), rejected},
		{"ttable prefix", append([]byte{charsetRequest}, append([]byte("[TTABLE]\x01"), []byte(";UTF-8")...)...), accepted},
		{"empty list", []byte{charsetRequest, ';'}, rejected},
	}
	for _, c := range cases {
		frame := h.onSubnegotiation(OptCharset, c.request)
		if !bytes.Equal(frame, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, frame, c.want)
		}
	}

	// Non-REQUEST subnegotiation -> no reply
	if frame := h.onSubnegotiation(OptCharset, []byte{charsetAccepted}); frame != nil {
		t.Errorf("expected no reply to ACCEPTED, got %v", frame)
	}
}

// TestEnvironSendAllVariables verifies an empty SEND returns every
// MNES variable with values.
func TestEnvironSendAllVariables(t *testing.T) {
	h := newHandshake(80, 24)
	frame := h.onSubnegotiation(OptNewEnviron, []byte{environSEND})
	if frame == nil {
		t.Fatalf("expected an IS reply")
	}

	var payload []byte
	payload = append(payload, environIS)
	appendVar := func(name, value string) {
		payload = append(payload, environVAR)
		payload = append(payload, []byte(name)...)
		payload = append(payload, environVALUE)
		payload = append(payload, []byte(value)...)
	}
	appendVar("CLIENT_NAME", "RUNE")
	appendVar("CLIENT_VERSION", version.Number)
	appendVar("CHARSET", "UTF-8")
	appendVar("MTTS", strconv.Itoa(mttsPlain))
	appendVar("TERMINAL_TYPE", "XTERM")
	want := subnegFrame(OptNewEnviron, payload)

	if !bytes.Equal(frame, want) {
		t.Fatalf("SEND-all reply:\n got %v\nwant %v", frame, want)
	}
}

// TestEnvironSendSpecificVariables verifies requested variables are
// echoed with the type they were requested as, and unknown variables
// come back without a VALUE.
func TestEnvironSendSpecificVariables(t *testing.T) {
	h := newHandshake(80, 24)

	request := []byte{environSEND, environVAR}
	request = append(request, []byte("CLIENT_NAME")...)
	request = append(request, environUSERVAR)
	request = append(request, []byte("MTTS")...)
	request = append(request, environVAR)
	request = append(request, []byte("BOGUS")...)

	frame := h.onSubnegotiation(OptNewEnviron, request)
	if frame == nil {
		t.Fatalf("expected an IS reply")
	}

	var payload []byte
	payload = append(payload, environIS, environVAR)
	payload = append(payload, []byte("CLIENT_NAME")...)
	payload = append(payload, environVALUE)
	payload = append(payload, []byte("RUNE")...)
	payload = append(payload, environUSERVAR)
	payload = append(payload, []byte("MTTS")...)
	payload = append(payload, environVALUE)
	payload = append(payload, []byte(strconv.Itoa(mttsPlain))...)
	payload = append(payload, environVAR)
	payload = append(payload, []byte("BOGUS")...) // no VALUE: undefined
	want := subnegFrame(OptNewEnviron, payload)

	if !bytes.Equal(frame, want) {
		t.Fatalf("SEND-specific reply:\n got %v\nwant %v", frame, want)
	}
}

// TestEnvironEscapeQuoting pins the ESC policy: ESC quotes the next
// byte unconditionally, as a lexical rule. Inside a name the quoted
// marker byte becomes data; before any VAR/USERVAR the quoted byte has
// no name to attach to and is discarded; a trailing ESC quotes nothing.
func TestEnvironEscapeQuoting(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want []environName
	}{
		{
			"quoted marker inside a name",
			[]byte{environVAR, 'A', environESC, environUSERVAR, 'B'},
			[]environName{{kind: environVAR, name: "A\x03B"}},
		},
		{
			"leading ESC discards its quoted marker",
			[]byte{environESC, environVAR, 'X'},
			nil, // quoted VAR is data with no name to join; bare X is ignored
		},
		{
			"trailing ESC quotes nothing",
			[]byte{environVAR, 'A', environESC},
			[]environName{{kind: environVAR, name: "A"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseEnvironNames(c.data)
			if len(got) != len(c.want) {
				t.Fatalf("parsed %+v, want %+v", got, c.want)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("name %d = %+v, want %+v", i, got[i], c.want[i])
				}
			}
		})
	}
}

// TestEnvironGarbageRequestGetsSendAll verifies a SEND whose name list
// dissolves entirely into quoted garbage is treated as an empty SEND:
// the reply is the full identity set, which is public by design.
func TestEnvironGarbageRequestGetsSendAll(t *testing.T) {
	all := newHandshake(80, 24).onSubnegotiation(OptNewEnviron, []byte{environSEND})
	got := newHandshake(80, 24).onSubnegotiation(OptNewEnviron,
		[]byte{environSEND, environESC, environVAR, 'X'})
	if all == nil || !bytes.Equal(got, all) {
		t.Fatalf("garbage SEND reply:\n got %v\nwant the send-all reply %v", got, all)
	}
}

// TestEnvironReplyRequotesEchoedNames verifies an unknown requested
// name carrying a quoted marker byte is echoed with the byte re-quoted,
// so the reply stays inside the RFC 1572 grammar.
func TestEnvironReplyRequotesEchoedNames(t *testing.T) {
	h := newHandshake(80, 24)
	request := []byte{environSEND, environVAR, 'B', environESC, environVAR, 'G'}

	frame := h.onSubnegotiation(OptNewEnviron, request)
	want := subnegFrame(OptNewEnviron,
		[]byte{environIS, environVAR, 'B', environESC, environVAR, 'G'})
	if !bytes.Equal(frame, want) {
		t.Fatalf("requoted echo:\n got %v\nwant %v", frame, want)
	}
}

// An unknown requested name is echoed byte for byte, including bytes that
// are not ASCII (RFC 1572 names are octets, not text).
func TestEnvironReplyEchoesNonASCIINameBytes(t *testing.T) {
	h := newHandshake(80, 24)
	request := []byte{environSEND, environVAR, 'N', 0xE9, 0xFF}

	frame := h.onSubnegotiation(OptNewEnviron, request)
	want := subnegFrame(OptNewEnviron, []byte{environIS, environVAR, 'N', 0xE9, 0xFF})
	if !bytes.Equal(frame, want) {
		t.Fatalf("echoed name:\n got %v\nwant %v", frame, want)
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
