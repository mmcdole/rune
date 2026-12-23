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
	// InboundConnected precedes all data and the disconnect for this connection.
	InboundConnected
)

// EventBatch owns the Session-facing events from one parser call.
type EventBatch struct {
	secure bool
	events []telnetEvent
}

// Inbound carries the lifecycle and data of one connection in wire order.
type Inbound struct {
	Kind         InboundKind
	ConnectionID uint64
	Address      string     // InboundConnected
	Batch        EventBatch // InboundBatch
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
	size       windowSize
	sentSize   windowSize // last size reported over NAWS
	ttypeIndex int
	nawsActive bool
	gmcpLocal  bool
	gmcpRemote bool
	localEcho  bool
}

type windowSize struct{ width, height int }

// NewProtocol creates the Telnet state for one connection, seeded with the
// current output size for NAWS, or 80x24 before it is known. Transport
// security rides on each EventBatch because Session creates the protocol
// before dialing.
func NewProtocol(width, height int) *Protocol {
	if width <= 0 || height <= 0 {
		width, height = 80, 24
	}
	return &Protocol{
		size:      windowSize{width, height},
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

// SetWindowSize records the output size for the next NAWS report.
func (p *Protocol) SetWindowSize(width, height int) {
	p.size = windowSize{width, height}
}

// WindowSizeReport returns a NAWS report when the server has enabled that
// option and has not been sent the current size.
func (p *Protocol) WindowSizeReport() []byte {
	if !p.nawsActive || p.size == p.sentSize {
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
	pkg, payload, _ = strings.Cut(strings.TrimSpace(string(data)), " ")
	return pkg, strings.TrimSpace(payload)
}
