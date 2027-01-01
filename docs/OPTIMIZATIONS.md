# Lu Optimizations

This is the catalog of optimizations implemented in the Lu compiler, runtime,
and GCC plugin. The numbering is an index of concrete techniques, not a claim
that every item is a separate standalone compiler pass.

## Front-end and type specialization

1. **Whole-program type inference** — locals, parameters, returns and globals
   are inferred as `int64`, `double`, `bool`, `Str*`, `Tbl*`, `Clo*` or `Val`.
2. **Unboxed integer locals** — integer variables compile to native `int64_t`
   values without `Val` tagging.
3. **Unboxed float locals** — float variables compile to native `double`.
4. **Unboxed boolean locals** — boolean variables compile to C `bool`.
5. **Typed pointer locals** — strings, tables and closures use direct C
   pointers instead of boxed values.
6. **Dynamic `Val` fallback** — only genuinely heterogeneous values use tagged
   `Val` boxing.
7. **Direct typed calls** — calls with a known `FuncInfo` signature compile to
   direct C function calls instead of indirect closure dispatch.
8. **Fresh closure identity** — each closure evaluation allocates a small
   `Clo` (no shared static singleton), preserving Lua closure identity and
   table-key semantics; direct calls still bypass `rt_clo_new` entirely.
9. **Environment allocation elision** — leaf functions/closures that only read
   ancestor captures reuse `parent_env` instead of allocating an env per call.
10. **Captured-variable cell snapshots** — captured variables live in typed
    heap cells; closure creation copies the current env struct by value so
    loop-local captures are fresh per iteration while outer captures share
    mutation.
11. **Flat global slots** — globals are emitted as typed static C variables and
    registered once as GC roots.
12. **String literal interning** — duplicate string literals share one static
    `Str*` slot (`strMap`).
13. **Static string-literal GC roots** — literal pointers are registered with
    the collector at startup so they are never collected.

## Constant folding and algebraic simplification

14. **Integer constant folding** — `+ - * // % & | ~ << >>` on integer
    constants are evaluated at compile time with wrap-around semantics.
15. **Float constant folding** — `+ - * / // % ^` on numeric constants are
    evaluated at compile time (including `inf`/`NaN`/negative-zero handling).
16. **Unary constant folding** — `-`, `~`, `not`, `#` on literal operands.
17. **String concatenation folding** — `"a" .. "b"` becomes one literal.
18. **String length folding** — `#("literal")` becomes an integer constant.
19. **Constant comparison folding** — integer, float, string, boolean and nil
    comparisons on constants are folded.
20. **Constant `and`/`or` folding** — constant logical expressions collapse to
    the operand Lu would return.
21. **Short-circuit constant-left elimination** — `false and expr` /
    `true or expr` omit `expr`; `true and expr` / `false or expr` collapse to
    `expr`.
22. **Constant `if` branch elimination** — constant true/false conditions drop
    unreachable branches (including `elseif` chains).
23. **Constant `while false` elimination** — dead loops are not emitted.
24. **`while true` condition elimination** — removes the redundant per-iteration
    condition check while preserving `break`/`continue`.
25. **Integer additive identities** — `x+0`, `0+x`, `x-0`, `0-x`.
26. **Integer multiplicative identities** — `x*1`, `1*x`, `x*0`, `0*x`.
27. **Bitwise identities** — `x & -1`, `x & 0`, `x | 0`, `x ^ 0`, `0 | x`,
    `0 ^ x`, `0 & x`.
28. **Shift identities** — `x << 0`, `x >> 0`, `0 << x`, `0 >> x`.
29. **Division/modulo identities** — `x // 1`, `x % 1`, `x % -1`.
30. **Multiply-by-power-of-two strength reduction** — `x * 2^k` becomes a
    wrapping shift.
31. **Double integer negation cancellation** — `-(-x)` becomes `x`.
32. **Double bitwise NOT cancellation** — `~~x` becomes `x`.
33. **Double boolean NOT cancellation** — `not not x` for known booleans
    becomes `x`.
34. **Empty-string concatenation elimination** — `s .. ""` and `"" .. s`
    avoid allocating a concat result.
35. **Direct boolean equality** — known-bool `==`/`~=` emits raw C comparisons
    without boxing.
36. **Truthiness elision** — known booleans/nil use direct C conditions instead
    of `rt_truthy`.

## Control flow and code generation

37. **Cached numeric-for bounds/step** — start/limit/step are evaluated once
    into temporaries and reused by the loop test/update.
38. **Short-circuit logical codegen** — `and`/`or` preserve Lu value semantics
    with labeled branches and only evaluate the right side when needed.
39. **Direct compound assignment** — `x += y` etc. update typed locals directly.
40. **Type-dispatched comparisons** — int/int, float/float, string/string,
    bool/bool and dynamic comparisons each take specialized code paths.
41. **Lazy `elseif` scoping** — conditions compile inside the previous `else`
    block, keeping temporaries scoped and skipping evaluation of untaken
    branches.
42. **Multiple-assignment RHS snapshot** — all right-hand sides are evaluated
    before any target write (correct swaps and aliasing).
43. **Constant `math` property inlining** — `math.pi`, `math.huge`,
    `math.maxinteger`, `math.mininteger` become C constants.
44. **Direct string character indexing** — `s[i]` calls the byte helper
    directly instead of generic dynamic indexing.
45. **Direct string/table length** — `#s` and `#t` use direct `len` helpers.
46. **Fast integer formatting** — integer-to-string conversion (including the
    fixed `.000000` suffix) uses a specialized decimal loop instead of
    `snprintf`; floats use `%.6f`.
47. **Snapshot materialization** — each evaluated operand/argument/RHS/target
    is copied into a C temporary in source order; gcc's SSA optimizer coalesces
    the copies while preserving left-to-right side-effect semantics.

## Lu-specific loop optimization

48. **Masked affine recurrence recognition** — detects numeric `for` loops of
    the form `acc = (A*acc + B*i + C) & (2^k-1)`.
49. **64-way closed-form loop unrolling** — precomputes the chunk transform and
    processes 64 iterations per step, shortening the loop-carried dependency
    chain.
50. **Side-effect guard** — affine transform only applies when the loop body is
    a single side-effect-free assignment with integer induction variable.
51. **Tail-loop remainder handling** — remaining iterations after the 64-way
    chunk use the original body.

## Tables, arrays and hashing

52. **Integer-key array fast path (read)** — `t[int]` reads directly from the
    array part without boxing the key (`rt_tbl_get_i`).
53. **Integer-key array fast path (write)** — `t[int] = v` writes/extends the
    array part without key boxing (`rt_tbl_set_i`).
54. **Bounded hole extension** — positive integer keys up to 1024 positions
    past the current array length extend the array; larger jumps use the hash.
55. **Array capacity doubling** — array growth uses amortized doubling.
56. **75% hash load factor** — open-addressing hash table grows before 75%
    occupancy, reducing rehashes.
57. **Specialized integer hashing** — integer keys use a multiplicative hash
    with inline probe comparison.
58. **Inline hash probing** — both get and set helpers inline probe loops.
59. **Hash-to-array migration** — when array growth covers keys stored in the
    hash part, those entries move into the array.
60. **Hash rebuild after migration** — migrated entries are removed and the
    probe table rebuilt, eliminating duplicate keys in `pairs`.
61. **Compact bool/nil arrays** — boolean array slots use 1 byte (`nil`, `false`,
    `true`) instead of a 16-byte `Val` — 16x less memory and much better cache
    behavior for dense boolean tables such as sieves.
62. **Transparent compact-to-Val widening** — storing a non-boolean into a
    compact table converts only that table's array to boxed storage.
63. **Boolean-literal write fast path** — `t[i] = true/false` calls
    `rt_tbl_set_b_i`, bypassing `Val` construction on compact tables.
64. **Direct table truthiness** — `if t[i]` / `if not t[i]` on integer indices
    calls `rt_tbl_truthy_i`, reading the compact byte directly for conditions.
65. **`pairs` array fast path** — iterates array slots via `rt_tbl_get_i` and
    skips `nil` holes.
66. **`ipairs` fast path** — iterates `1..#t` via `rt_tbl_get_i`.
67. **Table literal sequential stores** — positional fields use the integer
    fast path and boolean literals use the boolean helper.
68. **Compact-aware `table.remove` / `table.concat`** — read compact arrays
    through the array accessor and box only when returning.
69. **Compact reset on `table.clear`** — clears array length, capacity, storage
    kind and hash counts.
70. **Integral-float key normalization** — `t[1.0]` and `t[1]` normalize to the
    same integer key, including array selection.
71. **Exact integer/float comparison** — dynamic comparisons use
    `rt_cmp_num`/`rt_cmp_if`, avoiding loss above 2^53 and handling NaN and
    out-of-range doubles.
72. **Divisor-sign float modulo** — `rt_fmod` adjusts `fmod` results to Lua's
    modulo sign rule, used by both static and dynamic `%`.
73. **O(1) table length** — `#t` reads `arrlen` directly.
74. **String equality fast paths** — pointer equality, length check, then
    `memcmp`; empty strings avoid `memcmp`.
75. **String length direct read** — `#s` reads the length field.

## Garbage collector and runtime

76. **Bump-pointer allocation** — small objects allocate by bumping a pointer
    inside 4 MB GC chunks.
77. **Segregated free lists** — freed objects up to 512 bytes are recycled via
    32 size classes.
78. **Non-moving collector** — pointers never need updating on collection.
79. **16-byte GC headers** — magic/size/state validate candidate pointers
    (chunk lookup is a linear scan over the chunk list).
80. **Conservative stack/register scanning** — `setjmp` spills registers and the
    GC scans the C stack base.
81. **Static root registration** — globals and string literal slots are
    registered at startup.
82. **Adaptive GC threshold** — threshold becomes `max(4 MB, 2 * live bytes)`.
83. **Explicit worklist marking** — mark phase uses an iterative worklist.
84. **GC-managed table arrays/hash entries** — compact and boxed storage use the
    collector rather than per-object `malloc`.
85. **Compact arrays reduce GC scan volume** — 10M boolean slots are 10 MB for
    the collector to scan instead of 160 MB of `Val` cells.

## Control-flow safety / correctness-fast paths

86. **Direct nil/boolean/strict tag checks** — `rt_truthy` special-cases nil and
    false before generic truth tests.
87. **Direct integer division/modulo helpers** — typed integer `//` and `%`
    call always-inlineable `rt_idiv_i`/`rt_mod_i` with floor/modulo correction
    and `INT64_MIN / -1` special cases.
88. **Lua shift semantics helpers** — `rt_shl`/`rt_shr` implement negative-count
    direction reversal and zero for counts ≥ 64 using unsigned bit patterns.
89. **Direct integer comparison** — both-int comparisons emit raw C operators.
90. **Direct float comparison** — both-float comparisons emit raw C operators.
91. **Fast `type()` names** — `rt_type` returns literals instead of formatting.

## GCC plugin and compiler driver

92. **`lu_optimize` attribute** — Lu-generated functions and `main` carry the
    custom attribute when compiled with `-DLU_PLUGIN`.
93. **GIMPLE optimization pass** — plugin inserts `lu_opt` directly after GCC's
    `loopinit` pass.
94. **Small-loop unroll hint** — sets `loop->unroll = 16` on innermost loops
    with at most `max_nodes` (default 8) blocks.
95. **Vectorization hint** — sets `loop->force_vectorize = 1` on Lu loops.
96. **Large-loop guard** — loops above the block limit are skipped to limit
    code growth.
97. **Tunable plugin arguments** — `unroll`, `max_nodes`, `vectorize` and
    `verbose` via `-fplugin-arg-lu_opt-...` / `LU_PLUGIN_ARGS`.
98. **Plugin auto-discovery** — `lucc` searches `plugin/lu_opt.so` / `.dll`
    only next to the executable (or uses explicit `LU_PLUGIN=`); the current
    working directory is never searched, preventing native-code injection from
    untrusted checkouts.
99. **Plugin-capable compiler preference** — on Windows, `lucc` prefers an
    installed plugin-capable MSYS2 UCRT64/MINGW64 GCC when the plugin is present.
100. **`cc1.exe.a` capability probe** — skips the plugin on WinLibs GCC builds
     that lack plugin exports and falls back to normal compilation.
101. **Compiler PATH isolation** — selected compilers get their own `bin`
     directory prepended to `PATH` so their DLLs and plugin dependencies load
     even when not on the user's PATH.
102. **Explicit plugin override / disable** — `LU_PLUGIN=` forces a plugin,
     `LU_NO_PLUGIN=1` disables it, and explicit failures are reported.

## Safety-hardened fast paths and new features (post-audit)

103. **Overflow-safe numeric-for induction** — the internal counter is separate
     from the user variable; constant steps use tighter overflow thresholds and
     dynamic steps use guarded add/compare, rejecting zero steps at runtime.
104. **128-bit affine-loop counters** — full-range int64 loop counts/indices in
     the 64-way affine transform use `__int128`, eliminating signed-overflow UB.
105. **Native dynamic math helpers** — `rt_floor_val`/`rt_ceil_val`/
     `rt_round_val`/`rt_sign_val`/`rt_tointeger` return native integers directly
     for dynamic `Any` inputs instead of boxing through `Val`.
106. **Checked float-to-int casts** — `rt_floor_i`/`rt_ceil_i`/`rt_round_i`
     raise clean runtime errors for NaN/inf/out-of-range results.
107. **Handle cells with invalidation** — file and FFI library handles are
     stored in GC cells cleared in place on close; closed handles behave as
     `nil` everywhere (comparison, truthiness, `type`/`tostring`, table keys,
     indexing) and reject later use cleanly.
108. **Index-stable tombstone deletion** — assigning `nil` to a hash key marks
     a tombstone (reused on insertion) instead of rebuilding the whole probe
     table; rebuild/grow happens only when load or probe degradation requires
     it, making bulk deletion O(n). `pairs` iterates a snapshot of live hash
     slots captured at loop start, so deletions/insertions during traversal
     cannot skip or reorder entries in the active loop.
109. **Compact-aware positional table mutations** — `table.remove(t, pos)` and
     `table.insert(t, pos, v)` shift through compact-aware array accessors with
     exact bounds checks; `table.clear` releases array/hash storage.
110. **Bounded string builder for `string.format`** — formatting appends into a
     64 MB-capped growable buffer with bounded width/precision and manual
     `%s`/`%q` byte handling (no format-string injection). `%q` emits
     Lu-parseable quoted strings (short escapes or `\xHH`) and bare literal
     forms for `nil`/booleans/numbers; integer conversions and `%c` reject
     fractional/out-of-range values.
111. **Iterative heapsort for `table.sort`** — O(n log n) worst-case in-place
     array sort (no recursion stack) with default numeric/string order or a Lu
     comparator closure.
112. **Fresh-cell loop variable assignment** — numeric-for, for-in and local
     declarations in loop bodies allocate new captured cells each iteration,
     while env snapshots share cells for variables declared outside the loop.
113. **Immutable snapshot elision** — literal constants, interned string
     slots and single-assignment temporaries skip redundant copy temporaries
     while mutable variables/operands are still snapshotted for eval order.
114. **Self-recursion environment reuse** — a direct recursive call reuses
     `parent_env` only when the callee is the function's own declaration
     binding and that binding was never reassigned; any other closure of the
     same function literal (parameter/alias with a different captured
     environment) loads its actual closure and uses the callee's `env`. Calls
     to pure (env-free) functions skip closure loads entirely. Cuts `fib(40)`
     from 143 ms to ~124 ms.

## Modules, multiple returns, threads and debugging (115-125)
115. **Single-return fast path preserved** - the multi/zero-value `Ret` ABI
     (4 inline values plus heap spill for larger return lists up to 64, with
     a depth-4096 stack guard) is only used by functions whose return-shape
     analysis marks them multi or `CanReturnZero`; ordinary functions keep
     direct typed returns and the closed-call optimizations above.
116. **Static multi-return expansion** - `local a, b = f()` and `return f()`
     resolve callee return counts/types at compile time; last-position
     multi-returns are expanded at the call site and compile to direct `Ret`
     reads instead of dynamic array packing. Builtin calls use the same
     last-argument expansion path; more than 64 arguments/returns raise clean
     limit errors.
117. **Varargs as GC tables** - `...` extra arguments are packed into one GC
     table per call (no linked argument lists); `select("#", ...)` and
     `return ...` read it directly, and direct calls build the table inline;
     expansions above 64 values raise a clean limit error instead of truncating.
118. **Struct prototype lookup** - structs are plain tables with one hidden
     `proto` pointer; method lookup walks the prototype chain only after own
     entries miss (including nil own array holes falling back to prototype
     array entries), while writes/`pairs`/`rawget` stay on the instance.
119. **Prelude injection only when used** - vector/matrix builtins are written
     in Lu and parsed into the program only if `vec2`/`vec3`/`vec4`/`mat4` is
     referenced, so other programs pay no compile-time or startup cost.
120. **Typed byte-buffer accessors** - inline GC buffers with direct
     little-endian reads/writes (`rt_buf_get_*`/`rt_buf_set_*`) and O(1)
     `#buf`/`buf[i]` indexing, no per-access allocation.
121. **Inline call dispatcher for FFI** - `ffi.call` switches on a bitmask of
     argument kinds/arities to invoke exact C function pointer prototypes for
     31 mixed integer/double layouts (plus 8-integer/6-double fast paths),
     avoiding libffi and wrapper overhead.
122. **Thread-aware lock elision** - single-threaded programs never touch the
     GC allocation lock; once a worker is spawned, allocation paths take a
     global lock and automatic collection pauses while workers are active.
123. **Zero-cost debug metadata** - line ticks, frame push/pop and stack traces
     are emitted only with `-debug`/`-trace`/`lucc debug`; release builds keep
     the original tight loops.
124. **Separate module shared libraries** - `lucc build <project>` compiles each
     module once to a `.dll`/`.so` with a self-contained runtime and loads it
     lazily through `LoadLibraryA`/`dlopen`; `run`/`compile` still embed all
     modules into one optimized translation unit.
125. **Compile-time module graph** - `require("literal")` resolution walks the
     full AST of each file during project loading; dependency IDs are rewritten
     to canonical root-relative IDs so runtime lookup is a single table hit.
