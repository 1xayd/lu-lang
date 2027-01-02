# Tests

- `tests/*.lu` are discovered automatically by `TestLuPrograms` in
  `main_test.go`. Each file must end with `-- EXPECT: <line>` comments for
  every line of expected stdout (whitespace trimmed, CRLF normalized).
  - `14_compare_ifelse.lu`, `15_finch_regressions.lu`, `16_optimizations.lu`
    cover earlier bug-fix/optimization waves.
  - `17_bugfixes.lu` covers the 50 findings from `LU_LANG_BUG_REPORT.md`
    (methods, closures/envs, nil/return semantics, eval order, tables, loops,
    IO handles, tonumber, shifts, parser/lexer fixes).
  - `18_features.lu` covers `..=`, `string.format`, multi-arg `string.char`,
    `table.sort`, `math.tointeger/type/ult`.
  - `19_env_closures.lu` stress-tests captured cells, shared outer variables
    and per-iteration loop captures.
  - `20_loops_tables.lu` covers numeric-for safety, table bounds/positions,
    delete/clear behavior, C9 evaluation order, newline syntax and GC stress.
  - `21_multi_struct.lu` covers multiple return values, varargs, select,
    table.unpack/pack, closures/recursion with multi-returns, and structs
    (defaults, methods, prototypes, mutation, pairs, rawget/rawset).
  - `22_builtins_stdlib.lu` covers builtin vec2/vec3/vec4/mat4, byte buffers,
    extended string/table/math/io APIs, raw access and the gc API.
  - `23_threads.lu` covers thread spawn/join/detach, multi-return joins,
    mutexes, thread.with, channels, GC allocation stress and thread ids.
  - `24_ffi.lu` covers generic ffi.call signatures, call_i/call_d, allocated
    memory, pointer arithmetic and typed ffi read/write.
  - `25_round2_backend.lu` covers the round-2 audit fixes: boxed globals,
    parenthesized builtins/namespaces, dynamic numeric-for bounds, value
    `and`/`or`, integral floats, dynamic functions/comparators, `%q` literals,
    `pairs` deletion stability, eager builtin arguments, handle invalidation,
    builtin-named methods and table.concat nil separators.
  - `26_defer.lu` covers `defer`: LIFO order, argument capture at defer time,
    block/function scopes, return/break/continue in all loop kinds, `pcall`
    unwinding, errors inside defers, method/builtin defer forms and closure
    captures.
  - `27_coroutines.lu` covers `coroutine.create/resume/yield/status/wrap/
    running/isyieldable`, multiple resume/yield values, errors, nested
    coroutines, `pcall` interplay, defers in coroutines, GC of suspended
    coroutines and worker-thread coroutines.
- `modules_test.go` covers project folders with `require`, embedded module
  runs, per-module shared-library builds (`.dll`/`.so`), missing/circular
  module errors, `-debug` stack traces, `-trace`, and the interactive debugger.
- Go integration tests in this directory (`*_test.go`) share helpers in
  `test_helpers_test.go`; they build a temporary `lucc` from the repository
  root and exercise CLI/runtime behavior. Root-package tests remain for driver
  internals, module/DLL builds, build-cache units and embed tooling.
- `regression_test.go`, `lexer/lexer_test.go`, `parser/round2_parser_test.go`,
  `round2_frontend_test.go`, `codegen/round2_backend_test.go` and
  `ir/codec_test.go` add compile-error, runtime-error, malformed-source,
  lexer/parser/type-inference/codegen-shape, bytecode-codec, CLI and
  safety/RCE-hardening regression tests for the first two audit rounds.
- Round-3 coverage lives in `r3_frontend_test.go` (CLI/build/modules/debug
  paths/parser edge cases), `r3_resolve_test.go` and
  `codegen/round3_a3_test.go` (resolver/prelude/stdlib validation),
  `codegen/round3_a2_test.go` (runtime/channels/threads/GC/prototype array
  safety) and `codegen/round3_a4_test.go` (call ABI, builtin expansion,
  zero-return functions, method dispatch, recursion limits).
- Round-4 coverage lives in `r4_pcall_test.go` (end-to-end `pcall`/`xpcall`
  success/failure shapes, error values, argument forwarding/expansion, nested
  calls, worker threads, `thread.with` unlock on error, shadowing, 64-value
  return limit and uncaught-error regressions) and
  `codegen/round4_pcall_resolve_test.go` (builtin recognition, arity,
  non-function acceptance, return-shape expansion and shadowing).
- Round-5 language/tooling coverage lives in `round5_integration_test.go`
  (defer on uncaught errors, FFI callbacks with a compiled C helper shared
  library, the `lucc embed` C host API compiled and run as a native C host, and
  the package manager CLI end to end) and `codegen/round5_packages_test.go`
  (semver constraints, manifest parse/format/validation, deterministic lock
  formatting, path and local-git dependency installation, cycles/conflicts/
  missing deps, and `lucc add`/`remove` library operations).
- Round-5 standard-library coverage lives in `codegen/round5_stdlib_test.go`
  (utf8, Lua patterns, JSON, gzip/zlib/DEFLATE compression, TCP/UDP/HTTP
  loopback networking, random/date/log, filesystem helpers, test/argparse
  preludes, compile-time arity/namespace diagnostics and an all-builtins C
  emit-type syntax check) and `r5_stdlib_test.go` (CLI project build with
  argparse using real process arguments, module search via `<root>/lib` and
  `LU_PATH`, the optional `lib/sdl3.lu` missing-library error path, and the
  test prelude through `lucc run`). `tests/26_defer.lu` / `tests/27_coroutines.lu`
  cover cleanup/coroutines and `tests/26_round5_stdlib.lu` smoke-tests the new
  namespaces.
- `tests/perf/` holds performance microbenchmarks that are not part of the
  output-check test suite:
  - `loop10m.lu` — used by `TestLoop10MPerformance` / `BenchmarkLoop10M`
  - `loop100m.lu` — larger loop variant
  - `sum.lu` — loop with accumulation
  - `empty.lu` — startup baseline

Run the suite:

```powershell
go test ./...
```

Run just the performance test and enforce a limit:

```powershell
$env:LU_MAX_LOOP10M_MS = "5000"
go test -run TestLoop10MPerformance -v .
```
