-- Bars
-- Status bars: a named renderer returns a string or {left, center, right}
-- for a bar slot in the layout, plus Rune's default status bar (connection,
-- scroll state, the Tab completion list) and the Ctrl+C double-press quit.
--
-- Go calls rune.bars._render_all on its render tick and pushes the
-- results to the UI; this file owns the renderer registry and the default
-- status bar.
--
-- API:
--   rune.ui.bar(name, render_fn, opts?)  -- render_fn(width)
--   rune.bars.list()                     -- {bar, ...} by bar name
--   + shared management by bar name (get, enable, disable, toggle, remove,
--     count, clear, remove_group); see registry.lua
--
-- Notes:
--   The bar's layout name is its registry name, so re-registering it
--   replaces the renderer and rune.bars.disable("status") addresses the
--   bar you see. Replace the default status bar by registering your own:
--   rune.ui.bar("status", fn). A renderer that keeps failing is disabled,
--   not retried four times a second.

local green, yellow, gray, dim, inverse =
    rune.style.green, rune.style.yellow, rune.style.gray, rune.style.dim, rune.style.inverse

local registry = rune._registry.new{
    kind = "bar",
    on_change = rune._ui.bars_changed,
}

rune.bars = registry:expose()

-- rune.ui.bar extends the rune.ui table (ui.lua) because this file owns
-- the bar registry.
function rune.ui.bar(name, render_fn, opts)
    if type(name) ~= "string" or name == "" then
        rune._raise("rune.ui.bar: name must be a non-empty string")
    end
    if type(render_fn) ~= "function" then
        rune._raise("rune.ui.bar: render_fn must be a function")
    end
    return registry:add({
        name = name,
        action = render_fn,
    }, opts, "rune.ui.bar")
end

-- List all bars - returns array of {bar, name, group, enabled, source, core}
function rune.bars.list()
    local result = registry:list(function(row, data)
        row.bar = data.name
    end)
    table.sort(result, function(a, b) return a.bar < b.bar end)
    return result
end

-- INTERNAL: called by Go on the render tick.
-- Returns { [name] = string | {left, center, right} } for active bars.
function rune.bars._render_all(width)
    local out = {}
    -- Snapshot: a renderer that (re)registers bars must not perturb
    -- this render pass.
    for _, data in ipairs(registry:snapshot()) do
        if registry:active(data) then
            local ok, result = registry:call(data, width)
            if ok and (type(result) == "string" or type(result) == "table") then
                out[data.name] = result
            end
        end
    end
    return out
end

-- Defaults

-- /bars - List all bar renderers
rune.command.add("bars", function()
    rune._registry.print_list("Bars", rune.bars.list(), function(b)
        return string.format("%-16s", yellow(b.bar))
    end)
end, "List all bar renderers")

-- Ctrl+C double-press quit: the first press on an empty line arms quit
-- for QUIT_WINDOW seconds and the status bar says so; a second press in
-- that window quits. A timestamp rather than a timer, so nothing can
-- cancel the expiry and leave quit armed; the bar's periodic redraw
-- clears the warning.
local QUIT_WINDOW = 2
local quit_at

local function quit_armed()
    return quit_at ~= nil and rune.time() - quit_at < QUIT_WINDOW
end

local function on_ctrl_c()
    if rune.input.get() ~= "" then
        rune.input.set("")
        return
    end
    if quit_armed() then
        rune.quit()
    else
        quit_at = rune.time()
        rune.ui.refresh_bars()
    end
end

-- Render completion bar when cycling through matches
local function render_completion_bar(comp)
    local parts = {}

    for i, match in ipairs(comp.matches) do
        if i == comp.index then
            -- Current selection: inverse (highlighted)
            parts[#parts + 1] = inverse(match)
        else
            -- Other options: dimmed
            parts[#parts + 1] = dim(match)
        end
    end

    local left = table.concat(parts, " ")
    local right = dim("(" .. comp.index .. "/" .. #comp.matches .. ")")

    return { left = left, right = right }
end

-- Ctrl+C: with text in the input it clears the line; on an empty line the
-- first press warns and a second press within the window quits.
rune.bind("ctrl+c", on_ctrl_c)

-- The status bar. Go re-renders it every 250ms, which also clears an
-- expired quit warning.
rune.ui.bar("status", function()
    -- Check if we should show completion bar instead (only when cycling with multiple matches)
    local comp = rune._completion
    if comp and comp.original and #comp.matches > 1 then
        return render_completion_bar(comp)
    end

    local state = rune.state

    -- Left side: connection status (or quit warning)
    local left
    if quit_armed() then
        left = yellow("Press Ctrl+C again to exit")
    elseif state.connected then
        left = green("●") .. " " .. gray(state.address)
    else
        left = gray("●") .. " " .. gray("Disconnected")
    end

    -- Right side: scroll mode indicator
    local right
    if state.search_active then
        right = yellow("SEARCH")
    elseif state.scroll_mode == "scrolled" then
        right = yellow("SCROLL") .. " " .. dim("(" .. state.scroll_lines .. " new)")
    else
        right = dim("LIVE")
    end

    return { left = left, right = right }
end)
