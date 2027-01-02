# Embedding Lu in C/C++ hosts (C ABI)

`lucc embed` compiles a Lu file or project folder ahead of time into a native
shared library plus a C header:

```bash
lucc embed app.lu -o embed_out            # produces embed_out/app.dll|libapp.so|libapp.dylib + lu_embed.h
lucc embed myproject -o myproj_embed -debug
```

For a `.lu` file input the `.lu` suffix is stripped before naming the library.
For a directory input the full folder name is kept (only characters outside
`[A-Za-z0-9_-]` become `_`), so `lucc embed my.mod` writes
`my.mod_embed/my_mod.dll` rather than colliding with a separate `my` project.

The embedded chunk is **precompiled** into the shared library: `lu_run` does
not compile source at runtime, it executes the compiled top-level chunk (with
all `require`d modules embedded). The library is self-contained (runtime, GC,
FFI, coroutines, defers, package dependencies resolved at compile time).

## API (`lu_embed.h`)

```c
typedef enum LuValueTag {
    LU_NIL = 0, LU_INT = 1, LU_FLOAT = 2, LU_BOOL = 3, LU_STRING = 4, LU_POINTER = 7
} LuValueTag;

typedef struct LuValue {
    int32_t tag;
    int32_t pad;
    union { int64_t i; double f; int b; const char* s; void* p; } u;
} LuValue;

typedef struct LuState LuState;

typedef int64_t (*LuNativeFn)(int64_t, int64_t, int64_t, int64_t,
                              int64_t, int64_t, int64_t, int64_t);

LuState* lu_state_new(void);
void     lu_state_free(LuState* st);
int      lu_run(LuState* st);
int      lu_call(LuState* st, const char* name, int argc, const LuValue* argv,
                 LuValue* rets, int retcap, char* err, size_t errcap);
int      lu_register_native(LuState* st, const char* name, LuNativeFn fn);
const char* lu_last_error(LuState* st);
```

### `lu_state_new` / `lu_state_free`

`lu_state_new` allocates a state handle. The first call in a process
initializes the embedded runtime (GC, module registry, callback pool, string
literals, static roots). Multiple states in the same loaded library share the
same compiled globals; treat the runtime as a singleton and call `lu_run` once
per process. If that shared top-level chunk fails, every later state (including
states created after the failure) reports the same failure from `lu_run`
instead of pretending the process-wide globals were initialized. `lu_state_free`
only releases the handle; runtime globals and loaded FFI libraries stay alive
until process exit.

### `lu_run`

Runs the embedded top-level chunk once.

- returns `0` on success; calling it again after success is a no-op returning `0`;
- returns `1` on an uncaught Lu error. The message is stored in the state and
  returned by `lu_last_error(st)`. Pending top-level `defer`s run during the
  unwind before `lu_run` returns. A failed run does not leak call depth: later
  states and (after a successful run) later `lu_call`s are unaffected by the
  unwind.

### `lu_call`

Calls a **top-level global function** by name after `lu_run` succeeded.

- `argv[0..argc)` are marshalled into Lu values. `argc` must be 0..64.
- On success, up to `retcap` results are written to `rets`; the return value is
  the total number of results (including results not written because `retcap`
  was too small). Multiple returns are supported.
- On error (missing name, global is not a function, Lu error, bad marshalling,
  invalid argc/`argv`/`rets`), `-1` is returned and `err` receives a
  NUL-terminated message truncated to `errcap-1`; `lu_last_error(st)` is updated
  for every failure, including errors that happen before a Lu function runs.
- Only global functions are reachable: declare them with `function name(...)`
  (or `name = function(...)`). Top-level `local function` bindings are private
  to the chunk.

Marshalling:

| LuValue tag | Lu side | C side |
|---|---|---|
| `LU_NIL` | `nil` | tag only |
| `LU_INT` | integer | `u.i` |
| `LU_FLOAT` | float | `u.f` |
| `LU_BOOL` | boolean | `u.b` (canonical, 0 = false, non-zero = true; the upper bytes of the union are ignored) |
| `LU_STRING` | string | `u.s` NUL-terminated bytes (embedded NULs truncate) |
| `LU_POINTER` | pointer | `u.p` |

- Lu strings returned to the host point into the Lu GC heap and are valid until
  the next Lu call that allocates; copy them if they must outlive the call.
- Strings passed from C are copied into the Lu heap (`strlen` based, no embedded
  NULs).
- Tables/functions/files/buffers returned to C are reported as `LU_NIL`;
  passing those tags from C is an error (`unsupported LuValue tag`).

### `lu_register_native` and the `native` namespace

`lu_register_native(st, "twice", (LuNativeFn)twice)` registers a native C
function pointer (any function with up to 8 integer/pointer arguments returning
an integer/pointer, cast to `LuNativeFn`). Lu reads the pointer from the
builtin `native` table:

```lua
function call_native(x)
    return ffi.call_i(native.twice, x)          -- or ffi.call(native.add, "ii", a, b)
end
```

`native.<name>` evaluates to a Lu `pointer` value (or `nil` when not
registered). The registry holds 128 entries; registering an existing name
replaces its pointer. It returns `0` on success and `-1` for an empty/too-long
name or a full table.

## Host example

```c
#include "lu_embed.h"
#include <stdio.h>
#include <string.h>

static int64_t twice(int64_t x) { return x * 2; }

int main(void) {
    LuState* st = lu_state_new();
    if (lu_run(st) != 0) {
        fprintf(stderr, "init failed: %s\n", lu_last_error(st));
        return 1;
    }
    LuValue args[2]; memset(args, 0, sizeof args);
    args[0].tag = LU_INT; args[0].u.i = 20;
    args[1].tag = LU_INT; args[1].u.i = 22;
    LuValue rets[4]; char err[256];
    int n = lu_call(st, "add", 2, args, rets, 4, err, sizeof err);
    if (n < 0) { fprintf(stderr, "add: %s\n", err); return 1; }
    printf("add returned %d values: %lld\n", n, (long long)rets[0].u.i);

    lu_register_native(st, "twice", (LuNativeFn)twice);
    /* ... lu_call(st, "boom", ...) -> -1, err = "exploded" ... */

    lu_state_free(st);
    return 0;
}
```

Build the host by linking the produced shared library directly:

- Windows (MinGW/ucrt64 gcc): `gcc -O2 host.c app.dll -o host.exe`
  (the DLL must sit next to `host.exe` or on `PATH` when running).
- Linux: `gcc -O2 host.c path/to/libapp.so -Wl,-rpath,path/to -o host`
- macOS: `gcc -O2 host.c path/to/libapp.dylib -Wl,-rpath,path/to -o host`

## Limits / notes

- The embedded chunk is precompiled: there is no runtime parser/compiler in the
  library and `lu_run` is the only entry point for Lu code.
- One shared runtime per loaded library; states are lightweight handles, not
  isolated interpreters (globals, `native` registry and FFI callback pool are
  process-wide).
- Not thread-safe: call `lu_run`/`lu_call` from one host thread at a time.
  Lu's own `thread.spawn` workers still work inside the embedded runtime.
- The generated API is exported with `__declspec(dllexport)` on Windows and
  default visibility on Unix.
- The header has no `dllimport`; MinGW auto-import links directly against the
  DLL. For MSVC, generate/import a `.lib` with `lib /def:` from the DLL's
  exports if needed.

## Tests

`TestEmbedAPIIntegration` in `round5_integration_test.go` runs `lucc embed`,
compiles a C host against the generated library/header, runs init, calls
functions with multiple returns, triggers and recovers from a Lu error, handles
a missing function, registers a native function, checks value marshalling, and
verifies an erroring top-level chunk returns 1 with a message after running its
top-level `defer`.
