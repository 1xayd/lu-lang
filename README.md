# Lu Programming Language

Lu is a statically type-inferred, ahead-of-time compiled language with a
Lua-like syntax. The compiler performs whole-program type inference and lowers
typed code to optimized C, which the host C compiler (gcc/cc/clang, `-O3
-march=native -fwrapv`) turns into a small native executable. `lucc` also keeps
a portable `.lubc` bytecode container (`build` / `runbytecode`).

## License

Lu is released into the **public domain** under the [Unlicense](LICENSE).
You may use, modify, distribute, sell, embed, or relicense it for any purpose,
commercial or non-commercial, with no attribution or other conditions.

## Documentation
- [docs/LANGUAGE.md](docs/LANGUAGE.md) — full language reference (types,
  operators, control flow, functions/closures, tables, limitations).
- [docs/STDLIB.md](docs/STDLIB.md) — standard library reference: core builtins,
  `math`, `string` (including Lua patterns), `table`, `io`, `os`, `coroutine`,
  `utf8`, `json`, `compress`, `net`, `http`, `random`, `date`, `log`, `fs`,
  `test`, `argparse`, `ffi` (DLL/shared-library calls), and the optional SDL3
  module.
- [docs/COROUTINES_AND_DEFER.md](docs/COROUTINES_AND_DEFER.md) — `defer`
  (scoped LIFO cleanup, error unwinding) and stackful coroutines/generators.
- [docs/FFI_CALLBACKS.md](docs/FFI_CALLBACKS.md) — `ffi.callback` native
  function pointers (Win32/SDL/qsort-style callbacks), lifetimes and limits.
- [docs/EMBEDDING.md](docs/EMBEDDING.md) — `lucc embed` shared-library C ABI
  (`lu_state_new`, `lu_run`, `lu_call`, `lu_register_native`, `lu_embed.h`).
- [docs/PACKAGES.md](docs/PACKAGES.md) — `lu.project` manifest, semver
  constraints, `lucc install`/`add`/`remove`, git/path dependencies and `lu.lock`.
- [docs/GC_AND_RUNTIME.md](docs/GC_AND_RUNTIME.md) — compiler pipeline, GC
  design and limitations, Lu-specific optimizer passes, benchmark notes.
- [docs/BUILDING.md](docs/BUILDING.md) — building, CLI usage, tests,
  rebuilding benchmark binaries.
- [docs/GITHUB.md](docs/GITHUB.md) — step-by-step guide to installing Git/gh,
  pushing this repo to GitHub, and letting the agent update it later.
- [docs/OPTIMIZATIONS.md](docs/OPTIMIZATIONS.md) — numbered catalog of the
  compiler, runtime, table, GC and GCC-plugin optimizations (125 items).
- [plugin/README.md](plugin/README.md) — Lu-specific GCC plugin
  (`lu_optimize` attribute + GIMPLE loop-hint pass), build/usage/status notes.

## Repository layout
```
LICENSE                 Unlicense (public domain)
lexer/ parser/ ast/     front-end (tokens, AST, parser)
ir/                     portable LUBC bytecode container
codegen/                resolver/type inference + typed C emitter + runtime
tests/                  language tests (-- EXPECT:) and tests/perf/ microbenchmarks
lib/sdl3.lu             optional SDL3 binding module (requires SDL3 only at runtime)
examples/               small standalone demo programs
bench/                  benchmarks grouped by language (lu/, c/, zig/, go/)
docs/                   language, stdlib, runtime, build and GitHub guides
legacy/assembler/       old unused x86-64 assembler / ELF64 / PE64 code
main.go, main_test.go   lucc CLI driver and tests
regression_test.go      bug-report, security/safety and CLI regression tests
```

## Language

### Values and types
- **Integers** (`int64`): `10`, `0xFF`, integer arithmetic `+ - * // % & | ~ << >>`.
- **Floats** (`float64`): `1.5`, `1e-3`; `/` and `^` produce floats.
- **Booleans**: `true`, `false`.
- **Strings**: byte strings with `\n \t \r \a \b \f \v \0 \\ \" \' \xHH`
  escapes, `#s` length, `s[i]` 1-based character indexing, comparisons and `..`.
- **Tables**: array + hash hybrid with `O(1)` array access, `t[k]`, `t.field`,
  `{1, 2, x = 3, ["k"] = v}`, `#t`.
- **Functions**: first-class closures with mutable upvalues, recursion,
  varargs, and multiple return values (`return a, b, c`, `local a, b = f()`,
  `select`, `table.unpack`/`table.pack`, `{ 1, f() }` and `return ...`).
  Only the last positional expression in a call/table constructor expands;
  keyed table fields such as `{ last = f() }` take only the first value.
- **Error handling**: protected calls `pcall(f, ...)` and `xpcall(f, msgh, ...)`
  catch normal runtime errors (`error`, `assert`, dynamic type/bounds/limit
  errors). They return `true, results...` on success or `false, err` on failure
  (`xpcall` returns `false, handler_result`, or `false, handler_error` if the
  handler itself errors). Protected-call state is thread-local, OOM/allocator
  failures remain fatal, and uncaught errors still exit with status 1.
- **Structs**: `struct Point { x = 0, y = 0 }` creates a table-like constructor
  (`Point.new(x, y)`) whose instances are ordinary tables with a hidden
  prototype pointing at `Point`; methods (`function Point:sum() ... end`),
  defaults, mutation, `pairs`, `rawget`/`rawset` and identity equality all work
  like Lua tables.
- **Builtins**: byte buffers (`buffer.new`, typed `get_*`/`set_*`, `fill`,
  `copy`, `slice`, `from_string`, `to_string`, indexing `buf[i]`, `#buf`),
  vectors (`vec2`, `vec3`, `vec4`), 4x4 matrices (`mat4`), threads/synchronization
  (`thread.spawn/join/channel/mutex/...`), GC control (`gc.stats/collect/
  threshold/pause/resume`), and the round-5 standard library: `utf8`
  (code-point strings, case mapping, limited normalization), Lua-style
  patterns (`string.match/gmatch/matches/gsub`), `json.encode/decode`,
  `compress` (gzip/zlib/raw DEFLATE), `net` (TCP/UDP sockets), `http` (minimal
  HTTP/1.1 client), `random`, `date`, `log`, `fs` (recursive copy/remove,
  temp files, sorted walk, polling watcher, atomic write), plus the Lu-level
  `test` and `argparse` preludes. See [docs/STDLIB.md](docs/STDLIB.md).
  `lib/sdl3.lu` is an optional SDL3 binding loaded through FFI; SDL3 is not
  required to build or run Lu.
- **Modules**: `require("name")` loads sibling/dependent `.lu` modules relative
  to the requiring file or the entry folder, then `<project>/lib`,
  `<lucc-dir>/lib` and `LU_PATH` entries (the repository ships the optional
  `lib/sdl3.lu`). A project is a folder with
  `main.lu` plus module files. Modules execute once and are cached; circular
  requires are reported cleanly.
- **Deterministic cleanup (`defer`)**: `defer f(args)`, `defer obj:m(args)`,
  `defer expr` evaluate the callable and arguments immediately, then run LIFO
  on block/function exit, `return`/`break`/`continue`, `pcall` error unwind,
  and uncaught-error exit. Errors inside defers are isolated so remaining
  cleanups always run. GC finalizers are intentionally not used.
- **Coroutines**: `coroutine.create/resume/yield/status/wrap/running/
  isyieldable` with multiple values in both directions, `false, err` resume
  errors, nested coroutines, `pcall` interplay, GC-rooted suspended stacks and
  worker-thread independence. Windows uses fibers; POSIX uses `ucontext`.
- **FFI callbacks**: `ffi.callback(fn, signature)` (or `(signature, fn)`)
  returns a native C function pointer for `ffi.call`/C libraries (Win32
  `WndProc`, SDL/GLFW callbacks, `qsort` comparators, audio/physics callbacks);
  `ffi.free_callback(ptr)` releases the slot. Lu errors are caught at the C
  boundary (printed, zero returned); closures are GC-rooted. See
  `docs/FFI_CALLBACKS.md`.
- **Embedding C ABI**: `lucc embed <file|folder> -o outdir` emits a native
  shared library plus `lu_embed.h` exporting `lu_state_new/free`, `lu_run`
  (runs the precompiled embedded chunk once), `lu_call` (calls top-level global
  functions with `LuValue` marshalling and multiple returns),
  `lu_register_native` (exposes C function pointers as `native.<name>` for
  `ffi.call`), and `lu_last_error`. See `docs/EMBEDDING.md`.
- **Package manager**: `lu.project` manifest (`name`, `version`,
  `[dependencies]` with path and git + `tag`/`branch`/`rev`, optional semver
  `version` constraints), `lucc install|sync`, `lucc add`, `lucc remove`,
  local-path and git fetching into `.lu/packages`/`.lu/cache` (no network
  needed for local git repos), deterministic `lu.lock`, and `require("dep")`
  resolution for `run`/`compile`/`build`/`embed`. See `docs/PACKAGES.md`.
- **Nil**: `nil`.

Types of locals, parameters and return values are inferred automatically:
statically typed values are unboxed native `int64_t`/`double`/pointers, while
heterogeneous/dynamic values use a tagged `Val` (tables store `Val`).

### Statements
```lua
local x = 10
local a, b = 1, 2
local function fib(n)
    if n < 2 then return n end
    return fib(n - 1) + fib(n - 2)
end

if x > 10 then print("big") elseif x == 10 then print("ten") else print("small") end
while x > 0 do x = x - 1 end
repeat x = x + 1 until x == 10
for i = 1, 10, 2 do print(i) end          -- numeric for (negative steps too)
for i, v in ipairs(t) do print(i, v) end  -- array iteration
for k, v in pairs(t) do print(k, v) end   -- array + hash iteration
do local scoped = 1 end
break
continue
local y = 5; y += 2; y *= 3                -- compound assignment
local s = "a"; s ..= "b"                   -- compound concatenation
```

### Functions and closures
```lua
local function counter(start)
    local x = start
    return function(inc) x = x + inc; return x end
end
local c = counter(10)
print(c(5)) -- 15.000000
```
`function name(...) ... end` and `function t.field(...) ... end` declarations
are supported, plus `obj:method(args)` call syntax and `function t:m(...)`
method sugar (`self` is inserted as the first parameter).

### Standard library (built into the compiler)
- `print(...)` (tab-separated arguments, newline), `type`, `tostring`,
  `tonumber`, `assert`, `error`, `pcall(f, ...)` and `xpcall(f, msgh, ...)`
  (protected calls returning `true, results...` or `false, err` /
  `false, handler_result`; expansion in multi-value contexts, catchable
  runtime errors, thread-local state).
- `math`: `abs floor ceil sqrt sin cos tan asin acos atan exp log min max pow
  fmod sign round deg rad tointeger type ult` plus `atan2 hypot clamp lerp
  isnan isinf log2 log10 cbrt`, constants `math.pi`, `math.huge`,
  `math.maxinteger`, `math.mininteger`.
- `string`: `len sub upper lower rep reverse byte char find format` plus
  `split trim starts_with ends_with contains replace pad_left pad_right hex
  unhex` (callable as `string.f(s, ...)` or method `s:f(...)`;
  `string.char` accepts multiple byte arguments and `string.format` supports
  bounded C-style formatting).
- `table`: `insert remove concat unpack pack clear sort clone contains
  index_of reverse slice keys values map filter reduce` (also as methods;
  `sort` is an in-place heapsort with optional comparator closure).
- `io`: `open(path, mode)` (returns a file handle), `read(f, fmt)` (`"l"` line,
  `"a"` all, or a byte count), `write(f, ...)`, `flush(f)`, `close(f)`, plus
  convenience `readfile(path)`, `writefile(path, data)`, `appendfile`,
  `exists(path)`, `size(path)`.
- `os`: `time()`, `clock()`, `timestamp()` (epoch milliseconds), `exit(code)`,
  `getenv(name)`, `execute(cmd)`, `remove(path)`, `rename(a, b)`, `mkdir(path)`,
  `listdir(path)`, `sleep(seconds)`, `getcwd()`, `platform()`, `args()`.
- `buffer`: `new(size[, fill])`, `from_string`, `to_string`, `len`, `slice`,
  `copy`, `fill`, typed `get_u8/i8/u16/i16/u32/i32/i64/u64/f32/f64` and
  `set_*`, plus `buf[i]` byte indexing and `#buf`.
- `vec2` / `vec3` / `vec4`: `new`, `zero`, `one`, `from`, `add`, `sub`, `mul`,
  `div`, `scale`, `neg`, `dot`, (`vec3.cross`), `len`, `normalize`, `lerp`,
  `dist`, `unpack`, `tostring`; components are available as `v.x`/`v[1]` etc.
  `mat4`: `identity`, `new`, `translate`, `scale`, `rotate_x/y/z`, `mul`/
  `multiply`, `transpose`, `transform_point`, `transform_dir`, `perspective`,
  `look_at`, `tostring`. Namespace functions also work as methods
  (`v:add(w)`, `v:dot(w)`, `m:transform_point(p)`).
- `thread`: `spawn(fn, ...)`, `join` (returns the worker's return values),
  `detach`, `is_done`, `yield`, `sleep(ms)`, `id`, `count`, `mutex`, `lock`,
  `unlock`, `with(mutex, fn, ...)`, `channel`, `send`, `recv`, `try_recv`,
  `close`, `is_closed`.
- `gc`: `collect`, `step`, `count`, `stats`, `pause`, `resume`, `is_paused`,
  `threshold([bytes])`.
- `debug`: `traceback()`, `getinfo(level)`; runtime errors print a stack
  traceback with `file:line` when compiled with `-debug`.
- `rawget(t, k)` / `rawset(t, k, v)` bypass prototype lookup (useful with
  structs).
- `ffi`: dynamic library / DLL loading and calls:
  `local lib = ffi.load("kernel32.dll")`, `local fn = ffi.sym(lib, "GetTickCount64")`,
  `ffi.call_i(fn, ...)` (up to 8 integer/pointer arguments), `ffi.call_d(fn, ...)`
  (up to 6 doubles), `ffi.call(fn, signature, ...)` with mixed signatures
  (`"i"`/`"p"`/`"s"`/`"u"` integer/pointer, `"d"` double; return type
  `i/p/s/d/u/v`; up to 4 mixed args, or 8 integer / 6 double), `ffi.ptr_add`,
  `ffi.ptr_diff`, `ffi.alloc`/`ffi.free`, `ffi.errno()`, `ffi.string(ptr[, len])`,
  typed `ffi.read_*`/`ffi.write_*` (`u8/i8/u16/i16/u32/i32/i64/f32/f64`), and
  `ffi.close(lib)`. Uses `LoadLibraryA`/`GetProcAddress` on Windows and
  `dlopen`/`dlsym` on Unix.
  Example: `local u = ffi.load("user32.dll"); local mb = ffi.sym(u, "MessageBoxA"); ffi.call(mb, "ipssi", 0, "hello", "Lu", 0)`.
- `pairs` / `ipairs` in generic `for` loops.

Numbers are printed with six decimal places (`30.000000`) for compatibility
with the original Lu tests.

## Compiler and CLI
Requires Go 1.25+ to build `lucc`, and `gcc`, `cc` or `clang` on `PATH` for
native compilation.

```bash
go build -o lucc.exe .
lucc run <file.lu|folder>             # compile + run (debug: -debug, -trace)
lucc compile <file.lu|folder> [-o out.exe] [-debug]  # native executable
lucc build <file.lu|folder> [-o dir]  # project: module .dll/.so + exe; single file: .lubc
lucc runbytecode <out.lubc>           # run bytecode
lucc debug <file.lu|folder> [-break file:line]...   # interactive line debugger
lucc embed <file.lu|folder> [-o outdir] [-debug]    # shared library + lu_embed.h (C ABI)
lucc install|sync [project-dir] [-update]           # resolve lu.project -> .lu/packages + lu.lock
lucc add <name> <path|git-url> [--path|--git|--tag|--branch|--rev|--version] [--dir dir]
lucc remove <name> [--dir dir]                      # remove dependency + refresh lock
```
Flags are accepted before or after the file argument. Native compilation is
host-only (the target platform must match the host). A folder entry is a
project with `main.lu`; `require("name")` resolves `name.lu` relative to the
requiring file or the entry directory (dotted names map to nested paths, and
`folder/init.lu` is also accepted). `run`/`compile` embed modules into one
executable, while `build` on a project with modules emits one shared library
(`.dll` on Windows, `.so` on Linux, `.dylib` on macOS) per module plus the main
executable; place them together (or run from the output directory). Module
shared libraries use a self-contained copy of the runtime and disable automatic
GC for cross-library safety while still supporting the full language.

### Code generation and binary size
- Whole-program type inference gives unboxed `int64`/`double` math, direct
  native calls, register-allocated loops by the C optimizer, and no
  stack-machine or interpreter overhead.
- There is no embedded 1 MB static pool: strings/tables/closures use a fast
  conservative mark-sweep GC (bump-pointer allocation, segregated size-class
  free lists, non-moving, header magic/state/alignment validation with linear
  chunk lookup, `setjmp` register + stack scanning, static root registration).
  Generated executables are typically ~20 KB stripped (versus ~860 KB for an
  equivalent Zig ReleaseFast executable).
- Lu-specific optimizer pass: numeric `for` loops whose single assignment is
  a masked affine recurrence `acc = (A*acc + B*i + C) & (2^k-1)` are unrolled
  by 64 iterations into a precomputed closed-form chunk transform. This cuts
  the loop-carried dependency depth by 64x and explains the masked-LCG result
  below.
- The driver compiles with `-O3 -march=native -fomit-frame-pointer -fwrapv`
  and falls back to `-O2` if the tuning flags are unsupported.
- `-fwrapv` makes signed integer overflow wrap consistently.

## Tests
```bash
go test ./...
```
Tests live in `tests/*.lu` with `-- EXPECT:` lines; `main_test.go` also runs a
10M-loop performance smoke test on `tests/perf/loop10m.lu`
(`LU_MAX_LOOP10M_MS` can enforce a bound). `modules_test.go` covers project
folders, embedded modules, DLL module builds, circular/missing modules, and the
debugger/stack-trace line reporting. `regression_test.go`, `lexer/lexer_test.go`,
`parser/round2_parser_test.go`, `round2_frontend_test.go`,
`codegen/round2_backend_test.go`, `r3_frontend_test.go`, `r3_resolve_test.go`,
`codegen/round3_a2_test.go`, `codegen/round3_a3_test.go`,
`codegen/round3_a4_test.go`, `r4_pcall_test.go`,
`codegen/round4_pcall_resolve_test.go` and `ir/codec_test.go` cover the audit
bug reports and round-2/round-3/round-4 fixes (parser/type-inference/runtime/
ABI, protected `pcall`/`xpcall` calls), malformed-input/codec safety,
RCE-hardening and CLI regressions; `tests/25_round2_backend.lu` is the
end-to-end round-2 suite. `tests/26_defer.lu` and `tests/27_coroutines.lu`
cover defers and coroutines; `round5_integration_test.go` covers FFI callbacks
(real C helper DLL), the `lucc embed` C host API (compiled C host), uncaught
defer cleanup and the package-manager CLI; `codegen/round5_packages_test.go`
covers manifests, semver constraints, lock determinism and path/git installs.
See `tests/README.md` and `examples/README.md`.

## Benchmarks
`bench/` contains Lu, C, Zig and Go versions of the benchmarks. Best runs on
Windows x64 (Lu: MSYS2 UCRT64 gcc 16.2 + `lu_opt` plugin default, re-measured
after the audit/perf pass; C: gcc 16.2 `-O2 -fwrapv -s`; Zig 0.17.1
`-O ReleaseFast`; Go 1.25.4):

| Benchmark | Lu + plugin | C (gcc -O2) | Zig (ReleaseFast) | Go 1.25 |
|---|---:|---:|---:|---:|
| `fib(40)` recursive | **124.0 ms** | 135.6 ms | 230.7 ms | 405.9 ms |
| `while` sum loop (1e9 iters) | **5.9 ms** | 6.4 ms | 6.2 ms | 452.7 ms |
| masked LCG loop (2e8 iters) | **9.1 ms** | 137.6 ms | 15.0 ms | 184.8 ms |
| Mandelbrot 1000x1000, 100 iters | **66.4 ms** | 76.8 ms | 73.6 ms | 82.3 ms |
| Sieve 10M (sparse integer table) | 74.4 ms | **25.7 ms** | 30.1 ms | 38.0 ms (slice) |
| Sieve 10M (array-preallocated table) | 101.5 ms | **25.7 ms** | 30.1 ms | 38.0 ms (slice) |
| Lu numeric `for` sum (1e9 iters) | 6.1 ms | — | — | — |
| Go sieve using `map` | — | — | — | 4004.5 ms |

Notes:
- The while-sum loop is closed-form optimized by gcc and LLVM; Go executes
  the loop. It mostly measures process startup on the optimized side.
- The masked LCG is optimized by the Lu-specific affine loop transform
  (64-way closed-form chunking), much faster than generic C/Zig/Go.
- Sieve tables use **compact bool/nil array storage** (1 byte per boolean
  slot instead of a 16-byte `Val`), transparent widening for non-boolean
  values, boolean-literal store fast paths and direct truthiness reads.
  This cut the sparse 10M sieve from 297 ms to **74.4 ms** (and from 1286 ms
  before table fast paths) — ~54× faster than Go's `map`, though still ~3×
  slower than a raw byte array in C.
- The audit/perf pass additionally optimized self-recursive direct calls
  (reuse `parent_env` instead of reloading the captured closure), elides
  snapshots of immutable literals/temps, and keeps the 64-way affine loop
  transform overflow-safe with `__int128` counters. `fib(40)` dropped from
  143.4 ms to **124.0 ms** and is now faster than the C baseline.
- Benchmark sources are grouped by language: `bench/lu/*.lu`, `bench/c/*.c`,
  `bench/zig/*.zig`, and `bench/go/*.go`. See `bench/README.md` for rebuild
  commands.
- `lucc` does not ship a forked GCC; it is a Lu-specific optimizing
  front-end/compiler driver that lowers optimized C to the host gcc/clang.
  The GCC plugin (`plugin/`) is the default when available: it registers the
  `lu_optimize` attribute on Lu functions and `main` and adds a GIMPLE pass
  after `loopinit` with loop-unroll/vectorization hints. `lucc` prefers a
  plugin-capable compiler (MSYS2 UCRT64 GCC on Windows) when the plugin is
  built; plain WinLibs GCC is detected and compiles without the plugin.
  Auto-discovery checks only the directory next to the executable, never the
  current working directory; set `LU_PLUGIN=` for an explicit path.
  See `docs/OPTIMIZATIONS.md` and `plugin/README.md`.
