-- Timers
-- Run an action after a delay, or repeatedly at an interval.
--
-- Go schedules the wake-ups (rune._timer); this file owns the registry,
-- the actions, and what disabling means.
--
-- API:
--   rune.timer.after(seconds, action, opts?)  -- one-shot
--   rune.timer.every(seconds, action, opts?)  -- repeating
--   rune.timer.list()                         -- {seconds, remaining, mode, ...}
--   + shared management (get, enable, disable, toggle, remove, count,
--     clear, remove_group); see registry.lua. cancel is remove.
--
-- Notes:
--   An action is a string (sent as a command) or function(ctx), with
--   ctx = {name, group, type = "timer", remove()}. Handles add
--   :remaining(), seconds until the next wake-up (nil once removed).
--
--   every() uses fixed-interval scheduling: the next firing is scheduled
--   when the previous one fires, however long the action runs. Disabling
--   suppresses firing; a repeating timer keeps its schedule, and a
--   one-shot whose moment passes while disabled is removed.

local gray = rune.style.gray

-- Go timer id -> registry entry. Go only schedules wake-ups; this module
-- owns dispatch, so all timer state dies with the VM on reload.
local pending = {}

local registry = rune._registry.new{
    kind = "timer",
    on_remove = function(data)
        -- Stop the underlying Go timer when the entry goes away
        if data.timer_id then
            rune._timer.cancel(data.timer_id)
            pending[data.timer_id] = nil
        end
    end,
}

local function remaining(self)
    local data = self._data
    if data.removed then
        return nil
    end
    return rune._timer.remaining(data.timer_id)
end

-- Create a timer (internal)
local function create_timer(seconds, action, opts, repeating)
    local api = repeating and "rune.timer.every" or "rune.timer.after"
    if type(seconds) ~= "number" or seconds == math.huge or not (seconds >= 0) or (repeating and seconds == 0) then
        local kind = repeating and "positive" or "non-negative"
        rune._raise(api .. ": seconds must be a " .. kind .. " number")
    end
    if seconds >= rune._timer.seconds_limit then
        rune._raise(api .. ": delay exceeds the scheduler's range")
    end
    if repeating and seconds < rune._timer.min_interval then
        rune._raise(api .. ": interval must be at least 10 ms (0.01 seconds)")
    end
    if type(action) ~= "function" and type(action) ~= "string" then
        rune._raise(api .. ": action must be a function or string")
    end
    local data = {
        seconds = seconds,
        action = action,
        repeating = repeating,
    }

    local handle = registry:add(data, opts, api)
    handle.cancel = handle.remove -- :cancel() is intuitive for timers
    handle.remaining = remaining

    local schedule = repeating and rune._timer.every or rune._timer.after
    data.timer_id = schedule(seconds)
    pending[data.timer_id] = data

    return handle
end

-- Public API

rune.timer = registry:expose()
rune.timer.cancel = rune.timer.remove -- cancel is the natural verb for timers

-- One-shot timer (fires once after delay)
function rune.timer.after(seconds, action, opts)
    return create_timer(seconds, action, opts, false)
end

-- Repeating timer (fires every interval)
function rune.timer.every(seconds, action, opts)
    return create_timer(seconds, action, opts, true)
end

-- List all timers. Remaining seconds come from the Go schedule, even when
-- callbacks are suppressed by disable/group state. A spent wake-up reads zero.
function rune.timer.list()
    return registry:list(function(row, data)
        row.seconds = data.seconds
        row.remaining = rune._timer.remaining(data.timer_id)
        row.mode = data.repeating and "every" or "after"
        row.value = type(data.action) == "function" and "(function)" or tostring(data.action)
    end)
end

-- Dispatch

local function fire_timer(data)
    local handle = data._handle
    -- Individual state AND group master switch
    if not registry:active(data) then
        -- The Go wake-up for a one-shot is spent: it can never
        -- fire again, so remove the entry rather than leaving a
        -- zombie in the registry that re-enabling cannot revive.
        if not data.repeating then
            handle:remove()
        end
        return
    end

    local ctx = {
        name = data.name,
        group = data.group,
        type = "timer",
    }
    function ctx:remove()
        handle:remove()
    end

    if type(data.action) == "function" then
        registry:call(data, ctx)
    elseif type(data.action) == "string" and data.action ~= "" then
        rune.send(data.action)
    end

    -- Auto-remove one-shot timers after firing
    if not data.repeating then
        handle:remove()
    end
end

-- INTERNAL: called by Go when a timer fires. Unknown ids - cancelled
-- mid-flight, or scheduled by a previous VM generation - are ignored.
function rune.timer._fire(id)
    local data = pending[id]
    if data then
        fire_timer(data)
    end
end

-- Defaults

-- /timers - List all timers
rune.command.add("timers", function()
    rune._registry.print_list("Timers", rune.timer.list(), function(t)
        local timing = string.format("%s %.1fs (%.1fs left)", t.mode, t.seconds, t.remaining)
        local name = t.name and (" " .. gray("name:") .. t.name) or ""
        return string.format("%-12s %s %s%s", timing, gray("->"), t.value, name)
    end)
end, "List all timers")
