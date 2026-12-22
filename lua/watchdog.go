package lua

import (
	"sync"
	"time"
)

const (
	// watchdogBeat is how often a running script's time is counted.
	watchdogBeat = 250 * time.Millisecond
	// watchdogMaxCharge caps what one gap between counts can cost. Beats
	// arrive on time while the process runs, so a longer gap means that
	// nothing ran: the OS suspended the process or the Go runtime stopped it.
	watchdogMaxCharge = 2 * watchdogBeat
)

// watchdog interrupts a script that uses up its time budget. The budget is
// running time, not clock time: if the computer sleeps or the process is
// frozen mid-script, the script is not to blame. Time in a blocking host call
// still counts.
//
// That is why it ticks instead of setting one timer for the whole budget. A
// single timer cannot tell five seconds of looping from five seconds frozen.
// Ticking also bounds golang/go#81759, where a GC pause can last until the
// next timer fires.
//
// One timer is reused across entries. disarm leaves it running, and a fire
// checks the state under mu, so a stale fire does nothing.
type watchdog struct {
	// interrupt stops the running script. It runs on the timer's goroutine
	// with the watchdog locked, so it cannot hit a later entry.
	interrupt func()

	mu    sync.Mutex
	armed bool
	left  time.Duration
	last  time.Time // when left was last charged
	timer *time.Timer
}

// arm gives the script a budget, replacing any previous one.
func (w *watchdog) arm(budget time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.armed, w.left, w.last = true, budget, time.Now()
	next := max(min(budget, watchdogBeat), 0)
	if w.timer == nil {
		w.timer = time.AfterFunc(next, w.beat)
	} else {
		w.timer.Reset(next)
	}
}

// disarm stops charging the script.
func (w *watchdog) disarm() {
	w.mu.Lock()
	w.armed = false
	w.mu.Unlock()
}

// remaining returns the unspent budget, zero or less once it is used up. ok is
// false while disarmed.
func (w *watchdog) remaining() (left time.Duration, ok bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.armed {
		return 0, false
	}
	w.charge(time.Now())
	return w.left, true
}

func (w *watchdog) charge(now time.Time) {
	w.left -= min(now.Sub(w.last), watchdogMaxCharge)
	w.last = now
}

func (w *watchdog) beat() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.armed {
		return
	}
	w.charge(time.Now())
	if w.left > 0 {
		w.timer.Reset(min(w.left, watchdogBeat))
		return
	}
	w.interrupt()
}
