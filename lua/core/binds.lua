-- Binds
-- Key bindings: a key runs a function, or a named input action the UI
-- performs itself (input.submit, input.newline, ...).
--
-- Go routes keys: named actions run in the UI, callbacks round-trip to
-- rune.binds._dispatch. This file owns the registry and the defaults.
--
-- API:
--   rune.bind(key or {keys}, action, opts?)  -- returns a handle (or handles)
--   rune.unbind(key)
--   rune.binds.list()                       -- {key, action, ...} by key
--   + shared management by key (get, enable, disable, toggle, remove,
--     count, clear, remove_group); see registry.lua
--
-- Notes:
--   The key is the registry name, so rune.binds.disable("ctrl+g") names the
--   bind you made. A key routed to a disabled bind is consumed without a
--   callback. clear() restores the default keys.

local yellow = rune.style.yellow

local registry = rune._registry.new{
    kind = "bind",
    on_change = rune._ui.binds_changed,
}

rune.binds = registry:expose()

-- Actions the UI runs itself; anything else must be a function.
local editor_actions = {
    ["input.submit"] = true,
    ["input.newline"] = true,
    ["input.toggle_mode"] = true,
    ["input.cancel"] = true,
    ["input.open_editor"] = true,
    ["input.delete_word"] = true,
    ["input.word_left"] = true,
    ["input.word_right"] = true,
}

-- An array is shorthand for independent bindings; returns an array of handles.
function rune.bind(key, action, opts)
    if type(action) ~= "function" and not editor_actions[action] then
        rune._raise("rune.bind: expected a callback or known input action")
    end
    local keys = type(key) == "table" and key or {key}
    local count, highest = 0, 0
    for index, value in pairs(keys) do
        if type(index) ~= "number" or index % 1 ~= 0 or index < 1 or
            type(value) ~= "string" or value == "" then
            rune._raise("rune.bind: expected a key or non-empty array of keys")
        end
        count = count + 1
        if index > highest then
            highest = index
        end
    end
    if count == 0 or highest ~= count then
        rune._raise("rune.bind: expected a key or non-empty array of keys")
    end
    local source
    opts, source = registry:validate_options(opts, "rune.bind")
    local handles = {}
    for _, name in ipairs(keys) do
        handles[#handles + 1] = registry:add({
            name = name,
            action = action,
        }, opts, "rune.bind", source)
    end
    return type(key) == "table" and handles or handles[1]
end

-- Remove a binding by key. Returns true if one existed.
function rune.unbind(key)
    return registry:remove(key)
end

-- List all binds - returns array of {key, action, name, group, enabled, source, core}
function rune.binds.list()
    local result = registry:list(function(row, data)
        row.key = data.name
        row.action = type(data.action) == "string" and data.action or nil
    end)
    table.sort(result, function(a, b) return a.key < b.key end)
    return result
end

-- INTERNAL: called by Go when a bound key is pressed.
-- Returns true if the key had an active callback binding.
function rune.binds._dispatch(key)
    local data = registry:entry(key)
    if not data or not registry:active(data) or type(data.action) ~= "function" then
        return false
    end
    registry:call(data)
    return true
end

-- Include inactive entries so disabled keys are consumed, but not advertised.
function rune.binds._bindings()
    local bindings = {}
    for _, data in ipairs(registry:snapshot()) do
        local action = type(data.action) == "string" and data.action or ""
        -- Only the built-in slash callback also inserts text locally.
        if data.core and data.name == "/" then
            action = "input.command_picker"
        end
        bindings[data.name] = {
            action = action,
            enabled = registry:active(data),
            order = data.id,
        }
    end
    return bindings
end

-- Defaults
-- Ordinary bindings, installed before user configuration.
rune.bind("enter", "input.submit")
rune.bind({"ctrl+j", "shift+enter", "ctrl+enter"}, "input.newline")
rune.bind("alt+v", "input.toggle_mode")

rune.bind("esc", "input.cancel")
rune.bind("ctrl+e", "input.open_editor")

-- Most terminals send ctrl+backspace as ctrl+h, so that combination
-- cannot be bound distinctly.
rune.bind({"ctrl+w", "alt+backspace"}, "input.delete_word")
rune.bind({"alt+left", "ctrl+left"}, "input.word_left")
rune.bind({"alt+right", "ctrl+right"}, "input.word_right")

-- /binds - List all key bindings
rune.command.add("binds", function()
    -- The key is the name, so there is no separate name column to print.
    rune._registry.print_list("Binds", rune.binds.list(), function(b)
        return string.format("%-16s", yellow(b.key))
    end)
end, "List all key bindings")
