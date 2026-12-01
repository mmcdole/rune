# Rune

MUD client. Go is the kernel (I/O, concurrency); Lua is user space (logic, features, presentation). One Session goroutine owns the Lua state; other goroutines send it typed data, never closures.

Build `go build ./cmd/rune/`, test `go test ./...` (LuaJIT backend: `-tags luajit`). Read `docs/architecture.md` before structural changes and `docs/testing.md` before adding tests. For a reported bug, first add a failing `test/e2e/scenarios/regressions/` scenario, then fix.

## Rules

- Go registers only `rune._*` primitives; every public `rune.*` name is defined in Lua (`lua/core/`) and documented in `website/src/content/docs/reference/api/` (a test enforces this).
- Registries use `rune._registry.new`.
- Primitives return `nil, err` for recoverable failures and raise only for programmer errors.
- Never `support()` a telnet option without implementing its behavior.

Release: `git tag vX.Y.Z && git push --tags` (goreleaser stamps `version.Number`).
