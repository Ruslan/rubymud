# gopher-lua v1.1.2, patched for rubymud

This is github.com/yuin/gopher-lua v1.1.2 (MIT, see LICENSE), used through a
`replace` in `go/go.mod` and `go/cmd/rubymud-desktop/go.mod`.

Kept, unchanged unless listed under "The patch": every non-test `.go` file
of the root package, the `_vm.go` and `_state.go` templates, `ast/`, `parse/`
(with `parser.go.y` and its `Makefile`), `pm/`, `LICENSE`, `README.md`,
`go.mod` and `go.sum`.

Left out: every `*_test.go`, `cmd/` (the glua binary), `_tools/` (the
template inliner), `_glua-tests/`, `_lua5.1-tests/`, `.github/`, the
top-level `Makefile` and `.gitignore`. Every patched line carries a
`rubymud: MaxStringLength` comment.

## The patch: a cap on `..`

Why: Lua scripts in rubymud run untrusted-ish user code under time and memory
limits. Every library function that builds strings is capped in rubymud's own
code (`internal/luascript/strlib.go`), but the `..` operator is the VM's
OP_CONCAT: one instruction joins up to ~250 operands with a single
`strings.Join`, so `s .. s .. ... .. s` with 16 MB strings allocated 1.5 GB in
one step, before the heap watchdog could react. With the cap no Lua string can
grow past a fixed size, so every instruction's allocation is bounded.

What:

- `state.go` and its template `_state.go`: a new field `Options.MaxStringLength int` (0 = no limit, the
  upstream behaviour).
- `vm.go` and its template `_vm.go`, `stringConcat`: the operands' total
  length is added up while they are collected, and when it exceeds
  `L.Options.MaxStringLength` the function raises
  `string length overflow (a concatenation longer than N bytes)` instead of
  joining them.

## Upgrading

Copy the new upstream version over this directory (same file selection), then
re-apply the hunks above (search for `rubymud:`), and run
`go test ./internal/luascript/...` in `go/` (TestConcatIsCapped covers it).
