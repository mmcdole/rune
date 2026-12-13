-- Aliases
-- Match typed commands and expand or handle them.
--
-- Pure Lua; the regex engine is Go's (rune.regex). Input dispatch
-- (input.lua) calls rune.alias._process on every command.
--
-- API:
--   rune.alias.exact(phrase, action, opts?)   -- a literal command phrase
--   rune.alias.regex(pattern, action, opts?)  -- Go regexp on the whole line
--   rune.alias._process(input)                -- internal: processed, result
--   rune.alias.list()                         -- exact first, then regex
--   + shared management (get, enable, disable, toggle, remove, count,
--     clear, remove_group); see registry.lua
--
-- Options (beyond name, group):
--   once     = true  -- remove after the first match
--   priority = 50    -- order among regex aliases (lower first)
--
-- Notes:
--   Exact aliases are tried first (the longest registered phrase wins);
--   regex aliases only when none matches. An exact alias is named for its
--   normalized phrase.
--
--   An action is a string (expansion text; %1 %2 substitute regex
--   captures) or a function: function(args, ctx) for exact aliases (args
--   = text after the phrase), function(matches, ctx) for regex. ctx =
--   {line, name, group, type = "alias", args | matches}. A function that
--   returns a string expands to it; nil consumes the command.

local yellow, gray = rune.style.yellow, rune.style.gray

-- Exact-command index: a word trie, so dispatch follows only registered
-- prefixes and stops at the first impossible continuation. (An exact alias
-- is named for its phrase, so the registry's name index is the phrase map.)
local exact_root = { children = {} }

local function index_exact(data)
    local node = exact_root
    local words = {}
    for word in data.pattern:gmatch("%S+") do
        words[#words + 1] = word
        local child = node.children[word]
        if not child then
            child = { children = {} }
            node.children[word] = child
        end
        node = child
    end
    node.alias = data
    data._exact_words = words
end

local function unindex_exact(data)
    local words = data._exact_words
    if not words then
        return
    end

    local node = exact_root
    local path = { node }
    for _, word in ipairs(words) do
        node = node.children[word]
        if not node then
            data._exact_words = nil
            return
        end
        path[#path + 1] = node
    end

    if node.alias == data then
        node.alias = nil
    end
    for i = #words, 1, -1 do
        local child = path[i + 1]
        if child.alias == nil and next(child.children) == nil then
            path[i].children[words[i]] = nil
        else
            break
        end
    end
    data._exact_words = nil
end

local NONE = {}

local registry = rune._registry.new{
    kind = "alias",
    options = { priority = "number", once = "boolean" },
    index_by = "mode",
    on_add = function(data)
        if data.mode == "exact" then
            index_exact(data)
        end
    end,
    on_remove = function(data)
        if data.mode == "exact" then
            unindex_exact(data)
        end
    end,
}

-- Create an alias (internal)
local function create_alias(pattern, action, opts, mode)
    local api = "rune.alias." .. mode
    if type(action) ~= "function" and type(action) ~= "string" then
        rune._raise(api .. ": action must be a function or string")
    end
    return registry:add({
        pattern = pattern,
        action = action,
        mode = mode,
        name = mode == "exact" and pattern or nil, -- an exact alias is named for its phrase
    }, opts, api)
end

-- Public API

rune.alias = registry:expose()

-- Match a literal command phrase. Whitespace separates words rather
-- than being part of the phrase, matching the input parser's behavior.
-- The normalized phrase is the alias's name, so rune.alias.get("gc")
-- and rune.alias.disable("gc") address it by what you typed to make it.
function rune.alias.exact(phrase, action, opts)
    if type(phrase) ~= "string" then
        rune._raise("rune.alias.exact: phrase must be a string")
    end
    local normalized = phrase:gsub("%s+", " ")
    normalized = normalized:gsub("^ ", ""):gsub(" $", "")
    if normalized == "" then
        rune._raise("rune.alias.exact: phrase must contain at least one word")
    end
    return create_alias(normalized, action, opts, "exact")
end

-- Go regexp match on full input line
-- Raises on an invalid pattern so typos fail loudly at registration,
-- with the caller's file:line, instead of never matching.
function rune.alias.regex(pattern, action, opts)
    if type(pattern) ~= "string" then
        rune._raise("rune.alias.regex: pattern must be a string")
    end
    local ok, err = rune.regex.validate(pattern)
    if not ok then
        rune._raise("rune.alias.regex: invalid pattern '" .. pattern .. "': " .. tostring(err))
    end
    return create_alias(pattern, action, opts, "regex")
end

-- List all aliases - returns array of {match, mode, name, value, enabled, ...}
-- Exact aliases first (sorted by key), then regex aliases in priority order.
function rune.alias.list()
    local rows = registry:list(function(row, data)
        row.match = data.pattern
        row.value = type(data.action) == "function" and "(function)" or tostring(data.action)
        row.mode = data.mode
        row.once = data.once
    end)
    local exact, regex = {}, {}
    for _, row in ipairs(rows) do
        local bucket = row.mode == "exact" and exact or regex
        bucket[#bucket + 1] = row
    end
    table.sort(exact, function(a, b) return a.match < b.match end)
    for _, row in ipairs(regex) do
        exact[#exact + 1] = row
    end
    return exact
end

-- Dispatch

-- Run a matched alias. A function action is called protected (quarantined
-- after repeated failures) with arg and a ctx whose `field` holds arg; a
-- string action yields `expansion`. A once alias is removed. Returns true and
-- the result: a replacement command, or nil when the command was consumed.
local function fire(data, input, arg, field, expansion)
    -- The callback can send the same command again.
    if data.once then
        data._handle:remove()
    end
    local result = expansion
    if type(data.action) == "function" then
        local ctx = { line = input, name = data.name, group = data.group, type = "alias" }
        ctx[field] = arg
        local _, value = registry:call(data, arg, ctx)
        result = value
    end
    return true, result
end

-- Process input through aliases
-- Returns: processed (bool), result (string or nil)
-- If processed is true and result is nil, input was consumed by function alias
-- If processed is true and result is string, use result as new input
-- If processed is false, no alias matched
function rune.alias._process(input)
    -- First walk the exact-alias trie: a named phrase beats a pattern that
    -- happens to match it. Retaining the last active candidate makes the
    -- most specific (longest) phrase win.
    local winner, winner_end = nil, nil
    local node = exact_root
    local token_start, token_end = input:find("%S+")
    if token_start == 1 then
        while token_start do
            local token = input:sub(token_start, token_end)
            node = node.children[token]
            if not node then
                break
            end
            local candidate = node.alias
            if candidate and registry:active(candidate) then
                winner = candidate
                winner_end = token_end
            end
            token_start, token_end = input:find("%S+", token_end + 1)
        end
    end
    if winner then
        local args_start = input:find("%S", winner_end + 1)
        local args = args_start and input:sub(args_start) or ""
        local expansion
        if type(winner.action) == "string" then
            expansion = args ~= "" and (winner.action .. " " .. args) or winner.action
        end
        return fire(winner, input, args, "args", expansion)
    end

    -- Then try regex aliases (priority order) - uses Go regexp
    for _, data in ipairs(registry.indexed.regex or NONE) do
        if registry:active(data) then
            local matches = rune.regex.match(data.pattern, input)
            if matches then
                local expansion
                if type(data.action) == "string" then
                    expansion = rune._substitute_captures(data.action, matches)
                end
                return fire(data, input, matches, "matches", expansion)
            end
        end
    end

    return false, nil
end

-- Defaults

-- Alias Search (Ctrl+T)
rune.bind("ctrl+t", function()
    local aliases = rune.alias.list()

    -- Format for picker
    local items = {}
    for _, a in ipairs(aliases) do
        items[#items + 1] = {
            text = a.match,
            desc = a.value,
            value = a.match,
        }
    end

    rune.ui.picker.show({
        title = "Aliases",
        items = items,
        on_select = function(val)
            rune.input.set(val)
        end
    })
end)

-- /aliases - List all aliases
rune.command.add("aliases", function()
    rune._registry.print_list("Aliases", rune.alias.list(), function(a)
        -- An exact alias is named for its phrase, already in the match column.
        local name = (a.name and a.name ~= a.match) and (" " .. gray("name:") .. a.name) or ""
        return string.format("%-8s %s %s %s%s%s", a.mode, yellow('"' .. a.match .. '"'),
            gray("->"), a.value, name, rune._registry.flags(a.once and "once"))
    end)
end, "List all aliases")
