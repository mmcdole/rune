package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

func TestTerminalStateIsDeclaredOnInitialView(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 1))
	if cmd := m.Init(); cmd != nil {
		t.Fatal("Init returned an imperative terminal-state command")
	}

	view := m.View()
	if view.Content != "Loading..." {
		t.Fatalf("initial content = %q, want Loading...", view.Content)
	}
	if !view.AltScreen {
		t.Fatal("initial view does not request the alternate screen")
	}
	if view.MouseMode != tea.MouseModeNone {
		t.Fatalf("initial mouse mode = %v, want none", view.MouseMode)
	}
}

func TestMouseModeFollowsRuntimeConfig(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 1))

	next, _ := m.Update(ui.Config{Mouse: true})
	m = next.(*model)
	view := m.View()
	if !view.AltScreen {
		t.Fatal("mouse-enabled view does not request the alternate screen")
	}
	if view.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("enabled mouse mode = %v, want cell motion", view.MouseMode)
	}

	next, _ = m.Update(ui.Config{Mouse: false})
	m = next.(*model)
	view = m.View()
	if !view.AltScreen {
		t.Fatal("mouse-disabled view does not request the alternate screen")
	}
	if view.MouseMode != tea.MouseModeNone {
		t.Fatalf("disabled mouse mode = %v, want none", view.MouseMode)
	}
}

// TestKeyboardEnhancementsFollowNumpadConfig verifies the numpad setting
// requests the kitty keyboard flags that make NumLock-on keypad digits
// distinguishable from the number row, and releases them when turned off.
func TestKeyboardEnhancementsFollowNumpadConfig(t *testing.T) {
	m := newModel(make(chan ui.UIEvent, 1))
	if ke := m.View().KeyboardEnhancements; ke.ReportAllKeysAsEscapeCodes || ke.ReportAssociatedText {
		t.Fatal("numpad-off view enables enhanced key mode")
	}

	next, _ := m.Update(ui.Config{Numpad: true})
	m = next.(*model)
	ke := m.View().KeyboardEnhancements
	if !ke.ReportAllKeysAsEscapeCodes || !ke.ReportAssociatedText {
		t.Fatalf("numpad-on view enhancements = %+v, want all keys as escape codes with associated text", ke)
	}

	next, _ = m.Update(ui.Config{Numpad: false})
	m = next.(*model)
	if ke := m.View().KeyboardEnhancements; ke.ReportAllKeysAsEscapeCodes || ke.ReportAssociatedText {
		t.Fatal("numpad-off view still enables enhanced key mode")
	}
}

// TestMouseWheelScrollsOutputWindow verifies wheel events scroll the output
// window - the reason the terminal mouse is captured at all.
func TestMouseWheelScrollsOutputWindow(t *testing.T) {
	m := newTestModel(t)
	next, _ := m.Update(ui.Config{Mouse: true})
	m = next.(*model)

	if !m.output.live {
		t.Fatal("expected output window to start at bottom")
	}
	liveBottom := m.output.saveScroll().bottomSeq

	wheelUp := tea.MouseWheelMsg{Button: tea.MouseWheelUp}
	next, _ = m.Update(wheelUp)
	m = next.(*model)

	if m.output.live {
		t.Fatal("wheel up did not scroll the output window")
	}
	if got := liveBottom - m.output.saveScroll().bottomSeq; got != wheelScrollLines {
		t.Fatalf("wheel up scrolled %d lines, want %d", got, wheelScrollLines)
	}

	// Wheel down returns toward the bottom
	wheelDown := tea.MouseWheelMsg{Button: tea.MouseWheelDown}
	next, _ = m.Update(wheelDown)
	m = next.(*model)

	if !m.output.live {
		t.Fatal("wheel down did not scroll back to bottom")
	}
}

// TestMouseNonWheelEventsIgnored verifies clicks and motion do not
// disturb the output window.
func TestMouseNonWheelEventsIgnored(t *testing.T) {
	m := newTestModel(t)
	next, _ := m.Update(ui.Config{Mouse: true})
	m = next.(*model)

	click := tea.MouseClickMsg{Button: tea.MouseLeft}
	next, _ = m.Update(click)
	m = next.(*model)

	if !m.output.live {
		t.Fatal("non-wheel mouse event moved the output window")
	}
}

func TestStartupWaitsForConfiguredBindings(t *testing.T) {
	b := NewBubbleTeaUI()
	m := b.newModel()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(setInputMsg{text: "look"})
	m.Update(textPress("x"))
	m.Update(tea.PasteMsg{Content: "y"})
	m.Update(keyPress(tea.KeyEnter))
	if m.input.value() != "look" || m.View().Content != "Loading..." {
		t.Fatal("startup accepted input or displayed an unfinished layout")
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("Ctrl+C should cancel startup")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Ctrl+C did not request exit")
	}
	b.UpdateBinds(input.Bindings{"f9": {Action: "input.submit", Enabled: true}})
	b.EnableInput()
	m.Update(<-b.msgQueue)
	m.Update(keyPress(tea.KeyF9))
	if m.input.value() != "look" {
		t.Fatal("accepted a binding before startup finished")
	}
	m.Update(<-b.msgQueue)
	if m.View().Content == "Loading..." {
		t.Fatal("loading view survived startup")
	}
	m.Update(keyPress(tea.KeyF9))
	if m.input.value() != "" {
		t.Fatal("configured binding did not submit")
	}
	for len(b.events) > 0 {
		if e, ok := (<-b.events).(ui.InputSubmittedMsg); ok {
			if e.Submission.Text != "look" {
				t.Fatalf("submitted %q", e.Submission.Text)
			}
			return
		}
	}
	t.Fatal("submission missing")
}
