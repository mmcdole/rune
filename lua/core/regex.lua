-- Regex
-- Pattern matching with Go regexp syntax, and capture substitution.
--
-- Go owns compilation, caching, and matching (rune._regex); this file owns
-- how invalid patterns are reported and how captures reach actions.
--
-- API:
--   rune.regex.compile(pattern)      -- Regex userdata, or nil + error
--   rune.regex.validate(pattern)     -- true, or nil + error
--   rune.regex.match(pattern, text)  -- captures array, or nil
--   rune._substitute_captures(template, matches) -- internal: %1..%N

rune.regex = {}

-- Go compiles and caches valid patterns. Invalid ones are reported once each,
-- not on every line that tries them.
local reported = {}

-- Returns Regex userdata with :match(text) method, or nil + error
function rune.regex.compile(pattern)
    return rune._regex.compile(pattern)
end

-- Returns true, or nil + error message.
function rune.regex.validate(pattern)
    local re, err = rune._regex.compile(pattern)
    if not re then
        return nil, err
    end
    return true
end

-- Match pattern against text: the captures array (empty when the pattern has
-- none), or nil.
function rune.regex.match(pattern, text)
    local captures, err = rune._regex.match(pattern, text)
    if err and not reported[pattern] then
        reported[pattern] = true
        rune.echo(rune.style.red("[Regex]") .. " invalid pattern '" .. tostring(pattern) ..
            "': " .. tostring(err))
    end
    return captures
end

-- Substitute %1..%N capture references in a string action. Single pass
-- with greedy digits, so %10 means capture 10, not capture 1 then "0".
-- Unknown indices stay literal, and captured text is inserted literally,
-- so a "%" in matched text cannot corrupt the template.
function rune._substitute_captures(template, matches)
    return (template:gsub("%%(%d+)", function(d)
        return matches[tonumber(d)]
    end))
end
