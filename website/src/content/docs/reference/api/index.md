---
title: Lua API Overview
description: Every rune.* namespace, and the contracts they all share.
---

The complete public scripting API, one page per namespace. For a
task-oriented introduction, start with
[Scripting Basics](/getting-started/scripting-basics/) and
[The Scripting Model](/scripting/model/).

| Namespace | Page | What it does |
|---|---|---|
| `rune.send`, `rune.connect`, … | [Core](/reference/api/core/) | Sending, connecting, loading scripts, quitting |
| `rune.state`, `rune.line` | [State & Lines](/reference/api/state-lines/) | Read-only client state; the line object contract |
| `rune.session`, `rune.store`, `rune.world` | [Storage](/reference/api/storage/) | Session and durable storage; world bookmarks |
| `rune.alias` | [rune.alias](/reference/api/alias/) | Expand and transform your input |
| `rune.bind` | [rune.bind](/reference/api/bind/) | Key binding registration and management |
| `rune.clipboard` | [rune.clipboard](/reference/api/clipboard/) | Read and write the system clipboard |
| `rune.command` | [rune.command](/reference/api/command/) | Custom `/commands` |
| `rune.gmcp` | [rune.gmcp](/reference/api/gmcp/) | GMCP handlers, sending, subscriptions |
| `rune.group` | [rune.group](/reference/api/group/) | Batch enable/disable across registries |
| `rune.hooks` | [rune.hooks](/reference/api/hooks/) | Event handlers, plus the full event catalog |
| `rune.http` | [rune.http](/reference/api/http/) | Async HTTP requests with callbacks |
| `rune.input`, `rune.history` | [rune.input](/reference/api/input/) | The input line and command history |
| `rune.json` | [rune.json](/reference/api/json/) | Encode and decode JSON |
| `rune.log` | [rune.log](/reference/api/log/) | Session logging |
| `rune.pane` | [rune.pane](/reference/api/pane/) | Scrollable text panes |
| `rune.profile` | [rune.profile](/reference/api/profile/) | Callback timing and `/profile` reports |
| `rune.regex` | [rune.regex](/reference/api/regex/) | Go-regexp matching, validation, compilation |
| `rune.style` | [rune.style](/reference/api/style/) | ANSI color and attribute helpers |
| `rune.timer` | [rune.timer](/reference/api/timer/) | One-shot and repeating timers |
| `rune.trigger` | [rune.trigger](/reference/api/trigger/) | React to server output |
| `rune.ui` | [rune.ui](/reference/api/ui/) | Layout, bars, bar management |
| `rune.ui.picker` | [rune.ui.picker](/reference/api/picker/) | Fuzzy-filter selection panels |

Also in Reference: the built-in
[slash commands](/reference/slash-commands/) and the
[protocols](/reference/protocols/) rune negotiates on the wire.

The contracts below apply across the API; individual pages link here
rather than restating them.

## Handles

Every creation function (`rune.trigger.*`, `rune.alias.*`,
`rune.timer.*`, `rune.hooks.on`, `rune.bind`, `rune.ui.bar`,
`rune.gmcp.on`, `rune.command.add`) returns a handle:

| Method | Effect |
|---|---|
| `h:enable()` / `h:disable()` | Toggle without unregistering |
| `h:remove()` | Unregister (timers also accept `h:cancel()`) |
| `h:name()` | The item's name, or nil |
| `h:group()` | The item's group, or nil |
| `h:action()` | The registered action: the function, or the string for string actions |

Methods are chainable. See
[The Scripting Model](/scripting/model/#handles) for usage.

`h:action()` returns the callback as registered, so calling it runs
neither the enabled and group checks nor the failure quarantine. It is
for capturing an existing action and wrapping it, not for dispatch.

## Names

A registration's name identifies it in
[`get`, `enable`, `disable` and `remove`](#managing), replacement registrations,
and listing commands. Unnamed registrations are managed through their handles.

Most registries take the name from you. Four take it from what you passed
first:

| Creation function | Name | Because |
|---|---|---|
| `rune.trigger.*` | the `name` you give it | several triggers can match one line |
| `rune.alias.regex` | the `name` you give it | several can match one line |
| `rune.timer.*` | the `name` you give it | nothing about a timer is unique |
| `rune.hooks.on` | the `name` you give it | several handlers per event |
| `rune.gmcp.on` | the `name` you give it | several handlers per package |
| `rune.bind` | the key, `"ctrl+g"` | one bind per key |
| `rune.ui.bar` | the bar name, `"status"` | one renderer per named bar |
| `rune.command.add` | the command, `"greet"` | one handler per `/command` |
| `rune.alias.exact` | the phrase, `"chat off"` | one expansion per typed phrase |

Use `opts.name` to distinguish registrations that can share the same first
argument. Functions with one registration per key, bar, command, or phrase
use that argument as the name.

Either way the management calls look the same:

```lua
rune.trigger.contains("food", "eat bread", { name = "feeder" })
rune.bind("ctrl+g", toggle_map)

rune.trigger.disable("feeder")
rune.binds.disable("ctrl+g")
```

That is also why `rune.binds.disable("ctrl+g")` and
`rune.bars.get("status")` reach the core's own binds and bars, which are
registered without options at all.

For the four automatically named functions, `opts.name` is ignored with a
notice stating the registration's name.

## Options

Common `opts` fields accepted by every creation function:

| Option | Type | Default | Applies to |
|---|---|---|---|
| `group` | string | none | All: membership for batch operations |
| `priority` | number | 50 | Regex aliases, triggers, hooks. Lower runs first |
| `once` | bool | false | Aliases and triggers. Remove the entry before running its first action. |

`name` sets the name where the registry does not set its own; see
[Names](#names). Page-specific extras (e.g. trigger `gag`/`raw`) are
listed on each page.

## Managing

Every registry namespace (`rune.trigger`, `rune.alias`, `rune.timer`,
`rune.hooks`, `rune.binds`, `rune.bars`, `rune.command`, `rune.gmcp`)
exposes the same functions, each taking the item's name:

| Function | Effect |
|---|---|
| `.get(name)` | The item's handle, or nil |
| `.enable(name)` / `.disable(name)` / `.toggle(name)` | Enable, disable, or flip an item; `true` if it exists |
| `.remove(name)` | Unregister an item |
| `.list()` | All items with name, enabled state, group, source `file:line`, and `core` for Rune's own |
| `.count()` | Number of registered items |
| `.clear()` | Remove your items and restore Rune's defaults |
| `.remove_group(group)` | Remove all items in a group |

Handles have the same verbs: `h:enable()`, `h:disable()`, `h:toggle()`,
`h:remove()`. Enabling an item also resets its failure count.

Rune registers its own defaults in the same registries: the core hooks,
the default binds, the status bar, the built-in commands. `.clear()` removes
only what you added, then restores any default you removed, replaced, or
disabled, so `.count()` can be non-zero afterwards. `rune.hooks.clear(event)`
does the same for one event. To silence one default, disable it by name.

The matching slash commands — `/triggers`, `/aliases`, `/timers`,
`/hooks`, `/binds`, `/bars` — print the same listings.

## Quarantine

A callback that errors 3 times consecutively is disabled individually,
with a notice; each failure emits [`callback_error`](/reference/api/hooks/#notification-events)
and disabling emits [`quarantined`](/reference/api/hooks/#notification-events).
A callback the script watchdog interrupts is disabled on the first
interruption and emits `quarantined`. Re-enable it (`.enable(name)`),
re-register it, or `/reload` to reset the count; one successful run also clears it. See
[The Scripting Model](/scripting/model/#quarantine).

**Related:** [The Scripting Model](/scripting/model/) ·
[Slash Commands](/reference/slash-commands/) ·
[Protocols](/reference/protocols/)
