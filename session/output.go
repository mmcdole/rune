package session

import (
	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/text"
)

// printLocal sanitizes msg, prints it to the main output window, and records it
// in the IPC ring buffer as local output.
func (s *Session) printLocal(msg string) {
	safe := text.SanitizeDisplay(msg)
	s.ui.Print(safe)
	if s.ctlBuf != nil {
		s.appendSafeControlEntry(ctl.KindLocal, safe)
	}
}

// logWrite appends line to the open log and reports whether it was written.
func (s *Session) logWrite(line string) bool {
	written, err := s.log.WriteLine(line)
	if err != nil {
		s.printLocal(text.Red("[Log] " + err.Error()))
	}
	return written
}
