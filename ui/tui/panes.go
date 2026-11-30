package tui

// namedPane is the Model's view of a pane: layout plus text and scrolling.
// Tests substitute it to observe calls.
type namedPane interface {
	layoutWidget
	Write(string)
	Clear()
	ScrollUp(int)
	ScrollDown(int)
	ScrollToTop()
	ScrollToBottom()
	Title() string
}

var _ namedPane = (*pane)(nil)

// paneCapacity bounds the logical lines a user-created pane retains.
const paneCapacity = 1000

// pane creates a named pane on first use. The output pane is installed in
// NewModel, so looking it up always returns the same widget.
func (m *model) pane(name string) namedPane {
	if p, ok := m.panes[name]; ok {
		return p
	}
	p := newPane(name, paneCapacity, m.styles)
	m.panes[name] = p
	return p
}
