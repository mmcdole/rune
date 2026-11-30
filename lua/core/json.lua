-- JSON
-- Encoding and decoding JSON text.
--
-- Go parses and writes the text (rune._json) and sets the limits; this
-- file owns the Lua-specific details: which tables are arrays or objects,
-- and how JSON null is represented.
--
-- API:
--   rune.json.encode(value)   -- JSON text, or nil + error
--   rune.json.decode(text)    -- value, or nil + error
--   rune.json.array(t?)  rune.json.object(t?)  -- mark a table's JSON type
--   rune.json.null            -- the JSON null value
--
-- Notes:
--   The kinds table remembers each table's JSON type without adding fields
--   or changing its metatable; weak keys let unused tables be collected.

local native = rune._json
local null = native.null
local kinds = setmetatable({}, { __mode = "k" })
local next, rawget, type = next, rawget, type

rune.json = { null = null }

local function mark(value, kind)
    if value == nil then value = {} end
    if type(value) ~= "table" then
        rune._raise("rune.json." .. kind .. ": table expected")
    end
    kinds[value] = kind
    return value
end

function rune.json.array(value)
    return mark(value, "array")
end

function rune.json.object(value)
    return mark(value, "object")
end

function rune.json.encode(value)
    return native.encode(value, kinds)
end

function rune.json.decode(text)
    if type(text) ~= "string" then rune._raise("rune.json.decode: string expected") end
    local packed, err = native.decode(text)
    if err then return nil, err end
    -- Remove Go's temporary wrappers, restore null values, and remember
    -- whether each returned table came from a JSON array or object.
    local function unwrap(v)
        if type(v) ~= "table" then return v end
        local kind = rawget(v, 1)
        if kind == "null" then return null end
        local result = rawget(v, 2)
        for key, child in next, result do result[key] = unwrap(child) end
        kinds[result] = kind
        return result
    end
    return unwrap(packed)
end
