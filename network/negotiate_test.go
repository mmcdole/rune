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
	return subnegFrame(optTTYPE, append([]byte{cmdIS}, []byte(answer)...))
}

// TestTTYPECycle verifies the MTTS terminal-type cycle: client name,
// then terminal, then "MTTS <bits>" repeated on further SENDs.
func TestTTYPECycle(t *testing.T) {
	p := NewProtocol(80, 24)
	send := []byte{cmdSEND}

	want := [][]byte{
		ttypeIS("RUNE"),
		ttypeIS("XTERM"),
		ttypeIS("MTTS " + strconv.Itoa(mttsPlain)),
		ttypeIS("MTTS " + strconv.Itoa(mttsPlain)), // stays on MTTS
	}
	for i, expected := range want {
		frame := p.ttypeReply(send)
		if !bytes.Equal(frame, expected) {
			t.Fatalf("TTYPE SEND #%d: got %v, want %v", i+1, frame, expected)
		}
	}
}

// TestTTYPEReportsTLSBit verifies the MTTS SSL bit is set only on TLS
// connections - the bits must reflect real capabilities.
func TestTTYPEReportsTLSBit(t *testing.T) {
	p := NewProtocol(80, 24)
	p.secure = true
	send := []byte{cmdSEND}

	p.ttypeReply(send) // name
	p.ttypeReply(send) // terminal
	frame := p.ttypeReply(send)

	want := ttypeIS("MTTS " + strconv.Itoa(mttsPlain|mttsTLS))
	if !bytes.Equal(frame, want) {
		t.Fatalf("TLS MTTS: got %v, want %v", frame, want)
	}
}

// TestTTYPEIgnoresNonSend verifies garbage subnegotiations produce no reply.
func TestTTYPEIgnoresNonSend(t *testing.T) {
	p := NewProtocol(80, 24)
	if frame := p.ttypeReply([]byte{cmdIS, 'x'}); frame != nil {
		t.Fatalf("expected no reply to TTYPE IS, got %v", frame)
	}
	if frame := p.ttypeReply(nil); frame != nil {
		t.Fatalf("expected no reply to empty TTYPE, got %v", frame)
	}
}

// TestNAWSReportsSizeOnDO verifies DO NAWS gets an immediate
// big-endian size report and only a new size is reported again.
func TestNAWSReportsSizeOnDO(t *testing.T) {
	p := NewProtocol(120, 40)

	frame, _ := p.applyNegotiation(cmdDO, optNAWS)
	want := subnegFrame(optNAWS, []byte{0, 120, 0, 40})
	if !bytes.Equal(frame, want) {
		t.Fatalf("DO NAWS: got %v, want %v", frame, want)
	}

	if frame := p.WindowSizeReport(); frame != nil {
		t.Fatalf("size already sent on DO, got %v", frame)
	}

	// Resize while active -> one report, multi-byte width
	p.SetWindowSize(300, 50)
	frame = p.WindowSizeReport()
	want = subnegFrame(optNAWS, []byte{1, 44, 0, 50}) // 300 = 0x012C
	if !bytes.Equal(frame, want) {
		t.Fatalf("resize report: got %v, want %v", frame, want)
	}

	// Changing and changing back needs no report
	p.SetWindowSize(300, 20)
	p.SetWindowSize(300, 50)
	if frame := p.WindowSizeReport(); frame != nil {
		t.Fatalf("size did not change, got %v", frame)
	}

	// DONT NAWS -> resizes go quiet
	p.applyNegotiation(cmdDONT, optNAWS)
	p.SetWindowSize(100, 30)
	if frame := p.WindowSizeReport(); frame != nil {
		t.Fatalf("expected no NAWS report after DONT, got %v", frame)
	}
}

// TestNAWSEscapesIACWidth verifies a size byte of 255 is IAC-escaped
// inside the subnegotiation (RFC 1073 + telnet framing).
func TestNAWSEscapesIACWidth(t *testing.T) {
	p := NewProtocol(255, 24)
	frame, _ := p.applyNegotiation(cmdDO, optNAWS)

	// Payload [0, 255, 0, 24] -> 255 doubled on the wire
	want := []byte{cmdIAC, cmdSB, optNAWS, 0, 255, 255, 0, 24, cmdIAC, cmdSE}
	if !bytes.Equal(frame, want) {
		t.Fatalf("IAC width escaping: got %v, want %v", frame, want)
	}
}

// TestNAWSDefaultsWhenSizeUnknown verifies a connection that has never
// seen a resize reports 80x24 instead of 0x0.
func TestNAWSDefaultsWhenSizeUnknown(t *testing.T) {
	p := NewProtocol(0, 0)
	frame, _ := p.applyNegotiation(cmdDO, optNAWS)
	want := subnegFrame(optNAWS, []byte{0, 80, 0, 24})
	if !bytes.Equal(frame, want) {
		t.Fatalf("default size: got %v, want %v", frame, want)
	}
	p.SetWindowSize(80, 24)
	if frame := p.WindowSizeReport(); frame != nil {
		t.Fatalf("default size already sent, got %v", frame)
	}
}

// TestCharsetAcceptsUTF8 verifies REQUEST handling: UTF-8 accepted
// (case-insensitively), otherwise rejected, TTABLE prefix skipped.
func TestCharsetAcceptsUTF8(t *testing.T) {
	accepted := subnegFrame(optCharset, append([]byte{charsetAccepted}, []byte("UTF-8")...))
	rejected := subnegFrame(optCharset, []byte{charsetRejected})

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
		frame := charsetReply(c.request)
		if !bytes.Equal(frame, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, frame, c.want)
		}
	}

	// Non-REQUEST subnegotiation -> no reply
	if frame := charsetReply([]byte{charsetAccepted}); frame != nil {
		t.Errorf("expected no reply to ACCEPTED, got %v", frame)
	}
}

// TestEnvironSendAllVariables verifies an empty SEND returns every
// MNES variable with values.
func TestEnvironSendAllVariables(t *testing.T) {
	p := NewProtocol(80, 24)
	frame := p.environReply([]byte{environSEND})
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
	want := subnegFrame(optNewEnviron, payload)

	if !bytes.Equal(frame, want) {
		t.Fatalf("SEND-all reply:\n got %v\nwant %v", frame, want)
	}
}

// TestEnvironSendSpecificVariables verifies requested variables are
// echoed with the type they were requested as, and unknown variables
// come back without a VALUE.
func TestEnvironSendSpecificVariables(t *testing.T) {
	p := NewProtocol(80, 24)

	request := []byte{environSEND, environVAR}
	request = append(request, []byte("CLIENT_NAME")...)
	request = append(request, environUSERVAR)
	request = append(request, []byte("MTTS")...)
	request = append(request, environVAR)
	request = append(request, []byte("BOGUS")...)

	frame := p.environReply(request)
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
	want := subnegFrame(optNewEnviron, payload)

	if !bytes.Equal(frame, want) {
		t.Fatalf("SEND-specific reply:\n got %v\nwant %v", frame, want)
	}
}

// TestEnvironEscapeQuoting pins the ESC policy: ESC quotes the next
// byte unconditionally, as a lexical rule. Inside a name the quoted
// marker byte becomes data; before any VAR/USERVAR the quoted byte has
// no name to attach to and is discarded; a trailing ESC quotes nothing.
// An unknown requested name is echoed byte for byte, including bytes that
// are not ASCII (RFC 1572 names are octets, not text).
func TestEnvironReplyEchoesNonASCIINameBytes(t *testing.T) {
	p := NewProtocol(80, 24)
	request := []byte{environSEND, environVAR, 'N', 0xE9, 0xFF}
	frame := p.environReply(request)
	want := subnegFrame(optNewEnviron, []byte{environIS, environVAR, 'N', 0xE9, 0xFF})
	if !bytes.Equal(frame, want) {
		t.Fatalf("reply = % x, want % x", frame, want)
	}
}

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
		{
			"raw high byte preserved",
			[]byte{environVAR, 'A', 0x80, 'B'},
			[]environName{{kind: environVAR, name: "A\x80B"}},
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
	all := NewProtocol(80, 24).environReply([]byte{environSEND})
	got := NewProtocol(80, 24).environReply(
		[]byte{environSEND, environESC, environVAR, 'X'})
	if all == nil || !bytes.Equal(got, all) {
		t.Fatalf("garbage SEND reply:\n got %v\nwant the send-all reply %v", got, all)
	}
}

// TestEnvironReplyRequotesEchoedNames verifies an unknown requested
// name carrying a quoted marker byte is echoed with the byte re-quoted,
// so the reply stays inside the RFC 1572 grammar.
func TestEnvironReplyRequotesEchoedNames(t *testing.T) {
	p := NewProtocol(80, 24)
	request := []byte{environSEND, environVAR, 'B', environESC, environVAR, 'G'}

	frame := p.environReply(request)
	want := subnegFrame(optNewEnviron,
		[]byte{environIS, environVAR, 'B', environESC, environVAR, 'G'})
	if !bytes.Equal(frame, want) {
		t.Fatalf("requoted echo:\n got %v\nwant %v", frame, want)
	}
}
