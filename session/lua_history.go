package session

import (
	"slices"

	"github.com/mmcdole/rune/input"
)

// HistoryEntries implements lua.Host and preserves submission mode.
func (s *Session) HistoryEntries() []input.Submission {
	return slices.Clone(s.historyEntries)
}

// HistoryAdd implements lua.Host.
// The text-only rune.history.add API adds ordinary command entries.
func (s *Session) HistoryAdd(cmd string) {
	s.addHistorySubmission(input.Command(cmd))
}

// addHistorySubmission records the immutable submission as one history item.
// Adjacent entries dedupe only when both text and interpretation match.
func (s *Session) addHistorySubmission(entry input.Submission) {
	if entry.Text == "" {
		return
	}
	if len(s.historyEntries) > 0 && s.historyEntries[len(s.historyEntries)-1] == entry {
		return
	}
	s.historyEntries = append(s.historyEntries, entry)
	if len(s.historyEntries) > s.historyLimit {
		s.historyEntries = s.historyEntries[len(s.historyEntries)-s.historyLimit:]
	}
}
