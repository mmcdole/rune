-- Base
-- The thin Lua faces of things Go owns: configuration, client state,
-- line objects, session and durable storage, and the core actions.
--
-- Go owns every value here (rune._config, rune._state, rune._session,
-- rune._store) and the actions behind them; this file defines the public
-- names, since every public rune.* name lives in Lua.
--
-- API:
--   rune.time()  rune.quit()  rune.reload()  rune.load(path)
--   rune.config.get(key)  rune.config.set(key, value)
--   rune.state.<field>                     -- read-only client state
--   rune.line.new(raw)                     -- line object with :raw()/:clean()
--   rune.session.get/set/delete(key)       -- survives /reload
--   rune.store.get/set/delete(key)         -- survives restarts
--   rune.debug, rune.dbg(msg)
--
-- Notes:
--   Core files print Rune's own messages with rune._echo. The public
--   rune.echo (hooks.lua) is for script text, which also reaches the log.
--   rune.version, rune.engine, rune.config_dir, and rune.state_dir are data
--   set by Go.

-- Configuration
-- Go owns the typed values and defaults.

rune.config = {
    get = rune._config.get,
    set = rune._config.set,
}

setmetatable(rune.config, {
    __newindex = function()
        error("rune.config: values cannot be assigned directly; use rune.config.set(key, value)", 2)
    end,
})

-- Core actions

-- Wall-clock seconds since the Unix epoch, with sub-second precision.
-- Subtract two readings for a duration; os.date accepts it for display.
rune.time = rune._time

rune.quit = rune._quit
rune.reload = rune._reload

-- Load a Lua script. Returns true, or nil + error message.
rune.load = rune._load

rune.debug = false

function rune.dbg(msg)
    if rune.debug then
        rune.echo(rune.style.gray("[dbg]") .. " " .. msg)
    end
end

-- Client state
-- Go pushes updates into rune._state; rune.state is a read-only proxy so
-- scripts cannot corrupt it. Fields: connected, address, scroll_mode,
-- scroll_lines, search_active, width, height.

rune.state = setmetatable({}, {
    __index = function(_, key)
        return rune._state[key]
    end,
    __newindex = function()
        error("rune.state: read-only (the client owns this state)", 2)
    end,
})

-- Line objects
-- Server output arrives as objects with :raw() and :clean() methods (raw
-- keeps ANSI codes, clean strips them). rune.line.new builds a compatible
-- object from text, so a handler's rewrite flows on to the next handler.

rune.line = {}

function rune.line.new(raw)
    local clean
    return {
        raw = function() return raw end,
        clean = function()
            if clean == nil then
                clean = rune._strip_ansi(raw)
            end
            return clean
        end,
    }
end

-- Session store
-- Scoped to this client session: survives /reload (the VM is rebuilt)
-- but not exit. Values are strings; encode anything richer yourself.

rune.session = {
    set = rune._session.set,
    get = rune._session.get,
    delete = rune._session.delete,
}

-- Durable store
-- Backed by store.json in rune.config_dir, so values survive exit. Values
-- may be strings, numbers, booleans, or JSON-able tables. Writes hit disk
-- immediately.

rune.store = {
    set = rune._store.set,
    get = rune._store.get,
    delete = rune._store.delete,
}
