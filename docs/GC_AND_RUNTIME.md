# Compiler, Runtime, GC, and Optimizations

## Pipeline

1. `lu/lexer` tokenizes source (Lua-like syntax, comments, strings, numbers).
2. `lu/parser` builds the AST (`lu/ast`).
3. `lu/codegen/resolve.go` performs name resolution and whole-program type
   inference:
   - lexical scopes, global symbols, closed-over variables
   - type lattices (`int`, `float`, `bool`, `string`, `nil`, `table`,
     `func`, `any`), iterative fixpoint inference for parameters/returns
   - function environments: only functions that own captured variables or
     parent closures get their own env allocation; leaf recursive functions
     reuse `parent_env` to avoid per-call allocation
4. `lu/codegen/cgen.go` emits a self-contained C translation unit:
   - statically typed locals/params/returns become native C types
   - dynamic values use a 16-byte tagged `Val` (`tag` + union)
   - closures become `{ wrapper_fn, env }` structs; wrappers unbox boxed
     arguments for dynamic calls
   - tables use `Tbl` with array + open-addressing hash storage
   - `io`, `os`, and `ffi` are emitted as calls to runtime helpers
5. The `lucc` driver runs the host C compiler:
   `gcc -O3 -march=native -fomit-frame-pointer -fwrapv -std=gnu11 -fno-ident -s ... -lm`
   with fallback to `-O2 -fwrapv`.

The bytecode container (`lucc build` / `runbytecode`) stores the source text
in a versioned `LUBC` blob; `runbytecode` recompiles it for the host target.

## Garbage collector

Implemented in the generated C runtime (`gc_*` functions):

- **Conservative mark-sweep**, non-moving.
- Memory comes in 4 MB chunks (larger for single huge allocations).
- Every object has a 16-byte header: magic, size, state. User pointers are
  16-byte aligned; pointer validity is checked in O(1) from the header.
- Allocation: bump pointer for fresh memory; segregated free lists for
  reclaimed objects up to 512 bytes.
- Collection triggers when bytes allocated since last GC exceed a threshold
  (initial 4 MB, then `max(4 MB, 2 × live bytes)`).
- Roots:
  - conservative scan of the C stack and registers (via `setjmp`),
  - registered root ranges for all string literal globals and Lu globals
    (registered by generated `main`),
  - `gc_roots` list is maintained by generated startup code.
- Marking uses an explicit worklist; object contents are scanned word-wise,
  so false positives are possible but harmless (retain extra memory).
- Sweep walks chunks linearly, resets marks, rebuilds free lists.
- Freed objects remain at their addresses until reused; pointers are never
  moved or rewritten.

All Lu strings, tables, table arrays/hashes, closures, and environments are
GC-managed. Temp buffers inside `io`/`os` helpers use short-lived libc
`malloc`/`free` and are not GC objects.

### GC limitations

- Conservative scanning can retain unreachable objects if a stale word looks
  like a valid object pointer.
- Single-threaded only; no finalizers; no weak references.
- File handles are tagged GC values but their `FILE*` is not closed
  automatically on collection.
- Memory safety is not guaranteed (see `LANGUAGE.md` limitations).

## Lu-specific optimizations

### Masked affine loop unrolling

`matchAffineFor` recognizes numeric `for` loops whose body is a single
assignment:

```lua
for i = start, limit, step do
    acc = (A * acc + B * i + C) & (2^k - 1)
end
```

with integer `acc`, positive constant `step`, and mask `2^k - 1`, `k <= 32`
(and no other side effects). It symbolically decomposes the expression into
linear coefficients and emits a loop processing 64 iterations per step:

```
acc' = (A^64 * acc + P*i + Q) & mask
i    = i + 64*step
```

`P` and `Q` are derived from geometric sums of `A` mod `2^k`. This reduces
the loop-carried dependency chain by 64× and makes the masked LCG benchmark
faster than LLVM (Zig) and gcc-compiled C. Remaining iterations run the
original body.

### Integer-key table fast paths

Generated code calls specialized runtime helpers for `t[intExpr]`:

- `rt_tbl_get_i(Tbl*, int64_t)` — always-inlined; array hit first, then hash
  probing with inline integer key comparison (no `Val` key boxing).
- `rt_tbl_set_i(Tbl*, int64_t, Val)` — always-inlined; array overwrite or
  append, bounded hole extension (gaps up to 1024 grow the array with `nil`
  holes), otherwise open-addressing insert.
- `rt_tbl_grow_arr` doubles array capacity using GC-managed allocations.
- Sequential table-literal fields use `rt_tbl_set_i`.
- `pairs` array iteration reads via `rt_tbl_get_i` and skips `nil` holes.

### GCC flags and GCC plugin

- Flags: `-O3 -march=native -fomit-frame-pointer -fwrapv -std=gnu11
  -fno-ident -s` (fallback `-O2 -fwrapv`).
- See `docs/OPTIMIZATIONS.md` for the full catalog of compiler, runtime,
  compact-table, GC and plugin optimizations (100+ numbered techniques).
- The Lu-specific GCC plugin lives in `plugin/` (`lu_opt_plugin.cc`):
  it registers the `lu_optimize` attribute emitted on Lu-generated functions
  and `main` when `-DLU_PLUGIN=1` is passed, and installs a GIMPLE pass after
  `loopinit` that sets unroll/vectorization hints on small innermost loops of
  marked functions. `lucc` auto-loads `plugin/lu_opt.so` (Unix) or
  `plugin/lu_opt.dll` (MSYS2 Windows) or uses `LU_PLUGIN=`; extra plugin
  arguments can be supplied with `LU_PLUGIN_ARGS` and `LU_NO_PLUGIN=1`
  disables it.
- On Windows, MSYS2 UCRT64 GCC 16.2 with `mingw-w64-ucrt-x86_64-gcc-plugin`
  works (it ships `plugin/cc1.exe.a` with exported cc1 symbols); plain WinLibs
  GCC lacks that import library and is skipped automatically. See
  `plugin/README.md` for build and verification details.

## Benchmarks

Benchmark sources live under `bench/`, grouped by language:
- `bench/lu/*.lu` — Lu versions
- `bench/c/*.c` — C versions (gcc -O2 -fwrapv -s)
- `bench/zig/*.zig` — Zig versions (ReleaseFast)
- `bench/go/*.go` — Go versions (Go 1.25)

See `README.md` for the results table and notes on measurement caveats
(closed-form-optimized sum loop, boxed tables in sieve, etc.).
