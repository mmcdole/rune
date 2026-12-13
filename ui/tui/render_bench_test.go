package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/mmcdole/rune/ui"
)

func BenchmarkRenderScreen(b *testing.B) {
	for _, size := range [][2]int{{80, 24}, {270, 66}} {
		b.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(b *testing.B) {
			m := renderFixture(size[0], size[1], true)
			b.ReportAllocs()
			for b.Loop() {
				m.render()
			}
		})
	}
}

func BenchmarkRenderLayout(b *testing.B) {
	for _, sidebar := range []bool{false, true} {
		b.Run(fmt.Sprintf("sidebar=%t", sidebar), func(b *testing.B) {
			m := renderFixture(270, 66, sidebar)
			b.ReportAllocs()
			for b.Loop() {
				m.applyLayout()
			}
		})
	}
}

func BenchmarkLayoutFrame(b *testing.B) {
	m := newModel(make(chan ui.UIEvent, 100))
	m.width, m.height, m.initialized = 160, 50, true
	m.layout = normalized(ui.LayoutTree{Root: staggeredLayout()})
	m.applyLayout()
	for _, name := range []string{"map", "chat", "targets", "stats", "group", ui.OutputPaneName} {
		m.pane(name).write(strings.Repeat("sample text\n", 30))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		m.applyLayout()
		m.render()
		m.View()
	}
}

func BenchmarkRenderNestedLayout(b *testing.B) {
	for _, size := range [][2]int{{270, 66}, {20, 3}} {
		b.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(b *testing.B) {
			m := renderFixture(size[0], size[1], false)
			m.layout.Root = staggeredLayout()
			for _, row := range []*ui.LayoutNode{&m.layout.Root.Children[0], &m.layout.Root.Children[2]} {
				for i := range row.Children {
					if row.Children[i].Type == ui.LayoutTypePane {
						row.Children[i].Border = ui.PaneBorderFull
					}
				}
			}
			root := m.resolveNode(m.layout.Root, m.width, axisVertical)
			if root == nil {
				b.Fatal("nested fixture did not resolve")
			}
			assignSharedEdges(root, 0)
			plan := layoutPlan{terminalHeight: m.height}
			if constrained := plan.allocateChildren(root, m.height, axisVertical, m.width).constrained; constrained != (m.height == 3) {
				b.Fatalf("unexpected fallback: %t", constrained)
			}
			b.ReportAllocs()
			for b.Loop() {
				m.applyLayout()
			}
		})
	}
}

// One incoming line inside an already-open throttle window. This exposes
// per-message work that the render throttle does not eliminate.
func BenchmarkRenderUpdate(b *testing.B) {
	for _, lines := range []int{0, 100, 1000} {
		b.Run(fmt.Sprintf("draft_lines=%d", lines), func(b *testing.B) {
			m := renderFixture(270, 66, false)
			if lines > 0 {
				m.input.setValue(strings.Repeat("say This is a representative line of pasted MUD commands.\n", lines))
			}
			m.applyLayout()
			m.renderInterval, m.throttled = defaultRenderInterval, true
			b.ReportAllocs()
			for b.Loop() {
				m.Update(printLineMsg("a line of MUD output"))
				m.View()
			}
		})
	}
}

// Each operation is exactly 100 appends, ten prompt updates, and one frame
// boundary. Unlike a lines/second test, faster machines do not render more often.
func BenchmarkRenderFlood(b *testing.B) {
	m := renderFixture(270, 66, true)
	m.renderInterval, m.throttled = defaultRenderInterval, true
	n := 0
	b.ReportAllocs()
	for b.Loop() {
		for line := range 100 {
			m.Update(printLineMsg(fmt.Sprintf("\x1b[32mIncoming %d\x1b[0m: a line of MUD output", n)))
			n++
			m.View()
			if line%10 == 9 {
				m.Update(setPromptMsg("HP:100 >"))
				m.View()
			}
		}
		m.Update(renderTick{})
		m.View()
	}
	b.ReportMetric(100, "lines/op")
}

// Includes Rune Update/View, the ANSI->cells conversion used by Bubble Tea,
// and Ultraviolet's terminal diff/encoding. The writer counts bytes rather
// than measuring an OS pipe or a particular terminal emulator. Bubble Tea's
// scheduling, terminal negotiation, and physical display latency are excluded.
func BenchmarkRenderPipeline(b *testing.B) {
	for _, change := range []string{"prompt", "scroll"} {
		b.Run(change, func(b *testing.B) {
			m := renderFixture(270, 66, true)
			canvas := newCanvas(m.width, m.height)
			var output renderByteCounter
			renderer := uv.NewTerminalRenderer(&output, []string{"TERM=xterm-256color"})
			renderer.SetColorProfile(colorprofile.TrueColor)
			renderer.SetWidthMethod(ansi.GraphemeWidth)
			renderer.SetScrollOptim(true)
			flush := func() {
				canvas.Clear()
				uv.NewStyledString(m.View().Content).Draw(canvas, canvas.Bounds())
				renderer.Render(canvas.RenderBuffer)
				if err := renderer.Flush(); err != nil {
					b.Fatal(err)
				}
			}
			flush() // exclude the initial full-screen write
			output.bytes = 0
			n := 1
			b.ReportAllocs()
			for b.Loop() {
				if change == "prompt" {
					m.Update(setPromptMsg(fmt.Sprintf("HP:%d >", 100-n%2)))
				} else {
					m.Update(printLineMsg(fmt.Sprintf("\x1b[32mIncoming %d\x1b[0m: new output", n)))
				}
				flush()
				n++
			}
			b.ReportMetric(float64(output.bytes)/float64(b.N), "terminal-B/op")
		})
	}
}

// These messages do not change the screen. Measure the cost of ignoring them.
func BenchmarkRenderUnchanged(b *testing.B) {
	m := renderFixture(270, 66, true)
	m.renderInterval = defaultRenderInterval
	b.ReportAllocs()
	for b.Loop() {
		m.Update(setPromptMsg("HP:100 >"))
		m.View()
		m.Update(renderTick{})
		m.View()
	}
}

func BenchmarkRenderResize(b *testing.B) {
	m := renderFixture(80, 24, true)
	events := make(chan ui.UIEvent, 8)
	m.events.out = events
	n := 0
	b.ReportAllocs()
	for b.Loop() {
		size := [][2]int{{80, 24}, {120, 40}}[n%2]
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m.View()
		// Drain the resize event synchronously, so a long benchmark cannot
		// fill the Session queue and start rendering overflow warnings.
		for len(events) > 0 {
			<-events
		}
		n++
	}
}

// Border discovery visits provisional and final widths during layout. Draft
// label formatting is deliberately outside the work this query needs.
func BenchmarkRenderInputBorders(b *testing.B) {
	for _, width := range []int{180, 270} {
		b.Run(fmt.Sprintf("width=%d", width), func(b *testing.B) {
			m := autoLayoutFixture("input_beside_pane", 1000)
			b.ReportAllocs()
			for b.Loop() {
				m.input.outerBorders(width, 10)
			}
		})
	}
}

func BenchmarkRenderSearch(b *testing.B) {
	for _, colored := range []bool{false, true} {
		for _, query := range []string{"room", "not-present"} {
			b.Run(fmt.Sprintf("colored=%t/query=%s", colored, query), func(b *testing.B) {
				output := newPane(ui.OutputPaneName, 100000, defaultStyles())
				buffer := output.scrollback
				line := "You see an ordinary room with exits north and south."
				if colored {
					line = "\x1b[32m" + line + "\x1b[0m"
				}
				for range 100000 {
					buffer.append(line)
				}
				search := newSearch(output)
				search.open(query)
				b.ReportAllocs()
				for b.Loop() {
					search.reopen(query)
				}
			})
		}
	}
}

func BenchmarkRenderPane(b *testing.B) {
	for _, height := range []int{24, 66, 200} {
		b.Run(fmt.Sprintf("rows=%d", height), func(b *testing.B) {
			pane := newPane("chat", 1000, defaultStyles())
			for range 500 {
				pane.write("\x1b[32mSomeone says:\x1b[0m a short chat message.")
			}
			pane.setSize(80, height)
			b.ReportAllocs()
			for b.Loop() {
				pane.view()
			}
		})
	}
}

// BenchmarkRenderIdle is the unthrottled cost: one change from idle, rendered
// immediately.
func BenchmarkRenderIdle(b *testing.B) {
	m := newThrottledModel(b)
	m.Update(tea.WindowSizeMsg{Width: 270, Height: 66})
	m.Update(renderTick{})
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		m.Update(printLineMsg("a line of MUD output"))
		m.View()
		m.Update(renderTick{})
	}
}

func BenchmarkRenderAutoLayoutOutput(b *testing.B) {
	for _, kind := range []string{"default", "auto_side", "input_beside_pane"} {
		for _, draft := range []int{0, 1000} {
			b.Run(fmt.Sprintf("%s/draft=%d", kind, draft), func(b *testing.B) {
				m := autoLayoutFixture(kind, draft)
				b.ReportAllocs()
				for b.Loop() {
					m.Update(printLineMsg("incoming"))
					m.View()
				}
			})
		}
	}
}

func BenchmarkRenderDraftCursor(b *testing.B) {
	for _, kind := range []string{"default", "auto_side", "input_beside_pane"} {
		b.Run(kind, func(b *testing.B) {
			m := autoLayoutFixture(kind, 1000)
			events := make(chan ui.UIEvent, 16)
			m.events.out = events
			b.ReportAllocs()
			for b.Loop() {
				m.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
				m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
				m.View()
				for len(events) > 0 {
					<-events
				}
			}
		})
	}
}

func BenchmarkRenderBarUpdate(b *testing.B) {
	for _, kind := range []string{"default", "auto_side", "input_beside_pane"} {
		b.Run(kind, func(b *testing.B) {
			m := autoLayoutFixture(kind, 1000)
			m.layout.Root.Children = append([]ui.LayoutNode{
				{Type: ui.LayoutTypeBar, Name: "status", Size: ui.AutoSize()},
			}, m.layout.Root.Children...)
			updates := []updateBarsMsg{{"status": {Left: "HP:100"}}, {"status": {Left: "HP:99"}}}
			m.Update(updates[0])
			m.applyLayout()
			n := 0
			b.ReportAllocs()
			for b.Loop() {
				m.Update(updates[n%2])
				n++
			}
		})
	}
}

func BenchmarkRenderDraftEdit(b *testing.B) {
	for _, kind := range []string{"default", "auto_side", "input_beside_pane"} {
		b.Run(kind, func(b *testing.B) {
			m := autoLayoutFixture(kind, 1000)
			events := make(chan ui.UIEvent, 16)
			m.events.out = events
			b.ReportAllocs()
			for b.Loop() {
				m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
				m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
				for len(events) > 0 {
					<-events
				}
			}
		})
	}
}

type renderByteCounter struct{ bytes int64 }

func (w *renderByteCounter) Write(p []byte) (int, error) {
	w.bytes += int64(len(p))
	return len(p), nil
}

func BenchmarkAutoPaneWrite(b *testing.B) {
	for _, kind := range []string{"auto_side", "input_beside_pane"} {
		b.Run(kind, func(b *testing.B) {
			m := autoLayoutFixture(kind, 0)
			msg := paneWriteMsg{name: "chat", text: "incoming"}
			for range m.height {
				m.Update(msg)
			}
			b.ReportAllocs()
			for b.Loop() {
				m.Update(msg)
				m.View()
			}
		})
	}
}
