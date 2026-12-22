---
title: Logging
description: Session transcripts that read like your screen, with a logging policy you can rewrite.
---

One command starts a transcript:

```txt
/log start             -- ~/.local/state/rune/logs/<timestamp>.log
/log start quest.log   -- or name it: ~/.local/state/rune/logs/quest.log
/log start raw         -- keep the colors (view with `less -R`)
/log status
/log stop
```

The log is a transcript of your game:

- server lines after triggers ran (rewrites logged as rewritten, gagged
  lines omitted)
- the local echo of what you typed
- what your scripts print with `rune.echo`, and `/echo`

Rune's own messages stay out: command output such as `/help`, `[System]`
notices, and script errors. So do prompts and panes; to log pane text, call
`rune.log.write` too. Passwords stay out, because the echo doesn't fire
while the server hides input. By default the log is
ANSI-stripped so it reads anywhere; `raw` keeps the escape codes for a
color-faithful transcript.

An active log survives `/reload` (the file handle is owned by the client,
not the Lua VM) and closes cleanly on exit.

## From Lua

```lua
rune.log.start(path?, opts?)  -- returns the resolved path, or nil + error
                              -- opts: { raw = true } keeps ANSI codes
rune.log.stop()               -- returns true if a log was open
rune.log.status()             -- active path or nil
rune.log.write(text)          -- append a line directly (no-op when not logging)
```

## Changing the policy

What gets written is three hooks at priority 200: `log-output` (server
lines), `log-echo` (typed input), and `log-print` (script output). To add
timestamps, replace each one you want stamped by registering under its name:

```lua
rune.hooks.on("output", function(line)
    rune.log.write(os.date("[%H:%M:%S] ") .. line:clean())
end, { name = "log-output", priority = 200 })
```

To keep script output out of the log:

```lua
rune.hooks.disable("log-print")
```

To log every raw line including gagged ones, register at a priority below
100, before the trigger handler runs.

To auto-log every session:

```lua
rune.hooks.on("connected", function(addr)
    if not rune.log.status() then
        rune.log.start()
    end
end)
```

**Related:** [rune.log reference](/reference/api/log/),
[Hooks & Events](/scripting/hooks/),
[Triggers](/scripting/triggers/)
