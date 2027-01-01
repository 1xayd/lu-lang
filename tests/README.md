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
- `regression_test.go`, `lexer/lexer_test.go`, `ir/codec_test.go` add
  compile-error, runtime-error, malformed-source, bytecode-codec, CLI and
  safety/RCE-hardening regression tests.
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
