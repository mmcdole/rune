package lua

import (
	"fmt"
	"strings"

	"github.com/mmcdole/rune/script"
)

// OnGMCP dispatches a GMCP message to Lua: the raw JSON is decoded
// into a Go tree so handlers receive a real Lua value, plus the
// original raw text for anyone who wants it. Malformed JSON is
// reported once and the message dropped - a broken server message
// must not take anything else down.
func (e *Engine) OnGMCP(pkg, raw string) {
	var value any
	if raw != "" {
		decoded, err := decodeJSON(escapeRawJSONControlsInStrings(raw), boundedJSON)
		if err != nil {
			e.reportError("gmcp "+pkg, fmt.Errorf("malformed JSON: %w", err))
			return
		}
		value = decoded
	}

	e.dispatch("gmcp dispatch", "rune.gmcp", "_dispatch", pkg, script.Tree{V: value}, raw)
}

// registerGMCPFuncs registers rune._gmcp.* primitives.
// The public rune.gmcp API (handlers, subscriptions, the Core.Hello
// handshake) is defined in Lua (gmcp.lua). Encoding goes through
// the shared script/JSON bridge (see api_json.go).
func (e *Engine) registerGMCPFuncs() {
	e.vm.RegisterModule("rune._gmcp", map[string]script.GoFunc{
		// rune._gmcp.send(package, value?): value may be a string, number,
		// boolean, or JSON-able table; nil sends the bare package name.
		// Returns true, or nil + error message (not connected, GMCP not
		// negotiated, unencodable value).
		"send": func(c *script.Call) error {
			pkg := c.Str(1)
			value := c.Arg(2)

			data := ""
			if !value.IsNil() {
				raw, err := encodeJSONValue(value, nil, boundedJSON)
				if err != nil {
					return fail(c, err)
				}
				data = raw
			}

			if err := e.host.GMCPSend(pkg, data); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},

		// rune._gmcp.is_active(): whether GMCP is negotiated on the
		// current connection. Queried live so it cannot go stale across
		// /reload (see Host.GMCPActive).
		"is_active": func(c *script.Call) error {
			c.Return(e.host.GMCPActive())
			return nil
		},

		// rune._gmcp.send_raw(package, json?): sends the JSON text
		// verbatim (no validation) - the debugging escape hatch used by
		// "/gmcp send". Returns true, or nil + error message.
		"send_raw": func(c *script.Call) error {
			pkg := c.Str(1)
			data := c.OptStr(2, "")
			if err := e.host.GMCPSend(pkg, data); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},
	}, nil)
}

// escapeRawJSONControlsInStrings tolerates servers which put terminal control
// bytes directly in JSON strings instead of encoding them. Aardwolf does this
// with ANSI ESC bytes in colored Comm.Channel messages. Escaping them for the
// decoder preserves the bytes in the decoded value; OnGMCP still passes the
// original text to handlers as raw.
//
// Controls outside strings and controls following a JSON escape introducer are
// left alone so otherwise malformed JSON remains malformed.
func escapeRawJSONControlsInStrings(raw string) string {
	const hex = "0123456789abcdef"

	inString := false
	escaped := false
	last := 0
	var repaired strings.Builder

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}

		if escaped {
			escaped = false
			continue
		}
		switch {
		case c == '\\':
			escaped = true
		case c == '"':
			inString = false
		case c < 0x20:
			repaired.WriteString(raw[last:i])
			repaired.WriteString(`\u00`)
			repaired.WriteByte(hex[c>>4])
			repaired.WriteByte(hex[c&0x0f])
			last = i + 1
		}
	}

	if last == 0 {
		return raw
	}
	repaired.WriteString(raw[last:])
	return repaired.String()
}
