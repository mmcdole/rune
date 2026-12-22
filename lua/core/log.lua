-- Log
-- Session logging to a file: what gets written, and /log.
--
-- Go owns the file handle and mode, so an active log survives /reload
-- and is closed on exit; this file owns the policy.
--
-- API:
--   rune.log.start(path?, opts?)  -- opts.raw keeps ANSI; path, or nil + error
--   rune.log.stop()               -- true if a log was open
--   rune.log.status()             -- the active path, or nil
--   rune.log.write(text)          -- append a line (no-op while not logging)
--
-- Notes:
--   Written: server output after triggers (rewritten as rewritten, gagged
--   lines skipped), the local echo of typed input, and what scripts print
--   with rune.echo. Rune's own messages, prompts, and panes are not. Input
--   echo never fires while the server hides input, so passwords stay out. Plain
--   mode strips ANSI. Change the policy by re-registering the "log-output" /
--   "log-input-echo" / "log-echo" hooks.

local green, red, gray = rune.style.green, rune.style.red, rune.style.gray

rune.log = {}

-- Cache the mode so inactive hooks never cross into Go.
local _, mode = rune._log.status()

local function write(text)
    if not rune._log.write(text) then mode = nil end
end

local function default_path()
    return os.date("%Y-%m-%d_%H-%M-%S") .. ".log"
end

local function stamp(what)
    write("--- Log " .. what .. " " .. os.date("%Y-%m-%d %H:%M:%S") .. " ---")
end

-- Start logging. path defaults to state_dir/logs/<timestamp>.log; a
-- relative path is taken under state_dir/logs too (Go resolves it).
-- opts: { raw = true } keeps ANSI codes instead of stripping them.
-- Returns the resolved path, or nil + error message.
function rune.log.start(path, opts)
    if opts ~= nil and type(opts) ~= "table" then
        rune._raise("rune.log.start: opts must be a table")
    end
    if path == nil or path == "" then
        path = default_path()
    end
    local raw = not not (opts and opts.raw)
    local resolved, err = rune._log.start(path, raw)
    if not resolved then
        return nil, err
    end
    mode = raw and "raw" or "plain"
    stamp("started")
    return resolved
end

-- Stop logging. Returns true if a log was open.
function rune.log.stop()
    if not mode then return false end
    stamp("stopped")
    mode = nil
    return rune._log.stop()
end

-- Returns the active log path, or nil.
function rune.log.status()
    local path = rune._log.status()
    return path
end

-- Append one line to the log directly. No-op while no log is open.
rune.log.write = write

-- Defaults

-- Priority 200: runs after the core trigger handlers (priority 100),
-- so the log sees the final rewritten text and never sees gagged
-- lines.
rune.hooks.on("output", function(line)
    if mode then
        write(mode == "raw" and line:raw() or line:clean())
    end
end, { name = "log-output", priority = 200 })

rune.hooks.on("input_echo", function(text)
    if mode then
        write(mode == "raw" and text or rune._strip_ansi(text))
    end
end, { name = "log-input-echo", priority = 200 })

rune.hooks.on("echo", function(text)
    if mode then
        write(mode == "raw" and text or rune._strip_ansi(text))
    end
end, { name = "log-echo", priority = 200 })

-- /log - status, start [raw|path], stop
rune.command.add("log", function(args)
    local sub, rest = args:match("^(%S*)%s*(.*)$")
    if sub == "" or sub == "status" then
        local path = rune.log.status()
        if path then
            rune._echo(green("[Log]") .. " logging to " .. path ..
                (mode == "raw" and gray("  (raw)") or ""))
        else
            rune._echo(gray("[Log] not logging") ..
                "  (/log start [raw] [file], /log stop)")
        end
    elseif sub == "start" then
        local current = rune.log.status()
        if current then
            rune._echo("[Log] already logging to " .. current ..
                " (/log stop first)")
            return
        end
        local raw = false
        local file = rest
        local first, remainder = rest:match("^(%S+)%s*(.*)$")
        if first == "raw" then
            raw = true
            file = remainder
        end
        local path, err = rune.log.start(file ~= "" and file or nil, { raw = raw })
        if path then
            rune._echo(green("[Log]") .. " logging to " .. path ..
                (raw and gray("  (raw)") or ""))
        else
            rune._echo(red("[Error]") .. " " .. tostring(err))
        end
    elseif sub == "stop" then
        local path = rune.log.status()
        if rune.log.stop() then
            rune._echo(green("[Log]") .. " stopped (" .. path .. ")")
        else
            rune._echo(gray("[Log] not logging"))
        end
    else
        rune._echo("[Usage] /log [status] | /log start [raw] [file] | /log stop")
    end
end, "Log the session to a file (/log start [raw] [file], /log stop)")
