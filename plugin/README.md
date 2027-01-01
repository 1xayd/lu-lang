# Lu GCC Plugin (`lu_opt`) — Prototype

A real GCC plugin (GIMPLE pass + custom attribute) that gives GCC extra
Lu-specific optimization hints. It lives in `plugin/lu_opt_plugin.cc`.

## What it does

1. Registers the `lu_optimize` function attribute.
2. Lu codegen emits `LU_OPT_ATTR` on every generated Lu function. The macro
   expands to `__attribute__((lu_optimize))` only when compiled with
   `-DLU_PLUGIN` (added by `lucc` when the plugin is active), and to nothing
   otherwise, so generated C still compiles without the plugin.
3. The plugin inserts a GIMPLE pass named `lu_opt` immediately after GCC's
   `loopinit` pass. In functions marked `lu_optimize` it:
   - sets `loop->unroll = N` (default `8`) on small innermost loops
     (`loop->num_nodes <= max_nodes`, default `8`);
   - sets `loop->force_vectorize = 1` so GCC's vectorizer works harder on Lu
     loops;
   - leaves large loops alone to avoid code bloat.
4. `lucc` automatically adds `-DLU_PLUGIN=1 -fplugin=<path>` when it finds
   `plugin/lu_opt.so` next to the executable or in the current directory on
   Unix-like hosts, or when `LU_PLUGIN=/path/to/plugin` is set in the
   environment. `LU_NO_PLUGIN=1` disables it.

Plugin arguments (pass them to GCC directly):

```text
-fplugin-arg-lu_opt-verbose=1      print which functions/loops were hinted
-fplugin-arg-lu_opt-unroll=N       unroll factor for small innermost loops (default 8, 0=off)
-fplugin-arg-lu_opt-max_nodes=N    max basic blocks in a hinted loop (default 8)
-fplugin-arg-lu_opt-vectorize=0|1  set force_vectorize (default 1)
```

## Build and test on Linux/macOS

Requires a GCC with plugin support (`gcc-plugin-dev` / `gcc-plugin-headers`
and GMP/MPFR/MPC development headers):

```bash
make -C plugin
./lucc run examples/strings.lu       # auto-detects plugin/lu_opt.so
# or explicitly:
LU_PLUGIN="$PWD/plugin/lu_opt.so" ./lucc compile examples/tables.lu -o /tmp/t
gcc -O3 -fplugin="$PWD/plugin/lu_opt.so" -DLU_PLUGIN=1 \
    -fplugin-arg-lu_opt-verbose=1 -c some_generated.c -o /dev/null
```

Check the plugin pass is loaded:

```bash
gcc -O3 -fplugin="$PWD/plugin/lu_opt.so" -fplugin-arg-lu_opt-verbose=1 \
    -fdump-passes -c some_generated.c -o /dev/null 2>&1 | grep lu_opt
```

## Windows/MinGW status

On this Windows MinGW GCC 16.2 toolchain, `cc1.exe` has **no PE export
table**, so a plugin DLL cannot resolve GCC internals (`register_callback`,
pass API). A DLL exporting only `plugin_init` does load (verified), but the
moment it calls any GCC plugin API the loader fails with a missing procedure.
So the prototype cannot be executed by MinGW's `cc1.exe`; it needs a GCC
built with exported plugin symbols (normal Linux GCC) or a rebuilt/forked GCC.

What was verified on this machine:
- The plugin compiles cleanly against the installed GCC 16.2 plugin headers:
  ```powershell
  make -C plugin check-object
  # or:
  g++ -x c++ -O2 -fPIC -fno-rtti -fno-exceptions -std=gnu++17 ^
      -I plugin\stubs -I "<gcc plugin include dir>" ^
      -c plugin\lu_opt_plugin.cc -o plugin\lu_opt_plugin.o
  ```
- `lucc` without a plugin still builds all tests and benchmarks; generated C
  uses the empty `LU_OPT_ATTR` macro.
- `plugin/stubs/` contains minimal GMP/MPFR/MPC declarations used only for
  that compile check on hosts without those development headers.

Do not ship a wrapper pretending to be a forked GCC: the honest options are
running this plugin with a Linux/plugin-capable GCC, or rebuilding GCC with
plugin symbols exported.
