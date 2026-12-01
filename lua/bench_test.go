package lua

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
)

// BenchmarkEngineScriptWork measures raw script throughput through the
// engine on whichever backend this binary was built with. Compare:
//
//	go test ./lua/ -run '^$' -bench EngineScriptWork
//	go test -tags luajit ./lua/ -run '^$' -bench EngineScriptWork
func BenchmarkEngineScriptWork(b *testing.B) {
	engine := NewEngine(NewMockHost())
	if err := engine.Init(); err != nil {
		b.Fatal(err)
	}
	defer engine.Close()

	// Numeric + table work shaped like a pathfinding inner loop:
	// neighbor scans over a table graph with a running best-cost check.
	if err := engine.DoString("bench_setup.lua", `
		local nodes = {}
		for i = 1, 512 do
			nodes[i] = { cost = (i * 37) % 101, edges = {} }
			for j = 1, 8 do
				nodes[i].edges[j] = ((i + j * 61) % 512) + 1
			end
		end
		function bench_step()
			local best, total = math.huge, 0
			for i = 1, 512 do
				local n = nodes[i]
				for j = 1, 8 do
					local c = n.cost + nodes[n.edges[j]].cost
					total = total + c
					if c < best then best = c end
				end
			end
			return best, total
		end
	`); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := engine.DoString("bench_step.lua", `bench_step()`); err != nil {
			b.Fatal(err)
		}
	}
}

// Per-line hot-path benchmarks: the Go->Lua crossings Session makes for each
// inbound line, prompt, GMCP message, and keystroke. Compare backends with
//
//	go test ./lua -run '^$' -bench 'Hotpath' -benchmem
//	go test -tags luajit ./lua -run '^$' -bench 'Hotpath' -benchmem

// BenchmarkHotpathOnOutput is the per-line cost of the output hook chain,
// including trigger dispatch, as a function of the trigger list.
func BenchmarkHotpathOnOutput(b *testing.B) {
	for _, tc := range []struct {
		name  string
		setup string
	}{
		{"core", ""},
		// Attribute the fixed core cost: each variant disables one core
		// output hook that runs on every line.
		{"core-no-completion-cache", `rune.hooks.disable("_completion-output")`},
		{"core-no-log-hook", `rune.hooks.disable("log-output")`},
		{"core-triggers-only", `rune.hooks.disable("_completion-output"); rune.hooks.disable("log-output")`},
		{"literal10", literalTriggers(10)},
		{"literal50", literalTriggers(50)},
		{"literal200", literalTriggers(200)},
		{"regex10", regexTriggers(10)},
		{"regex50", regexTriggers(50)},
	} {
		b.Run(tc.name, func(b *testing.B) {
			engine := benchEngine(b, tc.setup)
			b.ReportAllocs()
			for b.Loop() {
				if _, show := engine.OnOutput(text.NewLine(combatLine)); !show {
					b.Fatal("gagged")
				}
			}
		})
	}
}

// BenchmarkHotpathOnPrompt is the per-prompt cost; Session calls it for every
// GA/EOR prompt and for every batch that ends in a partial line.
func BenchmarkHotpathOnPrompt(b *testing.B) {
	engine := benchEngine(b, "")
	line := text.NewLine("\x1b[1mHP:\x1b[32m150\x1b[0m/150 \x1b[1mSP:\x1b[36m100\x1b[0m/100 > ")
	b.ReportAllocs()
	for b.Loop() {
		engine.OnPrompt(line, true)
	}
}

// BenchmarkHotpathOnGMCP is one Char.Vitals message with one handler.
func BenchmarkHotpathOnGMCP(b *testing.B) {
	engine := benchEngine(b, `rune.gmcp.on("Char.Vitals", function(d) _G.hp = d.hp end)`)
	b.ReportAllocs()
	for b.Loop() {
		engine.OnGMCP("Char.Vitals", `{"hp":120,"maxhp":150,"sp":80,"maxsp":100,"ep":90,"maxep":120}`)
	}
}

// BenchmarkHotpathDraftChanged is the per-keystroke Session cost: every
// edit posts InputChangedMsg, which dispatches the input_changed hook even
// when no handler is registered.
func BenchmarkHotpathDraftChanged(b *testing.B) {
	engine := benchEngine(b, "")
	b.ReportAllocs()
	for b.Loop() {
		engine.NotifyDraftChanged("kill tro")
	}
}

// BenchmarkHotpathGuard isolates the watchdog scope that wraps every Go->Lua
// entry.
func BenchmarkHotpathGuard(b *testing.B) {
	engine := benchEngine(b, "")
	b.ReportAllocs()
	for b.Loop() {
		_ = engine.guard(func() error { return nil })
	}
}

// BenchmarkHotpathTextLine is the Go-side per-line text work: ANSI stripping
// for triggers and display sanitizing.
func BenchmarkHotpathTextLine(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		line := text.NewLine(combatLine)
		_ = text.SanitizeDisplay(line.Raw)
	}
}

// BenchmarkHistoryKeys is the cost of one Up or Down press with a full
// 10,000-entry history.
func BenchmarkHistoryKeys(b *testing.B) {
	host := NewMockHost()
	for i := range 10000 {
		host.History = append(host.History, input.Command(fmt.Sprintf("cmd %d", i)))
	}
	engine := NewEngine(host)
	if err := engine.Init(); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(engine.Close)
	if err := engine.LoadCore(); err != nil {
		b.Fatal(err)
	}

	b.Run("up-down", func(b *testing.B) {
		for b.Loop() {
			engine.HandleKeyBind("up")   // draft -> newest
			engine.HandleKeyBind("down") // newest -> draft
		}
	})
	b.Run("up-no-match", func(b *testing.B) {
		// Worst case: a prefix no entry has, so the whole history is scanned.
		if err := engine.DoString("draft.lua", `rune._input.restore("nomatch", "command")`); err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			engine.HandleKeyBind("up")
		}
	})
}

// BenchmarkTriggerDispatch is the cost per corpus event (output line or
// prompt) for the synthetic trigger sets in testdata/triggers. "core" has no
// user triggers and is the fixed cost of the hook chain; an "-off" set is
// its set with every trigger disabled. Compare runs with
//
//	go test ./lua -run '^$' -bench TriggerDispatch -benchmem -count 10 | benchstat -
func BenchmarkTriggerDispatch(b *testing.B) {
	events := loadReplayEvents(b, "session")
	for _, name := range []string{"core", "set70", "set150", "set300", "set150-off", "set300-off"} {
		b.Run(name, func(b *testing.B) {
			setup := dispatchSetup(b, name)
			engine := benchEngine(b, `H = function() end`)
			if setup != "" {
				if err := engine.DoString("set.lua", setup); err != nil {
					b.Fatal(err)
				}
			}
			// One warm pass, as a session would have run for a while.
			for _, ev := range events {
				runDispatchEvent(engine, ev)
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				runDispatchEvent(engine, events[i])
				i++
				if i == len(events) {
					i = 0
				}
			}
		})
	}
}

// BenchmarkTriggerChurn is the cost of a registration between lines: each
// op upserts one named trigger, then dispatches one corpus line, so any
// per-snapshot state rebuilds once per op.
func BenchmarkTriggerChurn(b *testing.B) {
	events := loadReplayEvents(b, "session")
	for _, name := range []string{"set70", "set150", "set300"} {
		b.Run(name, func(b *testing.B) {
			engine := benchEngine(b, `H = function() end`)
			if err := engine.DoString("set.lua", dispatchSetup(b, name)+`
function rune._bench_churn()
    rune.trigger.contains("churn", function() end, { name = "churn" })
end
`); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				if _, err := engine.vm.CallModule("rune", "_bench_churn", 0, nil, nil); err != nil {
					b.Fatal(err)
				}
				for events[i].prompt {
					i = (i + 1) % len(events)
				}
				engine.OnOutput(events[i].line)
				i = (i + 1) % len(events)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Shared benchmark helpers
// ---------------------------------------------------------------------------

const combatLine = "\x1b[1m\x1b[33mYou smash the troll in the chest with your longsword.\x1b[0m"

func benchEngine(b *testing.B, setup string) *Engine {
	b.Helper()
	engine := NewEngine(NewMockHost())
	if err := engine.Init(); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(engine.Close)
	if err := engine.LoadCore(); err != nil {
		b.Fatal(err)
	}
	if setup != "" {
		if err := engine.DoString("bench_setup.lua", setup); err != nil {
			b.Fatal(err)
		}
	}
	return engine
}

// literalTriggers registers n non-matching contains triggers, the shape of a
// typical highlight/counter list.
func literalTriggers(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "rune.trigger.contains(%q, function() end)\n", fmt.Sprintf("never-matches-%d", i))
	}
	return b.String()
}

func regexTriggers(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "rune.trigger.regex(%q, function() end)\n", fmt.Sprintf(`^Unused (\w+) number %d (\d+)$`, i))
	}
	return b.String()
}

// disableAllPrelude wraps the trigger constructors so every trigger a set
// registers is disabled at once: a set's "-off" variant, the cost of
// triggers that are registered but switched off.
const disableAllPrelude = `
for _, mode in ipairs({ "exact", "starts", "contains", "regex" }) do
    local add = rune.trigger[mode]
    rune.trigger[mode] = function(...)
        local h = add(...)
        h:disable()
        return h
    end
end
`

func dispatchSetup(tb testing.TB, name string) string {
	tb.Helper()
	if name == "core" {
		return ""
	}
	prelude := ""
	if base, ok := strings.CutSuffix(name, "-off"); ok {
		name, prelude = base, disableAllPrelude
	}
	src, err := os.ReadFile(triggerSetPath(name))
	if err != nil {
		tb.Fatal(err)
	}
	return prelude + string(src)
}

// replayEvent is one Session-visible event from the replay corpus: a
// complete line for the output hook or a prompt for the prompt hook.
type replayEvent struct {
	prompt bool
	line   text.Line
}

// runDispatchEvent delivers one corpus event the way Session does: a
// confirmed prompt flushes open spans before the prompt hook runs.
func runDispatchEvent(e *Engine, ev replayEvent) {
	if ev.prompt {
		e.FlushSpans()
		e.OnPrompt(ev.line, true)
	} else {
		e.OnOutput(ev.line)
	}
}

// loadReplayEvents splits a replay corpus into output lines and GA/EOR
// prompts, dropping Telnet negotiation and subnegotiation.
func loadReplayEvents(tb testing.TB, name string) []replayEvent {
	tb.Helper()
	data, err := os.ReadFile(filepath.Join("..", "test", "replay", "testdata", name+".bin"))
	if err != nil {
		tb.Fatal(err)
	}
	const iac, sb, se, ga, eor = 255, 250, 240, 249, 239
	var events []replayEvent
	var cur bytes.Buffer
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch {
		case c == iac && i+1 < len(data):
			switch data[i+1] {
			case sb:
				end := bytes.Index(data[i:], []byte{iac, se})
				i += end + 1
			case ga, eor:
				events = append(events, replayEvent{prompt: true, line: text.NewLine(cur.String())})
				cur.Reset()
				i++
			default:
				i += 2
			}
		case c == '\r' && i+1 < len(data) && data[i+1] == '\n':
			events = append(events, replayEvent{line: text.NewLine(cur.String())})
			cur.Reset()
			i++
		default:
			cur.WriteByte(c)
		}
	}
	return events
}
