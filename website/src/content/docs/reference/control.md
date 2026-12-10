---
title: Remote Control
description: Opt-in local IPC control socket and the rune ctl CLI for inspecting and driving a live session.
---

Rune can expose a local Unix domain socket so shell scripts and external tools
can read output from and send commands to a live session while keeping the TUI,
TLS/Telnet/GMCP handling, and Lua scripts intact.

Remote control is opt-in and Unix-only (Linux, macOS, BSD). On Windows,
`--control` and `rune ctl` return an unsupported error.

## Starting with a control socket

Pass `--control <name>` when launching Rune:

```sh
rune --control prod arctic
```

Add `--control-readonly` to allow status and output reads while rejecting sends:

```sh
rune --control prod --control-readonly arctic
```

### Socket path and security

- **Path:** `<state-dir>/ctl/<name>.sock` (defaults to
  `~/.local/state/rune/ctl/<name>.sock`; override with `--state-dir` or
  `RUNE_STATE_DIR`).
- **Name rules:** `[A-Za-z0-9._-]+`, non-empty, not `.`, and no `..` or path
  separators.
- **Permissions:** the `ctl/` directory is created with mode `0700` and the
  socket with mode `0600`.
- **Lifecycle:** Rune removes the socket on clean exit. On startup, an
  unresponsive stale socket is replaced; a live duplicate name fails before the
  TUI starts.
- **Visibility:** Commands received over IPC echo visibly in Rune's output pane
  and active session log as `[ipc] >>> <line>`. When the server disables local
  echo (password prompts), IPC sends are neither echoed, logged, nor stored in
  the ring buffer.

## `rune ctl` CLI

All single-instance commands require `-s <name>` and never auto-pick a socket.
Pass `--state-dir <dir>` (or set `RUNE_STATE_DIR`) if the target instance uses
a custom state directory.

| Command | Description |
|---|---|
| `rune ctl list` (`ls`) | Scan `<state-dir>/ctl/*.sock`, query live instances (skipping stale sockets), and print name, PID, connection status, address, TLS, and readonly state. Supports `--json`. |
| `rune ctl -s <name> status` | Print name, PID, connection status, address, TLS, readonly, current prompt, and latest `seq`. Supports `--json`. |
| `rune ctl -s <name> send [line]` | Send one line (or read lines from stdin when omitted or `-`) and print the `seq` cursor before execution. Flags: `--raw`, `--json`. |
| `rune ctl -s <name> tail` | Read buffered entries or stream live entries. Flags: `-n <count>` (default `50`), `--since <seq>`, `-f`/`--follow`, `--json` (NDJSON), `--ansi`. |

### Send modes

- **Default:** routes lines through Rune's command pipeline (input hooks,
  aliases, `;` separators, `#N` repeats, and `/commands`).
- **`--raw`:** writes lines directly to the MUD socket, bypassing Lua aliases
  and input hooks. Fails if the session is disconnected.

### Piping and composition

`send` prints the `seq` cursor captured right before command execution, and
`tail -f` treats `EPIPE` on stdout as a clean exit (`0`), so standard Unix tools
compose directly:

```sh
# Run a command and wait for a matching server line
seq=$(rune ctl -s prod send "look")
rune ctl -s prod tail -f --since "$seq" | grep -m 1 "Exits:"

# Capture synchronous local output from a slash command
seq=$(rune ctl -s prod send "/lua return 2 + 2")
rune ctl -s prod tail --since "$seq"

# Send multi-line text from stdin
cat note.txt | rune ctl -s prod send --raw -

# Replay everything currently buffered (not truncated to 50)
rune ctl -s prod tail --since 0
```

## HTTP+JSON wire protocol

The socket serves three HTTP/1.1 endpoints over the Unix domain socket. Output
is kept in a 5,000-entry in-memory ring buffer with monotonic `seq` numbers;
slow `follow=1` readers are disconnected rather than stalling the session.

### `GET /status`

Returns the current session snapshot:

```json
{
  "name": "prod",
  "pid": 12345,
  "connected": true,
  "address": "tls://mud.example.com:4000",
  "tls": true,
  "readonly": false,
  "prompt": "100hp 50mp> ",
  "seq": 42
}
```

### `POST /send`

Request body (maximum 1 MiB):

```json
{
  "lines": ["look"],
  "raw": false
}
```

Response (`200 OK`):

```json
{
  "seq": 43
}
```

Error status codes:

| Status | Meaning |
|---|---|
| `400 Bad Request` | Malformed JSON, empty `lines`, embedded CR/LF, or invalid command text |
| `403 Forbidden` | Session was started with `--control-readonly` |
| `409 Conflict` | `raw: true` while the session is disconnected |
| `413 Request Entity Too Large` | Request body exceeds 1 MiB |
| `504 Gateway Timeout` | Lua watchdog deadline exceeded while executing the command |

### `GET /output`

Query parameters:

| Parameter | Description |
|---|---|
| `last=<N>` | Return at most the last `N` matching entries (`last=0` replays no backlog). Defaults to `50` when `since` is omitted. |
| `since=<S>` | Return entries with `seq > S`. Passing `since=0` without `last` returns all retained entries. |
| `follow=0\|1` | `0` (default) returns a JSON array snapshot (`application/json`); `1` streams backlog and live entries as NDJSON (`application/x-ndjson`). |

Each entry has the schema:

```json
{
  "seq": 44,
  "ts": "2026-12-10T15:30:00Z",
  "kind": "line",
  "text": "You stand in a clearing.",
  "raw": "\u001b[32mYou stand in a clearing.\u001b[0m"
}
```

Entry `kind` values:

| Kind | Source |
|---|---|
| `line` | Server output line, captured before triggers run (gagged lines remain visible; ANSI color codes are kept in `raw`) |
| `prompt` | Server prompt |
| `send` | Non-hidden user or IPC command |
| `local` | Local main-window output (`rune.echo`, `/lua`, and system/error notices) |
