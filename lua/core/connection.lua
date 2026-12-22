-- Connection
-- Connecting: rune.connect/disconnect, world bookmarks, and the /connect,
-- /disconnect, /reconnect, /world, and /worlds commands.
--
-- Go owns the transport (dialing, TLS, telnet); this file owns how a
-- target is named and remembered. Bookmarks and the last address live in
-- rune.store, so they survive restarts.
--
-- API:
--   rune.connect(address)                 -- "host:port", optional tls:// scheme
--   rune.disconnect()
--   rune.world.add(name, address, opts?)  -- true, or nil + error
--   rune.world.remove(name)               -- true; false if absent; nil + error
--   rune.world.get(name)                  -- {address = ...}, or nil
--   rune.world.list()                     -- sorted {name, address}
--
-- Notes:
--   /connect resolves, in order: no arguments (a picker over saved
--   worlds), a world name, then "<host> <port> [tls|tls+insecure]" or a
--   bare address.

local green, red, yellow, gray = rune.style.green, rune.style.red, rune.style.yellow, rune.style.gray

local WORLDS_KEY = "worlds"
local USAGE_CONNECT = "[Usage] /connect <world> | /connect <host> <port> [tls|tls+insecure]"

rune.connect = rune._connect
rune.disconnect = rune._disconnect

-- World bookmarks

rune.world = {}

local function load_worlds()
    return rune.store.get(WORLDS_KEY) or {}
end

-- Add or replace a world. Extra opts keys are stored verbatim
-- alongside the address (room for future fields like on_connect).
-- Returns true, or nil + error message.
function rune.world.add(name, address, opts)
    if type(name) ~= "string" or name == "" or name:find("[%s:/]") then
        return nil, "world names cannot contain spaces, ':' or '/'"
    end
    if type(address) ~= "string" or not address:find(":") then
        return nil, "address must be host:port (optionally tls:// or tls+insecure://)"
    end
    local entry = {}
    if type(opts) == "table" then
        for k, v in pairs(opts) do entry[k] = v end
    end
    entry.address = address
    local worlds = load_worlds()
    worlds[name] = entry
    return rune.store.set(WORLDS_KEY, worlds)
end

-- Remove a world. Returns true if it existed, false if not, or nil + error
-- message if saving failed.
function rune.world.remove(name)
    local worlds = load_worlds()
    if not worlds[name] then
        return false
    end
    worlds[name] = nil
    return rune.store.set(WORLDS_KEY, worlds)
end

-- Returns the stored entry table ({address=..., ...}), or nil.
function rune.world.get(name)
    return load_worlds()[name]
end

-- Returns a sorted array of {name, address}.
function rune.world.list()
    local result = {}
    for name, entry in pairs(load_worlds()) do
        result[#result + 1] = { name = name, address = entry.address }
    end
    table.sort(result, function(a, b) return a.name < b.name end)
    return result
end

-- Parse "<host> <port> [tls|tls+insecure]" or a bare address into an
-- address string. Returns nil on bad scheme/shape.
local function parse_address(text)
    local host, port, scheme = text:match("^(%S+)%s+(%d+)%s*(%S*)$")
    if host then
        if scheme == "" then
            return host .. ":" .. port
        elseif scheme == "tls" or scheme == "tls+insecure" then
            return scheme .. "://" .. host .. ":" .. port
        end
        return nil
    end
    local addr = text:match("^(%S+)$")
    if addr and addr:find(":") then
        return addr
    end
    return nil
end

-- The address /reconnect dials and /world marks: this client's last connection,
-- or before its first, the last one saved by any client.
local function last_address()
    return rune.session.get("last_address") or rune.store.get("last_address")
end

local function print_worlds()
    local worlds = rune.world.list()
    rune.echo(green("[Worlds]") .. gray(" (" .. #worlds .. " total)"))
    if #worlds == 0 then
        rune.echo("  " .. gray("(none - /world add <name> <host> <port> [tls])"))
        return
    end
    local last = last_address()
    for _, w in ipairs(worlds) do
        local marker = (w.address == last) and green(" *") or "  "
        rune.echo(string.format(" %s %-16s %s", marker, yellow(w.name), w.address))
    end
end

-- Defaults

-- Remember the last address that actually connected (not every attempt).
rune.hooks.on("connected", function(addr)
    rune.session.set("last_address", addr)
    rune.store.set("last_address", addr)
end, { name = "_remember-address" })

rune.command.add("connect", function(args)
    if args == "" then
        local worlds = rune.world.list()
        if #worlds == 0 then
            rune.echo(USAGE_CONNECT)
            return
        end
        local items = {}
        for _, w in ipairs(worlds) do
            items[#items + 1] = { text = w.name, desc = w.address, value = w.name }
        end
        rune.ui.picker.show{
            title = "Connect",
            items = items,
            match_description = true,
            on_select = function(name)
                local entry = rune.world.get(name)
                if entry then
                    rune.connect(entry.address)
                end
            end,
        }
        return
    end

    local entry = rune.world.get(args)
    local address = entry and entry.address or parse_address(args)
    if address then
        rune.connect(address)
    else
        rune.echo(USAGE_CONNECT)
    end
end, "Connect to a world or address")

rune.command.add("disconnect", function()
    rune.disconnect()
end, "Disconnect from server")

rune.command.add("reconnect", function()
    local addr = last_address()
    if addr then
        rune.connect(addr)
    else
        rune.echo(red("[Error]") .. " No previous connection")
    end
end, "Reconnect to last server")

rune.command.add("world", function(args)
    local sub, rest = args:match("^(%S*)%s*(.*)$")
    if sub == "" or sub == "list" then
        print_worlds()
    elseif sub == "add" then
        local name, addr_text = rest:match("^(%S+)%s+(.+)$")
        local address = addr_text and parse_address(addr_text)
        if not address then
            rune.echo("[Usage] /world add <name> <host> <port> [tls|tls+insecure]")
            return
        end
        local ok, err = rune.world.add(name, address)
        if ok then
            rune.echo(green("[World]") .. " " .. name .. " -> " .. address)
        else
            rune.echo(red("[Error]") .. " " .. tostring(err))
        end
    elseif sub == "remove" then
        local name = rest:match("^(%S+)$")
        if not name then
            rune.echo("[Usage] /world remove <name>")
            return
        end
        local ok, err = rune.world.remove(name)
        if ok then
            rune.echo(green("[World]") .. " removed " .. name)
        elseif err then
            rune.echo(red("[Error]") .. " " .. tostring(err))
        else
            rune.echo(red("[Error]") .. " no world named " .. name)
        end
    else
        rune.echo("[Usage] /world [list] | /world add <name> <host> <port> [tls|tls+insecure] | /world remove <name>")
    end
end, "Manage world bookmarks (/world add|remove|list)")

rune.command.add("worlds", function()
    print_worlds()
end, "List saved worlds")
