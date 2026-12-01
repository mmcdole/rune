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
--   rune._caller_source()                    -- "file:line" of the user frame
--   rune._raise(message)                     -- error at the user's frame
--   rune._on_watchdog_reset(fn)              -- register cleanup for watchdog aborts
--
-- Notes:
--   Three consecutive failures disable an entry; one watchdog interruption
--   disables it at once. Enabling the entry again resets the count.

local MAX_CONSECUTIVE_FAILURES = 3

-- Entries currently inside guarded_call, outermost first. Lunar raises on
-- every instruction past the watchdog deadline, so an interrupted call never
-- pops its entry; rune._quarantine_runaway reads and clears what is left.
local active_labels = {}
local active_entries = {}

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

local function disable_runaway(label, data)
    if data and data.enabled then
        data._handle:disable()
        rune.echo(rune.style.yellow("[" .. label_text(label, data) .. "]") ..
            " disabled after exceeding the script watchdog")
    end
end

-- Run fn protected, tracking consecutive failures on `data` (a registry
-- entry, disabled through its handle so listeners hear about it). Errors are echoed under `label`; at the failure limit the entry
-- is disabled with a notice. A watchdog interruption disables it at once:
-- each repeat would stall the client for the full timeout. Returns ok and
-- fn's first result.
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

    data.failures = (data.failures or 0) + 1
    label = label_text(label, data)
    rune.echo(rune.style.red("[" .. label .. "]") .. " error: " .. tostring(result))
    if rune._watchdog_expired() then
        disable_runaway(label, data)
    elseif data.failures >= MAX_CONSECUTIVE_FAILURES and data.enabled then
        data._handle:disable()
        rune.echo(rune.style.yellow("[" .. label .. "]") .. " disabled after " ..
            data.failures .. " consecutive errors")
    end
    return false, nil
end

function rune._on_watchdog_reset(fn)
    reset_hooks[#reset_hooks + 1] = fn
end

-- INTERNAL: called by Go under a fresh deadline after the watchdog
-- interrupts a Lua entry. The interrupted guarded_call never reached its
-- own check; the innermost active entry is the callback that was running.
function rune._quarantine_runaway()
    for i = 1, #reset_hooks do
        reset_hooks[i]()
    end
    local depth = #active_entries
    local label, data = active_labels[depth], active_entries[depth]
    active_labels, active_entries = {}, {}
    disable_runaway(label, data)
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
