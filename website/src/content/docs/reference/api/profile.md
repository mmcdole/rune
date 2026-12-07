---
title: rune.profile
description: Profile Lua callback execution time — calls, self time, inclusive time, and max time per entry.
---

Measure where Lua CPU time is spent across triggers, hooks, aliases, timers,
GMCP handlers, bars, binds, and commands.

## Quick reference

```lua
rune.profile.start()       -- start a fresh run (true if started, false if already running)
rune.profile.stop()        -- stop and freeze stats (true if stopped, false if not running)
rune.profile.reset()       -- zero counters without changing running state
rune.profile.is_running()  -- true while profiling is active
rune.profile.stats()       -- snapshot of totals and per-entry timings (all times in seconds)

rune.profile.save(name)    -- keep the current stats() as a named snapshot
rune.profile.saved()       -- summaries of the saved snapshots, oldest first
rune.profile.load(name)    -- a saved snapshot, or nil
rune.profile.drop(name)    -- forget a snapshot ("all": every one); number dropped
rune.profile.compare(a, b) -- snapshot a against snapshot b, or the current run
```

While stopped, profiling has zero overhead: Rune's dispatch functions run
unwrapped. Starting swaps them internally and persists an active flag in
`rune.session` so a running profile restarts with fresh counters after `/reload`,
until you stop it.

## Slash command

```text
/profile                                  -- show status and usage
/profile on | start                       -- start a fresh profile run
/profile off | stop                       -- stop and freeze counters
/profile report [N] [self|total|max|calls] -- print top N entries (default 20, by self time)
/profile reset                            -- zero counters
/profile save <name>                      -- keep the current counters as a named snapshot
/profile list                             -- the saved snapshots
/profile compare <a> [b] [N|all]          -- snapshot a against b (default: the current run)
/profile drop <name|all>                  -- forget saved snapshots
```

`/profile report` prints the active engine (`lunar` or `luajit`), elapsed time,
traffic totals (`lines`, `prompts`, `GMCP`, `bar passes`), overall Lua CPU
(`ms/s` and `% of a core`), and per-entry timings:

```text
[Profile] stopped (luajit), 02:15
  1842 lines  120 prompts  410 GMCP  540 bar passes  Lua 3.2 ms/s (0.3% of a core)
  wrapper overhead: 0.4 us/call subtracted from parents
kind     entry                                    calls  self ms  us/call  incl ms   max us
───────────────────────────────────────────────────────────────────────────────────────────
Hook     output "_trigger-output" @core/trig...    1842    142.4     77.3    218.9     1420
Trigger  "combat-parse" @combat.lua:42              280     51.2    182.9     64.0      910
```

Because trigger matching runs in the core `_trigger-output` hook and invokes
matched function triggers inside it, `_trigger-output`'s `self ms` shows the
matching pass alone while `incl ms` includes the trigger actions it fired. At
`start()`, the profiler measures the portion of its own wrapper cost absorbed
by parent callbacks per nested child call and subtracts it from each parent
call's self time (clamped at 0; leaf callbacks are left raw).

## Comparing runs

The usual workflow measures a change: profile an activity, save it, change
your scripts and `/reload`, profile the same activity again, and compare:

```text
/profile on          -- ...play...
/profile save before
                     -- edit scripts, /reload (the run restarts fresh)
                     -- ...the same activity...
/profile compare before
```

```text
[Profile] compare before -> current
  before           02:15  1842 lines  Lua 3.2 ms/s (luajit)
  current          02:03  1690 lines  Lua 2.6 ms/s (luajit)
  Lua ms/s 3.2 -> 2.6 (-0.6)
kind     entry                                  before us   calls  after us   calls    chg us   chg %
─────────────────────────────────────────────────────────────────────────────────────────────────────
Trigger  "combat-parse" @combat.lua:42              182.9     280      61.0     251    -121.9    -67%
Hook     output "_trigger-output" @core/trig...      77.3    1842      74.1    1690      -3.2     -4%
Trigger  "loot" @loot.lua:8                             -       -      18.2      40     +18.2     new
```

Runs never cover exactly the same play, so compare uses the mean self time
per call, and the call counts show how much each mean rests on. Rows are
sorted by the size of the change in either direction. An entry present in
only one run shows as `new` or `gone`. Entries are matched the way the
report merges them, so a named entry matches across `/reload` and
re-registration.

Snapshots are kept in `rune.session` (as JSON): they survive `/reload` but
not exiting Rune, and nothing is written to disk. Names use letters, digits,
`_`, `.`, and `-` and keep their case (`Base` and `base` are two
snapshots); a bare number and `all` (in any case) are reserved.
Saving under an existing name replaces that snapshot.

## rune.profile.stats

```lua
rune.profile.stats() -> table
```

Returns a fresh snapshot table (all times in seconds):

| Field | Type | Meaning |
|---|---|---|
| `running` | boolean | Whether profiling is currently active |
| `elapsed` | number | Elapsed seconds for the run (frozen when stopped) |
| `lua_time` | number | Sum of `self_time` across all recorded entries |
| `overhead` | number | Calibrated wrapper overhead in seconds subtracted from parent callbacks per nested child call |
| `lines` | number | Server lines dispatched (`output` hook calls) |
| `prompts` | number | Prompt observations dispatched (`prompt` hook calls) |
| `gmcp` | number | GMCP messages dispatched |
| `bar_passes` | number | Bar render ticks (`_render_all` calls) |
| `entries` | array | Per-entry records, sorted descending by `self_time` |

Each record in `entries` has:

| Field | Type | Meaning |
|---|---|---|
| `key` | string | Printable identity used to merge and match entries (the same entry has the same key across runs) |
| `kind` | string | `"alias"`, `"bar"`, `"bind"`, `"command"`, `"gmcp"`, `"hook"`, `"timer"`, or `"trigger"` |
| `name` | string \| nil | Entry name, if named |
| `source` | string \| nil | Registering script `file:line`, if known |
| `label` | string | Formatted entry label |
| `calls` | number | Number of invocations recorded |
| `self_time` | number | Total time spent in the callback itself, excluding nested callbacks |
| `total_time` | number | Inclusive time (including nested callbacks, without double-counting recursion) |
| `mean_time` | number | Average self time per call (`self_time / calls`) |
| `max_time` | number | Maximum single-call self time |

Removed entries remain in `stats()` until `reset()` or the next `start()`.
Named entries re-registered under the same name merge into one row; unnamed
one-shot timers and `once` triggers merge by registration pattern and callback
definition location.

## rune.profile.save

```lua
rune.profile.save(name) -> true | nil, err
```

Keeps the current `stats()` (running or stopped) under `name`, replacing a
snapshot of that name. Fails if no run has started since the last
`reset()`, or for an invalid name.

## rune.profile.saved

```lua
rune.profile.saved() -> array
```

One record per saved snapshot, oldest first: `name`, `saved_at` (`os.time()`),
`engine`, `elapsed`, `lua_time`, `lines`, and `entries` (the number of entries).

## rune.profile.load

```lua
rune.profile.load(name) -> table | nil
```

The saved snapshot: the `stats()` totals at save time plus `name`,
`saved_at`, and `engine`. Its `entries` carry `key`, `kind`, `name`,
`label`, `calls`, `self_time`, `total_time`, and `max_time`.

## rune.profile.drop

```lua
rune.profile.drop(name) -> number
```

Forgets the snapshot `name`, or every snapshot with `"all"`. Returns how many
were dropped.

## rune.profile.compare

```lua
rune.profile.compare(a, b) -> table | nil, err
```

Compares saved snapshot `a` with snapshot `b`, or with the current run when
`b` is `nil`. Returns `before` and `after` summaries (`name`, `engine`,
`elapsed`, `lines`, `lua_ms_per_sec`) and `rows`, sorted by the absolute
change. Each row has:

| Field | Type | Meaning |
|---|---|---|
| `kind`, `label` | string | As in `stats()` (the label from the later run) |
| `name` | string \| nil | Entry name, if named |
| `before_calls`, `after_calls` | number \| nil | Calls in each run; `nil` where the entry is absent |
| `before_mean`, `after_mean` | number \| nil | Mean self time per call in seconds |
| `delta` | number | `after_mean - before_mean` in seconds (an absent side counts as 0) |
| `delta_pct` | number \| nil | `delta` as a percentage of `before_mean`; `nil` unless both runs have the entry and the before mean is above 0 |

**Related:** [Slash commands](/reference/slash-commands/) ·
[rune.hooks](/reference/api/hooks/) ·
[Core](/reference/api/core/)
