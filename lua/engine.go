package lua

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/mmcdole/rune/paths"
	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
	"github.com/mmcdole/rune/version"
)

// defaultCallTimeout bounds each entry into the Lua VM. A script that
// exceeds it (e.g. an accidental infinite loop) is interrupted with an
// error instead of hanging the event loop forever.
const defaultCallTimeout = 5 * time.Second

// Engine drives Rune's scripting environment through the engine-neutral
// script seam. It runs Lua code, embeds and loads the core scripts
// (LoadCore), and exposes rune._* primitives; Session owns the event
// loop, boot/reload orchestration, and user init.lua.
type Engine struct {
	vm   script.Engine
	host Host

	// Callback ids survive Init, so a picker left open or a request still in
	// flight across /reload can never settle a callback registered by the
	// rebuilt VM.
	pickerNextID int
	httpNextID   int

	// rune.session values: in memory, kept across /reload, lost on exit.
	// Durable state belongs in rune.store.
	sessionStore map[string]string

	// Layout tree, normalized to the canonical representation by
	// rune._ui.layout before it is published to the UI.
	layout ui.LayoutTree

	// Application configuration, owned and validated by Go. Init resets it
	// to the defaults.
	config engineConfig

	// Re-applied after every Init so reloads keep them visible.
	configDir string
	stateDir  string

	// Watchdog
	CallTimeout time.Duration // Time budget per Lua entry; see defaultCallTimeout
	inLua       bool          // True while inside a guarded Lua call (re-entrancy)
	deadline    time.Time     // Active watchdog deadline; zero outside Lua

	// True once the user has been warned that the core Lua pipeline is missing
	// or violated a result contract. Reset for each VM generation.
	coreBrokenReported bool

	// True while dispatching the "error" event, so failures inside
	// error handlers print directly instead of recursing.
	reportingError bool

	// Compiled regexes by pattern, shared by Regex objects and trigger
	// matchers so each pattern compiles once. Survives Init.
	regexps map[string]*regexp.Regexp

	// Monotonic anchor for rune._clock().
	startTime time.Time
}

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

// NewEngine creates an Engine with a Host interface. All module and
// type declarations happen here, once; Init (re)creates the VM and the
// backend re-installs them.
func NewEngine(host Host) *Engine {
	e := &Engine{
		host:         host,
		vm:           newScriptEngine(),
		layout:       ui.DefaultLayoutTree(),
		config:       defaultConfig(),
		sessionStore: make(map[string]string),
		CallTimeout:  defaultCallTimeout,
		startTime:    host.Now(),
	}
	e.registerAPIs()
	return e
}

// Init initializes (or re-initializes) the VM with fresh state. The
// backend re-installs every registered module and type; loading
// scripts is the caller's job.
func (e *Engine) Init() error {
	if err := e.vm.Init(); err != nil {
		return err
	}

	e.host.TimerCancelAll()

	e.layout = ui.DefaultLayoutTree()
	e.config = defaultConfig()
	e.coreBrokenReported = false

	if e.configDir != "" {
		e.vm.SetModuleField("rune", "config_dir", e.configDir)
	}
	if e.stateDir != "" {
		e.vm.SetModuleField("rune", "state_dir", e.stateDir)
	}
	return nil
}

// Close cleans up the VM.
func (e *Engine) Close() {
	e.host.TimerCancelAll()
	e.vm.Close()
}

// SetConfigDir exposes the config directory to scripts as
// rune.config_dir. Set as data, not generated source, so arbitrary
// path characters cannot break or inject code.
func (e *Engine) SetConfigDir(dir string) {
	e.configDir = dir
	e.vm.SetModuleField("rune", "config_dir", dir)
}

// SetStateDir exposes the state directory (logs and other files Rune
// writes while running) to scripts as rune.state_dir, set as data like
// rune.config_dir.
func (e *Engine) SetStateDir(dir string) {
	e.stateDir = dir
	e.vm.SetModuleField("rune", "state_dir", dir)
}

// ---------------------------------------------------------------------------
// Execution
// ---------------------------------------------------------------------------

// DoString executes a raw string of Lua code.
// The name parameter is used for stack traces.
func (e *Engine) DoString(name, code string) error {
	return e.guard(func() error { return e.vm.DoString(name, code) })
}

// DoFile executes a Lua file from the filesystem. The backend extends
// the script search path so the file's local requires resolve.
func (e *Engine) DoFile(path string) error {
	resolved, err := paths.Resolve(path)
	if err != nil {
		return err
	}
	return e.guard(func() error { return e.vm.DoFile(resolved) })
}

// BeginExecution shares one watchdog deadline across a caller-owned sequence of
// Lua calls. Call the returned function exactly once (normally in a defer) to
// report deadline exhaustion and release the scope. Nested scopes reuse the
// current deadline. Only the Session goroutine may use an execution scope.
func (e *Engine) BeginExecution() func(error) error {
	owner := !e.inLua
	var armErr error
	if owner {
		e.inLua = true
		armErr = e.armWatchdog()
	}
	return func(err error) error {
		// pauseWatchdog can re-arm the deadline; always inspect the active one.
		// pcall must not hide exhaustion of the shared deadline, and callers
		// recognize it as context.DeadlineExceeded.
		exceeded := e.deadlineExceeded()
		if exceeded && !errors.Is(err, context.DeadlineExceeded) {
			err = errors.Join(err, context.DeadlineExceeded)
		}
		if !owner {
			return err
		}
		e.inLua = false
		if disarmErr := e.setDeadline(time.Time{}); armErr != nil || disarmErr != nil {
			err = errors.Join(err, armErr, disarmErr)
		}
		if exceeded {
			e.quarantineRunaway()
			// Only the outer scope adds the user-facing interruption message.
			return fmt.Errorf("script interrupted after %v (runaway loop?): %w", e.CallTimeout, err)
		}
		return err
	}
}

// ---------------------------------------------------------------------------
// Hooks & dispatch
// ---------------------------------------------------------------------------

// OnEcho runs the echo hook. The core adds styling; user hooks may rewrite or
// hide the result.
func (e *Engine) OnEcho(in string) (string, bool) {
	// Echo is a presentation boundary. Preserve canonical submission bytes
	// elsewhere, but never let pasted terminal controls reach either Lua
	// styling or the degraded Go fallback as executable sequences.
	in = text.VisualizeTerminalControls(in, true)
	return e.rewriteHook("echo", text.Green("> "+in), in)
}

// OnOutput handles server text.
func (e *Engine) OnOutput(line text.Line) (string, bool) {
	return e.rewriteHook("output", line.Raw, script.Obj{Type: "line", Payload: &line})
}

// OnPrompt dispatches a prompt observation of the partial line through the
// "prompt" hook chain and returns the display text: the final rewrite, or ""
// when a handler gagged it. Dispatch failures fall back to the raw line.
func (e *Engine) OnPrompt(line text.Line, confirmed bool) string {
	shown, _ := e.rewriteHook("prompt", line.Raw, script.Obj{Type: "line", Payload: &line}, confirmed)
	return shown
}

// FlushSpans fires and closes every open multi-line trigger span; the
// triggers themselves survive.
func (e *Engine) FlushSpans() {
	e.dispatch("span flush", "rune.trigger", "_flush_spans")
}

// DiscardSpans drops every open multi-line trigger span without firing it.
func (e *Engine) DiscardSpans() {
	e.dispatch("span discard", "rune.trigger", "_discard_spans")
}

// NotifyReady notifies Lua after scripts load and before staged settings and
// UI state are applied.
func (e *Engine) NotifyReady() {
	e.notify("ready")
}

// NotifyConnecting notifies Lua that a connection attempt has started.
func (e *Engine) NotifyConnecting(address string) {
	e.notify("connecting", address)
}

// NotifyConnected notifies Lua that a connection has been established.
func (e *Engine) NotifyConnected(address string) {
	e.notify("connected", address)
}

// NotifyDisconnecting notifies Lua before the current connection is closed.
func (e *Engine) NotifyDisconnecting() {
	e.notify("disconnecting")
}

// NotifyDisconnected notifies Lua after the current connection has closed.
func (e *Engine) NotifyDisconnected() {
	e.notify("disconnected")
}

// NotifyReloading notifies Lua before the scripting environment is rebuilt.
func (e *Engine) NotifyReloading() {
	e.notify("reloading")
}

// NotifyReloaded notifies Lua after the scripting environment has been rebuilt.
func (e *Engine) NotifyReloaded() {
	e.notify("reloaded")
}

// NotifyWindowSizeChanged notifies Lua that the terminal size changed.
// The caller updates rune.state first so handlers see matching values.
func (e *Engine) NotifyWindowSizeChanged(width, height int) {
	e.notify("window_size_changed", width, height)
}

// NotifyDraftChanged notifies Lua that the input's current text changed.
func (e *Engine) NotifyDraftChanged(text string) {
	e.notify("input_changed", text)
}

// NotifyError reports an application error through Lua's error event.
func (e *Engine) NotifyError(message string) {
	e.notify("error", message)
}

// NotifyUpdateAvailable notifies Lua when a newer stable Rune release is known
// to be available at startup.
func (e *Engine) NotifyUpdateAvailable(current, latest, url string) {
	e.notify("update_available", script.Tree{V: map[string]any{
		"current": current,
		"latest":  latest,
		"url":     url,
	}})
}

// NotifyGMCPEnabled notifies Lua that GMCP became active on the current
// connection.
func (e *Engine) NotifyGMCPEnabled() {
	e.notify("gmcp_enabled")
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

func (e *Engine) registerAPIs() {
	// Data fields (not API): the client version, single-sourced from
	// the version package so TTYPE/MNES and /version cannot drift, and
	// the scripting engine this binary was built with.
	e.vm.RegisterModule("rune", nil, map[string]any{
		"version": version.Number,
		"engine":  Backend(),
	})

	e.registerCoreFuncs()
	e.registerTimerFuncs()
	e.registerRegexFuncs()
	e.registerJSONFuncs()
	e.registerUIFuncs()
	e.registerStateFuncs()
	e.registerConfigFuncs()
	e.registerHistoryFuncs()
	e.registerInputFuncs()
	e.registerStoreFuncs()
	e.registerLogFuncs()
	e.registerProfileFuncs()
	e.registerGMCPFuncs()
	e.registerHTTPFuncs()
}

// ---------------------------------------------------------------------------
// Watchdog
// ---------------------------------------------------------------------------

// guard bounds a single Lua entry, reusing an enclosing execution scope.
func (e *Engine) guard(fn func() error) (err error) {
	finish := e.BeginExecution()
	defer func() { err = finish(err) }()
	if e.deadlineExceeded() {
		return context.DeadlineExceeded
	}
	return fn()
}

// armWatchdog gives the current Lua entry a full CallTimeout from now.
func (e *Engine) armWatchdog() error {
	return e.setDeadline(time.Now().Add(e.CallTimeout))
}

// setDeadline records and installs the watchdog deadline; zero disarms it.
func (e *Engine) setDeadline(t time.Time) error {
	e.deadline = t
	if err := e.vm.SetDeadline(t); err != nil {
		return fmt.Errorf("script watchdog: %w", err)
	}
	return nil
}

func (e *Engine) deadlineExceeded() bool {
	return !e.deadline.IsZero() && !time.Now().Before(e.deadline)
}

// quarantineRunaway disables the guarded callback the watchdog interrupted.
// The interrupted entry could not run its own failure bookkeeping, so this
// runs it under a fresh deadline of its own.
func (e *Engine) quarantineRunaway() {
	e.inLua = true
	defer func() { e.inLua = false }()
	if err := e.armWatchdog(); err != nil {
		e.host.Print(text.Red("[Error] " + err.Error()))
		return
	}
	found, err := e.vm.CallModule("rune", "_quarantine_runaway", 0, nil, nil)
	exceeded := e.deadlineExceeded()
	if disarmErr := e.setDeadline(time.Time{}); err == nil {
		err = disarmErr
	}
	if exceeded {
		// A quarantined hook itself timed out; clean up without dispatching hooks.
		if armErr := e.armWatchdog(); armErr == nil {
			_, _ = e.vm.CallModule("rune", "_quarantine_runaway", 0, []any{true}, nil)
			_ = e.setDeadline(time.Time{})
		}
	}
	if err != nil {
		e.host.Print(text.Red("[Error] quarantine runaway script: " + err.Error()))
	} else if !found {
		e.reportCoreBroken()
	}
}

// pauseWatchdog runs fn with the watchdog deadline detached, then arms
// a fresh full deadline for the remainder of the Lua entry. Use it for
// host calls that legitimately block on the user (e.g. an external
// $EDITOR): time spent there is not runaway script time, and without
// this the expired deadline would kill the calling handler the moment
// it resumed.
func (e *Engine) pauseWatchdog(fn func()) error {
	if !e.inLua {
		fn()
		return nil
	}
	if err := e.setDeadline(time.Time{}); err != nil {
		return err
	}
	fn()
	return e.armWatchdog()
}

// ---------------------------------------------------------------------------
// Call helpers
// ---------------------------------------------------------------------------

// rewriteHook runs a rewriting hook chain and returns its final text, or
// "", false when a handler hid it. A missing or failing core falls back to
// fallback, shown.
func (e *Engine) rewriteHook(hook, fallback string, args ...any) (string, bool) {
	var out string
	var show bool
	found, err := e.callModule("rune.hooks", "_call", 2, append([]any{hook}, args...), func(vals []script.Value) error {
		if vals[1].False() {
			return nil
		}
		out, show = vals[0].String(), true
		return nil
	})
	if !found {
		e.reportCoreBroken()
		return fallback, true
	}
	if err != nil {
		e.reportError(hook+" dispatch", err)
		return fallback, true
	}
	return out, show
}

// dispatch calls a core module function under the watchdog and reports a
// failure under label. A missing function (core unavailable) is ignored.
func (e *Engine) dispatch(label, module, fn string, args ...any) {
	if _, err := e.callModule(module, fn, 0, args, nil); err != nil {
		e.reportError(label, err)
	}
}

// notify dispatches a fire-and-forget event through the Lua hook registry.
func (e *Engine) notify(event string, args ...any) {
	found, err := e.callModule("rune.hooks", "_call", 0, append([]any{event}, args...), nil)
	if !found {
		e.reportCoreBroken()
		// Errors must never disappear, even with hooks broken.
		if event == "error" {
			parts := make([]string, len(args))
			for i, arg := range args {
				parts[i] = fmt.Sprint(arg)
			}
			e.host.Print(text.Red("[Error] " + strings.Join(parts, " ")))
		}
		return
	}
	if err != nil {
		e.reportError("'"+event+"' hook", err)
	}
}

// callModule invokes <module>.<fn> under the watchdog; found=false means the
// module or function is unavailable (core failed to load or was clobbered).
func (e *Engine) callModule(
	module, fn string,
	nret int,
	args []any,
	consume func([]script.Value) error,
) (bool, error) {
	var found bool
	err := e.guard(func() error {
		var callErr error
		found, callErr = e.vm.CallModule(module, fn, nret, args, consume)
		return callErr
	})
	return found, err
}

// ---------------------------------------------------------------------------
// Error reporting
// ---------------------------------------------------------------------------

// reportError surfaces an engine-level error to the user through the
// Lua "error" hook. Failures inside the error hook itself fall back to
// direct printing rather than recursing.
func (e *Engine) reportError(source string, err error) {
	msg := source + ": " + err.Error()
	if e.reportingError {
		e.host.Print(text.Red("[Error] " + msg))
		return
	}
	e.reportingError = true
	defer func() { e.reportingError = false }()
	e.NotifyError(msg)
}

// reportCoreBroken warns once per VM generation that a required internal Lua
// entry point is unavailable. Callers retain their own safe fallback policy.
func (e *Engine) reportCoreBroken() {
	if e.coreBrokenReported {
		return
	}
	e.coreBrokenReported = true
	e.host.Print(text.Red("[System] Rune's core Lua pipeline is incomplete; some scripting is disabled. " +
		"Fix your scripts, then reload or restart Rune."))
}
