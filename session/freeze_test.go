//go:build unix

package session

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A process that the OS freezes mid-render must not report a runaway script
// or disable the bar. The child is this test binary, stopped with SIGSTOP for
// longer than the watchdog budget while a bar renders.
func TestFrozenProcessIsNotARunawayScript(t *testing.T) {
	if os.Getenv("RUNE_FREEZE_CHILD") == "1" {
		renderThroughFreeze(t)
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0],
		"-test.run=^TestFrozenProcessIsNotARunawayScript$", "-test.v", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), "RUNE_FREEZE_CHILD=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	frozen := false
	for lines := bufio.NewScanner(out); lines.Scan(); {
		log.WriteString(lines.Text() + "\n")
		if strings.Contains(lines.Text(), "RENDERING") {
			frozen = true
			if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
				t.Error(err)
			}
			time.Sleep(5500 * time.Millisecond)
			if err := cmd.Process.Signal(syscall.SIGCONT); err != nil {
				t.Error(err)
			}
		}
	}
	if err := cmd.Wait(); err != nil || !frozen {
		t.Fatalf("child: %v, frozen: %v\n%s", err, frozen, log.String())
	}
}

func renderThroughFreeze(t *testing.T) {
	s, _, display := newTestSession(t)
	// The first render lasts until the clock has moved past the budget. Only a
	// freeze gets it there without spending the budget.
	assertSessionLua(t, s.engine, `
		local rendered = false
		rune.ui.bar("clock", function()
			if not rendered then
				rendered = true
				local start = rune.time()
				io.stdout:write("RENDERING\n") io.stdout:flush()
				while rune.time() < start + 5.2 do end
			end
			return "static"
		end)`)
	display.drainPrinted()
	s.flushPresentation()
	s.handleBarTick()
	if out := display.drainPrinted(); len(out) != 0 {
		t.Errorf("reported: %q", out)
	}
	if _, b := display.drainBarPushes(); b["clock"].Left != "static" {
		t.Errorf("healthy bar was disabled: %v", b)
	}
}
