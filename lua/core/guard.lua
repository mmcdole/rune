-- Guard
-- How every user callback runs: protected, attributed, and quarantined
-- when it keeps failing. The Lua side of Go's Engine.guard.
--
-- Go owns the watchdog deadline and calls rune._quarantine_runaway after
-- interrupting a runaway entry; this file owns failure counting, the
-- notices, and source attribution.
--
-- API (internal):
--   rune._guarded_call(label, data, fn, ...) -- run fn protected; ok, result
--   rune._format_callback_error(info)        -- default error notice line
--   rune._format_quarantined(info)           -- default quarantine notice line
--   rune._caller_source()                    -- "file:line" of the user frame
--   rune._raise(message)                     -- error at the user's frame
--   rune._on_watchdog_reset(fn)              -- register cleanup for watchdog aborts
--
-- Notes:
--   Three consecutive failures disable an entry; one watchdog interruption
--   disables it at once. Enabling the entry again resets the count.
--   Failures emit "callback_error" and quarantines emit "quarantined"; errors
--   while emitting either event fall back to direct echo to avoid recursion.

local MAX_CONSECUTIVE_FAILURES = 3
local red, yellow = rune.style.red, rune.style.yellow

-- Entries currently inside guarded_call, outermost first. Lunar raises on
-- every instruction past the watchdog deadline, so an interrupted call never
-- pops its entry; rune._quarantine_runaway reads and clears what is left.
local active_labels = {}
local active_entries = {}

-- Set when LuaJIT's pcall catches a watchdog timeout inside guarded_call, so
-- quarantine runs under Go's fresh deadline in rune._quarantine_runaway.
local pending_runaway

-- True while dispatching callback_error or quarantined hooks; nested failures
-- echo directly instead of recursing.
local in_guard_event = false

-- Cleanup callbacks for call-scoped Lua state (such as rune.send's expansion
-- budget) that pcall teardown cannot reach when the watchdog interrupts a VM
-- entry.
local reset_hooks = {}

-- A label is a string or a function of the entry, so a hot dispatch path
-- builds its label only when something fails.
local function label_text(label, data)
    if type(label) == "function" then
        return label(data)
    end
    return label
end

local function format_callback_error(info)
    return red("[" .. tostring(info.label) .. "]") .. " error: " .. tostring(info.error)
end

local function format_quarantined(info)
    if info.reason == "watchdog" then
        return yellow("[" .. tostring(info.label) .. "]") ..
            " disabled after exceeding the script watchdog"
    end
    return yellow("[" .. tostring(info.label) .. "]") .. " disabled after " ..
        tostring(info.failures) .. " consecutive errors"
end

rune._format_callback_error = format_callback_error
rune._format_quarantined = format_quarantined

local function entry_info(label, data, err_msg, reason)
    local handle = data._handle
    local reg = handle and handle._registry
    return {
        label = label,
        kind = reg and reg.kind or nil,
        name = data.name,
        group = data.group,
        source = data.source,
        error = err_msg,
        failures = data.failures or 0,
        reason = reason,
    }
end

local function emit_guard_event(event, info, fallback)
    local hooks = rune.hooks
    if in_guard_event or type(hooks) ~= "table" or type(hooks._call) ~= "function" then
        rune.echo(fallback(info))
        return
    end
    in_guard_event = true
    local ok, err = pcall(hooks._call, event, info)
    if not ok and rune._watchdog_expired() then
        error(err, 0)
    end
    in_guard_event = false
    if not ok then
        rune.echo(fallback(info))
    end
end

local function disable_runaway(label, data)
    -- One-shot callbacks are already removed. Disabling their handle is a
    -- no-op, but observers still need to know which callback timed out.
    if data and data.enabled then
        data.failures = (data.failures or 0) + 1
        data._handle:disable()
        local info = entry_info(label_text(label, data), data, "exceeded the script watchdog", "watchdog")
        emit_guard_event("quarantined", info, format_quarantined)
    end
end

-- Run fn protected, tracking consecutive failures on `data` (a registry
-- entry, disabled through its handle so listeners hear about it). Failures
-- emit "callback_error" under `label`; at the failure limit the entry is
-- disabled and emits "quarantined". Watchdog interruptions defer quarantine
-- to rune._quarantine_runaway so hook handlers run under a fresh deadline.
-- Returns ok and fn's first result.
function rune._guarded_call(label, data, fn, ...)
    local depth = #active_entries + 1
    active_labels[depth] = label
    active_entries[depth] = data
    local ok, result = pcall(fn, ...)
    active_labels[depth] = nil
    active_entries[depth] = nil
    if ok then
        data.failures = nil
        return true, result
    end

    if rune._watchdog_expired() then
        if not pending_runaway then
            pending_runaway = { label = label, data = data }
        end
        error(result, 0)
    end

    data.failures = (data.failures or 0) + 1
    label = label_text(label, data)
    local err_msg = tostring(result)
    emit_guard_event("callback_error", entry_info(label, data, err_msg), format_callback_error)
    if (data.failures or 0) >= MAX_CONSECUTIVE_FAILURES and data.enabled and not data.removed then
        data._handle:disable()
        emit_guard_event("quarantined", entry_info(label, data, err_msg, "errors"), format_quarantined)
    end
    return false, nil
end

function rune._on_watchdog_reset(fn)
    reset_hooks[#reset_hooks + 1] = fn
end

-- INTERNAL: called by Go under a fresh deadline after the watchdog
-- interrupts a Lua entry. The interrupted guarded_call either never reached
-- its post-pcall check (Lunar) or re-raised after recording pending_runaway
-- (LuaJIT); either way, the innermost active entry is the callback that was
-- running. fallback_only skips hook dispatch when a quarantined handler itself
-- timed out.
function rune._quarantine_runaway(fallback_only)
    for i = 1, #reset_hooks do
        reset_hooks[i]()
    end
    local label, data
    if pending_runaway then
        label, data = pending_runaway.label, pending_runaway.data
        pending_runaway = nil
    else
        local depth = #active_entries
        label, data = active_labels[depth], active_entries[depth]
    end
    active_labels, active_entries = {}, {}
    if fallback_only then
        in_guard_event = true
    end
    disable_runaway(label, data)
    in_guard_event = false
end

-- First script frame outside the embedded core, or the outermost core
-- frame when called from core code itself (during boot). Returns the
-- stack level as seen by the caller of user_frame(), plus debug info.
local function user_frame()
    local getinfo = debug and debug.getinfo
    if not getinfo then
        return nil, nil
    end
    local fallback_level, fallback_info
    local level = 3 -- 1 = user_frame, 2 = _caller_source/_raise, 3 = their caller
    while true do
        local info = getinfo(level, "Sl")
        if not info then
            return fallback_level, fallback_info
        end
        local src = info.source
        if src and src ~= "=[C]" and src ~= "=(tail call)" then
            if not src:find("^@?core/") then
                return level - 1, info
            end
            fallback_level, fallback_info = level - 1, info
        end
        level = level + 1
    end
end

-- Source attribution
-- Returns "file:line" of the user script frame (or core frame during boot),
-- or nil. Registries record it so listings and errors can say whose code
-- is involved.
function rune._caller_source()
    local _, info = user_frame()
    if not info then
        return nil
    end
    local src = info.source:gsub("^@", "")
    if info.currentline and info.currentline > 0 then
        return src .. ":" .. info.currentline
    end
    return src
end

-- Raise `message` at the first stack frame outside the embedded core, so
-- argument checks inside shared helpers still point at the user's call.
-- Falls back to the outermost core frame when every frame is core code.
function rune._raise(message)
    local level = user_frame()
    error(message, level or 2)
end
