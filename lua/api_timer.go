package lua

import (
	"time"

	"github.com/mmcdole/rune/script"
)

// OnTimer handles wake-up calls from Session by dispatching to the
// Lua timer module, which owns the id -> callback mapping. Ids from a
// previous VM generation (or cancelled mid-flight) are ignored there.
func (e *Engine) OnTimer(id int) {
	e.dispatch("timer callback", "rune.timer", "_fire", id)
}

// registerTimerFuncs registers rune._timer.* primitives.
//
// Go only schedules wake-ups and returns ids; the Lua timer module
// (timers.lua) owns the id -> callback mapping and all dispatch,
// so callback state lives in exactly one place and dies with the VM
// on reload.
func (e *Engine) registerTimerFuncs() {
	e.vm.RegisterModule("rune._timer", map[string]script.GoFunc{
		// rune._timer.after(seconds): One-shot wake-up, returns ID
		"after": func(c *script.Call) error {
			id := e.host.TimerAfter(toDuration(c.Num(1)))
			c.Return(id)
			return nil
		},

		// rune._timer.every(seconds): Repeating wake-up, returns ID
		"every": func(c *script.Call) error {
			id := e.host.TimerEvery(toDuration(c.Num(1)))
			c.Return(id)
			return nil
		},

		// rune._timer.remaining(id): Seconds until the next wake-up, or zero if due/absent
		"remaining": func(c *script.Call) error {
			c.Return(e.host.TimerRemaining(c.Int(1)).Seconds())
			return nil
		},

		// rune._timer.cancel(id): Stop a scheduled wake-up
		"cancel": func(c *script.Call) error {
			e.host.TimerCancel(c.Int(1))
			return nil
		},
	}, map[string]any{
		// Lua checks these bounds before replacing a named timer. Go
		// durations are signed 64-bit nanoseconds. Zero means one-shot.
		"min_interval":  (10 * time.Millisecond).Seconds(),
		"seconds_limit": float64(1<<63) / float64(time.Second),
	})
}
