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
   - captured variables live in heap cells referenced by env slots; creating a
     closure snapshots the current env struct by value, sharing cells for outer
     variables while giving loop-local declarations fresh cells per iteration
   - return-shape analysis computes per-position return types, `ReturnCount`,
     `CanReturnZero` (fallthrough / bare `return` zero-value expansion) and
     whether a function needs the multi/zero-value `Ret` ABI (explicit multiple
     returns, `return f()`, `return ...`, `table.unpack`/`select`/`pcall`/
     `xpcall` propagation); `pcall`/`xpcall` are unbounded (up to 64 values)
     and never zero-return because the boolean status is always present
   - project loading resolves `require("literal")` graphs relative to each
     requiring file and the entry folder, producing one combined AST for
     embedded builds or one C unit per module for shared-library builds
   - `vec2`/`vec3`/`vec4`/`mat4` are provided by a small Lu prelude injected
     only when those names appear in the program
4. `lu/codegen/cgen.go` emits a self-contained C translation unit:
   - statically typed locals/params/returns become native C types; single-return
     non-zero functions keep the fast direct-call path; multi/zero-return
     functions return a small `Ret` (4 inline values plus heap spill for
     larger lists up to 64) through both direct calls and closures, with a
     depth-4096 recursion guard raising clean `runtime error: stack overflow`
   - dynamic values use a 16-byte tagged `Val` (`tag` + union)
   - each closure evaluation allocates a fresh `{ wrapper_fn, mwrapper_fn, env }`
     struct (distinct closure identity); wrappers unbox boxed arguments for
     dynamic calls, build vararg tables, and reject missing statically-typed
     arguments cleanly
   - tables use `Tbl` with array + open-addressing hash storage and an optional
     prototype pointer (`__setproto`, structs, vector methods)
   - buffers are inline GC objects (`Buf { len; data[] }`), threads/mutexes/
     channels wrap OS primitives, and `io`/`os`/`ffi`/`gc`/`debug` are emitted as
     calls to runtime helpers
   - when `-debug` is enabled, functions push/pop thread-local stack frames
     and statements update the current `file:line`; optional trace/breakpoint
     hooks use the same line updates
   - `pcall`/`xpcall` use a per-thread protected-call frame stack and
     thread-local pending error value. Normal runtime errors route to the
     nearest active frame instead of exiting; catching restores the debug
     frame top and multi-return recursion depth so nested protected calls and
     worker threads stay independent. Frames that hold resources (such as
     `thread.with`) release them on the error path. OOM/allocator failures
     remain process-fatal, and uncaught errors still print
     `runtime error: ...` and exit with status 1
   - shared-library module builds emit `lu_module_init()` and
     `lu_module_sethost()` exports; the main executable registers module IDs
     and loads `.dll`/`.so` files through `LoadLibraryA`/`dlopen`
5. The `lucc` driver runs the host C compiler:
   `gcc -O3 -march=native -fomit-frame-pointer -fwrapv -std=gnu11 -fno-ident -s ... -lm`
   with fallback to `-O2 -fwrapv`; module shared libraries use `-shared`
   (`-fPIC -ldl` on Unix) with `-O3 -fwrapv`.

The bytecode container (`lucc build` / `runbytecode`) stores the source text
in a versioned `LUBC` blob; `runbytecode` recompiles it for the host target.

## Garbage collector

Implemented in the generated C runtime (`gc_*` functions):

- **Conservative mark-sweep**, non-moving.
- Memory comes in 4 MB chunks (larger for single huge allocations). Chunk
  allocations reserve extra alignment padding and compute `end` from the true
  malloc range, so bump allocation cannot write past the allocation on hosts
  where `malloc` returns blocks aligned below 16 bytes.
- Every object has a 16-byte header: magic, size, state. User pointers are
  16-byte aligned. Object sizes are capped below `UINT32_MAX` (larger requests
  fail with `runtime error: allocation too large`) so the 32-bit header size
  never truncates. Candidate pointer validation checks the header magic/state
  and payload alignment after locating the containing chunk; locating the chunk
  is a linear scan over the chunk list (O(number of chunks)), not O(1).
- Allocation: bump pointer for fresh memory; segregated free lists for
  reclaimed objects up to 512 bytes.
- Collection triggers when bytes allocated since last GC exceed a threshold
  (initial 4 MB, then `max(4 MB, 2 × live bytes)`).
- Sweep only subtracts `gc_live_bytes` when a live (`state == 1`) object becomes
  free; already-free objects are re-added to the rebuilt free list without
  double-subtracting, so repeated GC cycles do not underflow the threshold.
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

### GC API and threading

- `gc.stats()` reports live bytes (`allocated`), cumulative reclaimed bytes
  (`freed`), collection count, current threshold, pause state and active thread
  count. `gc.count()` returns live bytes. `gc.threshold(n)` gets/sets the
  automatic trigger (minimum 4096 bytes). `gc.pause()`/`gc.resume()` control
  automatic threshold-triggered collection (manual `gc.collect()` still works).
- `gc_collect` tracks reclaimed bytes and `gc_ncollections`.
- **Thread safety:** allocation paths take a global allocation lock once the
  first worker is spawned (`gc_threads_started`); single-threaded programs keep
  the lock-free fast path. Module/DLL runtimes enable an always-taken
  allocation lock (`gc_lock_always`) because host-spawned worker threads may
  call module functions even though the module's own runtime never sees
  `thread.spawn`. Debug frame chains (`rt_dbg_top`/`rt_dbg_step`) and
  protected-call frames/pending error state are thread-local so `-debug`/
  `-trace` builds and `pcall`/`xpcall` catch state are safe and independent
  with threads. While any
  worker is active (`gc_active_threads > 0`)
  automatic and manual collection is skipped, because conservative stack
  scanning of a running peer thread is not safe without stop-the-world. Once
  all workers finish/join the counter returns to zero and normal collection
  resumes; thread objects keep args, results, and channel queues reachable
  through GC-scanned fields.
- **Shared-library modules:** each module DLL/so has its own runtime copy. To
  keep pointers crossing library boundaries valid without cross-heap tracing,
  main and module runtimes disable automatic GC in DLL mode (`rt_gc_disable`);
  embedded (`run`/`compile`) builds keep the normal collector enabled.

All Lu strings, tables, arrays/hashes, closures, environments, buffers, and
thread/mutex/channel objects are GC-managed. Temp buffers inside `io`/`os`
helpers and the FFI call dispatcher use short-lived libc `malloc`/`free` and
are not GC objects. Channel queues and thread arguments/results are stored in
GC-scanned objects.

### GC limitations

- Conservative scanning can retain unreachable objects if a stale word looks
  like a valid object pointer.
- No finalizers; weak tables (`table.weak(t, "k"|"v"|"kv"|"ephemeron")`)
  are implemented by tagging tables with a weak mode. During collection the
  table's array buffer stays strong while hash entries are scanned according
  to the mode: weak keys/values are not traced, ephemeron values are traced
  only after their key is proven alive (fixed-point loop), and entries whose
  weak side did not survive are tombstoned at the end of the cycle. Table
  objects are identified in the GC worklist by a kind tag stored in the upper
  bits of the object header state, so strong tables still use the fast raw
  word scan. Because stack/register scanning is conservative, stale pointers
  can delay clearing until a later cycle; integer/boolean keys never die and
  array-part entries are always strong. Thread/mutex/channel OS resources are
  released by the OS at process exit (mutexes/channels are not destroyed on
  collection, and detached thread handles are closed on detach).
- Automatic collection is paused while worker threads are active and disabled
  entirely in DLL module mode (documented trade-off for ABI simplicity).
- File handles are tagged GC values but their `FILE*` is not closed
  automatically on collection. Handles are stored in GC cells and `io.close` /
  `ffi.close` clear the cell in place, so closed handles are invalidated
  (`io.read` on a closed handle raises a clean error) and behave as `nil`
  everywhere: equality, truthiness (`if f`, `not f`, `and`/`or`), `type`,
  `tostring`, table keys/indices. Aliases observe the same closed cell.
- Table hash deletion marks an index-stable tombstone (reused by later
  insertions and rebuilt/resized only on load or probe degradation) instead of
  rebuilding per delete, so bulk deletion is O(n). `pairs` snapshots live hash
  entries at loop start, so deletion/reinsertion during traversal cannot skip
  or reorder surviving entries in the active traversal.
  `table.remove`/`table.clear` drop/clear removed slots. Channel queues use a
  dedicated ring buffer (`Val` array with head/count) that carries `nil`
  values faithfully and clears consumed slots so received values become
  collectible immediately; the buffer grows only to the peak pending count.
- Language-level string/table/IO/FFI operations use checked size arithmetic and
  bounds checks; host-native escape hatches (`ffi.*`, `os.execute`, ...) remain
  intentionally unsafe for untrusted input. See `LANGUAGE.md` limitations.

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
original body. Iteration count and induction index use `__int128` internally so
ranges spanning the full int64 domain cannot overflow; the user loop variable
is copied from the internal counter each iteration and mutations to it do not
affect the sequence.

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

### Runtime safety fast paths

- `rt_tbl_set` rejects nil/NaN keys; hash deletion uses tombstones (skipped by
  probe/lookup/`pairs` and reused on insert) so `pairs` never yields deleted
  keys while surviving entries stay index-stable.
- Ordering, arithmetic, call arguments, table constructors, assignment targets/
  RHS values and numeric-for bounds are snapshotted left-to-right so later
  side effects cannot change earlier operands.
- `rt_idiv_i`/`rt_mod_i` special-case `INT64_MIN // -1` and `INT64_MIN % -1`
  without hardware overflow; `rt_shl`/`rt_shr` implement Lua shift rules for
  negative and ≥64 counts.
- Float-to-integer math helpers (`rt_floor_i`, `rt_ceil_i`, `rt_round_i`,
  `rt_double_to_int_checked`) reject non-finite/out-of-range conversions with a
  clean runtime error; dynamic `Any` arguments use native-return helpers
  (`rt_floor_val`, `rt_ceil_val`, `rt_round_val`, `rt_sign_val`) instead of
  boxing through `Val`.
- Runtime string helpers check length overflow and allocation bounds
  (`rt_str_new`, `rt_str_concat`, `rt_str_rep`, `rt_str_from_byte`), file/FFI
  handle cells are invalidated on close, and table positions are bounds-checked.
- Runtime errors raised by these checks are catchable by `pcall`/`xpcall`
  when a protected-call frame is active; allocator failures (`out of memory`,
  `allocation too large`) remain process-fatal.

### GCC flags and GCC plugin

- Flags: `-O3 -march=native -fomit-frame-pointer -fwrapv -std=gnu11
  -fno-ident -s` (fallback `-O2 -fwrapv`).
- See `docs/OPTIMIZATIONS.md` for the full catalog of compiler, runtime,
  compact-table, GC, safety, modules, threads and plugin optimizations (125 numbered techniques).
- The Lu-specific GCC plugin lives in `plugin/` (`lu_opt_plugin.cc`):
  it registers the `lu_optimize` attribute emitted on Lu-generated functions
  and `main` when `-DLU_PLUGIN=1` is passed, and installs a GIMPLE pass after
  `loopinit` that sets unroll/vectorization hints on small innermost loops of
  marked functions. `lucc` auto-loads `plugin/lu_opt.so` (Unix) or
  `plugin/lu_opt.dll` (MSYS2 Windows) only from the directory next to the
  executable, or uses explicit `LU_PLUGIN=`; it does not search the current
  working directory. Extra plugin arguments can be supplied with
  `LU_PLUGIN_ARGS` and `LU_NO_PLUGIN=1` disables it.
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
