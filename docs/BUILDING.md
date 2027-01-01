# Building and Using Lu

## Requirements

- **Go 1.25+** to build `lucc`.
- A host C compiler on `PATH`: `gcc`, `cc`, or `clang` (MinGW-w64 gcc on
  Windows, system gcc/clang on Linux/macOS).
  - MinGW users need the `ucrt`/`posix` or standard MinGW-w64 gcc; the driver
    tries `gcc`, then `cc`, then `clang`.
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
.\lucc.exe compile file.lu -o app.exe
.\lucc.exe build file.lu -o app.lubc
.\lucc.exe runbytecode app.lubc
```

- `run` compiles to a temporary executable, runs it with inherited stdio,
  then deletes it.
- `compile` writes the native executable and prints `wrote <path>`.
- `build` writes a portable `.lubc` containing the source.
- `runbytecode` decodes `.lubc` and compiles for the host.
- Native compilation is **host-only**: `-target linux` on Windows returns an
  error because the driver invokes the host C compiler.
- `lucc run` accepts exactly one positional argument; passing extra program
  arguments requires compiling first and running the executable directly
  (they are visible through `os.args()`).

## Generated C backend

`codegen.CompileToC(src)` returns a single C file containing:
- runtime (`cRuntime`): GC, strings, tables, dynamic helpers, I/O, OS, FFI
- environment structs
- function prototypes and globals
- Lu function bodies
- boxed-call wrappers for all non-main functions
- `main(argc, argv)` that initializes GC, registers roots, initializes
  literals, and calls the transformed main body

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
- `regression_test.go`, `lexer/lexer_test.go` and `ir/codec_test.go` add
  compile-error, runtime-error, lexer/parser, bytecode-codec and
  safety/RCE-hardening regressions covering the audit findings.
- The project is public domain under the Unlicense (`LICENSE`).
- Note: `go test` removes `lucc.exe` afterwards via `defer os.Remove`; rebuild
  it after testing if you want to use the CLI.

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
auto-detects it (or set `LU_PLUGIN=/path` and `LU_PLUGIN_ARGS=...`).
Plain WinLibs MinGW lacks `plugin/cc1.exe.a` and exported cc1 symbols; `lucc`
detects that and compiles without the plugin. See `plugin/README.md`.

## Repository housekeeping

`.gitignore` excludes `*.exe`, `*.exe~`, `*.out`, `*.dll`, `*.so`, `*.o`,
`*.pdb`, `*.lubc`, `/lucc`, and temporary files. Commit sources, docs, tests,
and benchmark sources only.
