package tui

import "github.com/mmcdole/rune/ui/tui/widget"

// pane is a named widget with text and scrolling.
type pane interface {
	layoutWidget
	Write(string)
	Clear()
	ScrollUp(int)
	ScrollDown(int)
	ScrollToTop()
	ScrollToBottom()
	Title() string
}

var _ pane = (*widget.Pane)(nil)

// paneCapacity bounds the logical lines a user-created pane retains.
const paneCapacity = 1000

// pane creates a named pane on first use. The output pane is installed in
// NewModel, so looking it up always returns the same widget.
func (m *Model) pane(name string) pane {
	if p, ok := m.panes[name]; ok {
		return p
	}
	p := widget.NewPane(name, paneCapacity, m.styles)
	m.panes[name] = p
	return p
}
