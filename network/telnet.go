// Package network provides the telnet protocol layer for the client:
// stream parsing, option negotiation, and connection management.
package network

import "bytes"

// Telnet command codes.
const (
	cmdIAC  byte = 255 // Interpret As Command
	cmdWILL byte = 251 // Will use option
	cmdWONT byte = 252 // Won't use option
	cmdDO   byte = 253 // Do use option
	cmdDONT byte = 254 // Don't use option
	cmdNOP  byte = 241 // No operation
	cmdDM   byte = 242 // Data mark
	cmdAYT  byte = 246 // Are you there
	cmdSB   byte = 250 // Subnegotiation begin
	cmdSE   byte = 240 // Subnegotiation end
	cmdIS   byte = 0   // Subnegotiation IS
	cmdSEND byte = 1   // Subnegotiation SEND
	cmdGA   byte = 249 // Go ahead
	cmdEOR  byte = 239 // End of record
)

// Telnet option codes.
const (
	optEcho       byte = 1
	optSGA        byte = 3 // Suppress Go Ahead
	optTTYPE      byte = 24
	optEOR        byte = 25
	optNAWS       byte = 31
	optLinemode   byte = 34
	optNewEnviron byte = 39
	optCharset    byte = 42
	optMSSP       byte = 70
	optMCCP2      byte = 86
	optMCCP3      byte = 87
	optZMP        byte = 93
	optGMCP       byte = 201
)

// telnetEventKind represents the type of telnet event.
type telnetEventKind int

const (
	// telnetEventData is received application data.
	telnetEventData telnetEventKind = iota
	// telnetEventSendFrame is a negotiation reply the client must send.
	telnetEventSendFrame
	telnetEventIAC
	telnetEventNegotiation
	telnetEventSubnegotiation
	// telnetEventCompressStart marks the start of a negotiated MCCP2 stream.
	// data holds the bytes that followed it in the same read, possibly none;
	// they and every later byte are compressed.
	telnetEventCompressStart
)

// telnetEvent carries parser output.
type telnetEvent struct {
	kind    telnetEventKind
	command byte   // For IAC, Negotiation
	option  byte   // For Negotiation, Subnegotiation
	data    []byte // For Data, SendFrame, Subnegotiation, CompressStart
}

// compatibilityEntry represents the negotiation state for a single telnet option.
type compatibilityEntry struct {
	Local       bool // We support this option locally (us -> them)
	Remote      bool // We support this option remotely (them -> us)
	LocalState  bool // Option currently enabled locally
	RemoteState bool // Option currently enabled remotely
}

// compatibilityTable tracks negotiation state for all 256 telnet options.
type compatibilityTable [256]compatibilityEntry

func (t *compatibilityTable) supportLocal(option byte) {
	t[option].Local = true
}

func (t *compatibilityTable) supportRemote(option byte) {
	t[option].Remote = true
}

func (t *compatibilityTable) support(option byte) {
	t.supportLocal(option)
	t.supportRemote(option)
}

// maxSubnegotiation bounds one buffered IAC SB ... IAC SE. Real payloads,
// including large GMCP room and map messages, are far smaller. Past the cap
// the parser stops buffering and skips to the closing IAC SE, so an oversized
// or unterminated subnegotiation costs no memory and never leaks its payload
// into game text.
const maxSubnegotiation = 1 << 20

// scanState is receive's position in the Telnet command grammar.
type scanState int

const (
	stateNormal scanState = iota
	stateIAC
	stateNeg
	stateSub
	stateSubOpt
	stateSubIAC
)

// Parser is a telnet protocol parser.
type Parser struct {
	options compatibilityTable
	// buffer holds an incomplete command carried to the next Receive. The
	// scan resumes after its first scanned bytes in state, so each byte is
	// examined once however many reads a command spans.
	buffer  []byte
	scanned int
	state   scanState
	subOpt  byte
	// discarding skips an oversized subnegotiation through its IAC SE.
	discarding bool
}

// NewParser creates a parser with the default client compatibility table.
func NewParser() *Parser {
	return newParser(defaultCompatibility())
}

// newParser creates a parser over an explicit compatibility table; tests use
// it to exercise non-default negotiation states.
func newParser(table compatibilityTable) *Parser {
	return &Parser{
		options: table,
		buffer:  make([]byte, 0, 128),
	}
}

// Receive parses wire bytes into an EventBatch for Protocol.Process.
func (p *Parser) Receive(data []byte) EventBatch {
	return EventBatch{events: p.receive(data)}
}

// escapeIAC doubles IAC bytes for outbound data: [255 1] -> [255 255 1].
func escapeIAC(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte{cmdIAC}, []byte{cmdIAC, cmdIAC})
}

// unescapeIAC collapses doubled IAC bytes in received data:
// [255 255 1] -> [255 1].
func unescapeIAC(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte{cmdIAC, cmdIAC}, []byte{cmdIAC})
}

func (p *Parser) receive(data []byte) []telnetEvent {
	p.buffer = append(p.buffer, data...)

	var out []telnetEvent
	appendData := func(chunk []byte) {
		if len(chunk) == 0 {
			return
		}
		if n := len(out); n > 0 && out[n-1].kind == telnetEventData {
			out[n-1].data = append(out[n-1].data, chunk...)
			return
		}
		out = append(out, telnetEvent{kind: telnetEventData, data: chunk})
	}

	state, subOpt, discarding := p.state, p.subOpt, p.discarding
	cmdBegin := 0
	buf := p.buffer
	start := p.scanned
	p.buffer, p.scanned, p.state, p.discarding = nil, 0, stateNormal, false // Take ownership of buffer

	for i := start; i < len(buf); i++ {
		val := buf[i]
		switch state {
		case stateNormal:
			if val == cmdIAC {
				if cmdBegin != i {
					appendData(buf[cmdBegin:i:i])
				}
				state = stateIAC
				cmdBegin = i
			}

		case stateIAC:
			switch val {
			case cmdIAC:
				// Double IAC encodes one literal 255 data byte.
				appendData(buf[cmdBegin:i:i])
				state = stateNormal
				cmdBegin = i + 1
			case cmdSB:
				state = stateSub
			case cmdWILL, cmdWONT, cmdDO, cmdDONT:
				state = stateNeg
			default:
				// A stray SE outside a subnegotiation is ignored.
				if val != cmdSE {
					out = append(out, telnetEvent{kind: telnetEventIAC, command: val})
				}
				state = stateNormal
				cmdBegin = i + 1
			}

		case stateNeg:
			out = p.processNegotiation(out, buf[cmdBegin+1], val)
			state = stateNormal
			cmdBegin = i + 1

		case stateSub:
			subOpt = val
			state = stateSubOpt

		case stateSubOpt:
			if val == cmdIAC {
				state = stateSubIAC
			}

		case stateSubIAC:
			if val == cmdSE {
				// Negotiated MCCP2: everything after SE is compressed, so
				// parsing stops here. An unsolicited MCCP2 subnegotiation is
				// dropped without discarding the plaintext behind it, and
				// MCCP3 (client->server compression, always refused) never
				// changes the read path.
				mccp2 := p.options[optMCCP2]
				if discarding {
					discarding = false
					state = stateNormal
					cmdBegin = i + 1
				} else if subOpt == optMCCP2 && mccp2.Remote && mccp2.RemoteState {
					if ev, ok := p.processSub(buf[cmdBegin:i+1], buf[i+1:]); ok {
						out = append(out, ev)
					}
					cmdBegin = len(buf)
					i = len(buf) - 1 // Will be incremented to len(buf)
				} else {
					if ev, ok := p.processSub(buf[cmdBegin:i+1], nil); ok {
						out = append(out, ev)
					}
					state = stateNormal
					cmdBegin = i + 1
				}
			} else {
				// IAC IAC is an escaped data byte; anything else is
				// payload too. Either way the subnegotiation continues.
				state = stateSubOpt
			}
		}
	}

	if cmdBegin < len(buf) {
		switch state {
		case stateSub, stateSubOpt, stateSubIAC:
			if discarding || len(buf)-cmdBegin > maxSubnegotiation {
				discarding = true
				break
			}
			fallthrough
		case stateIAC, stateNeg:
			if cmdBegin == 0 {
				// No event references buf, so keep it rather than copying
				// a long subnegotiation again on every read.
				p.buffer = buf
			} else {
				p.buffer = append(p.buffer, buf[cmdBegin:]...)
			}
			p.scanned = len(p.buffer)
			p.state, p.subOpt = state, subOpt
		default:
			appendData(buf[cmdBegin:len(buf):len(buf)])
		}
	}
	if discarding {
		p.state, p.subOpt, p.discarding = state, subOpt, true
	}

	return out
}

// processSub interprets one complete IAC SB ... IAC SE slice.
func (p *Parser) processSub(buf, remaining []byte) (telnetEvent, bool) {
	// Accept subnegotiations for options enabled on either side.
	// Server-offered protocols (GMCP, MCCP) are enabled remotely
	// (WILL from the server, DO from us); client-answered options
	// (TTYPE, NAWS) are enabled locally (DO from the server, WILL
	// from us). Both directions legitimately carry subnegotiations.
	opt := buf[2]
	entry := p.options[opt]
	localOn := entry.Local && entry.LocalState
	remoteOn := entry.Remote && entry.RemoteState
	if !localOn && !remoteOn {
		return telnetEvent{}, false
	}

	if opt == optMCCP2 {
		return telnetEvent{kind: telnetEventCompressStart, data: remaining}, true
	}
	return telnetEvent{
		kind:   telnetEventSubnegotiation,
		option: opt,
		data:   unescapeIAC(buf[3 : len(buf)-2]),
	}, true
}

func (p *Parser) processNegotiation(out []telnetEvent, command, opt byte) []telnetEvent {
	entry := &p.options[opt]

	switch command {
	case cmdWILL:
		if entry.Remote && !entry.RemoteState {
			entry.RemoteState = true
			out = append(out, telnetEvent{
				kind: telnetEventSendFrame,
				data: []byte{cmdIAC, cmdDO, opt},
			}, telnetEvent{
				kind:    telnetEventNegotiation,
				command: command,
				option:  opt,
			})
		} else if !entry.Remote {
			out = append(out, telnetEvent{
				kind: telnetEventSendFrame,
				data: []byte{cmdIAC, cmdDONT, opt},
			})
		}

	case cmdWONT:
		if entry.RemoteState {
			entry.RemoteState = false
			out = append(out, telnetEvent{
				kind: telnetEventSendFrame,
				data: []byte{cmdIAC, cmdDONT, opt},
			})
		}
		out = append(out, telnetEvent{
			kind:    telnetEventNegotiation,
			command: command,
			option:  opt,
		})

	case cmdDO:
		if entry.Local && !entry.LocalState {
			// DO enables our side only; the remote side needs the
			// server's own WILL.
			entry.LocalState = true
			out = append(out, telnetEvent{
				kind: telnetEventSendFrame,
				data: []byte{cmdIAC, cmdWILL, opt},
			}, telnetEvent{
				kind:    telnetEventNegotiation,
				command: command,
				option:  opt,
			})
		} else if !entry.Local {
			out = append(out, telnetEvent{
				kind: telnetEventSendFrame,
				data: []byte{cmdIAC, cmdWONT, opt},
			})
		}

	case cmdDONT:
		if entry.LocalState {
			entry.LocalState = false
			out = append(out, telnetEvent{
				kind: telnetEventSendFrame,
				data: []byte{cmdIAC, cmdWONT, opt},
			})
		}
		out = append(out, telnetEvent{
			kind:    telnetEventNegotiation,
			command: command,
			option:  opt,
		})
	}

	return out
}

// defaultCompatibility advertises ONLY options the client actually
// implements. Advertising an option we cannot honor is worse than
// refusing it: agreeing to MCCP means the server starts sending
// compressed data we cannot decompress, agreeing to TTYPE/NAWS means
// the server waits for subnegotiation replies that never come. Add
// options here only together with their implementation.
func defaultCompatibility() compatibilityTable {
	var t compatibilityTable
	t.supportRemote(optEcho)      // WILL/WONT ECHO controls local echo (protocol.go); we never echo to the server
	t.support(optSGA)             // Suppress Go Ahead: full-duplex handshake
	t.supportRemote(optEOR)       // End of Record: servers mark prompts; we never send them
	t.supportLocal(optTTYPE)      // Terminal type + MTTS cycle (negotiate.go)
	t.supportLocal(optNAWS)       // Window size reports (negotiate.go, protocol.go)
	t.support(optCharset)         // UTF-8 charset negotiation (negotiate.go)
	t.supportLocal(optNewEnviron) // MNES client identification (negotiate.go)
	t.supportRemote(optMCCP2)     // Server->client zlib compression (client.go)
	t.support(optGMCP)            // Out-of-band JSON messages (protocol.go, Lua rune.gmcp)
	return t
}
