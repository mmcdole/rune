-- Log
-- Session logging to a file: what gets written, and /log.
--
-- Go owns the file handle (rune._log), so an active log survives /reload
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
--   lines skipped) and the local echo of typed input. Echo never fires
--   while the server hides input, so passwords stay out. Plain mode strips
--   ANSI so the log reads like the screen. Change the policy by
--   re-registering the "log-output" / "log-echo" hooks.

local green, red, gray = rune.style.green, rune.style.red, rune.style.gray

rune.log = {}

-- Whether a log is open, so the output hook skips its Go calls on every
-- line while none is. Go may still close the log after a write error;
-- writes are then no-ops until the next start.
local log_open = rune._log.status() ~= nil

-- Raw mode keeps ANSI codes in the log. The file handle outlives
-- /reload in Go, so the mode has to as well: it is mirrored into
-- rune.session and restored when this module reloads over an open
-- log - otherwise a raw log would silently turn stripped mid-file.
local raw_mode = log_open and rune.session.get("log_raw") ~= nil

local function default_path()
    return rune.state_dir .. "/logs/" .. os.date("%Y-%m-%d_%H-%M-%S") .. ".log"
end

local function stamp(what)
    rune._log.write("--- Log " .. what .. " " .. os.date("%Y-%m-%d %H:%M:%S") .. " ---")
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
    local resolved, err = rune._log.start(path)
    if not resolved then
        return nil, err
    end
    log_open = true
    raw_mode = not not (opts and opts.raw)
    if raw_mode then
        rune.session.set("log_raw", "1")
    else
        rune.session.delete("log_raw")
    end
    stamp("started")
    return resolved
end

-- Stop logging. Returns true if a log was open.
function rune.log.stop()
    if not rune._log.status() then
        log_open = false
        raw_mode = false
        rune.session.delete("log_raw")
        return false
    end
    stamp("stopped")
    log_open = false
    raw_mode = false
    rune.session.delete("log_raw")
    return rune._log.stop()
end

-- Returns the active log path, or nil.
rune.log.status = rune._log.status

-- Append one line to the log directly. No-op while no log is open.
rune.log.write = rune._log.write

-- Defaults

-- Priority 200: runs after the core trigger handlers (priority 100),
-- so the log sees the final rewritten text and never sees gagged
-- lines.
rune.hooks.on("output", function(line)
    if log_open then
        rune._log.write(raw_mode and line:raw() or line:clean())
    end
end, { name = "log-output", priority = 200 })

rune.hooks.on("echo", function(text)
    if log_open then
        rune._log.write(raw_mode and text or rune._strip_ansi(text))
    end
end, { name = "log-echo", priority = 200 })

-- /log - status, start [raw|path], stop
rune.command.add("log", function(args)
    local sub, rest = args:match("^(%S*)%s*(.*)$")
    if sub == "" or sub == "status" then
        local path = rune.log.status()
        if path then
            rune.echo(green("[Log]") .. " logging to " .. path ..
                (raw_mode and gray("  (raw)") or ""))
        else
            rune.echo(gray("[Log] not logging") ..
                "  (/log start [raw] [file], /log stop)")
        end
    elseif sub == "start" then
        local current = rune.log.status()
        if current then
            rune.echo("[Log] already logging to " .. current ..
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
            rune.echo(green("[Log]") .. " logging to " .. path ..
                (raw and gray("  (raw)") or ""))
        else
            rune.echo(red("[Error]") .. " " .. tostring(err))
        end
    elseif sub == "stop" then
        local path = rune.log.status()
        if rune.log.stop() then
            rune.echo(green("[Log]") .. " stopped (" .. path .. ")")
        else
            rune.echo(gray("[Log] not logging"))
        end
    else
        rune.echo("[Usage] /log [status] | /log start [raw] [file] | /log stop")
    end
end, "Log the session to a file (/log start [raw] [file], /log stop)")
