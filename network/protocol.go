package network

import (
	"fmt"
	"strings"
)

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
	handshake  *handshake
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
		handshake: newHandshake(width, height),
		localEcho: true,
	}
}

// Process interprets one event batch in wire order. emit is invoked
// synchronously for each externally visible effect. Returning false from emit
// stops the batch, allowing Session to abandon stale or failed connections.
func (p *Protocol) Process(batch EventBatch, emit func(Effect) bool) bool {
	p.handshake.setSecure(batch.Secure)

	for _, event := range batch.Events {
		switch event.Kind {
		case TelnetEventSendFrame:
			if !emit(Effect{Kind: EffectSendFrame, Data: event.Data}) {
				return false
			}

		case TelnetEventData:
			if !emit(Effect{Kind: EffectServerData, Data: event.Data}) {
				return false
			}

		case TelnetEventIAC:
			if event.Command != CmdGA && event.Command != CmdEOR {
				continue
			}
			if !emit(Effect{Kind: EffectPromptBoundary}) {
				return false
			}

		case TelnetEventNegotiation:
			gmcpJustEnabled := p.applyNegotiation(event.Command, event.Option)
			if frame := p.handshake.onNegotiation(event.Command, event.Option); frame != nil {
				if !emit(Effect{Kind: EffectSendFrame, Data: frame}) {
					return false
				}
			}
			if gmcpJustEnabled {
				if !emit(Effect{Kind: EffectGMCPEnabled}) {
					return false
				}
			}

		case TelnetEventSubnegotiation:
			if event.Option == OptGMCP {
				if !p.GMCPActive() {
					continue
				}
				pkg, payload := splitGMCP(event.Data)
				if pkg != "" && !emit(Effect{Kind: EffectGMCPMessage, Package: pkg, Payload: payload}) {
					return false
				}
				continue
			}
			if frame := p.handshake.onSubnegotiation(event.Option, event.Data); frame != nil {
				if !emit(Effect{Kind: EffectSendFrame, Data: frame}) {
					return false
				}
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
	return subnegFrame(OptGMCP, []byte(payload)), nil
}

// SetWindowSize records the terminal size and returns a NAWS report when the
// server has enabled that option.
func (p *Protocol) SetWindowSize(width, height int) []byte {
	return p.handshake.setWindowSize(width, height)
}

func (p *Protocol) applyNegotiation(command, option byte) (gmcpJustEnabled bool) {
	wasGMCPActive := p.GMCPActive()
	switch option {
	case OptEcho:
		switch command {
		case CmdWILL:
			p.localEcho = false
		case CmdWONT:
			p.localEcho = true
		}

	case OptGMCP:
		switch command {
		case CmdWILL:
			p.gmcpRemote = true
		case CmdWONT:
			p.gmcpRemote = false
		case CmdDO:
			p.gmcpLocal = true
		case CmdDONT:
			p.gmcpLocal = false
		}
	}
	return option == OptGMCP && !wasGMCPActive && p.GMCPActive()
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
