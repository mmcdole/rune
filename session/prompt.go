package session

import (
	"bytes"

	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// partialLineBuffer owns the partial server line. It joins application data
// across event batches and extracts lines terminated by LF, CRLF, LFCR, or
// bare CR. A delimiter's optional partner may arrive in a later event and is
// swallowed without delaying the completed line.
type partialLineBuffer struct {
	buffer bytes.Buffer

	// pendingPartner is the second byte of a delimiter pair whose first byte
	// was already consumed ('\r' after \n or '\n' after \r). If the next data
	// starts with it, it is swallowed.
	pendingPartner byte
}

func (b *partialLineBuffer) appendData(data []byte) []string {
	if b.pendingPartner != 0 {
		if len(data) == 0 {
			return nil
		}
		if data[0] == b.pendingPartner {
			data = data[1:]
		}
		b.pendingPartner = 0
	}
	if len(data) == 0 {
		return nil
	}

	b.buffer.Write(data)
	buf := b.buffer.Bytes()
	var lines []string
	last := 0

	for i := 0; i < len(buf); i++ {
		c := buf[i]
		if c != '\n' && c != '\r' {
			continue
		}
		// \r\n and \n\r each end one line; partner is the other half.
		partner := byte('\n')
		if c == '\n' {
			partner = '\r'
		}
		lines = append(lines, string(buf[last:i]))
		if i+1 < len(buf) && buf[i+1] == partner {
			i++
		} else if i+1 == len(buf) {
			// The partner may arrive in the next event.
			b.pendingPartner = partner
		}
		last = i + 1
	}

	if last > 0 {
		remaining := buf[last:]
		b.buffer.Reset()
		b.buffer.Write(remaining)
	}

	return lines
}

// peek returns the partial line without consuming it, or "" when there is none.
func (b *partialLineBuffer) peek() string {
	if !b.hasPartialLine() {
		return ""
	}
	return b.buffer.String()
}

// take clears and returns the partial line at a prompt boundary. Without a
// partial line it returns "" and keeps any buffered bytes.
func (b *partialLineBuffer) take() string {
	if !b.hasPartialLine() {
		return ""
	}
	line := b.buffer.String()
	b.buffer.Reset()
	return line
}

// discard drops the partial line at a local boundary. Buffered bytes without
// content survive, because the next server line begins with them.
// pendingPartner survives too: a swallowed delimiter partner belongs to the
// previous completed line, which a local boundary does not affect.
func (b *partialLineBuffer) discard() {
	if b.hasPartialLine() {
		b.buffer.Reset()
	}
}

// reset drops the partial line and any pending delimiter partner, for a new
// connection.
func (b *partialLineBuffer) reset() {
	b.buffer.Reset()
	b.pendingPartner = 0
}

// hasPartialLine reports whether the buffered bytes form a partial line: text
// with printable content. Bytes without content, such as a colour reset after
// the last delimiter or an escape sequence split across reads, are only the
// start of the next line. They are never observed, confirmed, or finished as
// a prompt; they stay buffered and become part of that line's raw text.
func (b *partialLineBuffer) hasPartialLine() bool {
	return text.HasContent(b.buffer.Bytes())
}

// promptOverlay tracks server text displayed below scrollback. active remains
// true when Lua gags the text to an empty string.
type promptOverlay struct {
	display   ui.UI
	text      string
	active    bool
	confirmed bool
}

func newPromptOverlay(display ui.UI) promptOverlay {
	return promptOverlay{display: display}
}

func (p *promptOverlay) replace(text string, confirmed bool) {
	p.text = text
	p.active = true
	p.confirmed = confirmed
	p.display.SetPrompt(text)
}

// commitOrDiscard commits a confirmed prompt and discards a superseded partial line.
func (p *promptOverlay) commitOrDiscard() {
	if !p.active {
		return
	}
	if p.confirmed {
		p.commit()
		return
	}
	p.discard()
}

// commitIfConfirmed commits a confirmed prompt before replacing the overlay.
func (p *promptOverlay) commitIfConfirmed() {
	if p.active && p.confirmed {
		p.commit()
	}
}

// commit moves the active prompt overlay to scrollback. Overlay text without
// printable content, such as a Lua rewrite to a bare colour code, adds no
// scrollback row. It returns true even when Lua gagged the overlay text.
func (p *promptOverlay) commit() bool {
	if !p.active {
		return false
	}
	committed := p.text
	if !text.HasContent(committed) {
		committed = ""
	}
	p.display.CommitPrompt(committed)
	p.reset()
	return true
}

func (p *promptOverlay) discard() {
	if !p.active {
		return
	}
	p.reset()
	p.display.SetPrompt("")
}

func (p *promptOverlay) reset() {
	p.text = ""
	p.active = false
	p.confirmed = false
}
