-- Hooks
-- Event handlers: inspect or change input, output, prompts, and input echo, and
-- react to client events. Several handlers per event, in priority order.
--
-- Go fires the events (Engine.callModule / notify); this file owns the
-- handler registry and how each event chains its handlers' results.
--
-- API:
--   rune.echo(text)                        -- print, then fire "echo"
--   rune.hooks.on(event, handler, opts?)   -- returns a handle
--   rune.hooks._call(event, ...)           -- internal: run an event's chain
--   rune.hooks.has(event)  rune.hooks.count(event?)  rune.hooks.clear(event?)
--   rune.hooks.list()                      -- {event, priority, name, ...}
--   + shared management (get, enable, disable, toggle, remove,
--     remove_group); see registry.lua
--
-- Options (beyond name, group):
--   priority = 50   -- lower runs first
--
-- Notes:
--   Data-flow events chain results:
--     "input"   (text, context) -- a string rewrites, false consumes.
--                context.mode is "command" or "verbatim"; context.hidden
--                is true while the server hides input (a password prompt)
--     "output"  (line)          -- false gags, a string rewrites
--     "prompt"  (line, confirmed) -- confirmed is false for a partial
--                line, true for a GA/EOR-confirmed prompt
--     "input_echo" (text)       -- the local echo of typed input: false
--                hides, a string rewrites; the core input-echo-style
--                handler adds the "> "
--   Notification events ignore return values: ready, connecting,
--   connected, disconnecting, disconnected, reloading, reloaded, loaded,
--   error, callback_error, quarantined, update_available, input_changed,
--   window_size_changed, sent (one game line queued while input is visible),
--   gmcp (package, data, raw; a catch-all beside
--   rune.gmcp.on), gmcp_enabled, echo (text; a script called rune.echo).

local gray = rune.style.gray

-- A failing handler is reported under this label. Built only on failure.
local function hook_label(entry)
    return "Hook " .. entry.event .. " " ..
        (entry.name and ('"' .. entry.name .. '"') or ("#" .. entry.id)) ..
        (entry.source and (" @" .. entry.source) or "")
end

local registry = rune._registry.new{
    kind = "hook",
    options = { priority = "number" },
    index_by = "event",
    label = hook_label,
}

-- Per-event dispatch lists (event -> sorted entries), so rune.hooks._call
-- doesn't scan unrelated events on every line.
local by_event = registry.indexed
local no_handlers = {}

-- Public API

rune.hooks = registry:expose()

-- Attach a handler to an event. Returns its handle.
function rune.hooks.on(event, handler, opts)
    if type(event) ~= "string" then
        rune._raise("rune.hooks.on: event must be a string")
    end
    if type(handler) ~= "function" then
        rune._raise("rune.hooks.on: handler must be a function")
    end
    return registry:add({
        event = event,
        action = handler,
    }, opts, "rune.hooks.on")
end

-- List all registered handlers
function rune.hooks.list()
    return registry:list(function(row, entry)
        row.event = entry.event
        row.priority = entry.priority
    end)
end

-- Remove user handlers for an event (or all events) and restore Rune's
-- own handlers there.
function rune.hooks.clear(event)
    if event == nil then
        return registry:clear()
    end
    registry:clear(function(entry)
        return entry.event == event
    end)
end

-- Check if any handlers are registered for an event
function rune.hooks.has(event)
    return by_event[event] ~= nil
end

-- Count handlers for an event, or all handlers
function rune.hooks.count(event)
    if event then
        return by_event[event] and #by_event[event] or 0
    end
    return registry:count()
end

-- Dispatch
--
-- Each handler runs directly through rune._guarded_call (not registry:call:
-- this runs for every handler on every line, and the extra frame is
-- measurable). A failing handler emits callback_error (and quarantined on
-- disable) and returns nil (pass through); failures inside those hooks fall
-- back to direct echo to avoid recursion.

-- Give each input handler its own read-only context.
local function reject_input_context_write()
    rune._raise("rune.hooks: input context is read-only")
end

-- One shared metatable per (mode, hidden) pair.
local input_context_metatables = {}
for _, mode in ipairs({ "command", "verbatim" }) do
    input_context_metatables[mode] = {}
    for _, hidden in ipairs({ true, false }) do
        input_context_metatables[mode][hidden] = {
            __index = { mode = mode, hidden = hidden },
            __newindex = reject_input_context_write,
            __metatable = false,
        }
    end
end

local function input_context(mode, hidden)
    local by_hidden = input_context_metatables[mode] or input_context_metatables.command
    return setmetatable({}, by_hidden[hidden == true])
end

-- Output and prompt chain Line objects; strings replace the object seen by
-- later handlers, and false gags it. Only prompt receives a second argument.
local function line_chain(event, handlers, line, confirmed)
    local is_prompt = event == "prompt"
    if is_prompt and #handlers > 0 and type(confirmed) ~= "boolean" then
        rune._raise("rune.hooks._call: prompt requires an explicit confirmed boolean")
    end
    for _, entry in ipairs(handlers) do
        if registry:active(entry) then
            local _, result
            if is_prompt then
                _, result = rune._guarded_call(hook_label, entry, entry.action, line, confirmed)
            else
                _, result = rune._guarded_call(hook_label, entry, entry.action, line)
            end
            if result == false then
                return "", false
            elseif type(result) == "string" then
                line = rune.line.new(result)
            end
        end
    end
    return line:raw(), true
end

-- Input echo chains display text; false hides it.
local function text_chain(_, handlers, text)
    for _, entry in ipairs(handlers) do
        if registry:active(entry) then
            local _, result = rune._guarded_call(hook_label, entry, entry.action, text)
            if result == false then
                return "", false
            elseif type(result) == "string" then
                text = result
            end
        end
    end
    return text, true
end

-- Input chains physical lines. Reject newlines before subsequent handlers
-- can act on them, and isolate each handler's view of the canonical mode.
local function input_chain(_, handlers, text, context)
    local mode = context and context.mode or "command"
    local hidden = context and context.hidden
    for _, entry in ipairs(handlers) do
        if registry:active(entry) then
            local _, result = rune._guarded_call(hook_label, entry, entry.action, text, input_context(mode, hidden))
            if result == false then
                return false
            elseif type(result) == "string" then
                if result:find("[\r\n]") then
                    error("input rewrite must stay on one line", 0)
                end
                text = result
            end
        end
    end
    return text
end

-- Notifications preserve the full argument list, including embedded/trailing
-- nil values. Handler return values do not affect subsequent notifications.
local function notify(_, handlers, ...)
    for _, entry in ipairs(handlers) do
        if registry:active(entry) then
            rune._guarded_call(hook_label, entry, entry.action, ...)
        end
    end
end

local chains = {
    output = line_chain,
    prompt = line_chain,
    input_echo = text_chain,
    input = input_chain,
}

-- Membership is fixed for the call: registrations replace by_event's array
-- rather than mutating it. Additions wait for the next dispatch; removals
-- are honored by each chain's registry:active check.
function rune.hooks._call(event, ...)
    return (chains[event] or notify)(event, by_event[event] or no_handlers, ...)
end

-- Script output

-- True while "echo" handlers run. A handler that echoes still prints, but
-- does not fire the event again.
local in_echo_event = false
rune._on_watchdog_reset(function() in_echo_event = false end)

-- Print text to the main window, then tell "echo" handlers (log-echo).
-- Rune's own messages use rune._echo, which fires nothing.
function rune.echo(text)
    if type(text) ~= "string" and type(text) ~= "number" then
        rune._raise("rune.echo: text must be a string")
    end
    text = rune._echo(text)
    if in_echo_event then return end
    in_echo_event = true
    rune.hooks._call("echo", text)
    in_echo_event = false
end

-- Defaults

-- /hooks - List all hooks
rune.command.add("hooks", function()
    rune._registry.print_list("Hooks", rune.hooks.list(), function(h)
        return string.format("%-12s %s %s %s", h.event, gray("pri:") .. tostring(h.priority),
            gray("->"), h.name or "(anonymous)")
    end)
end, "List all hooks")
