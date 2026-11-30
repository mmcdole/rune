package lua

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/mmcdole/rune/internal/paths"
	"github.com/mmcdole/rune/script"
	"github.com/mmcdole/rune/text"
	"github.com/mmcdole/rune/ui"
	"github.com/mmcdole/rune/version"
)

// DefaultCallTimeout bounds each entry into the Lua VM. A script that
// exceeds it (e.g. an accidental infinite loop) is interrupted with an
// error instead of hanging the event loop forever.
const DefaultCallTimeout = 5 * time.Second

// Engine drives Rune's scripting environment through the engine-neutral
// script seam. It is a pure mechanism: it knows how to run Lua code and
// expose APIs. It does NOT know about core scripts, config dirs, or
// boot sequences.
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
	// to the defaults; each change notifies the host.
	config Config

	// Re-applied after every Init so reloads keep it visible.
	configDir string

	// Watchdog
	CallTimeout time.Duration // Time budget per Lua entry; see DefaultCallTimeout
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
}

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
		CallTimeout:  DefaultCallTimeout,
	}
	e.registerAPIs()
	return e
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
	_, found, err := e.vm.CallModule("rune", "_quarantine_runaway", 0)
	if disarmErr := e.setDeadline(time.Time{}); err == nil {
		err = disarmErr
	}
	if err != nil {
		e.host.Print(text.Red("[Error] quarantine runaway script: " + err.Error()))
	} else if !found {
		e.reportCoreBroken()
	}
}

// guard bounds a single Lua entry, reusing an enclosing execution scope.
func (e *Engine) guard(fn func() error) (err error) {
	finish := e.BeginExecution()
	defer func() { err = finish(err) }()
	if e.deadlineExceeded() {
		return context.DeadlineExceeded
	}
	return fn()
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
	return nil
}

// Close cleans up the VM.
func (e *Engine) Close() {
	e.host.TimerCancelAll()
	e.vm.Close()
}

// OnTimer handles wake-up calls from Session by dispatching to the
// Lua timer module, which owns the id -> callback mapping. Ids from a
// previous VM generation (or cancelled mid-flight) are ignored there.
func (e *Engine) OnTimer(id int) {
	if err := e.guard(func() error {
		_, _, err := e.vm.CallModule("rune.timer", "_fire", 0, id)
		return err
	}); err != nil {
		e.reportError("timer callback", err)
	}
}

// SetConfigDir exposes the config directory to scripts as
// rune.config_dir. Set as data, not generated source, so arbitrary
// path characters cannot break or inject code.
func (e *Engine) SetConfigDir(dir string) {
	e.configDir = dir
	e.vm.SetModuleField("rune", "config_dir", dir)
}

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

// callHooks dispatches through rune.hooks.call; found=false means the
// hook system is unavailable (core failed to load or was clobbered).
func (e *Engine) callHooks(nret int, args ...any) ([]script.Result, bool, error) {
	var results []script.Result
	var found bool
	err := e.guard(func() error {
		var callErr error
		results, found, callErr = e.vm.CallModule("rune.hooks", "call", nret, args...)
		return callErr
	})
	return results, found, err
}

// OnEcho runs the echo hook. The core adds styling; user hooks may rewrite or
// hide the result.
func (e *Engine) OnEcho(in string) (string, bool) {
	// Echo is a presentation boundary. Preserve canonical submission bytes
	// elsewhere, but never let pasted terminal controls reach either Lua
	// styling or the degraded Go fallback as executable sequences.
	in = text.VisualizeTerminalControls(in, true)
	fallback := text.Green("> " + in)

	results, found, err := e.callHooks(2, "echo", in)
	if !found {
		e.reportCoreBroken()
		return fallback, true
	}
	if err != nil {
		e.reportError("echo dispatch", err)
		return fallback, true
	}

	modified, show := results[0], results[1]
	if show.False() {
		return "", false
	}
	return modified.String(), true
}

// OnOutput handles server text.
func (e *Engine) OnOutput(line text.Line) (string, bool) {
	results, found, err := e.callHooks(2, "output", script.Obj{Type: "line", Payload: &line})
	if !found {
		e.reportCoreBroken()
		return line.Raw, true
	}
	if err != nil {
		e.reportError("output dispatch", err)
		return line.Raw, true
	}

	modified, show := results[0], results[1]
	if show.False() {
		return "", false
	}
	return modified.String(), true
}

// OnPrompt dispatches a prompt observation of the partial line through the
// "prompt" hook chain and returns the display text: the final rewrite, or ""
// when a handler gagged it. Dispatch failures fall back to the raw line.
func (e *Engine) OnPrompt(line text.Line, confirmed bool) string {
	results, found, err := e.callHooks(2, "prompt",
		script.Obj{Type: "line", Payload: &line}, confirmed)
	if !found {
		e.reportCoreBroken()
		return line.Raw
	}
	if err != nil {
		e.reportError("prompt dispatch", err)
		return line.Raw
	}

	modified, show := results[0], results[1]
	if show.False() {
		return ""
	}
	return modified.String()
}

// FlushSpans fires and closes every open multi-line trigger span; the
// triggers themselves survive.
func (e *Engine) FlushSpans() {
	if err := e.guard(func() error {
		_, _, err := e.vm.CallModule("rune.trigger", "_flush_spans", 0)
		return err
	}); err != nil {
		e.reportError("span flush", err)
	}
}

// DiscardSpans drops every open multi-line trigger span without firing it.
func (e *Engine) DiscardSpans() {
	if err := e.guard(func() error {
		_, _, err := e.vm.CallModule("rune.trigger", "_discard_spans", 0)
		return err
	}); err != nil {
		e.reportError("span discard", err)
	}
}

// OnGMCP dispatches a GMCP message to Lua: the raw JSON is decoded
// into a Go tree so handlers receive a real Lua value, plus the
// original raw text for anyone who wants it. Malformed JSON is
// reported once and the message dropped - a broken server message
// must not take anything else down.
func (e *Engine) OnGMCP(pkg, raw string) {
	var value any
	if raw != "" {
		decoded, err := decodeJSON(escapeRawJSONControlsInStrings(raw), gmcpJSON)
		if err != nil {
			e.reportError("gmcp "+pkg, fmt.Errorf("malformed JSON: %w", err))
			return
		}
		value = decoded
	}

	if err := e.guard(func() error {
		_, _, err := e.vm.CallModule("rune.gmcp", "_dispatch", 0, pkg, script.Tree{V: value}, raw)
		return err
	}); err != nil {
		e.reportError("gmcp dispatch", err)
	}
}

// escapeRawJSONControlsInStrings tolerates servers which put terminal control
// bytes directly in JSON strings instead of encoding them. Aardwolf does this
// with ANSI ESC bytes in colored Comm.Channel messages. Escaping them for the
// decoder preserves the bytes in the decoded value; OnGMCP still passes the
// original text to handlers as raw.
//
// Controls outside strings and controls following a JSON escape introducer are
// left alone so otherwise malformed JSON remains malformed.
func escapeRawJSONControlsInStrings(raw string) string {
	const hex = "0123456789abcdef"

	inString := false
	escaped := false
	last := 0
	var repaired strings.Builder

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}

		if escaped {
			escaped = false
			continue
		}
		switch {
		case c == '\\':
			escaped = true
		case c == '"':
			inString = false
		case c < 0x20:
			repaired.WriteString(raw[last:i])
			repaired.WriteString(`\u00`)
			repaired.WriteByte(hex[c>>4])
			repaired.WriteByte(hex[c&0x0f])
			last = i + 1
		}
	}

	if last == 0 {
		return raw
	}
	repaired.WriteString(raw[last:])
	return repaired.String()
}

// notify dispatches a fire-and-forget event through the Lua hook registry.
func (e *Engine) notify(event string, args ...any) {
	callArgs := make([]any, len(args)+1)
	callArgs[0] = event
	copy(callArgs[1:], args)

	_, found, err := e.callHooks(0, callArgs...)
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

func (e *Engine) registerAPIs() {
	// Data fields (not API): the client version, single-sourced from
	// the version package so TTYPE/MNES and /version cannot drift, and
	// the scripting engine this binary was built with.
	e.vm.RegisterModule("rune", nil, map[string]any{
		"version": version.Number,
		"engine":  Backend(),
	})

	registerLineType(e.vm)
	e.registerCoreFuncs()
	e.registerTimerFuncs()
	e.registerRegexFuncs()
	e.registerJSONFuncs()
	e.registerUIFuncs()
	e.registerStateFuncs()
	e.registerConfigFuncs()
	e.registerLayoutFuncs()
	e.registerBindFuncs()
	e.registerBarFuncs()
	e.registerPickerFuncs()
	e.registerHistoryFuncs()
	e.registerInputFuncs()
	e.registerSessionFuncs()
	e.registerStoreFuncs()
	e.registerLogFuncs()
	e.registerGMCPFuncs()
	e.registerHTTPFuncs()
}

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
