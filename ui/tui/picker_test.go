package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	runetext "github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
)

// newInlinePickerModel builds a model with an inline picker open over a
// command-style item list and the input seeded with text, returning the
// event channel so tests can observe picker cancel messages.
func newInlinePickerModel(t *testing.T, dismissOnSpace bool, initial string) (*model, chan ui.UIEvent) {
	t.Helper()

	events := make(chan ui.UIEvent, 64)
	m := newModel(events)

	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(*model)

	next, _ = m.Update(ui.PickerOptions{
		Items: []ui.PickerItem{
			{Text: "/connect", Value: "/connect"},
			{Text: "/disconnect", Value: "/disconnect"},
		},
		CallbackID:     1,
		Inline:         true,
		DismissOnSpace: dismissOnSpace,
	})
	m = next.(*model)

	next, _ = m.Update(setInputMsg{text: initial})
	m = next.(*model)

	if m.input.mode() != modePickerInline {
		t.Fatalf("expected inline picker mode after setup, got %v", m.input.mode())
	}
	drainPickerCancels(events) // discard setup noise
	return m, events
}

// drainPickerCancels empties the event channel and returns any
// picker cancellation messages (Accepted == false) it contained.
func drainPickerCancels(events chan ui.UIEvent) []ui.PickerSelectMsg {
	var cancels []ui.PickerSelectMsg
	for {
		select {
		case ev := <-events:
			if sel, ok := ev.(ui.PickerSelectMsg); ok && !sel.Accepted {
				cancels = append(cancels, sel)
			}
		default:
			return cancels
		}
	}
}

// TestInlinePickerDismissesOnSpace verifies that a dismiss_on_space picker
// resets its mode and cancels its callback when an argument separator is typed.
func TestInlinePickerDismissesOnSpace(t *testing.T) {
	m, events := newInlinePickerModel(t, true, "/connect")

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = next.(*model)

	if m.input.mode() != modeNormal {
		t.Fatalf("expected picker to dismiss on space, mode = %v", m.input.mode())
	}
	cancels := drainPickerCancels(events)
	if len(cancels) != 1 || cancels[0].CallbackID != 1 {
		t.Fatalf("expected one cancel for cb1, got %v", cancels)
	}
	if got := m.input.value(); got != "/connect " {
		t.Fatalf("expected input to keep the typed space, got %q", got)
	}
}

// TestInlinePickerWithoutDismissOnSpaceKeepsFiltering verifies the
// space behavior is opt-in: a plain inline picker stays open.
func TestInlinePickerWithoutDismissOnSpaceKeepsFiltering(t *testing.T) {
	m, events := newInlinePickerModel(t, false, "/connect")

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = next.(*model)

	if m.input.mode() != modePickerInline {
		t.Fatalf("expected picker to stay open, mode = %v", m.input.mode())
	}
	if cancels := drainPickerCancels(events); len(cancels) != 0 {
		t.Fatalf("expected no cancel, got %v", cancels)
	}
}

// TestInlinePickerNormalTypingKeepsFiltering verifies ordinary
// characters do not close the picker.
func TestInlinePickerNormalTypingKeepsFiltering(t *testing.T) {
	m, events := newInlinePickerModel(t, true, "/con")

	next, _ := m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = next.(*model)

	if m.input.mode() != modePickerInline {
		t.Fatalf("expected picker to stay open, mode = %v", m.input.mode())
	}
	if cancels := drainPickerCancels(events); len(cancels) != 0 {
		t.Fatalf("expected no cancel, got %v", cancels)
	}
}

// TestInlinePickerClosesCleanlyOnEmptiedInput verifies that emptying the input
// closes the picker, resets its mode, and cancels its Lua callback.
func TestInlinePickerClosesCleanlyOnEmptiedInput(t *testing.T) {
	m, events := newInlinePickerModel(t, true, "/")

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = next.(*model)

	if m.input.value() != "" {
		t.Fatalf("expected empty input after backspace, got %q", m.input.value())
	}
	if m.input.mode() != modeNormal {
		t.Fatalf("expected mode reset after input emptied, mode = %v", m.input.mode())
	}
	cancels := drainPickerCancels(events)
	if len(cancels) != 1 || cancels[0].CallbackID != 1 {
		t.Fatalf("expected one cancel for cb1, got %v", cancels)
	}
}

// TestInlinePickerDismissesOnLuaEditWithSpace verifies Lua-driven input
// edits (rune.input.set) honor dismiss_on_space too.
func TestInlinePickerDismissesOnLuaEditWithSpace(t *testing.T) {
	m, events := newInlinePickerModel(t, true, "/connect")

	next, _ := m.Update(setInputMsg{text: "/connect vikingmud.org 2001"})
	m = next.(*model)

	if m.input.mode() != modeNormal {
		t.Fatalf("expected picker to dismiss, mode = %v", m.input.mode())
	}
	cancels := drainPickerCancels(events)
	if len(cancels) != 1 || cancels[0].CallbackID != 1 {
		t.Fatalf("expected one cancel for cb1, got %v", cancels)
	}
}

func newTestPicker(maxVisible int, texts ...string) *picker {
	p := newPicker(maxVisible, defaultStyles())
	items := make([]ui.PickerItem, len(texts))
	for i, txt := range texts {
		items[i] = ui.PickerItem{Text: txt, Value: txt}
	}
	p.setItems(items, false)
	return p
}

// Measure and allocate inputField within the supplied limit before rendering.
func pickerInput(p *picker, width, limit int) *inputField {
	in := newTestInput(width)
	in.picker = p
	in.overlay = overlayPickerModal
	in.setSize(width, in.measureHeight(width, limit))
	return in
}

func TestPickerFilterNarrowsMatches(t *testing.T) {
	p := newTestPicker(10, "apple", "banana", "cherry")

	p.filter("ban")
	sel, ok := p.selectedItem()
	if !ok || sel.Text != "banana" {
		t.Fatalf("selectedItem = %v (%v), want banana", sel, ok)
	}
	view := runetext.StripANSI(pickerInput(p, 60, ui.MaxLayoutCells).view())
	if strings.Contains(view, "apple") || strings.Contains(view, "cherry") {
		t.Errorf("filtered view should only show matches, got %q", view)
	}

	// Clearing the query restores every item.
	p.filter("")
	view = runetext.StripANSI(pickerInput(p, 60, ui.MaxLayoutCells).view())
	for _, want := range []string{"apple", "banana", "cherry"} {
		if !strings.Contains(view, want) {
			t.Errorf("unfiltered view missing %q", want)
		}
	}
}

func TestPickerNoMatchesShowsEmptyText(t *testing.T) {
	p := newTestPicker(10, "apple", "banana")

	p.filter("zzz")
	if _, ok := p.selectedItem(); ok {
		t.Error("selectedItem should report no item when nothing matches")
	}
	if view := runetext.StripANSI(pickerInput(p, 60, ui.MaxLayoutCells).view()); !strings.Contains(view, "No matches") {
		t.Errorf("empty view should show placeholder, got %q", view)
	}
}

func TestPickerSelectionWrapsBothWays(t *testing.T) {
	p := newTestPicker(10, "one", "two", "three")

	p.selectUp() // from 0 wraps to the end
	if sel, _ := p.selectedItem(); sel.Text != "three" {
		t.Errorf("selectUp from top = %q, want three", sel.Text)
	}
	p.selectDown() // from the end wraps back to 0
	if sel, _ := p.selectedItem(); sel.Text != "one" {
		t.Errorf("selectDown from bottom = %q, want one", sel.Text)
	}
}

func TestPickerScrollWindowFollowsSelection(t *testing.T) {
	var texts []string
	for i := 1; i <= 8; i++ {
		texts = append(texts, fmt.Sprintf("item%02d", i))
	}
	p := newTestPicker(3, texts...)

	for i := 0; i < 5; i++ {
		p.selectDown()
	}
	// Selection is item06; the 3-row window must have scrolled to it.
	view := runetext.StripANSI(pickerInput(p, 60, ui.MaxLayoutCells).view())
	if !strings.Contains(view, "item06") {
		t.Errorf("window should follow the selection, got %q", view)
	}
	if strings.Contains(view, "item01") {
		t.Errorf("scrolled-past items should leave the window, got %q", view)
	}
	if !strings.Contains(view, "> ") {
		t.Errorf("selected row should be marked, got %q", view)
	}
}

func TestPickerFilterClampsSelection(t *testing.T) {
	p := newTestPicker(10, "alpha", "beta", "gamma")
	p.selectDown()
	p.selectDown() // on gamma

	p.filter("alp") // one match; old index 2 is out of range
	sel, ok := p.selectedItem()
	if !ok || sel.Text != "alpha" {
		t.Fatalf("selectedItem after narrowing = %v (%v), want alpha", sel, ok)
	}
}

func TestPickerInputMeasuredHeight(t *testing.T) {
	p := newTestPicker(5, "a", "b", "c")
	// 3 results + query field + one internal separator.
	if got := pickerInput(p, 60, ui.MaxLayoutCells).measureHeight(60, 100); got != 5 {
		t.Errorf("input height = %d, want 5", got)
	}

	p.filter("zzz") // empty: placeholder row + query field and separators
	if got := pickerInput(p, 60, ui.MaxLayoutCells).measureHeight(60, 100); got != 3 {
		t.Errorf("empty input height = %d, want 3", got)
	}

	p.setHeader("Pick: ")
	p.filter("")
	// A label shares the existing query field row; it adds no height.
	if got := pickerInput(p, 60, ui.MaxLayoutCells).measureHeight(60, 100); got != 5 {
		t.Errorf("labeled input height = %d, want 5", got)
	}
}

func TestPickerRendersUntrustedTextAsOneSafeRow(t *testing.T) {
	raw := "a\n\x1b]x\a\tz"
	p := newPicker(5, defaultStyles())
	p.setHeader("History\n")
	p.setItems([]ui.PickerItem{{Text: raw, Description: "desc\x00\u202e", Value: raw}}, false)
	p.filter("\n\x1b")

	in := pickerInput(p, 32, ui.MaxLayoutCells)
	view := in.view()
	plain := runetext.StripANSI(view)
	if strings.Contains(view, "\x1b]52") || strings.ContainsRune(view, '\a') || strings.ContainsRune(view, '\t') {
		t.Fatalf("picker emitted terminal-active item/query text: %q", view)
	}
	for _, want := range []string{"␊", "␛", "␇", "␉", "␀", "\ufffd"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("safe picker view missing %q: %q", want, plain)
		}
	}
	if rows, want := len(strings.Split(view, "\n")), in.measureHeight(32, 100); rows != want {
		t.Fatalf("rendered rows = %d, measured height = %d: %q", rows, want, plain)
	}
	for n, row := range strings.Split(view, "\n") {
		if width := ansi.StringWidth(row); width > 32 {
			t.Fatalf("row %d width = %d, exceeds input width 32: %q", n, width, row)
		}
	}
	selected, ok := p.selectedItem()
	if !ok || selected.Value != raw {
		t.Fatalf("selected value = %q (%v), want exact raw value", selected.Value, ok)
	}
}

func TestPickerMatchDescAndQueryEditing(t *testing.T) {
	items := []ui.PickerItem{
		{Text: "north", Description: "travel toward mountains", Value: "n"},
		{Text: "south", Description: "return to town", Value: "s"},
	}

	in := newTestInput(60)
	in.showPicker(ui.PickerOptions{Items: items, MatchDesc: false})
	in.picker.typeText("mount")
	if _, ok := in.picker.selectedItem(); ok {
		t.Fatal("picker matched description when MatchDesc was false")
	}

	in.showPicker(ui.PickerOptions{Items: items, MatchDesc: true})
	in.picker.typeText("moun")
	in.picker.typeText("tÉ")
	in.picker.backspace()
	if got := in.picker.query; got != "mount" {
		t.Fatalf("picker query after typeText/backspace = %q, want %q", got, "mount")
	}
	sel, ok := in.picker.selectedItem()
	if !ok || sel.Value != "n" {
		t.Fatalf("picker selection with MatchDesc = %+v (%v), want north", sel, ok)
	}
}
