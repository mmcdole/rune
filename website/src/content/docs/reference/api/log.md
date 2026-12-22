---
title: rune.log
description: Full signatures for session logging — start, stop, status, direct writes, and the logging policy.
---

Log the session to a file. For a task-oriented introduction, see
[Logging](/scripting/logging/).

## Quick reference

```lua
rune.log.start(path?, opts?)  -- start logging; returns resolved path, or nil + err
rune.log.stop()               -- stop; true if a log was open
rune.log.status()             -- the active log path, or nil
rune.log.write(text)          -- append a line directly (no-op while not logging)
```

`start` defaults the path to `<state_dir>/logs/<timestamp>.log`. A
relative path is also taken under `<state_dir>/logs/` wherever Rune was
started, so `quest.log` becomes `<state_dir>/logs/quest.log`. An absolute or `~` path is used as given.
An existing file is appended to, never truncated. Directories `start`
creates are private (`0700`) and a new log file is `0600`, since logs
hold tells and chats. `start`
stamps a header line; `stop` stamps a footer. `opts` takes
`{ raw = true }` to keep ANSI codes in the log instead of stripping
them — a color-faithful transcript, viewable with `less -R`. The file
handle is Go-owned: an active log (raw mode included) survives
`/reload` and is closed cleanly on exit. `/log start [raw] [file]`,
`/log stop`, and `/log status` drive the same functions from the
input line; `/log status` shows `(raw)` when the mode is on.

## The logging policy

What gets written is Lua policy, carried by three priority-200 hooks:

- `log-output`: server output after trigger processing (rewrites are logged
  as rewritten, gagged lines are not logged)
- `log-input-echo`: the local echo of accepted, possibly rewritten input
- `log-echo`: text scripts print with `rune.echo`, and `/echo`

Plain mode strips ANSI; raw mode keeps the codes. Prompts, panes, and Rune's
own messages (command output, `[System]` notices, script errors) are not
logged.

`rune.log.write` appends text as given, without stripping ANSI. A script that
already calls `rune.echo` does not need it for the same line.

:::note
The `input_echo` hook does not fire while the server suppresses echo, so
passwords stay out of logs.
:::

For a different policy, disable the default hooks and write your own
against `rune.log.write`:

```lua
rune.hooks.disable("log-output")
rune.hooks.on("output", function(line)
    rune.log.write(os.date("[%H:%M:%S] ") .. line:clean())
end, { priority = 200 })
```

**Related:** [Logging guide](/scripting/logging/) ·
[rune.hooks](/reference/api/hooks/) ·
[rune.trigger](/reference/api/trigger/)
