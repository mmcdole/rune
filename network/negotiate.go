package network

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/mmcdole/rune/version"
)

// CHARSET subnegotiation commands (RFC 2066).
const (
	charsetRequest  byte = 1
	charsetAccepted byte = 2
	charsetRejected byte = 3
)

// NEW-ENVIRON subnegotiation commands and variable types (RFC 1572).
const (
	environIS      byte = 0
	environSEND    byte = 1
	environVAR     byte = 0
	environVALUE   byte = 1
	environESC     byte = 2
	environUSERVAR byte = 3
)

// MTTS capability bits (https://tintin.mudhalla.net/protocols/mtts/).
const (
	mttsANSI      = 1
	mttsVT100     = 2
	mttsUTF8      = 4
	mtts256Colors = 8
	mttsTruecolor = 256
	mttsMNES      = 512
	mttsTLS       = 2048
)

// mnesVars is the set (and reply order) of variables offered when the
// server sends an empty SEND, meaning "everything you have".
var mnesVars = []string{"CLIENT_NAME", "CLIENT_VERSION", "CHARSET", "MTTS", "TERMINAL_TYPE"}

type environName struct {
	kind byte // environVAR or environUSERVAR, echoed back in the reply
	name string
}

// nawsFrame builds the RFC 1073 window-size report and records it as sent.
func (p *Protocol) nawsFrame() []byte {
	p.sentSize = p.size
	w, ht := p.size.width, p.size.height
	if w <= 0 {
		w = 80
	}
	if ht <= 0 {
		ht = 24
	}
	payload := []byte{byte(w >> 8), byte(w), byte(ht >> 8), byte(ht)}
	return subnegFrame(optNAWS, payload)
}

// ttypeReply answers TTYPE SEND per the MTTS cycle:
// client name, then terminal type, then "MTTS <bits>" (repeated).
func (p *Protocol) ttypeReply(data []byte) []byte {
	if len(data) < 1 || data[0] != cmdSEND {
		return nil
	}

	var answer string
	switch p.ttypeIndex {
	case 0:
		answer = clientName
	case 1:
		answer = "XTERM"
	default:
		answer = "MTTS " + strconv.Itoa(p.mtts())
	}
	if p.ttypeIndex < 2 {
		p.ttypeIndex++
	}

	payload := append([]byte{cmdIS}, []byte(answer)...)
	return subnegFrame(optTTYPE, payload)
}

// charsetReply answers a CHARSET REQUEST: ACCEPTED UTF-8 when offered,
// REJECTED otherwise. Handles the optional [TTABLE] prefix by refusing
// translation tables (we only ever accept UTF-8 verbatim).
func charsetReply(data []byte) []byte {
	if len(data) < 1 || data[0] != charsetRequest {
		return nil
	}
	rest := data[1:]

	// RFC 2066: REQUEST may carry "[TTABLE]" plus a version byte
	// before the charset list. Skip it; we never accept a ttable.
	if after, ok := bytes.CutPrefix(rest, []byte("[TTABLE]")); ok {
		rest = after
		if len(rest) < 1 {
			return subnegFrame(optCharset, []byte{charsetRejected})
		}
		rest = rest[1:] // version byte
	}
	if len(rest) < 2 {
		return subnegFrame(optCharset, []byte{charsetRejected})
	}

	sep := rest[0]
	for _, cs := range bytes.Split(rest[1:], []byte{sep}) {
		if strings.EqualFold(string(cs), "UTF-8") {
			payload := append([]byte{charsetAccepted}, []byte("UTF-8")...)
			return subnegFrame(optCharset, payload)
		}
	}
	return subnegFrame(optCharset, []byte{charsetRejected})
}

// environReply answers NEW-ENVIRON SEND per RFC 1572 / MNES:
// requested variables get VALUE entries (echoing the VAR/USERVAR type
// they were requested with); unknown ones are echoed without a VALUE;
// an empty SEND gets every variable we define.
func (p *Protocol) environReply(data []byte) []byte {
	if len(data) < 1 || data[0] != environSEND {
		return nil
	}

	payload := []byte{environIS}

	appendVar := func(kind byte, name string) {
		payload = append(payload, kind)
		payload = append(payload, environEscape(name)...)
		if value, ok := p.environValue(name); ok {
			payload = append(payload, environVALUE)
			payload = append(payload, environEscape(value)...)
		}
	}

	requested := parseEnvironNames(data[1:])
	if len(requested) == 0 {
		for _, name := range mnesVars {
			appendVar(environVAR, name)
		}
	} else {
		for _, req := range requested {
			appendVar(req.kind, req.name)
		}
	}

	return subnegFrame(optNewEnviron, payload)
}

// subnegFrame builds IAC SB <option> <escaped payload> IAC SE.
func subnegFrame(option byte, payload []byte) []byte {
	escaped := escapeIAC(payload)
	buf := make([]byte, 0, len(escaped)+5)
	buf = append(buf, cmdIAC, cmdSB, option)
	buf = append(buf, escaped...)
	buf = append(buf, cmdIAC, cmdSE)
	return buf
}

// clientName is the uppercase client name MTTS/MNES expect.
var clientName = strings.ToUpper(version.Name)

// mtts computes the MTTS bitvector. Honesty rule: every bit here must
// reflect a real client capability.
func (p *Protocol) mtts() int {
	bits := mttsANSI | mttsVT100 | mttsUTF8 | mtts256Colors | mttsTruecolor | mttsMNES
	if p.secure {
		bits |= mttsTLS
	}
	return bits
}

// parseEnvironNames decodes the VAR/USERVAR name list of a SEND
// request, honoring ESC-quoted bytes.
func parseEnvironNames(data []byte) []environName {
	var names []environName
	var kind byte
	var buf []byte
	active := false

	flush := func() {
		if active && len(buf) > 0 {
			names = append(names, environName{kind: kind, name: string(buf)})
		}
		active = false
		buf = buf[:0]
	}

	for i := 0; i < len(data); i++ {
		switch data[i] {
		case environVAR, environUSERVAR:
			flush()
			kind = data[i]
			active = true
		case environESC:
			// ESC quotes the next byte unconditionally - a lexical
			// rule, like telnet's IAC IAC. A quoted byte outside any
			// name has nowhere to attach and is discarded (RFC 1572
			// leaves that case undefined).
			if i+1 < len(data) {
				i++
				if active {
					buf = append(buf, data[i])
				}
			}
		default:
			if active {
				buf = append(buf, data[i])
			}
		}
	}
	flush()
	return names
}

// environValue returns the MNES value for a variable, or ok=false for
// variables we do not define.
func (p *Protocol) environValue(name string) (string, bool) {
	switch strings.ToUpper(name) {
	case "CLIENT_NAME":
		return clientName, true
	case "CLIENT_VERSION":
		return version.Number, true
	case "CHARSET":
		return "UTF-8", true
	case "MTTS":
		return strconv.Itoa(p.mtts()), true
	case "TERMINAL_TYPE":
		return "XTERM", true
	}
	return "", false
}

// environEscape ESC-quotes the VAR/VALUE/ESC/USERVAR bytes so they
// ride as data (RFC 1572). Our own names and values are ASCII; only
// echoed request names can carry quoted markers.
func environEscape(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case environVAR, environVALUE, environESC, environUSERVAR:
			out = append(out, environESC)
		}
		out = append(out, s[i])
	}
	return out
}
