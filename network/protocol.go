package network

import (
	"fmt"
	"strings"
)

// InboundKind identifies a message produced by a transport connection.
type InboundKind uint8

const (
	// InboundBatch carries the Session-facing events from one parser call. The
	// event slice keeps the order in which bytes appeared on the wire.
	InboundBatch InboundKind = iota
	// InboundDisconnect reports that the connection can no longer be read.
	InboundDisconnect
)

// EventBatch owns the Session-facing events from one parser call after
// the transport has removed MCCP activation events.
type EventBatch struct {
	secure bool
	events []telnetEvent
}

// Inbound is one transport message to Session: an event batch or a
// disconnect, tagged with the connection that produced it.
type Inbound struct {
	Kind         InboundKind
	ConnectionID uint64
	Batch        EventBatch
}

// EffectKind identifies one ordered consequence of a Telnet event.
type EffectKind uint8

const (
	// EffectSendFrame is a Telnet frame that must be queued before processing
	// later effects from the batch.
	EffectSendFrame EffectKind = iota
	// EffectServerData is received application text.
	EffectServerData
	// EffectPromptBoundary is a Telnet GA or EOR, which ends a prompt.
	EffectPromptBoundary
	// EffectGMCPEnabled fires once when negotiation first activates GMCP.
	EffectGMCPEnabled
	// EffectGMCPMessage is one received GMCP package with its JSON payload.
	EffectGMCPMessage
)

// Effect is emitted synchronously by Protocol.Process. Data contains bytes for
// outbound frames and server text; Package and Payload describe a GMCP message.
type Effect struct {
	Kind    EffectKind
	Data    []byte
	Package string
	Payload string
}

// Protocol interprets parser events and owns the Telnet state used by Session.
// A Protocol belongs to one connection and is called only by Session's event
// loop. Effects are emitted synchronously as each event is applied, so a Lua
// callback handling one effect observes negotiation state exactly as of that
// point in wire order - never state from later in the batch.
type Protocol struct {
	secure     bool
	width      int
	height     int
	ttypeIndex int
	nawsActive bool
	gmcpLocal  bool
	gmcpRemote bool
	localEcho  bool
}

// NewProtocol creates the Telnet state for one connection, seeded with the
// current window size for NAWS. Transport security rides on each EventBatch
// instead of this constructor: Session builds the Protocol before the dial
// resolves TLS, and a batch may reach Session before the dial's completion
// event does.
func NewProtocol(width, height int) *Protocol {
	return &Protocol{
		width:     width,
		height:    height,
		localEcho: true,
	}
}

// Process interprets one event batch in wire order. emit is invoked
// synchronously for each externally visible effect. Returning false from emit
// stops the batch, allowing Session to abandon stale or failed connections.
func (p *Protocol) Process(batch EventBatch, emit func(Effect) bool) bool {
	p.secure = batch.secure

	for _, event := range batch.events {
		switch event.kind {
		case telnetEventSendFrame:
			if !emit(Effect{Kind: EffectSendFrame, Data: event.data}) {
				return false
			}

		case telnetEventData:
			if !emit(Effect{Kind: EffectServerData, Data: event.data}) {
				return false
			}

		case telnetEventIAC:
			if !emit(Effect{Kind: EffectPromptBoundary}) {
				return false
			}

		case telnetEventNegotiation:
			frame, gmcpJustEnabled := p.applyNegotiation(event.command, event.option)
			if frame != nil {
				if !emit(Effect{Kind: EffectSendFrame, Data: frame}) {
					return false
				}
			}
			if gmcpJustEnabled {
				if !emit(Effect{Kind: EffectGMCPEnabled}) {
					return false
				}
			}

		case telnetEventSubnegotiation:
			var frame []byte
			switch event.option {
			case optGMCP:
				if !p.GMCPActive() {
					continue
				}
				pkg, payload := splitGMCP(event.data)
				if pkg != "" && !emit(Effect{Kind: EffectGMCPMessage, Package: pkg, Payload: payload}) {
					return false
				}
			case optTTYPE:
				frame = p.ttypeReply(event.data)
			case optCharset:
				frame = charsetReply(event.data)
			case optNewEnviron:
				frame = p.environReply(event.data)
			}
			if frame != nil && !emit(Effect{Kind: EffectSendFrame, Data: frame}) {
				return false
			}
		}
	}
	return true
}

// GMCPActive reports whether the current negotiation permits GMCP messages.
func (p *Protocol) GMCPActive() bool {
	return p.gmcpLocal || p.gmcpRemote
}

// LocalEchoEnabled reports whether submitted commands should be shown locally.
func (p *Protocol) LocalEchoEnabled() bool {
	return p.localEcho
}

// GMCPFrame builds an outbound GMCP frame when GMCP is active.
func (p *Protocol) GMCPFrame(pkg, data string) ([]byte, error) {
	if !p.GMCPActive() {
		return nil, fmt.Errorf("GMCP not negotiated on this connection")
	}
	payload := pkg
	if data != "" {
		payload += " " + data
	}
	return subnegFrame(optGMCP, []byte(payload)), nil
}

// SetWindowSize records the terminal size and returns a NAWS report when the
// server has enabled that option.
func (p *Protocol) SetWindowSize(width, height int) []byte {
	p.width, p.height = width, height
	if !p.nawsActive {
		return nil
	}
	return p.nawsFrame()
}

func (p *Protocol) applyNegotiation(command, option byte) (frame []byte, gmcpJustEnabled bool) {
	switch option {
	case optEcho:
		switch command {
		case cmdWILL:
			p.localEcho = false
		case cmdWONT:
			p.localEcho = true
		}

	case optGMCP:
		wasActive := p.GMCPActive()
		switch command {
		case cmdWILL:
			p.gmcpRemote = true
		case cmdWONT:
			p.gmcpRemote = false
		case cmdDO:
			p.gmcpLocal = true
		case cmdDONT:
			p.gmcpLocal = false
		}
		return nil, !wasActive && p.GMCPActive()

	case optNAWS:
		switch command {
		case cmdDO:
			p.nawsActive = true
			return p.nawsFrame(), false
		case cmdDONT:
			p.nawsActive = false
		}
	}
	return nil, false
}

// splitGMCP separates "Package.SubPackage <json>" into the package
// name and the raw JSON payload (which may be empty).
func splitGMCP(data []byte) (pkg, payload string) {
	msg := strings.TrimSpace(string(data))
	if msg == "" {
		return "", ""
	}
	if i := strings.IndexByte(msg, ' '); i >= 0 {
		return msg[:i], strings.TrimSpace(msg[i+1:])
	}
	return msg, ""
}
