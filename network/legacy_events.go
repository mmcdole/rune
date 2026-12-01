package network

// Temporary exports so session tests can build event batches by hand while
// they still use the pre-merge test helpers. Removed with those helpers.

type TelnetEventKind = telnetEventKind

const (
	TelnetEventData           = telnetEventData
	TelnetEventSendFrame      = telnetEventSendFrame
	TelnetEventIAC            = telnetEventIAC
	TelnetEventNegotiation    = telnetEventNegotiation
	TelnetEventSubnegotiation = telnetEventSubnegotiation

	CmdIAC  = cmdIAC
	CmdWILL = cmdWILL
	CmdWONT = cmdWONT
	CmdDO   = cmdDO
	CmdDONT = cmdDONT
	CmdSB   = cmdSB
	CmdSE   = cmdSE
	CmdGA   = cmdGA
	CmdEOR  = cmdEOR

	OptEcho = optEcho
	OptGMCP = optGMCP
)

type TelnetEvent struct {
	Kind    TelnetEventKind
	Command byte
	Option  byte
	Data    []byte
}

// BatchOf builds an inbound batch from hand-written events.
func BatchOf(events ...TelnetEvent) EventBatch {
	out := make([]telnetEvent, len(events))
	for i, e := range events {
		out[i] = telnetEvent{kind: e.Kind, command: e.Command, option: e.Option, data: e.Data}
	}
	return EventBatch{events: out}
}
