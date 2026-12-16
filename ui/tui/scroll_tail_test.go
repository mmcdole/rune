package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/ui"
)

func TestScrollTailTracksOutputWithoutMovingHistory(t *testing.T) {
	p, _ := newTestPane(4, 8)
	p.scrollTail = 2
	p.setSize(4, 8)
	for i := 1; i <= 12; i++ {
		p.write(fmt.Sprint(i))
	}
	check := func(want string) {
		t.Helper()
		if got := strings.ReplaceAll(ansi.Strip(p.view()), "\n", " "); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	check("5 6 7 8 9 10 11 12")
	p.scrollUp(1)
	check("4 5 6 7 8 ──── 11 12")
	p.scrollDown(1)
	check("5 6 7 8 9 10 11 12")
	p.setPrompt("HP>")
	p.scrollUp(1)
	check("5 6 7 8 9 ──── 12 HP>")
	// A partial prompt can disappear just before its completed line arrives.
	p.setPrompt("")
	check("5 6 7 8 9 ──── 11 12")
	p.write("13")
	p.setPrompt("MP>")
	check("5 6 7 8 9 ──── 13 MP>")
	if p.live || p.newLines != 1 {
		t.Fatalf("live=%v newLines=%d", p.live, p.newLines)
	}
	p.scrollDown(2)
	check("7 8 9 10 11 12 13 MP>")
	if !p.live || p.newLines != 0 {
		t.Fatal("failed to resume live output")
	}
	p.scrollToTop()
	check("1 2 3 4 5 ──── 13 MP>")
	p.clear()
	check("       MP>")
}

func TestScrollTailReflowsAndRestoresSearchPosition(t *testing.T) {
	p, buf := newTestPane(2, 8, "aabbccddeeffgghhiijjkkllmmnnoopp")
	p.scrollTail = 2
	p.setSize(2, 8)
	p.scrollUp(2)
	if got := ansi.Strip(p.view()); got != "gg\nhh\nii\njj\nkk\n──\noo\npp" {
		t.Fatal(got)
	}
	pos := p.saveScroll()
	p.centerOn(buf.seq(0), 6)
	if got := viewRows(p)[2]; got != "dd" {
		t.Fatalf("centered row = %q", got)
	}
	p.write("qq")
	p.restoreScroll(pos)
	if got := viewRows(p); got[4] != "kk" || got[7] != "qq" || p.newLines != 1 {
		t.Fatalf("restore = %q, new lines = %d", got, p.newLines)
	}
	p.setSize(3, 8)
	if got := viewRows(p)[4]; got != "jjk" {
		t.Fatalf("reflowed anchor = %q", got)
	}
	p.setSize(3, 7)
	if got := viewRows(p); len(got) != 7 || got[6] != "jjk" {
		t.Fatalf("small pane = %q", got)
	}
	p.setSize(3, 8)
	if got := viewRows(p)[4]; got != "jjk" {
		t.Fatalf("restored split = %q", got)
	}
}

func TestScrollTailPlacementAndPaging(t *testing.T) {
	m := newBareModel(t)
	layout := func(tail int) {
		setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
			{Type: ui.LayoutTypePane, Name: "chat", Size: ui.Cells(8), Border: ui.PaneBorderNone, ScrollTail: tail},
			{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(1), Border: ui.PaneBorderNone},
			{Type: ui.LayoutTypeInput},
		}})
	}
	layout(2)
	chat := m.panes["chat"]
	for i := 1; i <= 60; i++ {
		chat.write(fmt.Sprint(i))
		m.output.write(fmt.Sprint(i))
	}
	m.scrollPane(chat, ui.PanePageUp, 0)
	if got := viewRows(chat); got[0] != "49" || got[4] != "53" || got[7] != "60" {
		t.Fatalf("split page = %q", got)
	}
	m.scrollPane(chat, ui.PanePageDown, 0)
	if !chat.live {
		t.Fatal("page down did not return to live")
	}
	first := viewRows(m.output)[0]
	m.scrollPane(m.output, ui.PanePageUp, 0)
	if got := viewRows(m.output); got[len(got)-1] != first {
		t.Fatalf("default page = %q", got)
	}
	m.scrollPane(chat, ui.PaneScrollUp, 20)
	if got := viewRows(chat)[0]; got != "33" {
		t.Fatalf("explicit scroll = %q", got)
	}
	layout(0)
	if got := viewRows(chat)[7]; got != "37" {
		t.Fatalf("disabled tail bottom = %q", got)
	}
	layout(2)
	if got := viewRows(chat); got[4] != "37" || got[7] != "60" {
		t.Fatalf("re-enabled tail = %q", got)
	}
}

func TestScrollTailEviction(t *testing.T) {
	p := newPane("chat", 10, defaultStyles())
	p.scrollTail = 2
	p.setSize(2, 8)
	for i := 1; i <= 10; i++ {
		p.write(fmt.Sprint(i))
	}
	p.scrollToTop()
	for i := 11; i <= 30; i++ {
		p.write(fmt.Sprint(i))
	}
	if got := ansi.Strip(p.view()); got != "21\n22\n23\n24\n25\n──\n29\n30" {
		t.Fatal(got)
	}
}

func TestScrollTailEvictionCanLeaveOnlyOneScreen(t *testing.T) {
	p := newPane("chat", 3, defaultStyles())
	p.scrollTail = 2
	p.setSize(2, 8)
	p.write(strings.Repeat("a", 20))
	p.write("b")
	p.write("c")
	p.scrollToTop()
	if p.live {
		t.Fatal("expected wrapped history")
	}
	p.write("d")
	if !p.live || p.newLines != 0 || ansi.Strip(p.view()) != "b\nc\nd\n\n\n\n\n" {
		t.Fatalf("after eviction: live=%v new=%d view=%q", p.live, p.newLines, p.view())
	}
}

func TestScrollTailDividerDuringSearch(t *testing.T) {
	m := newBareModel(t)
	setLayout(m, ui.LayoutNode{Type: ui.LayoutTypeColumn, Children: []ui.LayoutNode{
		{Type: ui.LayoutTypePane, Name: ui.OutputPaneName, Size: ui.Fraction(1), Border: ui.PaneBorderNone, ScrollTail: 8},
		{Type: ui.LayoutTypeInput},
	}})
	m.Update(printLineMsg("earlier match"))
	for i := range 30 {
		m.Update(printLineMsg(fmt.Sprintf("line %d", i)))
	}
	m.Update(ui.SearchOptions{Query: "match"})
	screen := ansi.Strip(m.View().Content)
	divider := "── ● LIVE " + strings.Repeat("─", 70)
	above, below, ok := strings.Cut(screen, divider)
	if !ok || !strings.Contains(above, "earlier match") || !strings.Contains(below, "line 29") || !strings.Contains(below, "Search:") {
		t.Fatalf("expected labeled live output between history and search:\n%s", screen)
	}
}
