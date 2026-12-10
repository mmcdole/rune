-- Profiler
-- Measure callback execution time (calls, self time, inclusive time, max self
-- time) across triggers, hooks, aliases, timers, GMCP handlers, bars, binds,
-- and commands, with zero overhead while stopped.
--
-- API:
--   rune.profile.start()       -- start a fresh run (true if started, false if already running)
--   rune.profile.stop()        -- stop and freeze elapsed time (true if stopped)
--   rune.profile.reset()       -- zero counters without changing running state
--   rune.profile.is_running()  -- true while profiling is active
--   rune.profile.stats()       -- snapshot table (all times in seconds)
--   rune.profile.save(name)    -- write the current stats() as snapshot name
--   rune.profile.load(name)    -- a saved snapshot, or nil and an error
--   rune.profile.list()        -- the saved snapshots' summaries, oldest first
--   rune.profile.delete(name)  -- delete a snapshot (true if there was one)
--   rune.profile.compare(a, b) -- snapshot a against b (nil: the current run)
--
-- Commands:
--   /profile [on|off|start|stop|reset|report [N] [self|total|max|calls]]
--   /profile save <name> | list | compare <a> [b] [N|all] | delete <name>
--
-- Notes:
--   While stopped, rune._guarded_call, rune.hooks._call, and
--   rune.bars._render_all run untouched. Starting swaps them internally and
--   persists an active flag in rune.session so /reload automatically starts
--   a fresh run until stopped. Saved snapshots are files, one per name, at
--   <state_dir>/profiles/<name>.json (rune._profile: Go checks names and
--   writes atomically), so they outlive the session; compare and list read
--   them from there.

local clock = rune._clock
local gray, cyan, yellow = rune.style.gray, rune.style.cyan, rune.style.yellow

local SESSION_KEY = "_profile_active"
local FORMAT = 1   -- the snapshot file layout; load refuses any other

local running = false
local started_at, stopped_at
local gen = 0
local overhead = 0

local lines, prompts, gmcp_count, bar_passes = 0, 0, 0, 0
local by_key = {}
local cache = setmetatable({}, { __mode = "k" })

-- Parallel nesting stack avoids allocating a frame table per callback.
local depth = 0
local stack_child = {}
local stack_child_calls = {}
local stack_incl = {}
local stack_bucket = {}
local stack_gen = {}

local CAL_BATCHES = 20
local CAL_CALLS = 50

local orig_guarded_call
local orig_hooks_call
local orig_bars_render

local function clear_counters()
    lines, prompts, gmcp_count, bar_passes = 0, 0, 0, 0
    by_key = {}
    cache = setmetatable({}, { __mode = "k" })
end

-- Watchdog aborts unwind past timed_guarded_call; reset the nesting stack and
-- active recursion counts so subsequent calls stay consistent.
rune._on_watchdog_reset(function()
    for i = 1, depth do
        local b = stack_bucket[i]
        if b then
            b.active_depth = 0
        end
        stack_child[i] = nil
        stack_child_calls[i] = nil
        stack_incl[i] = nil
        stack_bucket[i] = nil
        stack_gen[i] = nil
    end
    depth = 0
end)

local function fn_location(fn, fallback)
    local getinfo = debug and debug.getinfo
    if getinfo and type(fn) == "function" then
        local info = getinfo(fn, "S")
        if info and info.source then
            local src = info.source:gsub("^@", "")
            if info.linedefined and info.linedefined > 0 then
                return src .. ":" .. info.linedefined
            end
            return src
        end
    end
    return fallback or ""
end

local function format_label(label, data)
    if type(label) == "function" then
        return label(data)
    end
    return tostring(label)
end

-- A merge key from its parts: joined with "|", any "|" or "%" inside a part
-- percent-escaped, so keys stay printable and distinct parts never collide.
local function join_key(...)
    local parts = { ... }
    for i = 1, select("#", ...) do
        parts[i] = (tostring(parts[i]):gsub("[%%|]", function(c)
            return string.format("%%%02X", c:byte())
        end))
    end
    return table.concat(parts, "|")
end

-- Build a stable merge key and display label (only called on weak-cache miss).
-- Named entries merge by (kind, scope, name) so remove + re-add combines into
-- one row; unnamed entries omit #id and merge by callback site + pattern/event.
local function bucket_identity(label, data, fn)
    local handle = data._handle
    local reg = handle and handle._registry
    local kind = reg and reg.kind or "unknown"
    local name = data.name
    local source = data.source

    if name ~= nil then
        local scope = ""
        if kind == "hook" then
            scope = data.event or ""
        elseif kind == "gmcp" then
            scope = data.package or ""
        elseif kind == "trigger" then
            scope = data.on or "output"
        end
        local key = join_key("n", kind, scope, name)
        return key, kind, name, source, format_label(label, data)
    end

    local loc = fn_location(fn, source)
    local src_suffix = source and (" @" .. source) or ""
    if kind == "trigger" then
        local on = data.on or "output"
        local key = join_key("u", "trigger", on, data.mode or "", data.pattern or "", loc)
        return key, kind, nil, source, 'Trigger "' .. tostring(data.pattern or "") .. '"' .. src_suffix
    elseif kind == "alias" then
        local key = join_key("u", "alias", data.mode or "", data.pattern or "", loc)
        return key, kind, nil, source, 'Alias "' .. tostring(data.pattern or "") .. '"' .. src_suffix
    elseif kind == "hook" then
        local key = join_key("u", "hook", data.event or "", loc)
        return key, kind, nil, source, "Hook " .. tostring(data.event or "") .. src_suffix
    elseif kind == "gmcp" then
        local key = join_key("u", "gmcp", data.package or "", loc)
        return key, kind, nil, source, 'GMCP "' .. tostring(data.package or "") .. '"' .. src_suffix
    elseif kind == "timer" then
        local mode = data.repeating and "every" or "after"
        local key = join_key("u", "timer", mode, source or "", loc)
        return key, kind, nil, source, "Timer (" .. mode .. ")" .. src_suffix
    end

    local raw = format_label(label, data)
    return join_key("u", kind, raw, loc), kind, nil, source, raw
end

local function bucket_for(label, data, fn)
    local b = cache[data]
    if b then
        return b
    end
    local key, kind, name, source, display = bucket_identity(label, data, fn)
    b = by_key[key]
    if b then
        b.source = source
        b.label = display
    else
        b = {
            key = key,
            kind = kind,
            name = name,
            source = source,
            label = display,
            calls = 0,
            self_time = 0,
            total_time = 0,
            max_time = 0,
            active_depth = 0,
        }
        by_key[key] = b
    end
    cache[data] = b
    return b
end

local function timed_guarded_call(label, data, fn, ...)
    local my_gen = gen
    local b = bucket_for(label, data, fn)
    b.active_depth = b.active_depth + 1
    local d = depth + 1
    depth = d
    stack_bucket[d] = b
    stack_child[d] = 0
    stack_child_calls[d] = 0
    stack_incl[d] = 0
    stack_gen[d] = my_gen
    local t0 = clock()

    local ok, result = orig_guarded_call(label, data, fn, ...)

    local dt = clock() - t0
    if dt < 0 then
        dt = 0
    end
    if depth > d then
        for i = d + 1, depth do
            local leaked = stack_bucket[i]
            if leaked and leaked.active_depth > 0 then
                leaked.active_depth = leaked.active_depth - 1
            end
            stack_child[i] = nil
            stack_child_calls[i] = nil
            stack_incl[i] = nil
            stack_bucket[i] = nil
            stack_gen[i] = nil
        end
    end
    local child = stack_child[d] or 0
    local child_calls = stack_child_calls[d] or 0
    local child_incl = stack_incl[d] or 0
    stack_child[d] = nil
    stack_child_calls[d] = nil
    stack_incl[d] = nil
    stack_bucket[d] = nil
    stack_gen[d] = nil
    depth = d - 1
    if b.active_depth > 0 then
        b.active_depth = b.active_depth - 1
    end

    if running and my_gen == gen then
        local self_dt = dt - child - child_calls * overhead
        if self_dt < 0 then
            self_dt = 0
        end
        local incl_dt = self_dt + child_incl
        b.calls = b.calls + 1
        b.self_time = b.self_time + self_dt
        if b.active_depth == 0 then
            b.total_time = b.total_time + incl_dt
        end
        if self_dt > b.max_time then
            b.max_time = self_dt
        end
        if d > 1 and stack_gen[d - 1] == my_gen then
            stack_child[d - 1] = stack_child[d - 1] + dt
            stack_child_calls[d - 1] = stack_child_calls[d - 1] + 1
            stack_incl[d - 1] = stack_incl[d - 1] + incl_dt
        end
    end

    return ok, result
end

local function cal_noop() end

-- Measure the portion of timed_guarded_call's wrapper cost absorbed by a
-- parent callback per nested child call. Taking the minimum across batches
-- lets LuaJIT compile the wrapper first and ignores GC pauses.
local function calibrate_overhead()
    local parent_data = { name = "_cal_parent" }
    local child_data = { name = "_cal_child" }
    local function run_batch()
        for _ = 1, CAL_CALLS do
            timed_guarded_call("cal-child", child_data, cal_noop)
        end
    end

    local prev_overhead = overhead
    overhead = 0
    local min_per_call
    for _ = 1, CAL_BATCHES do
        timed_guarded_call("cal-parent", parent_data, run_batch)
        local b = cache[parent_data]
        if b and b.calls > 0 then
            local per_call = b.self_time / CAL_CALLS
            if min_per_call == nil or per_call < min_per_call then
                min_per_call = per_call
            end
            b.calls, b.self_time, b.total_time, b.max_time = 0, 0, 0, 0
        end
        local cb = cache[child_data]
        if cb then
            cb.calls, cb.self_time, cb.total_time, cb.max_time = 0, 0, 0, 0
        end
    end
    overhead = prev_overhead
    return min_per_call or 0
end

local function timed_hooks_call(event, ...)
    if running then
        if event == "output" then
            lines = lines + 1
        elseif event == "prompt" then
            prompts = prompts + 1
        elseif event == "gmcp" then
            gmcp_count = gmcp_count + 1
        end
    end
    return orig_hooks_call(event, ...)
end

local function timed_bars_render(width)
    if running then
        bar_passes = bar_passes + 1
    end
    return orig_bars_render(width)
end

local function current_elapsed()
    if started_at == nil then
        return 0
    end
    local end_at = running and clock() or stopped_at
    local elapsed = end_at - started_at
    return elapsed > 0 and elapsed or 0
end

-- Public API

rune.profile = {}

function rune.profile.start()
    if running then
        return false
    end
    clear_counters()
    gen = gen + 1
    orig_guarded_call = rune._guarded_call
    orig_hooks_call = rune.hooks._call
    orig_bars_render = rune.bars._render_all
    running = true
    overhead = calibrate_overhead()
    clear_counters()
    gen = gen + 1
    started_at = clock()
    stopped_at = nil
    rune._guarded_call = timed_guarded_call
    rune.hooks._call = timed_hooks_call
    rune.bars._render_all = timed_bars_render
    rune.session.set(SESSION_KEY, "1")
    return true
end

function rune.profile.stop()
    if not running then
        return false
    end
    stopped_at = clock()
    running = false
    rune._guarded_call = orig_guarded_call
    rune.hooks._call = orig_hooks_call
    rune.bars._render_all = orig_bars_render
    orig_guarded_call, orig_hooks_call, orig_bars_render = nil, nil, nil
    rune.session.delete(SESSION_KEY)
    return true
end

function rune.profile.reset()
    clear_counters()
    gen = gen + 1
    if running then
        started_at = clock()
        stopped_at = nil
    else
        started_at = nil
        stopped_at = nil
        overhead = 0
    end
end

function rune.profile.is_running()
    return running
end

function rune.profile.stats()
    local entries = {}
    local lua_time = 0
    for _, b in pairs(by_key) do
        if b.calls > 0 then
            lua_time = lua_time + b.self_time
            entries[#entries + 1] = {
                key = b.key,
                kind = b.kind,
                name = b.name,
                source = b.source,
                label = b.label,
                calls = b.calls,
                self_time = b.self_time,
                total_time = b.total_time,
                mean_time = b.self_time / b.calls,
                max_time = b.max_time,
            }
        end
    end
    table.sort(entries, function(a, b)
        if a.self_time ~= b.self_time then
            return a.self_time > b.self_time
        end
        return a.label < b.label
    end)
    return {
        running = running,
        elapsed = current_elapsed(),
        lua_time = lua_time,
        overhead = overhead,
        lines = lines,
        prompts = prompts,
        gmcp = gmcp_count,
        bar_passes = bar_passes,
        entries = entries,
    }
end

-- Saved snapshots

-- Write the current stats() as snapshot name, replacing a snapshot of that
-- name. Names are lowercase letters, digits, _ . - starting with a letter
-- or digit, at most 64 characters, not a number, "all" or a name Windows
-- reserves. Returns true, or nil and an error.
function rune.profile.save(name)
    if type(name) ~= "string" then
        return nil, "snapshot name must be a string"
    end
    if started_at == nil then
        return nil, "nothing to save: no profile run"
    end
    local s = rune.profile.stats()
    local entries = {}
    for i, e in ipairs(s.entries) do
        entries[i] = {
            key = e.key,
            kind = e.kind,
            name = e.name,
            label = e.label,
            calls = e.calls,
            self_time = e.self_time,
            total_time = e.total_time,
            max_time = e.max_time,
        }
    end
    local snap = {
        format = FORMAT,
        saved_at = os.time(),
        engine = tostring(rune.engine),
        rune_version = tostring(rune.version),
        elapsed = s.elapsed,
        lua_time = s.lua_time,
        overhead = s.overhead,
        lines = s.lines,
        prompts = s.prompts,
        gmcp = s.gmcp,
        bar_passes = s.bar_passes,
        entries = rune.json.array(entries),
    }
    local text, err = rune.json.encode(snap)
    if not text then
        return nil, err
    end
    return rune._profile.save(name, text)
end

local function is_num(v)
    return type(v) == "number"
end

-- True if snap has every field compare and list read, with the right types
local function well_formed(snap)
    if not (is_num(snap.saved_at) and is_num(snap.elapsed) and is_num(snap.lua_time)
            and is_num(snap.lines) and type(snap.entries) == "table") then
        return false
    end
    for _, e in ipairs(snap.entries) do
        if type(e) ~= "table" or type(e.key) ~= "string" or type(e.kind) ~= "string"
            or type(e.label) ~= "string" or not is_num(e.calls) or e.calls <= 0
            or not is_num(e.self_time) or not is_num(e.total_time) or not is_num(e.max_time) then
            return false
        end
    end
    return true
end

-- A saved snapshot: the save-time stats() fields plus name (from the file
-- name), saved_at, engine, rune_version and format; entries carry key,
-- kind, name, label, calls, self_time, total_time, max_time. Returns nil
-- and an error for a missing, corrupt or unsupported snapshot.
function rune.profile.load(name)
    if type(name) ~= "string" then
        return nil, "snapshot name must be a string"
    end
    local text, err = rune._profile.load(name)
    if text == nil then
        return nil, err
    end
    if text == false then
        return nil, "no saved snapshot \"" .. name .. "\""
    end
    local snap, derr = rune.json.decode(text)
    if type(snap) ~= "table" then
        return nil, "snapshot \"" .. name .. "\" is not valid JSON" .. (derr and (": " .. derr) or "")
    end
    if snap.format ~= FORMAT then
        return nil, "snapshot \"" .. name .. "\" has unsupported format " .. tostring(snap.format)
    end
    if not well_formed(snap) then
        return nil, "snapshot \"" .. name .. "\" is malformed"
    end
    snap.name = name
    return snap
end

-- The saved snapshots that load, sorted by saved_at then name: name,
-- saved_at, engine, rune_version, elapsed, lua_time, lines and the number
-- of entries. Files that don't load are left out. Returns nil and an error
-- if the profiles directory can't be read.
function rune.profile.list()
    local names, err = rune._profile.list()
    if not names then
        return nil, err
    end
    local list = {}
    for _, name in ipairs(names) do
        local snap = rune.profile.load(name)
        if snap then
            list[#list + 1] = {
                name = name,
                saved_at = snap.saved_at,
                engine = snap.engine,
                rune_version = snap.rune_version,
                elapsed = snap.elapsed,
                lua_time = snap.lua_time,
                lines = snap.lines,
                entries = #snap.entries,
            }
        end
    end
    table.sort(list, function(x, y)
        if x.saved_at ~= y.saved_at then
            return x.saved_at < y.saved_at
        end
        return x.name < y.name
    end)
    return list
end

-- Delete a snapshot's file. Returns true if there was one, false if not,
-- or nil and an error.
function rune.profile.delete(name)
    if type(name) ~= "string" then
        return nil, "snapshot name must be a string"
    end
    return rune._profile.delete(name)
end

local function run_summary(snap, name)
    local secs = snap.elapsed or 0
    return {
        name = name,
        engine = snap.engine or tostring(rune.engine),
        elapsed = secs,
        lines = snap.lines or 0,
        lua_ms_per_sec = secs > 0 and (snap.lua_time / secs * 1000) or 0,
    }
end

-- Compare saved snapshot a with snapshot b, or with the current run when b
-- is nil. Rows pair entries by profiler identity and compare mean self time
-- per call (runs differ in length, so totals don't compare); each row has
-- kind, name, label, before_calls, before_mean, after_calls, after_mean
-- (seconds; nil where the entry is absent from that run), delta (seconds),
-- and delta_pct (nil unless both runs have the entry and the before mean is
-- above 0). Sorted by the size of the change.
-- Returns { before = summary, after = summary, rows = rows }, or nil and an
-- error.
function rune.profile.compare(a, b)
    local A, err = rune.profile.load(a)
    if not A then
        return nil, err
    end
    local B, bname
    if b ~= nil then
        B, err = rune.profile.load(b)
        bname = b
        if not B then
            return nil, err
        end
    else
        if started_at == nil then
            return nil, "no current run to compare with"
        end
        B, bname = rune.profile.stats(), "current"
    end

    local rows, by = {}, {}
    local function row_for(e)
        local r = by[e.key]
        if not r then
            r = { kind = e.kind, name = e.name, label = e.label }
            by[e.key] = r
            rows[#rows + 1] = r
        end
        return r
    end
    for _, e in ipairs(A.entries) do
        local r = row_for(e)
        r.before_calls, r.before_mean = e.calls, e.self_time / e.calls
    end
    for _, e in ipairs(B.entries) do
        local r = row_for(e)
        r.label = e.label
        r.after_calls, r.after_mean = e.calls, e.self_time / e.calls
    end
    for _, r in ipairs(rows) do
        r.delta = (r.after_mean or 0) - (r.before_mean or 0)
        if r.before_mean and r.after_mean and r.before_mean > 0 then
            r.delta_pct = r.delta / r.before_mean * 100
        end
    end
    table.sort(rows, function(x, y)
        local dx, dy = math.abs(x.delta), math.abs(y.delta)
        if dx ~= dy then
            return dx > dy
        end
        return x.label < y.label
    end)
    return { before = run_summary(A, a), after = run_summary(B, bname), rows = rows }
end

-- Formatting & /profile command

local function format_duration(sec)
    local total = math.floor(sec)
    local h = math.floor(total / 3600)
    local m = math.floor((total % 3600) / 60)
    local s = total % 60
    if h > 0 then
        return string.format("%d:%02d:%02d", h, m, s)
    end
    return string.format("%02d:%02d", m, s)
end

local SORT_KEYS = {
    self = "self_time",
    total = "total_time",
    incl = "total_time",
    max = "max_time",
    calls = "calls",
}

local function strip_kind_prefix(label)
    return (label:gsub("^%a+ ", "", 1))
end

local function format_kind(kind)
    if kind == "gmcp" then
        return "GMCP"
    end
    return (kind:gsub("^%l", string.upper))
end

local function truncate(text, width)
    if #text <= width then
        return text
    end
    if width <= 3 then
        return text:sub(1, width)
    end
    return text:sub(1, width - 3) .. "..."
end

local function format_entry(label, width)
    local text = truncate(strip_kind_prefix(label), width)
    local pad = width - #text
    local head, tail = text:match("^(.-)( @%S+)$")
    if head then
        return head .. gray(tail) .. string.rep(" ", pad)
    end
    return text .. string.rep(" ", pad)
end

local function style_col(text, active)
    return active and cyan(text) or gray(text)
end

local function print_report(limit, sort_name)
    local s = rune.profile.stats()
    local state = s.running and "running" or "stopped"
    rune.echo(cyan("[Profile]") .. " " .. state .. " (" .. tostring(rune.engine) .. "), " ..
        format_duration(s.elapsed))

    local ms_per_sec = s.elapsed > 0 and (s.lua_time / s.elapsed * 1000) or 0
    local pct = s.elapsed > 0 and (s.lua_time / s.elapsed * 100) or 0
    rune.echo(string.format(
        "  %d lines  %d prompts  %d GMCP  %d bar passes  Lua %.1f ms/s (%.1f%% of a core)",
        s.lines, s.prompts, s.gmcp, s.bar_passes, ms_per_sec, pct))
    if s.overhead > 0 then
        rune.echo(gray(string.format(
            "  wrapper overhead: %.1f us/call subtracted from parents", s.overhead * 1e6)))
    end

    if #s.entries == 0 then
        rune.echo(gray("  (no callbacks recorded)"))
        return
    end

    local sort_field = SORT_KEYS[sort_name] or "self_time"
    if sort_field ~= "self_time" then
        table.sort(s.entries, function(a, b)
            if a[sort_field] ~= b[sort_field] then
                return a[sort_field] > b[sort_field]
            end
            return a.label < b.label
        end)
    end

    local shown = math.min(limit, #s.entries)
    rune.echo(table.concat({
        gray(string.format("%-8s %-38s", "kind", "entry")),
        style_col(string.format("%7s", "calls"), sort_field == "calls"),
        style_col(string.format("%8s", "self ms"), sort_field == "self_time"),
        gray(string.format("%8s", "us/call")),
        style_col(string.format("%8s", "incl ms"), sort_field == "total_time"),
        style_col(string.format("%8s", "max us"), sort_field == "max_time"),
    }, " "))
    rune.echo(gray(string.rep("─", 91)))
    for i = 1, shown do
        local e = s.entries[i]
        rune.echo(string.format(
            "%s %s %7d %8.1f %8.1f %8.1f %8.0f",
            gray(string.format("%-8s", format_kind(e.kind))),
            format_entry(e.label, 38),
            e.calls,
            e.self_time * 1000, e.mean_time * 1e6,
            e.total_time * 1000, e.max_time * 1e6))
    end
    if #s.entries > shown then
        rune.echo(gray(string.format("  showing top %d of %d", shown, #s.entries)))
    end
end

local function print_saved()
    local list, err = rune.profile.list()
    if not list then
        rune.echo(yellow("[Profile]") .. " " .. err)
        return
    end
    if #list == 0 then
        rune.echo(cyan("[Profile]") .. " no saved snapshots " .. gray("(/profile save <name>)"))
        return
    end
    rune.echo(cyan("[Profile]") .. " saved snapshots")
    rune.echo(gray(string.format("  %-16s %-16s %8s %8s %9s %8s %-7s",
        "name", "saved", "run", "lines", "Lua ms/s", "entries", "engine")))
    for _, r in ipairs(list) do
        local ms = r.elapsed > 0 and (r.lua_time / r.elapsed * 1000) or 0
        rune.echo(string.format("  %-16s %-16s %8s %8d %9.1f %8d %-7s",
            truncate(r.name, 16), os.date("%Y-%m-%d %H:%M", r.saved_at), format_duration(r.elapsed),
            r.lines, ms, r.entries, tostring(r.engine)))
    end
end

local function print_compare(a, b, limit)
    local c, err = rune.profile.compare(a, b)
    if not c then
        rune.echo(yellow("[Profile]") .. " " .. err)
        return
    end
    local before, after = c.before, c.after
    rune.echo(cyan("[Profile]") .. " compare " .. before.name .. " -> " .. after.name)
    for _, run in ipairs({ before, after }) do
        rune.echo(string.format("  %-16s %s  %d lines  Lua %.1f ms/s (%s)",
            truncate(run.name, 16), format_duration(run.elapsed), run.lines, run.lua_ms_per_sec, run.engine))
    end
    rune.echo(string.format("  Lua ms/s %.1f -> %.1f (%+.1f)",
        before.lua_ms_per_sec, after.lua_ms_per_sec, after.lua_ms_per_sec - before.lua_ms_per_sec))
    if before.engine ~= after.engine then
        rune.echo(yellow("  different engines: " .. before.engine .. " vs " .. after.engine))
    end
    if #c.rows == 0 then
        rune.echo(gray("  (no callbacks recorded)"))
        return
    end

    rune.echo(gray(string.format("%-8s %-38s %9s %7s %9s %7s %9s %7s",
        "kind", "entry", "before us", "calls", "after us", "calls", "chg us", "chg %")))
    rune.echo(gray(string.rep("─", 101)))
    local shown = limit and math.min(limit, #c.rows) or #c.rows
    local function mean(v) return v and string.format("%9.1f", v * 1e6) or gray(string.format("%9s", "-")) end
    local function calls(v) return v and string.format("%7d", v) or gray(string.format("%7s", "-")) end
    for i = 1, shown do
        local r = c.rows[i]
        local pct
        if not r.before_mean then
            pct = string.format("%7s", "new")
        elseif not r.after_mean then
            pct = string.format("%7s", "gone")
        elseif r.delta_pct then
            pct = string.format("%+6.0f%%", r.delta_pct)
        else
            pct = gray(string.format("%7s", "-"))
        end
        rune.echo(string.format("%s %s %s %s %s %s %+9.1f %s",
            gray(string.format("%-8s", format_kind(r.kind))),
            format_entry(r.label, 38),
            mean(r.before_mean), calls(r.before_calls),
            mean(r.after_mean), calls(r.after_calls),
            r.delta * 1e6, pct))
    end
    if #c.rows > shown then
        rune.echo(gray(string.format("  showing top %d of %d changes", shown, #c.rows)))
    end
end

local USAGE = "usage: /profile on|off|report [N] [self|total|max|calls]|reset|" ..
    "save <name>|list|compare <a> [b] [N|all]|delete <name>"

rune.command.add("profile", function(args)
    local parts = {}
    for token in (args or ""):gmatch("%S+") do
        parts[#parts + 1] = token   -- names as typed: an uppercase one is refused, not folded
    end
    local sub = parts[1] and parts[1]:lower()

    if not sub then
        local s = rune.profile.stats()
        local state = s.running and "running" or "stopped"
        rune.echo(cyan("[Profile]") .. " " .. state .. " (" .. format_duration(s.elapsed) ..
            ", " .. #s.entries .. " entries)  " ..
            gray(USAGE))
        return
    end

    if sub == "on" or sub == "start" then
        if rune.profile.start() then
            rune.echo(cyan("[Profile]") .. " started")
        else
            rune.echo(cyan("[Profile]") .. " already running")
        end
    elseif sub == "off" or sub == "stop" then
        if rune.profile.stop() then
            rune.echo(cyan("[Profile]") .. " stopped (" .. format_duration(current_elapsed()) ..
                "; run /profile report to view)")
        else
            rune.echo(cyan("[Profile]") .. " not running")
        end
    elseif sub == "reset" then
        rune.profile.reset()
        rune.echo(cyan("[Profile]") .. " counters reset")
    elseif sub == "report" then
        local limit = 20
        local sort_name = "self"
        for i = 2, #parts do
            local n = tonumber(parts[i])
            local opt = parts[i]:lower()
            if n and n >= 1 and math.floor(n) == n then
                limit = n
            elseif SORT_KEYS[opt] then
                sort_name = opt
            else
                rune.echo(yellow("[Profile]") .. " unknown report option: " .. parts[i])
                return
            end
        end
        print_report(limit, sort_name)
    elseif sub == "save" then
        local name = parts[2]
        if not name or parts[3] then
            rune.echo(yellow("[Profile]") .. " usage: /profile save <name>")
            return
        end
        local replaced = type(rune._profile.load(name)) == "string"
        local ok, err = rune.profile.save(name)
        if ok then
            rune.echo(cyan("[Profile]") .. " saved " .. name .. (replaced and " (replaced)" or ""))
        else
            rune.echo(yellow("[Profile]") .. " " .. err)
        end
    elseif sub == "list" then
        print_saved()
    elseif sub == "compare" then
        local names, limit = {}, 20
        local bad_limit = false
        for i = 2, #parts do
            -- a row limit is all digits (names never are); a name like 1.0 stays a name
            local digits = parts[i]:match("^%d+$")
            if parts[i]:lower() == "all" then
                limit = nil
            elseif digits then
                limit = tonumber(digits)
                bad_limit = bad_limit or limit < 1
            else
                names[#names + 1] = parts[i]
            end
        end
        if #names < 1 or #names > 2 or bad_limit then
            rune.echo(yellow("[Profile]") .. " usage: /profile compare <a> [b] [N|all]")
            return
        end
        print_compare(names[1], names[2], limit)
    elseif sub == "delete" then
        local name = parts[2]
        if not name or parts[3] then
            rune.echo(yellow("[Profile]") .. " usage: /profile delete <name>")
            return
        end
        local removed, err = rune.profile.delete(name)
        if removed == nil then
            rune.echo(yellow("[Profile]") .. " " .. err)
        elseif removed then
            rune.echo(cyan("[Profile]") .. " deleted " .. name)
        else
            rune.echo(yellow("[Profile]") .. " no saved snapshot \"" .. name .. "\"")
        end
    else
        rune.echo(yellow("[Profile]") .. " " .. USAGE)
    end
end, "Profile Lua callback execution")

-- Resume profiling across /reload with fresh counters.
if rune.session.get(SESSION_KEY) == "1" then
    rune.profile.start()
end
