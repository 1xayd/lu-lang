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
- `main_test.go` builds `lucc.exe`, runs every `.lu` test, compares output,
  and runs `TestLoop10MPerformance` on `perf.lu` (set
  `LU_MAX_LOOP10M_MS` to enforce a bound).
- Note: `go test` removes `lucc.exe` afterwards via `defer os.Remove`; rebuild
  it after testing if you want to use the CLI.

## Benchmarks

Directory layout:
```
bench/
  fib.lu fib.c fib.zig
  loop.lu loop.c loop.zig
  mix.lu mix.c mix.zig
  mandelbrot.lu mandelbrot.c mandelbrot.zig
  sieve.lu sieve_array.lu sieve.c sieve.zig
  gobench/go.mod gobench/{loop,fib,mix,sieve,sieve_map,mandelbrot}_go.go
  *_lu.exe *_c.exe *_zig.exe *_go.exe   (ignored by git)
```

Rebuild Lu benchmark binaries:
```powershell
.\lucc.exe compile bench\fib.lu -o bench\fib_lu.exe
.\lucc.exe compile bench\loop.lu -o bench\loop_lu.exe
.\lucc.exe compile bench\mix.lu -o bench\mix_lu.exe
.\lucc.exe compile bench\mandelbrot.lu -o bench\mandelbrot_lu.exe
.\lucc.exe compile bench\sieve.lu -o bench\sieve_lu.exe
.\lucc.exe compile bench\sieve_array.lu -o bench\sieve_array_lu.exe
```

Compile C variants:
```powershell
gcc -O2 -fwrapv -s bench\fib.c -o bench\fib_c.exe
# ... similarly for loop.c, mix.c, mandelbrot.c, sieve.c
```

Zig variants (from `bench/`):
```powershell
zig build-exe fib.zig -O ReleaseFast --name fib_zig
```

Go variants (from `bench/gobench/`):
```powershell
go build -o ..\fib_go.exe fib_go.go
```

Run one benchmark 3 times and take the minimum:
```powershell
1..3 | ForEach-Object { (Measure-Command { & .\bench\fib_lu.exe *> $null }).TotalMilliseconds }
```

## Repository housekeeping

`.gitignore` excludes `*.exe`, `*.exe~`, `*.out`, `*.dll`, `*.so`, `*.o`,
`*.pdb`, `*.lubc`, `/lucc`, and temporary files. Commit sources, docs, tests,
and benchmark sources only.
