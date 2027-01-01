# Tests

- `tests/*.lu` are discovered automatically by `TestLuPrograms` in
  `main_test.go`. Each file must end with `-- EXPECT: <line>` comments for
  every line of expected stdout (whitespace trimmed, CRLF normalized).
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
