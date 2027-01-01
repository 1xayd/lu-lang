# Lu Programming Language

Lu is a statically type-inferred, ahead-of-time compiled language with a
Lua-like syntax. The compiler performs whole-program type inference and lowers
typed code to optimized C, which the host C compiler (gcc/cc/clang, `-O3
-march=native -fwrapv`) turns into a small native executable. `lucc` also keeps
a portable `.lubc` bytecode container (`build` / `runbytecode`).

## Documentation
- [docs/LANGUAGE.md](docs/LANGUAGE.md) — full language reference (types,
  operators, control flow, functions/closures, tables, limitations).
- [docs/STDLIB.md](docs/STDLIB.md) — standard library reference: core builtins,
  `math`, `string`, `table`, `io`, `os`, and `ffi` (DLL/shared-library calls).
- [docs/GC_AND_RUNTIME.md](docs/GC_AND_RUNTIME.md) — compiler pipeline, GC
  design and limitations, Lu-specific optimizer passes, benchmark notes.
- [docs/BUILDING.md](docs/BUILDING.md) — building, CLI usage, tests,
  rebuilding benchmark binaries.
- [docs/GITHUB.md](docs/GITHUB.md) — step-by-step guide to installing Git/gh,
  pushing this repo to GitHub, and letting the agent update it later.
- [docs/OPTIMIZATIONS.md](docs/OPTIMIZATIONS.md) — numbered catalog of the
  compiler, runtime, table, GC and GCC-plugin optimizations (100+ items).
- [plugin/README.md](plugin/README.md) — Lu-specific GCC plugin
  (`lu_optimize` attribute + GIMPLE loop-hint pass), build/usage/status notes.

## Repository layout
```
lexer/ parser/ ast/     front-end (tokens, AST, parser)
ir/                     portable LUBC bytecode container
codegen/                resolver/type inference + typed C emitter + runtime
tests/                  language tests (-- EXPECT:) and tests/perf/ microbenchmarks
examples/               small standalone demo programs
bench/                  benchmarks grouped by language (lu/, c/, zig/, go/)
docs/                   language, stdlib, runtime, build and GitHub guides
legacy/assembler/       old unused x86-64 assembler / ELF64 / PE64 code
main.go, main_test.go   lucc CLI driver and tests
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
  varargs (the first extra argument is accessible as `...`).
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
  `tonumber`, `assert`, `error`.
- `math`: `abs floor ceil sqrt sin cos tan asin acos atan exp log min max pow
  fmod sign round deg rad`, constants `math.pi`, `math.huge`,
  `math.maxinteger`, `math.mininteger`.
- `string`: `len sub upper lower rep reverse byte char find` (callable as
  `string.f(s, ...)` or method `s:f(...)`).
- `table`: `insert remove concat clear` (also as methods).
- `io`: `open(path, mode)` (returns a file handle), `read(f, fmt)` (`"l"` line,
  `"a"` all, or a byte count), `write(f, ...)`, `flush(f)`, `close(f)`, plus
  convenience `readfile(path)` / `writefile(path, data)`.
- `os`: `time()`, `clock()`, `exit(code)`, `getenv(name)`, `execute(cmd)`,
  `remove(path)`, `rename(a, b)`, `sleep(seconds)`, `getcwd()`, `platform()`,
  `args()` (command-line arguments table).
- `ffi`: dynamic library / DLL loading and calls:
  `local lib = ffi.load("kernel32.dll")`, `local fn = ffi.sym(lib, "GetTickCount64")`,
  `local t = ffi.call_i(fn)`, `ffi.call_i(fn, a, b, c)` for up to six
  integer/pointer arguments (strings are passed as C `char*`),
  `ffi.call_d(fn, x, y)` for up to four `double` arguments, and `ffi.close(lib)`.
  Uses `LoadLibraryA`/`GetProcAddress` on Windows and `dlopen`/`dlsym` on Unix.
  Example: `local u = ffi.load("user32.dll"); local mb = ffi.sym(u, "MessageBoxA"); ffi.call_i(mb, 0, "hello", "Lu", 0)`.
- `pairs` / `ipairs` in generic `for` loops.

Numbers are printed with six decimal places (`30.000000`) for compatibility
with the original Lu tests.

## Compiler and CLI
Requires Go 1.25+ to build `lucc`, and `gcc`, `cc` or `clang` on `PATH` for
native compilation.

```bash
go build -o lucc.exe .
lucc run <file.lu>                    # compile + run
lucc compile <file.lu> [-o out.exe]   # produce a native executable
lucc build <file.lu> [-o out.lubc]    # produce portable bytecode
lucc runbytecode <out.lubc>           # run bytecode
```
Flags are accepted before or after the file argument. Native compilation is
host-only (the target platform must match the host).

### Code generation and binary size
- Whole-program type inference gives unboxed `int64`/`double` math, direct
  native calls, register-allocated loops by the C optimizer, and no
  stack-machine or interpreter overhead.
- There is no embedded 1 MB static pool: strings/tables/closures use a fast
  conservative mark-sweep GC (bump-pointer allocation, segregated size-class
  free lists, non-moving, O(1) pointer validation, `setjmp` register + stack
  scanning, static root registration). Generated executables are typically
  ~20 KB stripped (versus ~860 KB for an equivalent Zig ReleaseFast
  executable).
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
(`LU_MAX_LOOP10M_MS` can enforce a bound). See `tests/README.md` and
`examples/README.md`.

## Benchmarks
`bench/` contains Lu, C, Zig and Go versions of the benchmarks. Best of 5 runs
on Windows x64 (Lu: MSYS2 UCRT64 gcc 16.2 + `lu_opt` plugin default; C:
gcc 16.2 `-O2 -fwrapv -s`; Zig 0.17.1 `-O ReleaseFast`; Go 1.25.4):

| Benchmark | Lu + plugin | C (gcc -O2) | Zig (ReleaseFast) | Go 1.25 |
|---|---:|---:|---:|---:|
| `fib(40)` recursive | 143.4 ms | **135.6 ms** | 230.7 ms | 405.9 ms |
| `while` sum loop (1e9 iters) | **5.8 ms** | 6.4 ms | 6.2 ms | 452.7 ms |
| masked LCG loop (2e8 iters) | **8.9 ms** | 137.6 ms | 15.0 ms | 184.8 ms |
| Mandelbrot 1000x1000, 100 iters | **65.9 ms** | 76.8 ms | 73.6 ms | 82.3 ms |
| Sieve 10M (sparse integer table) | 74.5 ms | **25.7 ms** | 30.1 ms | 38.0 ms (slice) |
| Sieve 10M (array-preallocated table) | 104.2 ms | **25.7 ms** | 30.1 ms | 38.0 ms (slice) |
| Lu numeric `for` sum (1e9 iters) | 6.0 ms | — | — | — |
| Go sieve using `map` | — | — | — | 4004.5 ms |

Notes:
- The while-sum loop is closed-form optimized by gcc and LLVM; Go executes
  the loop. It mostly measures process startup on the optimized side.
- The masked LCG is optimized by the Lu-specific affine loop transform
  (64-way closed-form chunking), much faster than generic C/Zig/Go.
- Sieve tables now use **compact bool/nil array storage** (1 byte per boolean
  slot instead of a 16-byte `Val`), transparent widening for non-boolean
  values, boolean-literal store fast paths and direct truthiness reads.
  This cut the sparse 10M sieve from 297 ms to **74.5 ms** (and from 1286 ms
  before table fast paths) — ~4× faster than the previous Lu result and ~54×
  faster than Go's `map`, though still ~3× slower than a raw byte array in C.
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
  See `docs/OPTIMIZATIONS.md` and `plugin/README.md`.
