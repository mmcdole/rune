package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/ui"
)

func TestPaneLookupPreservesOutputAndContent(t *testing.T) {
	m := newModel(nil)
	output := m.output

	reserved, ok := m.panes[ui.OutputPaneName]
	if !ok || reserved != output {
		t.Fatalf("reserved output = (%v, %v), want original output pane", reserved, ok)
	}
	if created := m.pane(ui.OutputPaneName); created != output {
		t.Fatal("creating output replaced the output pane")
	}

	chat := m.pane("chat")
	if again := m.pane("chat"); again != chat {
		t.Fatal("re-creating a pane replaced the existing buffer")
	}
	if _, ok := m.panes["missing"]; ok {
		t.Fatal("unknown pane exists without create or write")
	}

	written := m.pane("log")
	written.write("one\ntwo")
	written.setSize(20, 2)
	if got := written.view(); got != "one\ntwo" {
		t.Fatalf("written pane view = %q, want two stored rows", got)
	}
}

func TestOutputRetainsLastPlacementGeometryWhileHidden(t *testing.T) {
	output := newPane(ui.OutputPaneName, 100000, defaultStyles())
	output.setFallbackSize(80, 24)
	output.setFallbackSize(100, 30)
	if output.width != 100 {
		t.Fatalf("unplaced fallback width = %d, want latest terminal width 100", output.width)
	}

	output.setSize(24, 6)
	output.setFallbackSize(120, 40)
	if output.width != 24 {
		t.Fatalf("hidden output width = %d, want retained placement width 24", output.width)
	}
	output.write(strings.Repeat("x", 30))
	if got := output.measureHeight(output.width, 10); got != 2 {
		t.Fatalf("hidden write measures %d rows at retained width, want 2", got)
	}
}

func TestMouseWheelScrollsPaneUnderPointer(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 1024))
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(updateConfigMsg{Mouse: true})
	m.Update(updateLayoutMsg{Root: ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypeRow, Size: ui.Fraction(1), Dividers: true, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(1), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(30), Border: ui.PaneBorderNone},
		}},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}}})
	for i := range 100 {
		m.Update(printLineMsg(fmt.Sprintf("line %d", i)))
		m.Update(paneWriteMsg{name: "chat", text: fmt.Sprintf("chat %d", i)})
	}
	m.View()

	chat := m.panes["chat"]
	before := chat.view()
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 70, Y: 5})
	if chat.view() == before {
		t.Fatal("a wheel tick over the chat pane should scroll it")
	}
	if !m.output.live {
		t.Fatal("a wheel tick over the chat pane should leave the output live")
	}

	scrolled := chat.view()
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 5, Y: 5})
	if m.output.live {
		t.Fatal("a wheel tick over the output should scroll the output")
	}
	if chat.view() != scrolled {
		t.Fatal("a wheel tick over the output should leave the chat pane alone")
	}

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 70, Y: 5})
	if chat.view() == scrolled {
		t.Fatal("wheel down over the chat pane should scroll it forward")
	}
}
