package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/ui"
)

// TestFirstChangeRendersImmediately verifies the idle->hot transition: a
// change arriving while unthrottled is on screen right away (not parked
// until a tick) and starts a throttle window for what follows.
func TestFirstChangeRendersImmediately(t *testing.T) {
	m := newThrottledModel(t)
	before := m.renders

	_, cmd := m.Update(printLineMsg("hello"))
	if m.renders != before+1 || !strings.Contains(m.View().Content, "hello") {
		t.Fatal("first line was not rendered immediately")
	}
	if cmd == nil || !m.throttled {
		t.Fatal("first change did not start a throttle window")
	}
}

func TestInputReadyRendersPendingStartupChangesOnce(t *testing.T) {
	m := newThrottledModel(t)
	m.loading = make(chan struct{})
	m.Update(printLineMsg("first line"))
	m.Update(printLineMsg("last startup line"))
	before := m.renders

	if _, cmd := m.Update(inputReadyMsg{}); cmd != nil {
		t.Fatal("startup scheduled a second tick")
	}
	if !strings.Contains(m.View().Content, "last startup line") {
		t.Fatal("first visible frame omitted pending output")
	}
	m.Update(renderTick{})
	if m.renders != before+1 {
		t.Fatalf("startup rendered %d times, want once", m.renders-before)
	}
}

// TestKeyPressRendersInsideThrottleWindow: typing is drawn at once even while
// a server flood keeps the throttle window open, and the window stays open,
// so output that follows still waits for the tick.
func TestKeyPressRendersInsideThrottleWindow(t *testing.T) {
	m := newThrottledModel(t)
	m.Update(printLineMsg("first-visible"))
	m.Update(printLineMsg("server-line"))
	rendered := m.renders

	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"}); cmd != nil {
		t.Fatal("key press scheduled a second tick inside the window")
	}
	if m.renders != rendered+1 || m.dirty || !m.throttled {
		t.Fatalf("key press: renders=%d dirty=%v throttled=%v", m.renders-rendered, m.dirty, m.throttled)
	}
	if got := m.View().Content; !strings.Contains(got, "server-line") {
		t.Fatal("key press render did not include pending output")
	}

	m.Update(printLineMsg("after-key"))
	if m.renders != rendered+1 || strings.Contains(m.View().Content, "after-key") {
		t.Fatal("output after a key press bypassed the throttle")
	}
	m.Update(renderTick{})
	if !strings.Contains(m.View().Content, "after-key") {
		t.Fatal("tick did not render output that waited")
	}
}

// TestThrottledChangesRenderOnce verifies every message type is throttled
// by the same rule: state applies at once, the screen waits for the tick.
func TestThrottledChangesRenderOnce(t *testing.T) {
	m := newThrottledModel(t)
	m.Update(printLineMsg("first-visible"))
	first := m.View().Content
	rendered := m.renders

	for _, msg := range []tea.Msg{
		printLineMsg("server-line"),
		printLineMsg("echo-line"),
		setPromptMsg("prompt-text"),
		commitPromptMsg("committed-prompt"),
		setInputMsg{text: "typed-draft"},
		paneWriteMsg{name: "unplaced", text: "pane-row"},
		updateBarsMsg{},
	} {
		if _, cmd := m.Update(msg); cmd != nil {
			t.Fatalf("%T scheduled a second tick while throttled", msg)
		}
		if got := m.View().Content; got != first {
			t.Fatalf("%T changed the screen while throttled", msg)
		}
	}
	if m.renders != rendered {
		t.Fatalf("rendered %d times inside one interval", m.renders-rendered)
	}
	wantScrollback(t, m, "first-visible", "server-line", "echo-line", "committed-prompt")

	_, cmd := m.Update(renderTick{})
	if m.renders != rendered+1 {
		t.Fatalf("tick rendered %d times, want 1", m.renders-rendered)
	}
	if cmd == nil {
		t.Fatal("tick with pending changes did not re-arm")
	}
	got := m.View().Content
	for _, want := range []string{"server-line", "echo-line", "committed-prompt", "typed-draft"} {
		if !strings.Contains(got, want) {
			t.Fatalf("tick did not show %q", want)
		}
	}
}

// TestTickChainStopsWhenIdle verifies that a tick finding pending changes
// re-arms once, while the first tick with nothing pending ends the
// chain. An idle client must have no standing timer.
func TestTickChainStopsWhenIdle(t *testing.T) {
	m := newThrottledModel(t)
	m.Update(printLineMsg("line 1"))
	m.Update(printLineMsg("line 2"))

	if _, cmd := m.Update(renderTick{}); cmd == nil {
		t.Fatal("tick with pending changes did not re-arm")
	}
	rendered := m.renders
	if _, cmd := m.Update(renderTick{}); cmd != nil {
		t.Fatal("tick with nothing pending did not stop the chain")
	}
	if m.throttled || m.renders != rendered {
		t.Fatal("idle tick left the throttle on or rendered again")
	}
}

// TestThrottleNeverShowsStaleGeometry verifies a change that was never rendered
// survives messages that arrive inside the same interval, including a resize
// and a clear.
func TestThrottleNeverShowsStaleGeometry(t *testing.T) {
	m := newThrottledModel(t)
	m.Update(printLineMsg("first-visible"))
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	m.Update(printLineMsg("after-resize"))
	m.Update(renderTick{})
	assertExactBlock(t, m.View().Content, 40, 12)

	m.Update(paneClearMsg{name: ui.OutputPaneName})
	m.Update(renderTick{})
	if strings.Contains(m.View().Content, "first-visible") {
		t.Fatal("clear left dirty rows on screen")
	}
}

// TestScrollStateReportsOnlyChangesOncePerInterval pins the Session-facing
// contract: each report costs a Lua bar render, so an unchanged value posts
// nothing and a value changing on every line posts once per interval.
func TestScrollStateReportsOnlyChangesOncePerInterval(t *testing.T) {
	events := make(chan ui.UIEvent, 4096)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	for range 100 {
		m.Update(printLineMsg("history"))
	}
	m.Update(renderTick{})
	m.Update(renderTick{})
	if got := drainScrollReports(events); len(got) != 0 {
		t.Fatalf("live output posted unchanged scroll state: %v", got)
	}

	m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollUp, lines: 5})
	if got := drainScrollReports(events); len(got) != 1 || !got[0].Scrolled {
		t.Fatalf("scrolling from idle reported %v, want one scrolled report", got)
	}
	for range 50 {
		m.Update(printLineMsg("flood"))
	}
	if got := drainScrollReports(events); len(got) != 0 {
		t.Fatalf("lines posted %d scroll reports while throttled, want 0", len(got))
	}
	m.Update(renderTick{})
	if got := drainScrollReports(events); len(got) != 1 || got[0].NewLines != 50 {
		t.Fatalf("tick reported %v, want one report of 50 new lines", got)
	}
}

// TestScrollStateRetriesAfterFullQueue verifies a report the Session queue
// rejected is not lost: the tick chain stays alive until it is accepted.
func TestScrollStateRetriesAfterFullQueue(t *testing.T) {
	events := make(chan ui.UIEvent, 1)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24}) // fills the queue
	m.events.outputSize = m.outputSize()               // already reported
	for range 100 {
		m.Update(printLineMsg("history"))
	}
	m.Update(renderTick{})
	m.Update(renderTick{})

	m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollUp, lines: 5})
	rendered := m.renders
	for range 3 {
		if _, cmd := m.Update(renderTick{}); cmd == nil {
			t.Fatal("tick chain ended with scroll state still unreported")
		}
		if m.dirty || m.renders != rendered {
			t.Fatal("rejected scroll report dirtied or redrew the screen")
		}
	}
	<-events
	if _, cmd := m.Update(renderTick{}); cmd != nil || m.throttled {
		t.Fatal("accepted retry did not stop the tick chain")
	}
	if got := drainScrollReports(events); len(got) != 1 || !got[0].Scrolled {
		t.Fatalf("retry reported %v, want one scrolled report", got)
	}
	if m.renders != rendered {
		t.Fatal("accepted scroll report redrew the screen")
	}
}

func TestScrollReportRetryWaitsForPendingFrame(t *testing.T) {
	m := newThrottledModel(t)
	m.Update(printLineMsg(strings.Repeat("history\n", 100)))
	m.Update(renderTick{})
	m.Update(renderTick{})
	events := make(chan ui.UIEvent, 1)
	events <- ui.WindowSizeChangedMsg{Width: 80, Height: 24}
	m.events.out = events
	m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollUp, lines: 5})
	rendered, screen := m.renders, m.screen
	m.Update(printLineMsg("arrived while report was rejected"))
	<-events
	m.Update(struct{}{})
	if len(events) != 0 || m.renders != rendered || m.View().Content != screen {
		t.Fatal("pending frame or report escaped the throttle")
	}
	m.Update(renderTick{})
	if m.renders != rendered+1 || m.dirty {
		t.Fatal("pending changes were not rendered at the tick")
	}
	if got := drainScrollReports(events); len(got) != 1 || !got[0].Scrolled || got[0].NewLines != 1 {
		t.Fatalf("frame reported %v, want the updated scroll state", got)
	}
}

func TestZeroIntervalRendersDuringUpdate(t *testing.T) {
	m := newBareModel(t)
	rendered := m.renders
	if _, cmd := m.Update(printLineMsg("one")); cmd != nil {
		t.Fatal("zero render interval scheduled a tick")
	}
	m.Update(printLineMsg("two"))
	if m.renders != rendered+2 || m.dirty || !strings.Contains(m.screen, "one") || !strings.Contains(m.screen, "two") {
		t.Fatal("zero interval did not render changes during Update")
	}
}

func TestViewOnlyReturnsPreparedScreen(t *testing.T) {
	for _, throttled := range []bool{false, true} {
		t.Run(fmt.Sprint(throttled), func(t *testing.T) {
			events := make(chan ui.UIEvent, 16)
			m := newModel(events)
			if throttled {
				m.renderInterval = defaultRenderInterval
			}
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m.Update(printLineMsg("one"))
			rendered, screen, dirty, queued := m.renders, m.screen, m.dirty, len(events)
			for range 3 {
				if got := m.View().Content; got != screen {
					t.Fatal("View did not return the prepared screen")
				}
			}
			if m.renders != rendered || m.dirty != dirty || len(events) != queued {
				t.Fatal("View rendered or posted an event")
			}
		})
	}
}

func TestZeroIntervalRetriesScrollReportOnNextUpdate(t *testing.T) {
	events := make(chan ui.UIEvent, 1)
	m := newModel(events)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24}) // fills the queue
	m.events.outputSize = m.outputSize()               // already reported
	m.Update(printLineMsg(strings.Repeat("history\n", 100)))
	if _, cmd := m.Update(paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollUp, lines: 5}); cmd != nil || m.throttled || m.dirty {
		t.Fatal("rejected report scheduled a timer or dirtied the screen")
	}
	rendered := m.renders
	<-events
	m.View()
	if len(events) != 0 {
		t.Fatal("View retried the scroll report")
	}
	if _, cmd := m.Update(struct{}{}); cmd != nil || m.renders != rendered {
		t.Fatal("report retry scheduled a timer or redrew the screen")
	}
	if got := drainScrollReports(events); len(got) != 1 || !got[0].Scrolled {
		t.Fatalf("next Update reported %v, want one scrolled report", got)
	}
}

func TestInputLabelsRefreshWithoutLayout(t *testing.T) {
	for _, width := range []int{120, 40, 20, 3} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), width, 12)
			m.input.openDraftEditor("first\nsecond", 0)
			// Place input away from the origin and between shared borders.
			// Its fixed height keeps geometry unchanged throughout the edits.
			setLayout(m, containedInputLayout(ui.PaneBorderFull, ui.Cells(5), 0))
			m.render()

			for _, step := range []struct {
				name   string
				change func()
				want   string
				absent string
			}{
				{"mode", func() { m.input.setSubmissionMode(input.ModeCommand) }, "COMMAND", "VERBATIM"},
				{"discard", func() { m.input.discardPending = true }, "Esc again to discard", "Esc×2 discard"},
				{"continue", func() { m.input.discardPending = false }, "Esc×2 discard", "Esc again to discard"},
				{"line_count", func() { m.input.setValue("first\nsecond\nthird") }, "3 lines", "2 lines"},
				{"remove_hints", func() { m.input.setBindings(nil) }, "COMMAND", "Enter run"},
				{"remove_labels", m.input.reset, "", "COMMAND"},
			} {
				t.Run(step.name, func(t *testing.T) {
					step.change()
					// Repaint directly: no dispatch, layout, sizing, or canvas clear.
					m.render()
					got := m.screen
					assertExactBlock(t, got, width, 12)
					if width == 120 {
						plain := ansi.Strip(got)
						if !strings.Contains(plain, step.want) || strings.Contains(plain, step.absent) {
							t.Fatalf("want %q without %q:\n%s", step.want, step.absent, plain)
						}
					}
					// Reusing the plan and canvas must match a fresh layout/render,
					// including colors, erased label tails, and shared junctions.
					m.applyLayout()
					m.render()
					if got != m.screen {
						t.Fatalf("reused layout left stale or misplaced labels\nreused:\n%s\nfresh:\n%s", got, m.screen)
					}
				})
			}
		})
	}
}

func TestInputLabelsTakePrecedenceOverPaneTitleOnSharedBorder(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 14)
	m.input.openDraftEditor("first\nsecond", 0)
	title := "Output Pane Title That Would Cover Input Hints"
	setLayout(m, ui.LayoutNode{
		Type: ui.LayoutTypeColumn,
		Children: []ui.LayoutNode{
			{Type: ui.LayoutTypeInput, Size: ui.Cells(5)},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderFull, Title: &title},
		},
	})
	m.render()

	inputLeaf := findLeaf(t, m.layoutPlan, "", ui.LayoutTypeInput)
	outputLeaf := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, ui.OutputPaneName)
	sharedY := outputLeaf.outer.Min.Y
	if inputLeaf.outer.Max.Y-1 != sharedY {
		t.Fatalf("expected input bottom border and pane top border to share a row: input=%v output=%v",
			inputLeaf.outer, outputLeaf.outer)
	}

	rows := strings.Split(ansi.Strip(m.screen), "\n")
	sharedRow := rows[sharedY]
	if !strings.Contains(sharedRow, "Enter send") || strings.Contains(sharedRow, "Output Pane Title") {
		t.Fatalf("pane title overwrote input key hints on shared border %d: %q", sharedY, sharedRow)
	}
}

func TestLayoutChangeErasesUncoveredCells(t *testing.T) {
	m := renderFixture(80, 24, false)
	output := ui.LayoutNode{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Border: ui.PaneBorderNone, Size: ui.Cells(3)}
	chat := ui.LayoutNode{Type: ui.LayoutTypePane, Name: "chat", Border: ui.PaneBorderNone, Size: ui.Cells(10)}
	inputNode := ui.LayoutNode{Type: ui.LayoutTypeInput, Size: ui.Cells(3)}
	m.layout.Root = ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{output, chat, inputNode}}
	m.pane("chat").write(strings.Repeat("GAP-MARKER\n", 8))
	m.applyLayout()
	m.render()
	if !strings.Contains(m.View().Content, "GAP-MARKER") {
		t.Fatal("setup missing marker")
	}
	m.layout.Root.Children = []ui.LayoutNode{output, inputNode}
	m.applyLayout()
	// Preparing borders must not consume the pending canvas clear.
	m.resolveBorderCells(&m.layoutPlan.borders)
	m.render()
	if strings.Contains(m.View().Content, "GAP-MARKER") {
		t.Fatal("removed pane remains in uncovered cells")
	}
}

func TestAppearanceChangesReuseLayout(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 24)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(4)},
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	m.Update(setInputMsg{text: "unchanged\nmultiline draft"})
	for _, msg := range []tea.Msg{
		printLineMsg("server text"), printLineMsg("local echo"),
		setPromptMsg("HP>"), commitPromptMsg("HP>"),
		paneWriteMsg{name: "chat", text: "chat message"},
		paneReplaceMsg{name: "chat", text: "replacement"},
		paneClearMsg{name: "chat"},
		printLineMsg(strings.Repeat("history\n", 40)),
		paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollUp, lines: 5},
		paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollDown, lines: 2},
		paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToTop},
		paneScrollMsg{name: ui.OutputPaneName, op: ui.PaneScrollToBottom},
		tea.MouseWheelMsg{Button: tea.MouseWheelUp},
		tea.MouseWheelMsg{Button: tea.MouseWheelDown},
		input.Bindings{},
		ui.Config{Mouse: true, Numpad: true},
		renderTick{},
	} {
		before := m.layouts
		m.Update(msg)
		view := m.View()
		if m.layouts != before {
			t.Fatalf("%T resized unchanged widgets %d times", msg, m.layouts-before)
		}
		// Reusing geometry must paint exactly the same screen as a fresh
		// layout, including changed labels and erased pane content.
		m.applyLayout()
		m.render()
		if view.Content != m.screen {
			t.Fatalf("%T reused layout produced a stale or misplaced view", msg)
		}
		if _, ok := msg.(ui.Config); ok && (view.MouseMode != tea.MouseModeCellMotion || !view.KeyboardEnhancements.ReportAllKeysAsEscapeCodes) {
			t.Fatal("config update did not apply terminal options")
		}
	}
}

func TestContentSizedPaneGrowsAndShrinks(t *testing.T) {
	for _, nested := range []bool{false, true} {
		t.Run(map[bool]string{false: "pane", true: "container"}[nested], func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 24)
			auto := ui.LayoutNode{Type: ui.LayoutTypePane, Name: "chat", Size: ui.AutoSize()}
			if nested {
				auto.Size = ui.Fraction(1)
				auto = ui.LayoutNode{Type: ui.LayoutTypeColumn, Size: ui.AutoSize(), Children: []ui.LayoutNode{auto}}
			}
			setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
				auto,
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
				{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
			}})
			before := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat").outer.Dy()
			m.Update(paneWriteMsg{name: "chat", text: "one\ntwo\nthree"})
			after := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat").outer.Dy()
			if after <= before {
				t.Fatalf("auto-sized content did not grow: before=%d after=%d", before, after)
			}
			m.Update(paneReplaceMsg{name: "chat", text: "replacement"})
			replaced := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat").outer.Dy()
			if replaced >= after || !strings.Contains(m.View().Content, "replacement") {
				t.Fatalf("replacement did not shrink and repaint the pane: height=%d, previous=%d", replaced, after)
			}
			m.Update(paneClearMsg{name: "chat"})
			cleared := findLeaf(t, m.layoutPlan, ui.LayoutTypePane, "chat").outer.Dy()
			if cleared != before || strings.Contains(m.View().Content, "replacement") {
				t.Fatalf("clear did not restore the empty pane: height=%d, want=%d", cleared, before)
			}
		})
	}
}

func TestUnchangedMessagesDoNotScheduleRender(t *testing.T) {
	m := newThrottledModel(t)
	m.Update(setPromptMsg("HP>"))
	m.Update(updateBarsMsg{"status": {Left: "ready"}})
	m.Update(renderTick{})
	m.Update(renderTick{})
	before := m.renders
	for _, msg := range []tea.Msg{
		setPromptMsg("HP>"), updateBarsMsg{"status": {Left: "ready"}},
		tea.MouseClickMsg{Button: tea.MouseLeft}, renderTick{},
	} {
		if _, cmd := m.Update(msg); cmd != nil {
			t.Fatalf("%T scheduled a render for unchanged pixels", msg)
		}
		m.View()
	}
	if m.renders != before {
		t.Fatal("unchanged pixels were rerendered")
	}
}

func TestLayoutChangeErasesRemovedPane(t *testing.T) {
	m := renderFixture(80, 24, true)
	m.Update(paneReplaceMsg{name: "chat", text: "REMOVED-PANE"})
	if !strings.Contains(m.View().Content, "REMOVED-PANE") {
		t.Fatal("setup did not render the pane")
	}
	m.Update(normalized(ui.DefaultLayoutTree()))
	if strings.Contains(m.View().Content, "REMOVED-PANE") {
		t.Fatal("removed pane left pixels on the reused canvas")
	}
}

func TestOnlyAutoPaneContentRequestsLayout(t *testing.T) {
	for _, nested := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			msg  tea.Msg
			want bool
		}{
			{"output", printLineMsg("server text"), false},
			{"echo", printLineMsg("local echo"), false},
			{"prompt", setPromptMsg("HP>"), false},
			{"commit", commitPromptMsg("HP>"), false},
			{"auto", paneWriteMsg{name: "chat", text: "one\ntwo\nthree"}, true},
			{"replace_auto", paneReplaceMsg{name: "chat", text: "replacement"}, true},
			{"clear_empty_auto", paneClearMsg{name: "chat"}, false},
			{"hidden", paneWriteMsg{name: "hidden", text: "one\ntwo"}, false},
			{"replace_hidden", paneReplaceMsg{name: "hidden", text: "replacement"}, false},
			{"clear_hidden", paneClearMsg{name: "hidden"}, false},
		} {
			t.Run(fmt.Sprintf("%s/nested=%t", tc.name, nested), func(t *testing.T) {
				m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 80, 24)
				auto := ui.LayoutNode{Type: ui.LayoutTypePane, Name: "chat", Size: ui.AutoSize()}
				if nested {
					auto.Size = ui.Fraction(1)
					auto = ui.LayoutNode{Type: ui.LayoutTypeColumn, Size: ui.AutoSize(), Children: []ui.LayoutNode{auto}}
				}
				setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
					{Type: ui.LayoutTypePane, Name: "fixed", Size: ui.Cells(3)},
					auto, {Type: ui.LayoutTypePane, Name: ui.OutputPaneName}, {Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
				}})
				before := m.layouts
				m.Update(tc.msg)
				if got := m.layouts > before; got != tc.want {
					t.Fatalf("layout applied = %t, want %t", got, tc.want)
				}
			})
		}
	}
}

func TestInputNavigationReusesLayout(t *testing.T) {
	for _, mode := range []string{"normal", "draft", "picker", "search"} {
		t.Run(mode, func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 40, 16)
			setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
				{Type: ui.LayoutTypePane, Name: "probe", Size: ui.Cells(3)},
				{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
				{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
			}})
			m.Update(printLineMsg("north one\nnorth two\nnorth three"))
			switch mode {
			case "normal":
				m.Update(setInputMsg{text: "look north"})
			case "draft":
				m.Update(setInputMsg{text: strings.Repeat("one two three\n", 20)})
			case "picker":
				m.Update(ui.PickerOptions{Items: pickerTestItems})
			case "search":
				m.Update(ui.SearchOptions{Query: "north"})
			}
			for _, key := range []rune{tea.KeyLeft, tea.KeyRight, tea.KeyUp, tea.KeyDown, tea.KeyF12} {
				before := m.layouts
				m.Update(keyPress(key))
				if m.layouts != before {
					t.Fatalf("%v rebuilt layout", key)
				}
				view := m.View().Content
				m.applyLayout()
				m.render()
				if view != m.View().Content {
					t.Fatalf("%v differed from a fresh layout", key)
				}
			}
		})
	}
}

func TestInputTransitionsMatchFreshLayout(t *testing.T) {
	for _, size := range [][2]int{{40, 16}, {20, 3}, {1, 1}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), size[0], size[1])
			fresh := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), size[0], size[1])
			// The second model reapplies layout after every message, including
			// cursor movement, to preserve the old navigation and scroll behavior.
			messages := []tea.Msg{
				printLineMsg("north one\nsouth two\nnorth three"),
				setInputMsg{text: "look"}, textPress("!"), tea.PasteMsg{Content: " north"},
				ctrlPress('j'), textPress("界"),
				setInputMsg{text: strings.Repeat("numbered draft line\n", 20)},
				ctrlPress(tea.KeyHome), keyPress(tea.KeyDown), keyPress(tea.KeyDown),
				ctrlPress(tea.KeyEnd), keyPress(tea.KeyUp), keyPress(tea.KeyUp),
				setInputCursorMsg{pos: 0}, keyPress(tea.KeyDown), keyPress(tea.KeyUp),
				keyPress(tea.KeyBackspace), keyPress(tea.KeyEsc), keyPress(tea.KeyEsc),
				ui.PickerOptions{Items: pickerTestItems}, textPress("disconnect"),
				keyPress(tea.KeyBackspace), keyPress(tea.KeyEsc),
				ui.SearchOptions{Query: "north"}, keyPress(tea.KeyUp),
				textPress(" missing"), keyPress(tea.KeyEsc),
			}
			for _, msg := range messages {
				m.Update(msg)
				fresh.Update(msg)
				fresh.applyLayout()
				fresh.input.search.applyPosition(fresh.input.mode == modeSearch)
				fresh.render()
				if m.View().Content != fresh.View().Content {
					t.Fatalf("%T (%v) differed from a fresh layout", msg, msg)
				}
			}
		})
	}
}

func TestBarTextReusesLayoutAndVisibilityResizes(t *testing.T) {
	m := resizeModel(t, newModel(make(chan ui.UIEvent, 100)), 40, 16)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: "probe", Size: ui.Cells(3)},
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName},
		{Type: ui.LayoutTypeBar, Name: "status", Size: ui.AutoSize()},
		{Type: ui.LayoutTypeInput, Size: ui.AutoSize()},
	}})
	for _, tc := range []struct {
		content updateBarsMsg
		layout  bool
	}{
		{updateBarsMsg{"status": {Left: "ready"}}, true},
		{updateBarsMsg{"status": {Center: "busy"}}, false},
		{updateBarsMsg{"status": {Right: "界"}}, false},
		{updateBarsMsg{"status": {Left: "\x1b[31m"}}, true},
		{updateBarsMsg{"status": {}}, false},
		{updateBarsMsg{}, false},
		{updateBarsMsg{"status": {Left: "back"}}, true},
		{updateBarsMsg{}, true},
	} {
		before := m.layouts
		m.Update(tc.content)
		if got := m.layouts > before; got != tc.layout {
			t.Fatalf("%v: layout = %t, want %t", tc.content, got, tc.layout)
		}
		view := m.View().Content
		m.applyLayout()
		m.render()
		if view != m.View().Content {
			t.Fatalf("%v differed from a fresh layout", tc.content)
		}
	}
}

// drainScrollReports empties the event queue and returns its scroll reports.
func drainScrollReports(events chan ui.UIEvent) (reports []ui.ScrollStateChangedMsg) {
	for {
		select {
		case event := <-events:
			if report, ok := event.(ui.ScrollStateChangedMsg); ok {
				reports = append(reports, report)
			}
		default:
			return reports
		}
	}
}

func TestWindowAndSearchRetryAtRenderTick(t *testing.T) {
	events := make(chan ui.UIEvent, 1)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.Update(ui.SearchOptions{})
	m.events.outputSize = m.outputSize() // already reported
	if len(events) != 1 {
		t.Fatal("missing initial resize")
	}
	<-events
	for range 100 {
		m.Update(printLineMsg("output"))
	}
	if len(events) != 0 {
		t.Fatal("unrelated output retried a pending report before the tick")
	}
	_, cmd := m.Update(renderTick{})
	if cmd == nil || len(events) != 1 {
		t.Fatal("lost retry")
	}
	if got := <-events; got != (ui.WindowSizeChangedMsg{Width: 100, Height: 24}) {
		t.Fatal(got)
	}
	before := m.renders
	_, cmd = m.Update(renderTick{})
	if len(events) != 1 || <-events != ui.SearchStateChangedMsg(true) {
		t.Fatal("missing search")
	}
	if cmd != nil || m.renders != before || m.output.scrollback.len() != 100 {
		t.Fatal("unexpected tick, redraw or warning")
	}
}

func TestSearchRetryUsesLatestMode(t *testing.T) {
	events := make(chan ui.UIEvent, 1)
	m := newModel(events)
	m.renderInterval = defaultRenderInterval
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(ui.SearchOptions{})
	m.Update(keyPress(tea.KeyEsc))
	m.events.outputSize = m.outputSize() // already reported
	if len(events) != 1 {
		t.Fatal("missing initial resize")
	}
	<-events
	m.Update(renderTick{})
	if len(events) != 0 {
		t.Fatal("replayed stale search state")
	}
}
