package lua

import (
	"testing"

	"github.com/mmcdole/rune/input"
	"github.com/mmcdole/rune/text"
)

// setupTest creates a test environment and returns a cleanup function
func setupTest(t *testing.T) (*Engine, *MockHost, func()) {
	t.Helper()

	host := NewMockHost()
	engine := NewEngine(host)

	// Initialize the VM
	if err := engine.Init(); err != nil {
		t.Fatal("Failed to initialize engine:", err)
	}

	loadTestCoreScripts(t, engine)

	cleanup := func() {
		engine.Close()
	}

	return engine, host, cleanup
}

// loadTestCoreScripts loads the embedded core in production boot order.
func loadTestCoreScripts(t *testing.T, engine *Engine) {
	t.Helper()
	if err := engine.LoadCore(); err != nil {
		t.Fatal(err)
	}
}

// assertLua runs a Lua assert() block and fails the test on error.
func assertLua(t *testing.T, engine *Engine, code string) {
	t.Helper()
	if err := engine.DoString("assert", code); err != nil {
		t.Fatal(err)
	}
}

// featureCase is one semantic variant: register something in Lua,
// feed a single line through the engine, and assert the commands that
// reach the host, in order. Variant matrices are tables of these in
// the feature's test file (trigger_test.go, alias_test.go, ...).
type featureCase struct {
	name   string
	setup  string   // Lua run before the stimulus (raw string; may be multi-line)
	input  string   // user input line, dispatched through the input hook
	output string   // server line, dispatched through the output hook
	want   []string // commands that must reach the host, in order
}

func runFeatureCases(t *testing.T, cases []featureCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, host, cleanup := setupTest(t)
			defer cleanup()

			if tc.setup != "" {
				if err := engine.DoString("setup", tc.setup); err != nil {
					t.Fatalf("setup failed: %v", err)
				}
			}
			if tc.input != "" {
				dispatchTestCommand(engine, tc.input)
			}
			if tc.output != "" {
				engine.OnOutput(text.NewLine(tc.output))
			}
			assertCommands(t, host, tc.want)
		})
	}
}

// assertCommands verifies commands are received in order
func assertCommands(t *testing.T, host *MockHost, expected []string) {
	t.Helper()

	actualCommands := host.DrainNetworkCalls()

	if len(actualCommands) != len(expected) {
		t.Errorf("expected %d commands %q, got %d %q",
			len(expected), expected, len(actualCommands), actualCommands)
		return
	}

	for i, exp := range expected {
		if actualCommands[i] != exp {
			t.Errorf("command %d: expected %q, got %q", i, exp, actualCommands[i])
		}
	}
}

// dispatchTestLine exercises the Engine's one-line preparation and dispatch boundary.
// Submission iteration, budgets, echo, and history are tested through Session.
func dispatchTestLine(engine *Engine, line input.Line) bool {
	effective, proceed := processTestLine(engine, line)
	if !proceed {
		return false
	}
	if err := engine.ExecuteInputLine(effective, false); err != nil {
		engine.reportError("input", err)
		return false
	}
	return true
}

func dispatchTestCommand(engine *Engine, text string) bool {
	return dispatchTestLine(engine, input.Line{Text: text, Mode: input.ModeCommand})
}

func processTestLine(engine *Engine, line input.Line) (input.Line, bool) {
	result, keep, err := engine.ProcessSubmittedLine(line, false)
	if err != nil {
		engine.reportError("submitted line", err)
	}
	return result, keep
}
