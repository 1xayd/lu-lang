# Benchmarks

Sources are grouped by language:

```
bench/
  lu/    fib forloop loop mandelbrot mix sieve sieve_array
  c/     fib loop mandelbrot mix sieve
  zig/   fib loop mandelbrot mix sieve
  go/    go.mod + fib loop mandelbrot mix sieve sieve_map (.go files)
```

Build outputs (`*.exe`, `*.pdb`) are ignored by `.gitignore`. Results and
measurement notes are in the root [README.md](../README.md); the benchmark
workflow is documented in [docs/BUILDING.md](../docs/BUILDING.md).

## Build commands (from repository root)

Lu (`lucc.exe`):

```powershell
.\lucc.exe compile bench\lu\fib.lu -o bench\lu\fib_lu.exe
.\lucc.exe compile bench\lu\loop.lu -o bench\lu\loop_lu.exe
.\lucc.exe compile bench\lu\forloop.lu -o bench\lu\forloop_lu.exe
.\lucc.exe compile bench\lu\mix.lu -o bench\lu\mix_lu.exe
.\lucc.exe compile bench\lu\mandelbrot.lu -o bench\lu\mandelbrot_lu.exe
.\lucc.exe compile bench\lu\sieve.lu -o bench\lu\sieve_lu.exe
.\lucc.exe compile bench\lu\sieve_array.lu -o bench\lu\sieve_array_lu.exe
```

C:

```powershell
gcc -O2 -fwrapv -s bench\c\fib.c -o bench\c\fib_c.exe
# same for loop, mix, mandelbrot, sieve
```

Zig (run from `bench/zig`):

```powershell
Push-Location bench\zig
zig build-exe fib.zig -O ReleaseFast --name fib_zig
# same for loop, mix, mandelbrot, sieve
Pop-Location
```

Go (run from `bench/go`):

```powershell
Push-Location bench\go
go build -o fib_go.exe fib.go
# same for loop, mix, mandelbrot, sieve, sieve_map
Pop-Location
```

## Timing

Best of 3 runs, redirecting output:

```powershell
1..3 | ForEach-Object { (Measure-Command { & .\bench\lu\fib_lu.exe *> $null }).TotalMilliseconds }
```
