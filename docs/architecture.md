# Rune Architecture

Rune is a terminal MUD client written in Go with Lua scripting. Go runs the
network connection, event loops, and terminal renderer. Lua scripts configure
the layout and define commands, aliases, triggers, key bindings, and bars.

## 1. Go and Lua responsibilities

- **Go:** Concurrency, TCP/Telnet parsing, terminal rendering, editing,
  timer scheduling, and file I/O.
- **Lua:** Key bindings, layout declarations, aliases, triggers, commands,
  and bar renderers.

### Example

- **Lua** binds `Ctrl+R` to the picker, passes a history snapshot as its item
  source, and restores the selected entry and navigation state.
- **Go** builds the picker rows directly from that snapshot and filters them
  for display. Script-defined pickers can supply a Lua table of items.

The snapshot shares history storage. Adding and trimming history leave existing
entries intact, so a selection still refers to the row the user saw.

Trigger matching splits the same way. Go tests a line against every trigger
pattern in one call (`rune._regex.matcher`); Lua owns which triggers exist,
their order, enable and group state, and what a match does: actions, gags,
rewrites, spans, and `once`.

## 2. System Overview

```mermaid
graph TD
    subgraph "UI Domain (Bubble Tea)"
        Input[Input Loop]
        Render[Render Loop]
        Model[UI Model]
    end

    subgraph "Core Domain (Session Loop)"
        Session[Session Orchestrator]
        PartialLine[Partial Server Line]
        Protocol[network.Protocol<br/>Session-confined]
        Lua[Lua VM]
        Timer[Timer Service]
    end

    subgraph "Network Domain"
        NetRead[TCP Reader]
        NetWrite[TCP Writer]
        Parser[Telnet Parser]
    end

    %% Data Flow
    Input -->|Ordered UIEvent: input/actions/state| Session
    NetRead --> Parser
    Parser -->|Inbound: Session-facing EventBatch| Session
    Timer -->|Msg: Tick| Session

    Session -->|Process batch| Protocol
    Protocol -->|Ordered effects| Session
    Session --> PartialLine
    Session -->|Update: LayoutTree/Bars/Content| Model
    Session -->|Connection-scoped write| NetWrite
    Session -->|Exec| Lua
```

## 2.1 The Session

Start in [session.go](../session/session.go). `New` prepares the client without
starting goroutines. `Run` owns one lifetime for the event loop and its workers.
It binds the optional control socket first so a name conflict appears in the shell.
The UI drains output while `runEventLoop` loads Lua, starts serving control
requests and enters `processEvents`. When the UI returns, `Run` cancels the
loop and waits for it to finish before closing the socket and Lua VM.

The terminal shows `Loading...` while scripts run. After the Lua `ready` hook,
Session queues the initial presentation followed by a message enabling input.
Until the model handles that message it ignores typing, pastes and scrolling.
Ctrl+C still requests shutdown. A broken `init.lua` leaves input available for
`/reload`.

[boot.go](../session/boot.go) loads the core and user scripts on startup and
reload. The first successful core load also runs the update check and handles
the CLI connection target. If the core fails to load, a successful reload
can finish those steps. Later reloads leave the current connection alone.

### The event loop

After boot, only `Session.processEvents` and its handlers mutate session state
or call Lua. Workers send typed results back to the loop. The first `select`
gives pending UI events priority during server floods. The second waits for
any source or cancellation. Each channel preserves FIFO order.

| Lane | Carries | Handler |
|---|---|---|
| `ui.Events()` | One ordered stream of `ui.UIEvent`: draft changes, `InputSubmittedMsg`, binds, picker results, and view state | `handleUIEvent` |
| `net.Inbound()` | Connection established, data batches and remote disconnect, in order for each connection ID | `handleNetworkEvent` |
| `timerEvents` | Due Lua timers | `handleTimerEvent` |
| `barTicker` | 250ms bar update tick (local to `processEvents`) | `handleBarTick` |
| `sessionEvents` | Typed results of Session-owned background work (`connectFailed`, `httpFinished`) and opt-in IPC control requests (`ctlStatusReq`, `ctlSendReq`, `ctlOutputReq`, `ctlFollowReq`, `ctlUnsubscribe`) | `handleSessionEvent` |

[input.go](../session/input.go) reconciles UI edits with Lua changes, runs
submitted lines, and records command history.
[inbound.go](../session/inbound.go) applies Telnet events and uses
[prompt.go](../session/prompt.go) to track partial lines and displayed prompts.

Each handler [publishes changed UI snapshots](../session/presentation.go)
once when it returns. A Lua callback can request a reload while it runs.
The loop waits for that callback and its event to finish before replacing
the VM. The reload publishes its own snapshots before the next event.

### Shutdown

During startup, cancellation quits the UI so a script waiting for space
in the output queue can finish.
Once the loop is running, it finishes the current handler before quitting
the UI. An external editor can therefore delay shutdown until it restores
the terminal.
The loop signals completion separately from cancellation so an IPC `/quit`
can still deliver its reply. Session joins its workers before closing Lua.

## 2.2 The UI (Presentation and Input Mechanics)

The UI layer (built with Bubble Tea) owns terminal interaction mechanics, not
application policy.

- **Interaction mechanics:** It owns editing, draft editor mode, picker and search
  modes, output scrolling, wrapping, and render throttling.
- **Application policy:** Lua decides which binds, bars, layouts, triggers, and
  commands exist. The UI never calls Lua directly.
- **Push Architecture:** It renders based entirely on state snapshots pushed to it by the Session.
- **Ordered events:** It sends typed actions and state changes (for example
  `ExecuteBindMsg`, `InputChangedMsg`, `PickerSelectMsg`, and `InputSubmittedMsg`)
  through one bounded `Events()` channel.

The model sends through [sessionEvents](../ui/tui/events.go), which owns
the buffered channel’s delivery and retry rules. It checks
that the whole action fits before posting any of its events. Only Session can
change the remaining capacity during the send, by freeing more space.
If there is too little room, the UI keeps the draft and picker intact and
shows a warning. Session handles the accepted events individually in order.

Window size and search activity are reported immediately when they change.
If the queue is full, the next render tick retries the latest values without
forcing a redraw. Submissions, Lua binds, and editor requests first offer
pending size, search, and draft changes so they cannot overtake those reports.
The UI also reports pending window and search changes before a fresh draft
edit, since Lua draft hooks can read both. Scroll state follows the rendered frame.

## 2.3 The Lua Engine

A wrapper around the scripting seam in `script/`, which the Lunar backend
implements by default and the LuaJIT backend implements under `-tags luajit`.

- **Single Host interface:** The Engine depends on one `lua.Host` interface (`lua/host.go`). Session exposes it through an unexported `luaHost` adapter (`session/host.go`) that delegates to Session and its storage services. Tests substitute a mock Host.
- **Reactivity:** The Engine updates `rune._state` whenever system state changes (connection, scroll position). Scripts read it through `rune.state`, a read-only proxy defined in Lua, to render UI elements reactively.
- **Submitted lines:** Keyboard submissions and normal control sends share `Session.runInputLines` in `session/input.go`. The loop calls `Engine.ProcessSubmittedLine`, echoes the surviving text, then calls `Engine.ExecuteInputLine`. Lua expands history and runs input hooks in the first call, and executes local commands or game sends in the second. The pause between them lets Go echo the actual text before execution produces effects. See the submission flow below.
- **Trigger matching:** The trigger module builds one `Matcher` per pass (output, prompt) from its registry snapshot, rebuilt only when the snapshot changes. Each line costs one Go call that returns the matching positions and captures; Lua then visits only those positions, plus open spans, in priority order. A rewrite re-matches the rest of the pass, so later triggers see it. Regex compilation is cached per Engine and shared with `rune.regex`.
- **Config publication:** Go owns the typed config schema and defaults. Session compares the UI-facing settings from `Engine.Config()` against what the UI last received at the end of each event, publishing an update only when they differ. Startup and reload are single events, so everything core scripts, user scripts, and ready hooks set publishes as one snapshot.

## 2.4 Script Robustness

- **Watchdog**: every Go→Lua entry runs under `Engine.guard` with a budget of running time (`Engine.CallTimeout`, default 5s). Time while the process is frozen, such as system sleep, barely counts. Runaway scripts are interrupted with an error; the VM stays usable. Nested entries share the outermost budget. Host calls that legitimately block on the user (e.g. `open_editor` running `$EDITOR`) run under `Engine.pauseWatchdog`, which pauses the countdown and resumes with the remaining budget.
- **Handler isolation**: `rune.hooks._call` runs each handler under `pcall`; a throwing handler is reported and skipped, not allowed to abort the chain.
- **Failure quarantine**: `rune._guarded_call(label, data, fn, ...)` (`lua/core/guard.lua`) tracks consecutive failures on a registry entry and disables it after 3 in a row, or at once when the watchdog interrupts it, since each repeat would stall the client for the full timeout. Used by every registry (hooks, triggers, aliases, timers, binds, bar renderers, slash commands, GMCP handlers) through `registry:call`. Commands are quarantined individually (`rune.command._dispatch`), so a broken user command cannot abort the internal input dispatcher.
- **Degraded mode**: missing hook dispatch passes authored input onward unchanged; missing input routing falls back to verbatim physical-line sends or plain command sends while preserving `/quit` and `/reload`. Output falls back to raw text. An internal dispatcher that starts and then errors is never retried through Go, because it may already have sent part of the submission.
- **Source attribution**: registrations record the registering script's `file:line` (`rune._caller_source`); it appears in error messages and the `/hooks`, `/triggers`, `/aliases`, `/timers`, `/binds`, `/bars` listings.
- **Engine-level failures** route through `Engine.reportError` → the Lua `"error"` event, with a re-entrancy guard that falls back to direct printing.

## 3. UI Architecture: The "Push" Model

To solve thread-safety issues between the UI rendering loop and the Lua execution loop, Rune uses a strict Push/Snapshot model.

### 3.1 Layout and Bars

Lua core declares the normal layout; Go provides a minimal output/input recovery
tree. The Lua parser checks table types and the exactly-one-input invariant.
`ui.NormalizeLayoutTree` validates structure and copies the declaration with
axis-aware size defaults. `ui.LayoutTree` is the shared, immutable snapshot:
containers divide space, leaves select widgets, and `hidden` is local
placement state. Pane names and region IDs address the same copy-on-write
visibility operation.

Session serializes Lua work. Presentation changes mark it dirty, and each event
handler publishes its final snapshots on return. Config, layout, bars, and binds remain
separate messages; the TUI never calls Lua during measurement or rendering.

The TUI prunes inactive nodes and measures widgets without resizing them.
The layout plan allocates rectangles and records each pane height used to
size an automatic track. When text changes, the plan checks that height at
the original width and row limit. A pane that still fills its limit can
repaint without rebuilding the layout. Fixed panes need no check unless
a parent uses their content to determine its own height.

Terminal size, layout declarations, draft edits, overlay geometry and bar
visibility can also trigger layout. The TUI applies new geometry before
moving the search selection or handling the next message. Cursor
movement updates the input window without rebuilding layout; ordinary single-line
edits and bar text changes repaint using the existing rectangles. Input compares
overlay/result geometry and draft text revisions without copying or reshaping
the draft. Draft edits remain conservative because layout may measure them at
several widths.

Search saves the output position and highlight when it opens. It previews
matches against the history available at that point. Enter keeps the preview
and Escape restores the saved view. Both moves wait for the final layout
because closing search changes the height of the output pane.

Rendering builds the screen from that layout. `Model` renders the first change
after idle immediately, then coalesces changes inside a 16ms window. Its timer
stops when nothing changes. Bubble Tea has a separate terminal flush clock.
`View` returns the last rendered screen. Scroll state is reported with the screen
that shows it, retrying if Session's queue is full. Identical prompt and bar
snapshots do not schedule a render. Input's minimum remains protected on both
axes when constraints cannot fit.

Rendering terminology distinguishes borders (widget boundaries), edges (sides
of a rectangle), and rules (positioned lines). A frame is a complete screen
update. The draft editor edits input inside Rune; an external editor runs in
`$EDITOR`. Picker and search query fields are separate from the draft editor.

All widgets measure and render content without outside borders. Layout reserves
and draws pane and input borders with the same inset rule. Input supplies only
its internal picker/search separator and labels for the surrounding borders.
Borders, dividers, and separators feed one border grid. Container boundaries are
resolved once and reused by measurement and allocation; a constrained allocation drops their seam decisions. A layout's first
render resolves junctions into positioned cells; later renders reuse those cells
with current labels. Widget content is clipped to its rectangle.
Each widget draw clears that rectangle; a full canvas clear is needed only
on the first render after layout changes. Titles cannot overwrite junctions.

All leaves implement the layout-owned `layoutWidget` interface: minimum size,
bounded height measurement, size application, and `View`. Named panes also expose
text and scroll operations.
The model owns their map and creates missing panes on first write or placement.
Every named pane is a `Pane`; the reserved `output` entry is the one
created at startup with a larger capacity, not a controller wrapping another
widget. A pane owns its prompt, scrolling, wrapping, and `Scrollback`, the
bounded ring of retained logical lines. It wraps only the lines it shows, so a
width change reflows history. Search reads the output ring using
eviction-stable sequence numbers.

The draft editor keeps one layout of wrapped rows and insertion positions until
text or width changes. Cursor movement locates an existing insertion point;
height measurement stops at eight rows and preserves the editing layout.
Incoming output does not rebuild an unchanged draft.

Bar callbacks run on Session's 250ms ticker with the terminal width. The TUI
aligns/clips their snapshots to the assigned slot. No layout-to-Lua width
feedback is needed.

Pane buffers and scrolling survive layout replacement and Lua reload. Hidden
values reset from each declaration; `is_hidden` reads local state, not ancestors.
Bar registrations survive layout replacement but are rebuilt on reload.

### 3.2 Key Bindings

- **Registration:** Lua registers a bind: `rune.bind("ctrl+r", fn)`.
- **Sync:** Session pushes an `input.Bindings` snapshot to the UI.
- **Naming:** `keyToString` (`ui/tui/keys.go`) gives each press one name that does not depend on the keyboard protocol or numpad mode: numpad keys by physical name, text-typing presses (Shift-only, or Ctrl+Alt as AltGr) by their text, everything else by Bubble Tea's keystroke. `keys_test.go` checks this against raw bytes from each encoding.
- **Detection:** When a key is pressed, the UI checks this map.
  - **If Bound:** Within the current context, the UI executes named input actions locally or sends callbacks as an `ExecuteBindMsg` to Session. Disabled bindings are consumed.
  - **If Unbound:** The UI handles it normally (for example, typing text).

### 3.3 The Generic Picker

Input owns result placement, input placement, height measurement, and
separator rules. Picker and Search supply result rows and query state.
The renderer joins Input's separators to surrounding layout dividers.

- **Modal mode:** History and alias pickers show results above their filter
  field. The command draft is hidden and preserved while the picker is open.
- **Inline mode:** Slash-command suggestions appear above the active command
  field and filter from its text.
- **Search:** Find shows matching scrollback rows and navigation help above
  its query field. The selected match controls the output window position.

**Flow:**

1. Lua calls `rune.ui.picker.show({ items=..., mode="inline" })`.
2. Session passes `ui.PickerOptions`, including a callback ID, to `UI.ShowPicker`, which sends the options directly to the TUI model.
3. UI renders the picker.
4. User selects an item.
5. UI sends `PickerSelectMsg` (with the ID) back to Session.
6. Session executes the stored Lua callback.

Inline Tab posts the completed draft before the selection. Inline submission
posts the selection before the command. Each pair must fit together. Escape
and forced replacement dismiss immediately. If Session is busy, the UI keeps
the exact cancellation IDs and retries them on render ticks. Each cancellation
only releases its own Lua callback, so unrelated actions can proceed while
cleanup is pending.

## 4. Networking & Telnet

Rune implements a bespoke Telnet parser (`network/telnet.go`) ported from
`libmudtelnet`. Networking has two explicit ownership domains:

- **Transport:** `TCPClient` owns TCP/TLS, the read and write goroutines, Telnet
  framing, and MCCP read-source changes. `Parser.receive` returns the
  Session-facing events alongside any MCCP2 activation remainder; `TCPClient`
  publishes any remaining events from one read as one `EventBatch` of owned
  copies before switching the read source to zlib decompression. An MCCP-only
  read publishes no batch. Events are never expanded into independently
  scheduled channel messages. The reader publishes `InboundConnected` before
  reading any bytes, so Lua sees the connected state and runs the `connected`
  hook before the first greeting or prompt. Each batch carries the transport's
  TLS status for identity negotiation. Failed dials have no reader and report
  their error through `sessionEvents`.
- **Protocol:** Session creates one `network.Protocol` per connection and is
  the only goroutine that calls it. It owns application-visible Telnet state
  such as local echo, GMCP, identity negotiation, and NAWS. Its `Process`
  method walks a complete batch synchronously in wire order and emits effects
  back while Session is handling that batch.

MCCP activation remains a transport concern because decompression must begin
before the next socket read. The transport consumes the activation marker and
preserves every other event in its original batch order. All socket writes go
through the connection's one writer. Session supplies the expected connection
ID to `SendLine` or `SendFrame`, so checking the active connection and queuing
the write is one operation.

### 4.1 Server text lifecycle

TCP read boundaries do not delimit lines or confirm prompts. `Username:` may be
a complete login prompt or the first part of a longer line. A batch boundary
only gives Rune a safe point to display the partial line as it stands; Rune
does not use a timer or prompt pattern to guess the final classification.

The parser records ordered Telnet facts: application data, commands,
negotiation transitions, subnegotiations, and required reply frames. It does
not assemble lines or classify prompts. `network.Protocol` translates those
facts into ordered effects such as server data, GA, EOR, GMCP messages, and
outbound Telnet frames. Session consumes each effect before `Process` advances
to the next one, so protocol state changes, Lua callbacks, and writes all see
one coherent wire order.

Session owns `partialLine`, a `partialLineBuffer`: the sole assembler of
server lines. Its event-loop goroutine joins data across batches and recognizes
CRLF, LFCR, LF, and bare CR. CR terminates the line immediately, including at
the end of an event or batch; an optional following LF is swallowed even when
it arrives in a later event or batch. Because the buffer and Protocol are
confined to Session, neither needs a mutex.

A line is the raw bytes between delimiters; a delimited line is output even
when it prints nothing (`\x1b[0m\r\n` is a blank line). The bytes after the
last delimiter form a partial line only when they have content: a byte
outside every escape sequence that is not a terminal control
(`text.HasContent`). Content-free bytes, such as a color reset or an escape
split across reads, are the start of the next line. They are never observed,
confirmed, committed, or discarded as a prompt; they stay buffered until a
connection change and appear unchanged at the start of the next line's raw
text. Every prompt rule below applies only to a partial line with content.

Session turns those facts into Rune events:

| Observation | Session behavior |
|---|---|
| A batch delivers server data and ends with a non-empty partial line | Replace the prompt overlay and call `prompt(line, false)`. This cumulative observation may repeat across batches. |
| A line delimiter arrives | Consume the completed line through `output` exactly once. Output and multi-line triggers see it. |
| A GA/EOR prompt boundary follows server data in the same batch | Consume the non-empty partial line through `prompt(line, true)` without first exposing it as `confirmed = false`. |
| A prompt boundary arrives in a later batch | Consume the previously observed partial line through `prompt(line, true)`. Empty boundaries do nothing. |
| The user submits anything | Apply the atomic post-submit draft and finish the partial line; then run input hooks before local echo, history, aliases, or slash commands. |
| A programmatic game send is accepted | Queue the write immediately. Finish the partial line after the active `network.EventBatch` has installed its final rewrite or gag. |
| The connection ends or changes | Finish the partial line at once, then drop the rest of the batch and all connection-scoped state. |

Each trigger selects one stream: text may first reach prompt triggers while
partial and later reach output triggers if CR/LF completes it. A partial
observation never runs output triggers or changes span state. A GA/EOR-confirmed prompt closes
open spans before prompt hooks run. Finishing a partial line on submission or
an accepted game send commits its already processed overlay and closes spans;
it does not run the prompt hook again. A send with no partial line leaves open
spans alone.

Every submission closes any active partial-line display, regardless of whether
an input hook consumes it, whether it is a slash command, connection state, or
a later send failure. Session processes each physical line through input hooks,
echo, and dispatch. A `false` result suppresses that line's history, echo, and
dispatch; later lines still run. Session records the surviving lines together
after processing. History expansion reads current history, including explicit script additions.
Separately, Lua actions
from aliases, triggers, timers, and other callbacks finish the partial line
only when the connection accepts their game send. Deferring that finish to the
end of the active batch keeps the wire write immediate while letting the
callback that sent it rewrite or gag the visible line before it is committed.
During inbound processing, `activeBatch` points to the `inboundBatch` for
one `network.EventBatch`; it records whether server data arrived since the
last prompt boundary and whether an accepted send owes a partial-line finish.
Only after the complete batch has run
does Session publish any remaining partial observation and perform the owed
finish; multiple accepted sends still finish the line once. A failed game send
and protocol traffic such as GMCP, NAWS, and Telnet negotiation do not finish
server text.

If the partial text was really the beginning of a fragmented ordinary line,
submitting input or accepting a game send commits that visible prefix; later
server text begins a new line. This is the explicit trade-off for immediate
partial-line display without a timer or per-MUD prompt pattern.

The control socket keeps the latest sanitized, pre-hook partial line outside
its transcript ring. A completed line replaces it, GA/EOR confirms it, and
finishing the partial line commits it as a prompt. Only transcript entries
advance the replay cursor. The UI overlay keeps the Lua-processed display
text and tracks whether it is active and confirmed.

A submission's local echo is printed when Session handles the submission. Since
UI events go first, that is after all server text already displayed and before
any batch still queued: the echo marks what the user had seen when they acted.
Session does not hold echoes to restore socket arrival order; like other MUD
clients, it echoes at send time.

A connection change (server close, disconnect, or connect, including one a
callback makes mid-batch) finishes the partial line before resetting
connection state: server text processed before the change stays in
scrollback exactly as displayed, and nothing from the old connection is
written after it. A deferred send finish then has nothing left to commit, and
data later in the same batch is dropped. Open spans with no committed text are
discarded without firing.

### 4.2 Supported options

The default compatibility table advertises only implemented options: Echo, SGA, EOR, TTYPE/MTTS, NAWS, CHARSET, NEW-ENVIRON/MNES (identity responders in `network/negotiate.go`, pure functions with byte-exact tests), MCCP2 (zlib read path in `client.go`; the source is a byte-exact `bufio.Reader`, so a clean stream end resumes plain telnet), and GMCP (option 201; framing and JSON conversion in Go, policy in `gmcp.lua`). MCCP3, MSSP, ZMP, and Linemode stay refused. The parser accepts subnegotiations for options enabled on either side (server-offered GMCP/MCCP are remote; client-answered TTYPE/NAWS are local).

### 4.3 Ordered negotiation and GMCP

Protocol effects are handled as they are produced; Session does not prequeue
all replies or collapse a batch to its final negotiation state. For example,
if one batch contains `WILL GMCP`, a GMCP payload, and `WONT GMCP`, Rune queues
`DO GMCP`, marks GMCP active, runs `gmcp_enabled` (whose Lua policy queues
`Core.Hello`, plus `Core.Supports.Set` when the configured support set is
non-empty), dispatches the payload and any handler
writes, then queues `DONT GMCP` and marks GMCP inactive. Splitting those bytes
across arbitrary TCP reads has the same ordered result.

`network.Protocol` is the authoritative source for whether GMCP and local
echo are active. Session asks it to build an outbound GMCP frame and rejects
the request when that connection has not negotiated GMCP. Parser compatibility
state remains private framing bookkeeping; application code does not query it
as protocol state.

## 5. Design Patterns Used

### 5.1 The Adapter Pattern

The `ui/tui/tui.go` file acts as an adapter, converting the Bubble Tea `Update`/`View` model into the channel-based API expected by the Session.

### 5.2 The Observer Pattern (Reactive State)

`rune.state` in Lua serves as an observable state store. Go pushes updates to the `rune._state` table behind it; Lua reads from it during render cycles.

### 5.3 Typed Message Passing

Work entering Session is data, not a callback into hidden code. The UI publishes
`UIEvent` values and Session-owned workers publish `sessionEvent` completion
values. The Session loop interprets both and serializes every application-state
or Lua mutation. Dial and HTTP work share the Session's Run context, so stopping
the Session also stops producers waiting to publish a result. Engine assigns
HTTP and picker callback IDs that never repeat across `/reload`, so a result
from before a reload matches no callback in the rebuilt VM.

## 6. Directory Structure

- `cmd/rune/`: Entry point and `rune ctl` CLI
- `ctl/`: Opt-in local IPC control protocol (HTTP+JSON over Unix domain socket, ring buffer, client)
- `paths/`: Config and state dir resolution (XDG/APPDATA) and `~` expansion for user-given paths
- `input/`: Input submission types and cursor conversions
- `lua/`: Scripting engine, `rune._*` primitive registration, embedded Lua core (`lua/core/`). `Engine.LoadCore` runs the core files in the order listed by `coreOrder` (`lua/core.go`); a file loads after everything it uses at load time.
- `network/`: TCP and Telnet logic
- `storage/` owns the active log, profile files, and the durable stores: `store.json` for scripts and `worlds.json` for bookmarks. Each store edit locks and re-reads the file, then changes one key, so clients sharing a config directory keep each other's data. Edits become visible only after atomic replacement succeeds. A failed read or failed corrupt-file backup disables writes until restart. The update cache shares the JSON file writer.
- `session/`: Main application controller (exposes `lua.Host` via `session/host.go`)
- `text/`: Line type, ANSI stripper, degraded-path colors
- `timer/`: Timer scheduling service
- `version/`: Version number, single-sourced for `/version` and TTYPE/MNES
- `ui/`: UI interface and messages
  - `tui/`: Bubble Tea implementation: model, layout, rendering, and widgets (Input, Pane, Picker, Search, Bar)

### Drafts, submissions, and lines

A **draft** is the editable text, cursor, and Command/Verbatim mode owned by the
UI. A **submission** is the immutable block the user asked Rune to execute.
A **line** is one physical line selected from that block. Session mirrors draft
text and cursor so Lua can inspect them without calling the UI goroutine.

Script edits (`rune.input.set`, `set_cursor`) update the mirror immediately and
carry an increasing revision to the UI. Every draft report the UI sends back
names the latest revision it had applied, and Session ignores reports with an
older one: they describe text that the newer edit replaces on screen. Applying
a script edit sends nothing back, since Session already mirrors it. Built-in
editing actions such as `input.delete_word` run in the UI and need no round
trip at all.

The default `/` binding inserts the slash locally and then asks Lua for command
choices. The picker filters the current draft when it arrives. It is discarded
if the user has already submitted, moved on to arguments, or left the command.
A script that rebinds `/` controls the key as usual.

For an accepted keyboard submission, `Session.submit` runs these steps.

1. Mirror the draft left after Enter, then finish the displayed partial prompt.
2. Notify `input_changed` observers if the draft text changed.
3. Select physical lines with `Submission.Lines`: multiline Command input skips
   blank lines; Verbatim preserves them; an empty single-line Enter still runs.
4. In `runInputLines`, call `ProcessSubmittedLine` for each line. Lua's `_process_submitted_line`
   expands history in Command mode, then runs the input hooks in either mode.
   A string replaces the text; `false` consumes that line. Record surviving
   text for history, echo it, then call `ExecuteInputLine`.
5. Save the visible surviving lines as one history entry with the submission's mode.

Normal IPC sends enter the same loop at step 4. They leave the draft and
history alone, use a distinct IPC echo, and capture the output cursor after
the first surviving line's echo and before its execution. Both paths suppress
echo for hidden input. Raw IPC sends bypass the loop and write directly.

`ExecuteInputLine` calls Lua's `_execute_input_line`: Verbatim sends literally,
a leading slash command runs locally, and other text goes through `rune.send`.
`rune.send` executes separators, repeats, and aliases. `rune.send_raw` splits
literal physical lines and stops at the first send failure. Neither public
send API runs interactive history expansion, input hooks, input echo, or
history recording.

The whole draft notification and line loop share one watchdog budget through
`Engine.BeginExecution`. Preparation errors are separate from consumed lines:
line-local errors are reported and later lines continue; deadline exhaustion
stops the submission. Ordinary command errors are isolated in Lua. An internal
execution failure stops the remaining lines and is never retried, since it may
already have sent commands. Missing Lua entry points retain the small recovery
fallback. Without the dispatcher, only `/quit` and `/reload` work locally. Rune
withholds every other command-mode line starting with `/`, even at password
prompts. Verbatim input stays literal.
`/quit` stops subsequent lines; `/reload` waits until submission ends.
History is saved after execution, even if a send failed. Hooks do not see the
current entry; expansion and public reads do see explicit script additions.

Draft edits flow one way per owner:

- User edits travel UI → Session. Session mirrors the text and cursor and
  notifies `input_changed` observers. If the queue fills, the UI remembers
  whether text or just the cursor changed. It retries from the editor on the
  next render tick. A text report includes the latest cursor and revision.
  A Session edit replaces any pending text, while a cursor move leaves
  pending text intact.
- Session applies script edits, history recalls and external-editor results
  through one path. It updates the draft, cursor and revision, queues the UI
  update, then notifies observers synchronously if the text changed. A history
  recall can restore the mode even when the text is unchanged. A text
  replacement supersedes older reports. A newer cursor move only overrides
  the position, using the same rune offset that Session sent to the editor.
- Submission carries its following draft and the revision the UI had applied.
  If a picker callback replaced the text after Enter, Session preserves that
  replacement and still executes the submitted command.

Script draft edits normalize CRLF and CR to LF using the same rule as the
rune-based draft editor. Observers can edit the draft again; nested callbacks execute
synchronously under the enclosing watchdog. The `input_changed` event name and
public `rune.input` APIs remain unchanged.

The draft editor preserves draft structure independently of its submission mode.
Text that opens the draft editor initially selects Verbatim; an explicit mode choice persists
for the draft. `rune.bind` registers callbacks and named input actions in one
registry. The input field resolves the input action once per key from the same
binding snapshot used for callback membership and hints. Modal overlays capture
keys; the draft editor retains its editing mechanics. Missing core bindings use Go
recovery defaults; a successful empty snapshot means no bindings.

The UI validates Command text before queueing so rejected submissions retain
their draft. Session also validates admission, and the Engine checks hook
results at the scripting boundary. `input.Line` carries one physical line and
its unchanged mode. Physical newlines in hook replacements are rejected before
later handlers run; final Command replacements must be valid command text.

### JSON conversion

`lua/api_json.go` converts JSON text and Lua values for `rune.json`,
GMCP, and durable storage. The public JSON API uses strict validation and
bounded conversion; GMCP and storage select their existing compatibility
policy. GMCP still owns raw-control-byte repair and its protocol-specific
nesting check.

`lua/core/json.lua` owns the public null value and private weak table-kind
marks. Encoding streams JSON directly from Lua values across `script.TableView`
in a single pass, consulting the weak marks table and null sentinel without
building intermediate shadow trees. Decoding uses tagged container trees so the
script backend interface carries nulls and empty arrays without losing their
identity. Both VM backends use the same implementation; generic `script.Tree`
conversion and existing GMCP callback values stay unchanged.
HTTP carries strings and does not infer a JSON body or response.
