# Building and Using Lu

## Requirements

- **Go 1.25+** to build `lucc`.
- A host C compiler on `PATH`: `gcc`, `cc`, or `clang` (MinGW-w64 gcc on
  Windows, system gcc/clang on Linux/macOS).
  - MinGW users need the `ucrt`/`posix` or standard MinGW-w64 gcc; the driver
    tries `gcc`, then `cc`, then `clang`. Setting `CC` prepends a candidate
    command line, and arguments are supported (`CC="ccache gcc"`,
    `CC="gcc -m32"`; single/double quotes group words). Only the executable is
    resolved with `LookPath`; the extra arguments are placed before the
    standard compiler flags. Real compiler diagnostics are preserved when a
    later candidate is missing (the "not found" lookup error no longer
    overwrites an earlier compile failure).
- For benchmarks only: Zig (0.17+ tested ReleaseFast), Go 1.25+; C and Lu
  need only the tools above.

> If `go` is not on your PATH on this machine, use the installed Go
> toolchain directly:
> `C:\Users\1xayd1\go\pkg\mod\golang.org\toolchain@v0.0.1-go1.25.4.windows-amd64\bin\go.exe`
> (or add `C:\Users\1xayd1\sdk\go\bin` to PATH with `GOTOOLCHAIN=go1.25.4`).

## Build

```powershell
cd F:\Разное\lu
$go = 'C:\Users\1xayd1\go\pkg\mod\golang.org\toolchain@v0.0.1-go1.25.4.windows-amd64\bin\go.exe'
& $go build -o lucc.exe .
```

Generic shell:

```bash
go build -o lucc .
```

## CLI

Flags may appear before or after the source file.

```powershell
.\lucc.exe run file.lu
.\lucc.exe run project_folder -debug          # line info + stack traces
.\lucc.exe run file.lu -trace                 # print executed file:line
.\lucc.exe compile project_folder -o app.exe -debug
.\lucc.exe build project_folder -o build_out  # module .dll/.so files + main exe
.\lucc.exe build file.lu -o app.lubc          # single-file bytecode (no modules)
.\lucc.exe runbytecode app.lubc
.\lucc.exe debug file.lu -break file.lu:12    # interactive c/n/s/b/q debugger
```

- `<file.lu>` may be a file or a folder containing `main.lu` and any module
  `.lu` files. `require("name")` loads modules relative to the requiring file
  or the project root (see `LANGUAGE.md`).
- `run` compiles to a temporary executable, runs it with inherited stdio,
  then deletes it. Modules are embedded in the temporary executable.
- `compile` writes one native executable with all modules embedded and prints
  `wrote <path>`. `-o` is honoured for both files and folders; without `-o`,
  directory inputs derive their default name from the resolved absolute
  folder name (never `..exe`). `-debug` enables line tracking and stack traces.
- `build` on a project folder or a file with `require`d modules compiles each
  module into a shared library (`<sanitized-id>.dll` on Windows,
  `.so` on Linux, `.dylib` on macOS; colliding sanitized names receive a
  deterministic hash suffix) and the main chunk into the main executable
  inside the output directory (default `<resolved-entry>_build`, e.g.
  `dotproj_build` rather than `._build`); running the executable loads
  libraries from its own directory first, then the current directory. Keep
  the generated executable and libraries together.
- `build` on a single file with no modules keeps writing portable `.lubc`
  bytecode.
- `runbytecode` decodes `.lubc` and compiles for the host; it accepts
  `-debug`/`-trace` to compile the stored source with debug info/line tracing
  (single-file bytecode does not persist debug metadata itself, so
  `build <file.lu> -debug` only warns; semantic validation runs at bytecode
  build time).
- `debug` starts the line debugger at the supplied `file:line` breakpoints
  (interactive commands are read from stdin: `c` continue, `n`/`s` step,
  `b` backtrace, `q` quit). Breakpoint paths are normalized (full/relative,
  `/` or `\`, entry base name, module IDs); line numbers must be plain digits,
  and unresolved breakpoints print a warning.
- Native compilation is **host-only**: `-target linux` on Windows returns an
  error because the driver invokes the host C compiler. On Windows executables
  are linked with a 16 MiB stack reserve (`-Wl,--stack,16777216`) so the
  runtime recursion guard has room to raise clean `stack overflow` errors while
  still allowing deep recursion.
- **Build cache and parallel builds:** `compile` and `build` cache native
  artifacts and single-file `.lubc` bytecode in `.lu-cache/` (override with
  `LU_CACHE_DIR`, disable with `LU_NO_CACHE=1` or `-no-cache`). Keys include
  the cache version, generated C source (which embeds Lu source and options),
  target, artifact kind and `CC`, so edits to source, flags, compiler output or
  `CC` miss the cache while unchanged repeat builds are copies. Every entry is
  wrapped in a magic/format-version/kind header with a SHA-256 payload digest;
  a truncated, edited or kind-mismatched entry is treated as a miss (and
  removed), so a corrupted cache can never be copied to an output or reported
  as a successful build. Bytecode sources are still semantically checked even
  on a cache hit. Cache writes are atomic temp-file renames and failures are
  ignored. Project `build` generates
  module C and compiles every module shared library plus the main executable
  in parallel (up to `min(8, max(2, NumCPU))` compiler jobs); outputs are
  printed in the stable module-then-executable order and failures are reported
  in that order.
  module C and compiles every module shared library plus the main executable
  in parallel (up to `min(8, max(2, NumCPU))` compiler jobs); outputs are
  printed in the stable module-then-executable order and failures are reported
  in that order.
- `lucc run` accepts exactly one positional argument; passing extra program
  arguments requires compiling first and running the executable directly
  (they are visible through `os.args()`).

## Generated C backend

`codegen.CompileToC(src)` and the project APIs (`CompileProjectToC`,
`CompileModuleToC`, `CompileProjectMainDLLToC`) return C files containing:
- runtime (`cRuntime` + generated `ffi.call` dispatcher): GC, strings, tables,
  prototypes, buffers, threads/mutexes/channels, dynamic helpers, I/O, OS, FFI,
  gc/debug APIs, dynamic loader/module registry
- environment structs
- function prototypes and globals
- Lu function bodies (multi-return functions use `Ret`, single-return
  functions keep typed native returns)
- boxed-call wrappers (`wrap_N`, plus `mwrap_N` for multi-return functions)
- either `main(argc, argv)` (exe: initializes GC, modules/DLL registry,
  roots/literals and runs the main body) or `lu_module_init()` /
  `lu_module_sethost()` exports (module shared library: runs the module chunk
  as an IIFE, disables GC for cross-library pointer safety, and forwards
  `require` to the host callback)

The C is compiled with:
```
gcc -O3 -march=native -fomit-frame-pointer -fwrapv -std=gnu11 -fno-ident -s prog.c -o out -lm
```
If that fails (older compiler/arch), the driver retries with:
```
-O2 -fwrapv -std=gnu11 prog.c -o out -lm
```

No generated `.c` files are left in the repository (temporary directory is
removed).

## Tests

```powershell
$go = 'C:\Users\1xayd1\go\pkg\mod\golang.org\toolchain@v0.0.1-go1.25.4.windows-amd64\bin\go.exe'
& $go test ./...
```

- Tests live in `tests/*.lu` and encode expected stdout lines with
  `-- EXPECT: ...` comments.
- `main_test.go` builds `lucc.exe`, runs every `tests/*.lu` test, compares
  output, and runs `TestLoop10MPerformance` on `tests/perf/loop10m.lu` (set
  `LU_MAX_LOOP10M_MS` to enforce a bound). Other perf microbenchmarks live in
  `tests/perf/`; `examples/` holds standalone demos.
- `tests/regression_test.go`, `lexer/lexer_test.go`, `parser/round2_parser_test.go`,
  `round2_frontend_test.go`, `codegen/round2_backend_test.go` and
  `ir/codec_test.go` add compile-error, runtime-error, lexer/parser,
  type-inference, codegen-shape, bytecode-codec and safety/RCE-hardening
  regressions covering the first two audit rounds.
- `tests/r3_frontend_test.go`, `tests/r3_resolve_test.go`,
  `codegen/round3_a2_test.go`, `codegen/round3_a3_test.go` and
  `codegen/round3_a4_test.go` cover the round-3 audit fixes (CLI/build/modules,
  debug paths, resolver/prelude/stdlib validation, runtime/threads/GC and call
  ABI/builtin expansion).
- `codegen/round4_pcall_resolve_test.go` (resolver/validation/return-shape/
  shadowing) and `tests/r4_pcall_test.go` (end-to-end `pcall`/`xpcall`
  behavior, forwarding, expansion, threads, mutex cleanup, 64-value limit and
  uncaught error regressions) cover the round-4 protected-call work.
- `tests/25_round2_backend.lu` exercises the round-2 fixes end-to-end.
- `codegen/round5_stdlib_test.go` and `tests/r5_stdlib_test.go` cover the round-5
  standard library: `utf8` (multibyte/CJK/emoji/invalid UTF-8, case mapping,
  limited normalization), Lua patterns (`match`/`gmatch`/`matches`/`gsub`,
  captures, quantifiers, `%b`/`%f`, replacement strings/functions/tables,
  malformed patterns), `json`, `compress` (reference gzip/zlib/DEFLATE vectors
  from Python plus round-trips and corrupt-input errors), `net`/`http`
  (loopback TCP/UDP/HTTP in worker threads, timeouts, clean close), `random`,
  `date`, `log`, `fs` (temp trees, recursive copy/remove, walk, atomic writes,
  polling watcher), `test`, `argparse` (with real process arguments through a
  built native project), and the optional SDL3 module's missing-library error
  path. `tests/26_round5_stdlib.lu` is the `-- EXPECT:` smoke test.
- `modules_test.go` tests project folders, embedded modules, per-module shared
  library builds/loading, missing/circular module errors, debugger
  breakpoints/trace, and stack-trace line reporting.
- Go integration tests now live primarily under `tests/` (`tests/*_test.go`
  with shared helpers); the root package retains only CLI-runner, module,
  driver-frontend, build-cache and embed-tooling tests.
- `tests/21_multi_struct.lu`, `22_builtins_stdlib.lu`, `23_threads.lu` and
  `24_ffi.lu` cover multiple returns, structs, buffers/vectors/matrices,
  extended stdlib, threads/GC API and generic FFI calls.
- The project is public domain under the Unlicense (`LICENSE`).
- Note: `go test` removes `lucc.exe` afterwards via `defer os.Remove`; rebuild
  it after testing if you want to use the CLI.

### Round-5 stdlib runtime notes

- The round-5 helpers are embedded in the generated C (after the core runtime)
  and need **no extra include paths or link flags**: on Windows the socket
  layer loads `ws2_32.dll` at runtime through `LoadLibraryA`/`GetProcAddress`,
  and on POSIX it uses the standard libc socket API (`-lm -ldl -pthread` are
  already passed by `lucc` and the test helpers). Compression, JSON, patterns,
  UTF-8 and filesystem helpers are self-contained C in the runtime.
- `test` and `argparse` are Lu preludes (like `vec2`/`mat4`) injected only into
  programs that mention those names; `lib/sdl3.lu` is an optional module and
  SDL3 is not required to build or run the test suite. `require` searches the
  requiring file's directory, the project root, `<project>/lib`,
  `<lucc-dir>/lib` and `LU_PATH` entries.
- To exercise the SDL3 module manually, install SDL3 (or set `SDL3_LIBRARY`
  to the shared library) and run a program that calls `require("sdl3")`;
  without SDL3 the module raises a clear `sdl3: SDL3 library not found`
  error.

## Benchmarks

Directory layout:
```
bench/
  README.md
  lu/    fib.lu forloop.lu loop.lu mandelbrot.lu mix.lu sieve.lu sieve_array.lu
  c/     fib.c loop.c mandelbrot.c mix.c sieve.c
  zig/   fib.zig loop.zig mandelbrot.zig mix.zig sieve.zig
  go/    go.mod fib.go loop.go mandelbrot.go mix.go sieve.go sieve_map.go
  (built *.exe / *.pdb files are ignored by git)
```

Rebuild Lu benchmark binaries:
```powershell
.\lucc.exe compile bench\lu\fib.lu -o bench\lu\fib_lu.exe
.\lucc.exe compile bench\lu\loop.lu -o bench\lu\loop_lu.exe
.\lucc.exe compile bench\lu\forloop.lu -o bench\lu\forloop_lu.exe
.\lucc.exe compile bench\lu\mix.lu -o bench\lu\mix_lu.exe
.\lucc.exe compile bench\lu\mandelbrot.lu -o bench\lu\mandelbrot_lu.exe
.\lucc.exe compile bench\lu\sieve.lu -o bench\lu\sieve_lu.exe
.\lucc.exe compile bench\lu\sieve_array.lu -o bench\lu\sieve_array_lu.exe
```

Compile C variants:
```powershell
gcc -O2 -fwrapv -s bench\c\fib.c -o bench\c\fib_c.exe
# ... similarly for loop.c, mix.c, mandelbrot.c, sieve.c
```

Zig variants (from `bench/zig/`):
```powershell
cd bench\zig
zig build-exe fib.zig -O ReleaseFast --name fib_zig
cd ..\..
```

Go variants (from `bench/go/`):
```powershell
cd bench\go
go build -o fib_go.exe fib.go
cd ..\..
```

Run one benchmark 3 times and take the minimum:
```powershell
1..3 | ForEach-Object { (Measure-Command { & .\bench\lu\fib_lu.exe *> $null }).TotalMilliseconds }
```

See `bench/README.md` for the complete command list.

## Repository layout

```
.
├── LICENSE                      Unlicense (public domain)
├── main.go, main_test.go        CLI driver and Go tests
├── modules_test.go              modules/DLL build/debugger integration tests
├── regression_test.go           bug-report/security/safety regression tests
├── lexer/, parser/, ast/        front-end
├── ir/                          bytecode source container (LUBC)
├── codegen/                     resolver/type inference + typed C emitter
├── tests/                       language tests (-- EXPECT:) + perf microbenchmarks
├── examples/                    standalone demo programs
├── bench/                       benchmark sources grouped by language
├── docs/                        language, stdlib, runtime, build, GitHub guides
├── plugin/                      Lu-specific GCC plugin (attribute + GIMPLE pass)
└── legacy/assembler/            old unused x86-64 assembler/ELF/PE code
```

### Optional GCC plugin

`lucc` builds fine without it. On plugin-capable GCC (normal Linux GCC, or
MSYS2 UCRT64 GCC with `mingw-w64-ucrt-x86_64-gcc-plugin`), build
`plugin/lu_opt.so` / `plugin/lu_opt.dll` with `make -C plugin`; `lucc` then
auto-detects the plugin only next to the executable (`<exe-dir>/plugin/lu_opt.*`)
or uses an explicit `LU_PLUGIN=/path` (with optional `LU_PLUGIN_ARGS=...`).
The current working directory is deliberately not searched, so running `lucc`
inside an untrusted checkout cannot load an attacker-supplied `plugin/lu_opt.*`.
Plain WinLibs MinGW lacks `plugin/cc1.exe.a` and exported cc1 symbols; `lucc`
detects that and compiles without the plugin. See `plugin/README.md`.

## Repository housekeeping

`.gitignore` excludes `*.exe`, `*.exe~`, `*.out`, `*.dll`, `*.so`, `*.o`,
`*.pdb`, `*.lubc`, `/lucc`, and temporary files. Commit sources, docs, tests,
and benchmark sources only.
