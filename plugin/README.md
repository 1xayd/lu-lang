# Lu GCC Plugin (`lu_opt`)

A real GCC plugin (custom function attribute + GIMPLE optimization pass)
that feeds Lu-specific optimization hints into GCC. It lives in
`plugin/lu_opt_plugin.cc` and has been compiled and loaded successfully with
MSYS2 UCRT64 GCC 16.2.0 on Windows as well as normal plugin-capable GCC on
Unix-like hosts.

## What it does

1. Registers the `lu_optimize` function attribute.
2. Lu codegen marks every generated Lu function and `main` with `LU_OPT_ATTR`.
   The macro expands to `__attribute__((lu_optimize))` only when compiled
   with `-DLU_PLUGIN` (added by `lucc` when the plugin is active), and to
   nothing otherwise, so generated C still compiles without the plugin.
3. The plugin inserts a GIMPLE pass named `lu_opt` immediately after GCC's
   `loopinit` pass. In functions marked `lu_optimize` it:
   - sets `loop->unroll = N` (default `16`) on small innermost loops
     (`loop->num_nodes <= max_nodes`, default `8`) so GCC unrolls them even
     when its generic heuristic would not;
   - sets `loop->force_vectorize = 1` so GCC's vectorizer tries harder on Lu
     loops;
   - leaves large loops alone to avoid code bloat.
4. `lucc` automatically adds `-DLU_PLUGIN=1 -fplugin=<path>` when it finds
   `plugin/lu_opt.so` (Unix) or `plugin/lu_opt.dll` (Windows) next to the
   executable (`<exe-dir>/plugin/`), or when `LU_PLUGIN=/path/to/plugin`
   is set. The current working directory is not searched, so an untrusted
   directory cannot inject a plugin. On Windows the auto-detected plugin is
   only used when the host GCC provides `cc1.exe.a` (MSYS2 style); when the
   plugin is present, `lucc` prefers an installed plugin-capable MSYS2
   UCRT64/MINGW64 GCC over a PATH GCC that cannot load plugins (e.g. plain
   WinLibs). Compilers without plugin support fall back cleanly to compiling
   without the plugin. `LU_NO_PLUGIN=1` disables plugin loading.

Plugin arguments can be forwarded through `LU_PLUGIN_ARGS`:

```text
-fplugin-arg-lu_opt-verbose=1      print which functions/loops were hinted
-fplugin-arg-lu_opt-unroll=N       unroll factor for small innermost loops (default 16, 0=off)
-fplugin-arg-lu_opt-max_nodes=N    max basic blocks in a hinted loop (default 8)
-fplugin-arg-lu_opt-vectorize=0|1  set force_vectorize (default 1)
```

Example:

```powershell
$env:LU_PLUGIN_ARGS = "-fplugin-arg-lu_opt-verbose=1"
.\lucc.exe compile bench\lu\sieve_array.lu -o sieve_array.exe
```

## Build

### Linux/macOS

Requires a GCC with plugin support (`gcc-plugin-dev` / `gcc-plugin-headers`):

```bash
make -C plugin
./lucc run examples/strings.lu       # auto-detects <exe-dir>/plugin/lu_opt.so
LU_PLUGIN="$PWD/plugin/lu_opt.so" ./lucc compile examples/tables.lu -o /tmp/t
```

### Windows with MSYS2 UCRT64 GCC

Install the GCC plugin package (it provides `plugin/cc1.exe.a` and plugin
headers):

```bash
pacman -S mingw-w64-ucrt-x86_64-gcc mingw-w64-ucrt-x86_64-gcc-plugin
```

Build from a shell with `C:\msys64\ucrt64\bin` on `PATH` (the Makefile links
`cc1.exe.a` automatically on Windows):

```bash
make -C plugin
# or manual:
g++ -O2 -fPIC -fno-rtti -fno-exceptions -std=gnu++17 -I plugin/stubs \
    -I "$(gcc -print-file-name=plugin)/include" -c plugin/lu_opt_plugin.cc -o plugin/lu_opt_plugin.o
g++ -shared plugin/lu_opt_plugin.o -o plugin/lu_opt.dll \
    "$(gcc -print-file-name=plugin)/cc1.exe.a" -static -static-libgcc -static-libstdc++
```

Then run `lucc` with MSYS2 UCRT64 `gcc` first on `PATH` (or set
`CC=C:\msys64\ucrt64\bin\gcc.exe`):

```powershell
$env:PATH = "C:\msys64\ucrt64\bin;$env:PATH"
.\lucc.exe compile bench\lu\sieve_array.lu -o bench\lu\sieve_array_lu.exe
```

Check the pass is loaded / running:

```powershell
# compile generated C manually with verbose output, or use a C probe:
gcc -O3 -fplugin="$PWD\plugin\lu_opt.dll" -DLU_PLUGIN=1 `
    -fplugin-arg-lu_opt-verbose=1 -c probe.c -o probe.o
# stderr: lu_opt: sum: hinted 1 loop(s) (unroll=16, vectorize=1)
```

### WinLibs GCC note

The WinLibs MinGW GCC 16.2 build installed earlier in this environment has
`--enable-plugin` in its configure line but ships no `plugin/cc1.exe.a` and
its `cc1.exe` has no PE export table. A plugin DLL that only exports
`plugin_init` loads, but calling any GCC plugin API fails to resolve. Use
MSYS2 UCRT64 GCC (verified working) or a Linux plugin-capable GCC for the
plugin; plain WinLibs still builds Lu normally without it.

`plugin/stubs/` contains minimal GMP/MPFR/MPC declarations used when the host
ships GCC plugin headers without those extra development headers; the plugin
itself makes no GMP/MPFR/MPC calls.

## Verification on this machine

- Plugin built with MSYS2 UCRT64 GCC 16.2.0 and loaded by MSYS2 `cc1.exe`.
- `lu_opt` GIMPLE pass confirmed running with `-fplugin-arg-lu_opt-verbose=1`
  (e.g. `lu_opt: main: hinted 7 loop(s)` on the sieve benchmark).
- Lu tests and benchmarks compile both with the plugin active (MSYS2 GCC) and
  without it (default WinLibs GCC fallback).
- Benchmarks with the plugin showed ~4–5% lower median time on the
  table-heavy 10M sieve (unroll=16 + vectorize hints) while keeping identical
  output; other benchmarks are dominated by memory/recursion/closed-form code.
