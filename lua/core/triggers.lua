-- Triggers
-- Match server output and prompts, and act on them: send, run a function,
-- gag, rewrite, or collect a multi-line message.
--
-- Go matches each line against every active trigger in one call
-- (rune._regex.matcher); this file owns the registry and everything a
-- match means: spans, gags, rewrites, and once.
--
-- API:
--   rune.trigger.exact(line, action, opts?)       -- whole line, literal
--   rune.trigger.starts(prefix, action, opts?)    -- line starts with
--   rune.trigger.contains(substr, action, opts?)  -- line contains
--   rune.trigger.regex(pattern, action, opts?)    -- Go regexp
--   rune.trigger.list()
--   + shared management (get, enable, disable, toggle, remove, count,
--     clear, remove_group); see registry.lua
--
-- Options (beyond name, group):
--   priority = 50        -- lower runs first
--   once     = true      -- remove after the first match (spans: first fire)
--   gag      = true      -- hide the matching line (spans: every line)
--   raw      = true      -- match the raw line, with ANSI codes
--   on       = "output"  -- "output" (default) or "prompt"
--   span     = {         -- collect a multi-line message; the action fires once
--     to  = "regex",     --   line that ends the span, inclusive (optional)
--     raw = true,        --   match `to` against the raw line
--     max = 8,           --   flush after N lines, header included
--   }
--
-- Notes:
--   An action is a string (sent; %1 %2 substitute regex captures), a
--   function(matches, ctx), or nil (with gag, a pure gag). ctx = {line,
--   name, group, type = "trigger", matches, confirmed?}; span actions also
--   get ctx.text (the joined message) and ctx.lines, and their return
--   values are ignored because the lines were already displayed.

local green, red, yellow, cyan, gray = rune.style.green, rune.style.red, rune.style.yellow, rune.style.cyan, rune.style.gray

-- Bumped on anything that can change which triggers are active (add,
-- remove, enable, disable, a group switch); passes resync their matcher's
-- active flags when it has moved.
local changes = 0

local registry = rune.registry.new{
    kind = "trigger",
    options = {
        priority = "number",
        once = "boolean",
        gag = "boolean",
        raw = "boolean",
        on = "string",
        span = "table",
    },
    on_change = function() changes = changes + 1 end,
}

-- Match modes
local MODE_EXACT = "exact"
local MODE_STARTS = "starts"
local MODE_CONTAINS = "contains"
local MODE_REGEX = "regex"

local ON_OUTPUT = "output"
local ON_PROMPT = "prompt"

-- Create a trigger (internal)
local function create_trigger(pattern, action, opts, mode)
    local api = "rune.trigger." .. mode
    if type(pattern) ~= "string" then
        rune._raise(api .. ": pattern must be a string")
    end
    if mode == MODE_REGEX then
        local ok, err = rune.regex.validate(pattern)
        if not ok then
            rune._raise(api .. ": invalid pattern '" .. pattern .. "': " .. tostring(err))
        end
    end
    local action_type = type(action)
    if action_type ~= "function" and action_type ~= "string" and action ~= nil then
        rune._raise(api .. ": action must be a function, string, or nil")
    end
    if opts ~= nil and type(opts) ~= "table" then
        rune._raise(api .. ": opts must be a table")
    end
    opts = opts or {}

    local on = opts.on
    if on == nil then
        on = ON_OUTPUT
    end
    if type(on) ~= "string" or
            (on ~= ON_OUTPUT and on ~= ON_PROMPT) then
        rune._raise(api .. ': on must be "output" or "prompt"')
    end

    if opts.span ~= nil and on ~= ON_OUTPUT then
        rune._raise(api .. ': span requires on = "output"')
    end

    local span = nil
    if opts.span ~= nil then
        if type(opts.span) ~= "table" then
            rune._raise(api .. ": span must be a table")
        end
        local to = opts.span.to
        if to ~= nil then
            if type(to) ~= "string" then
                rune._raise(api .. ": span.to must be a string pattern")
            end
            local ok, err = rune.regex.validate(to)
            if not ok then
                rune._raise(api .. ": invalid span.to pattern '" .. tostring(to) .. "': " .. tostring(err))
            end
        end
        local max = opts.span.max
        if max == nil then
            max = 8
        elseif type(max) ~= "number" or max < 1 or max % 1 ~= 0 then
            rune._raise(api .. ": span.max must be an integer >= 1")
        end
        -- Copy, so callers mutating their opts table later can't skew
        -- an already-registered trigger.
        span = { to = to, raw = not not opts.span.raw, max = max }
    end

    return registry:add({
        pattern = pattern,
        action = action,
        mode = mode,
        gag = opts.gag or false,
        raw = opts.raw or false,
        on = on,
        span = span,
    }, opts, api)
end

-- Public API

rune.trigger = registry:expose({})

-- Exact line match (literal, whole line)
function rune.trigger.exact(line, action, opts)
    return create_trigger(line, action, opts, MODE_EXACT)
end

-- Prefix match (literal, line starts with)
function rune.trigger.starts(prefix, action, opts)
    return create_trigger(prefix, action, opts, MODE_STARTS)
end

-- Substring match (literal, line contains)
function rune.trigger.contains(substring, action, opts)
    return create_trigger(substring, action, opts, MODE_CONTAINS)
end

-- Go regexp match
-- Raises on an invalid pattern so typos fail loudly at registration,
-- with the caller's file:line, instead of never firing.
function rune.trigger.regex(pattern, action, opts)
    return create_trigger(pattern, action, opts, MODE_REGEX)
end

-- List all triggers - returns array of {match, value, mode, name, enabled, ...}
function rune.trigger.list()
    return registry:list(function(row, data)
        row.match = data.pattern
        row.value = type(data.action) == "function" and "(function)" or tostring(data.action)
        row.mode = data.mode
        row.gag = data.gag
        row.once = data.once
        row.raw = data.raw
        row.on = data.on
        row.span = data.span and { to = data.span.to, raw = data.span.raw, max = data.span.max } or nil
    end)
end

-- Matching runs in Go: each pass (output, prompt) has a Matcher that tests
-- a line against every active trigger of the pass in one call and returns
-- the positions that match, so disabled triggers cost nothing. Everything
-- else a match means (spans, gags, rewrites, once) is decided here, and
-- active() is still checked per visit. Passes are rebuilt when the registry
-- list changes; the registry replaces that list on every add and remove.
-- Their active flags are resynced when `changes` moves.
local built_from
local passes = {}

local function build_pass(triggers)
    local specs, position = {}, {}
    for i, data in ipairs(triggers) do
        specs[i] = { mode = data.mode, pattern = data.pattern, raw = data.raw }
        position[data] = i
    end
    return {
        triggers = triggers,
        position = position,
        matcher = #triggers > 0 and rune._regex.matcher(specs) or nil,
    }
end

-- Bring the pass's matcher flags up to date with the registry: one Go call
-- per batch of changes, none while nothing changes.
local function sync(pass)
    if pass.synced == changes or not pass.matcher then
        return
    end
    local flags = {}
    for i, data in ipairs(pass.triggers) do
        flags[i] = registry:active(data)
    end
    pass.matcher:set_active(flags)
    pass.synced = changes
end

-- The pass for `on` ("output" or "prompt") over the current snapshot.
local function current_pass(on)
    local snapshot = registry:snapshot()
    if snapshot ~= built_from then
        local lists = { [ON_OUTPUT] = {}, [ON_PROMPT] = {} }
        for _, data in ipairs(snapshot) do
            local list = lists[data.on]
            list[#list + 1] = data
        end
        passes[ON_OUTPUT] = build_pass(lists[ON_OUTPUT])
        passes[ON_PROMPT] = build_pass(lists[ON_PROMPT])
        built_from = snapshot
    end
    local pass = passes[on]
    sync(pass)
    return pass
end

local function trim(s)
    return (s:gsub("%s+$", ""))
end

-- Open spans: data table ref -> {lines, pieces, matches}. Module
-- state, so /reload drops any in-progress span with the VM.
local open = {}

local function drop_inactive_spans()
    for data in pairs(open) do
        if not registry:active(data) then
            open[data] = nil
        end
    end
end

-- Fire a complete or explicitly closed span. Its lines have already passed
-- through the display pipeline, so return values are ignored.
local function fire_span(data, span_state, to_remove)
    local ctx = {
        line = span_state.lines[1],
        lines = span_state.lines,
        text = table.concat(span_state.pieces, " "),
        name = data.name,
        group = data.group,
        type = "trigger",
        matches = span_state.matches,
    }
    if type(data.action) == "function" then
        registry:call(data, span_state.matches, ctx)
    elseif type(data.action) == "string" and data.action ~= "" then
        rune.send(rune.substitute_captures(data.action, span_state.matches))
    end
    if data.once then
        to_remove[#to_remove + 1] = data._handle
    end
end

local function remove_once_triggers(to_remove)
    for _, handle in ipairs(to_remove) do
        handle:remove()
    end
end

-- Fire and close every open span.
function rune.trigger._flush_spans()
    if next(open) == nil then return end
    drop_inactive_spans()
    if next(open) == nil then return end
    local to_remove = {}
    for _, data in ipairs(registry:snapshot()) do
        local span_state = open[data]
        if span_state then
            open[data] = nil
            -- An earlier span action may have removed, disabled, or muted a
            -- later trigger from this snapshot.
            if registry:active(data) then
                fire_span(data, span_state, to_remove)
            end
        end
    end
    remove_once_triggers(to_remove)
end

-- Drop open spans without firing actions or removing once-triggers.
function rune.trigger._discard_spans()
    open = {}
end

local function new_span(data, matches, line, clean_line)
    local piece = (data.mode == MODE_REGEX and #matches > 0)
        and matches[#matches] or clean_line
    local span_state = { lines = { line }, pieces = {}, matches = matches }
    piece = trim(piece)
    if piece ~= "" then
        span_state.pieces[1] = piece
    end
    return span_state
end

local function span_ends(data, span_state, raw_line, clean_line)
    local sp = data.span
    if sp.to and rune.regex.match(sp.to, sp.raw and raw_line or clean_line) then
        return true
    end
    return #span_state.lines >= sp.max
end

local function trigger_context(data, matches, line)
    return {
        line = line, -- Line object with :raw() and :clean()
        name = data.name,
        group = data.group,
        type = "trigger",
        matches = matches,
    }
end

-- Run one non-span trigger action with context prepared by its caller.
local function fire_trigger(data, matches, ctx, to_remove)
    local gagged = data.gag
    local replacement = nil

    if data.action then
        if type(data.action) == "function" then
            local ok, result = registry:call(data, matches, ctx)
            if ok then
                if result == false then
                    gagged = true
                elseif type(result) == "string" then
                    replacement = result
                end
            end
        elseif type(data.action) == "string" and data.action ~= "" then
            rune.send(rune.substitute_captures(data.action, matches))
        end
    end

    if data.once then
        to_remove[#to_remove + 1] = data._handle
    end
    return gagged, replacement
end

-- Positions in `pass` to visit at or after `from`, ascending: every match,
-- plus every open span, which also collects the lines that do not match it.
-- Returns the positions and a map from matching position to captures.
local function output_visits(pass, from, positions, captures)
    local order, matches_at = {}, {}
    for i, pos in ipairs(positions or {}) do
        order[i] = pos
        matches_at[pos] = captures[i]
    end
    local merged = false
    for data in pairs(open) do
        local pos = pass.position[data]
        if pos and pos >= from and not matches_at[pos] then
            order[#order + 1] = pos
            merged = true
        end
    end
    if merged then
        table.sort(order)
    end
    return order, matches_at
end

-- Process one complete line, including output triggers and spans.
function rune.trigger._process_output(line)
    drop_inactive_spans()

    local raw_line = line:raw()
    -- The pass is fixed for this line: a trigger action that adds or removes
    -- triggers must not perturb it (removals are still honored via active()).
    local pass = current_pass(ON_OUTPUT)
    if not pass.matcher then
        return raw_line, true
    end
    local clean_line = line:clean()
    local positions, captures = pass.matcher:match(clean_line, raw_line, 1)
    if not positions and next(open) == nil then
        return raw_line, true
    end

    local gagged = false
    local to_remove = {}
    local order, matches_at = output_visits(pass, 1, positions, captures)
    local k = 1
    while k <= #order do
        local pos = order[k]
        k = k + 1
        local data = pass.triggers[pos]
        if registry:active(data) then
            local matches = matches_at[pos]
            local replacement
            if open[data] then
                local span_state
                if matches then
                    -- New header mid-span: flush the previous message and
                    -- start a new one from this line if the action left this
                    -- reusable trigger active.
                    local previous = open[data]
                    open[data] = nil
                    fire_span(data, previous, to_remove)
                    if not data.once and registry:active(data) then
                        span_state = new_span(data, matches, line, clean_line)
                    end
                else
                    span_state = open[data]
                    span_state.lines[#span_state.lines + 1] = line
                    local piece = trim(clean_line)
                    if piece ~= "" then
                        span_state.pieces[#span_state.pieces + 1] = piece
                    end
                end
                if span_state then
                    if data.gag then
                        gagged = true
                    end
                    if span_ends(data, span_state, raw_line, clean_line) then
                        open[data] = nil
                        fire_span(data, span_state, to_remove)
                    else
                        open[data] = span_state
                    end
                end
            elseif matches then
                if data.span then
                    if data.gag then
                        gagged = true
                    end
                    local span_state = new_span(data, matches, line, clean_line)
                    if span_ends(data, span_state, raw_line, clean_line) then
                        fire_span(data, span_state, to_remove)
                    else
                        open[data] = span_state
                    end
                else
                    local action_gagged
                    action_gagged, replacement = fire_trigger(
                        data, matches, trigger_context(data, matches, line),
                        to_remove)
                    if action_gagged then
                        gagged = true
                    end
                    if replacement ~= nil then
                        line = rune.line.new(replacement)
                        raw_line = line:raw()
                        clean_line = line:clean()
                    end
                end
            end
            if replacement ~= nil or pass.synced ~= changes then
                -- Later triggers see rewrites and enables/disables from
                -- earlier actions, so the rest of the pass is matched again.
                sync(pass)
                order, matches_at = output_visits(pass, pos + 1,
                    pass.matcher:match(clean_line, raw_line, pos + 1))
                k = 1
            end
        end
    end

    remove_once_triggers(to_remove)
    if gagged then
        return "", false
    end
    return raw_line, true
end

-- Process one prompt overlay update without changing span state.
function rune.trigger._process_prompt(line, confirmed)
    local raw_line = line:raw()
    local pass = current_pass(ON_PROMPT)
    if not pass.matcher then
        return raw_line, true
    end
    local clean_line = line:clean()
    local positions, captures = pass.matcher:match(clean_line, raw_line, 1)
    if not positions then
        return raw_line, true
    end

    local gagged = false
    local to_remove = {}
    local i = 1
    while i <= #positions do
        local pos, matches = positions[i], captures[i]
        i = i + 1
        local data = pass.triggers[pos]
        if registry:active(data) then
            local ctx = trigger_context(data, matches, line)
            ctx.confirmed = confirmed
            local action_gagged, replacement = fire_trigger(
                data, matches, ctx, to_remove)
            if action_gagged then
                gagged = true
            end
            if replacement ~= nil then
                line = rune.line.new(replacement)
                raw_line = line:raw()
                clean_line = line:clean()
            end
            if replacement ~= nil or pass.synced ~= changes then
                -- Later prompt triggers see rewrites and enables/disables
                -- from earlier actions, so the rest of the pass is matched
                -- again.
                sync(pass)
                positions, captures = pass.matcher:match(clean_line, raw_line, pos + 1)
                positions = positions or {}
                i = 1
            end
        end
    end

    remove_once_triggers(to_remove)
    if gagged then
        return "", false
    end
    return raw_line, true
end

-- Defaults

-- Every output line runs through the triggers at priority 100.
rune.hooks.on("output", function(line)
    local modified, show = rune.trigger._process_output(line)
    if not show then
        return false
    end
    return modified
end, { name = "_trigger-output", priority = 100 })

-- Prompt triggers opt into partial lines, which may repeat as they grow.
rune.hooks.on("prompt", function(line, confirmed)
    local modified, show = rune.trigger._process_prompt(line, confirmed)
    if not show then
        return false
    end
    return modified
end, { name = "_trigger-prompt", priority = 100 })

-- /triggers - List all triggers
rune.command.add("triggers", function()
    local triggers = rune.trigger.list()
    rune.echo(green("[Triggers]") .. gray(" (" .. #triggers .. " total)"))
    if #triggers == 0 then
        rune.echo("  " .. gray("(none)"))
        return
    end
    for _, t in ipairs(triggers) do
        local status = t.enabled and green("[on] ") or red("[off]")
        local group_str = t.group and ("  " .. cyan("<" .. t.group .. ">")) or ""
        local flags = {}
        if t.gag then flags[#flags + 1] = "gag" end
        if t.once then flags[#flags + 1] = "once" end
        if t.raw then flags[#flags + 1] = "raw" end
        if t.span then flags[#flags + 1] = "span" end
        if t.on == "prompt" then flags[#flags + 1] = "on:prompt" end
        local name_str = t.name and (" " .. gray("name:") .. t.name) or ""
        local flags_str = #flags > 0 and ("  " .. gray("(" .. table.concat(flags, ", ") .. ")")) or ""
        local src_str = rune.registry._origin(t)
        rune.echo(string.format("  %s %-8s %s %s %s%s%s%s%s",
            status, t.mode, yellow('"' .. t.match .. '"'), gray("->"), t.value, name_str, group_str, flags_str, src_str))
    end
end, "List all triggers")

-- /test <line> - Simulate server output (test triggers)
rune.command.add("test", function(args)
    if args == "" then
        rune.echo("[Usage] /test <line>")
        return
    end

    rune.echo("[Test Input] " .. args)

    local modified, show = rune.trigger._process_output(rune.line.new(args))
    if show and modified ~= "" then
        rune.echo("[Test Output] " .. modified)
    else
        rune.echo("[Test Output] (gagged)")
    end
end, "Test triggers with simulated line")
