# FFI callbacks and native function pointers

Lu can turn a Lu function into a native C function pointer (a "callback") that
can be passed to C libraries: Win32 window procedures, SDL/GLFW event
callbacks, `qsort` comparators, audio callbacks, physics contact callbacks, etc.
The implementation lives in `codegen/runtime_r5.go` (`buildCallbackC`).

```lua
local lib = ffi.load("mylib.dll")            -- or libmylib.so
local cb = ffi.callback(fn, signature)       -- also accepts (signature, fn)
ffi.call(ffi.sym(lib, "register_cb"), "vp", cb)
-- ...
ffi.free_callback(cb)                        -- optional; releases the slot
```

## Signature encoding

The signature string uses the same encoding as `ffi.call`:
the **first character is the return type**, the remaining characters are the
argument types.

| Char | Meaning (arguments) | Meaning (return) |
|---|---|---|
| `i`, `u` | 64-bit integer | integer |
| `p` | pointer | pointer |
| `s` | `char*` string pointer | `char*` (converted to a Lu string) |
| `d` | `double` | `double` |
| `v` | — | void (callback's return value is ignored) |

Argument type letters other than `d` all use the same machine-level integer
argument class (`int64_t` on x86-64/ARM64), matching the platform C ABI for
integers and pointers. `i`, `u`, `p`, `s` matter only for how the argument is
presented to Lu: `i`/`u` arrive as Lu integers, `p`/`s` arrive as Lu `pointer`
values (usable with `ffi.read_*`, `ffi.string`, `ffi.call`, `ffi.ptr_add`).
Boolean-like C arguments (0/1) arrive as integers.

Supported ABI shapes (the same limits as `ffi.call`, whose generic dispatcher
supports every listed return/argument combination):

- 0..8 integer/pointer arguments (`i`/`u`/`p`/`s`), return `i`/`u`/`p`/`s`/`v`
  or `d`;
- 0..4 arguments with any mix of `d` and integer/pointer arguments, return any
  supported type;
- 5..6 all-`double` arguments, return `d`/`v`/integers/pointers.

Anything else is rejected at `ffi.callback` time with a clean runtime error
("ffi.callback signature is not supported ...").

Each `ffi.callback` call occupies one of 16 trampoline slots per signature
shape (1184 slots total across all shapes). Freeing a callback with
`ffi.free_callback(ptr)` releases its slot, clears the reference to the Lu
closure, and returns `true`; freeing an unknown/already-freed pointer returns
`false`. Freed pointers must not be invoked by C any more.

## Return value conversion

The callback's first return value is converted to the C return type:

- `d`: numeric conversion to `double`;
- `v`: ignored, C receives nothing (0 in the return register);
- `i`/`u`/`p`/`s`: integer/pointer bits via the same conversion as `ffi.call`
  arguments (`number`, `string` → `char*` data pointer, `pointer`, `buffer`,
  `file`/`lib` handle).

Multiple return values are ignored beyond the first.

## Errors at the C boundary

A Lu error raised inside a callback never unwinds through foreign C frames.
The callback trampoline installs its own protected frame, catches the error,
runs any pending `defer` cleanups pushed by the callback (down to the cleanup
mark at callback entry) - keeping the callback depth elevated so a cleanup
still cannot `coroutine.yield` across the C boundary - and prints

```
runtime error in ffi callback: <message>
```

to `stderr`. It then returns zero (or `0.0` for `d` returns). Return-value
conversion is performed inside the same protected frame, so an invalid return
value (for example returning `nil`/a string/table for a `d` callback) is
reported the same way and yields `0.0` rather than escaping through C;
errors raised by an error object's `__tostring` during message formatting are
also contained. Execution continues normally in the C caller and in Lu after
the foreign call returns. Errors raised by code outside the callback are
unaffected.

## Lifetime and GC safety

- Callback closures and everything they capture are kept alive by a GC root
  table (`lu_cb_pool`) for as long as the callback is registered. Call
  `ffi.free_callback(ptr)` when C no longer needs the pointer so the closure
  can be collected; forgetting to free a callback leaks its closure for the
  rest of the process (there are at most 1184 registered callbacks).
- Callback pointers are stable for the lifetime of the process (they point at
  static trampoline functions), so C may store them.
- Callbacks are per-process: all Lu threads/coroutines share the callback
  table.
- Callback registration is not synchronized across OS threads. Register and
  free callbacks from the main thread (or before spawning workers).

## Threading and coroutine restrictions

- The Lu runtime is single-threaded per OS thread and the GC stack scanner is
  configured for the thread that initialized the program. Invoke callbacks
  from the thread that runs Lu (the main thread); invoking a Lu callback from a
  foreign thread that Lu never initialized is not supported.
- `coroutine.yield` inside a callback (or anything called by it) raises
  `attempt to yield across a C-call boundary` instead of unwinding through C.
  Coroutines may be created/resumed inside a callback as long as they do not
  try to yield the calling coroutine across the C frame.
- Calling `ffi.callback` with a signature using Windows `__stdcall` on 32-bit
  x86 is not supported; x86-64 calling conventions are unified, and all
  supported targets (x86-64 Windows/Linux, ARM64) use the C ABI directly.

## Example: qsort comparator

```lua
local libc = ffi.load("msvcrt.dll") -- or "libc.so.6"
local qsort = ffi.sym(libc, "qsort")
local buf = ffi.alloc(8 * 3)
ffi.write_i64(buf, 30, 0)
ffi.write_i64(buf, 10, 8)
ffi.write_i64(buf, 20, 16)
local cmp = ffi.callback("ipp", function(a, b)
    local x = ffi.read_i64(a)
    local y = ffi.read_i64(b)
    if x < y then return -1 end
    if x > y then return 1 end
    return 0
end)
-- qsort(base, count, size, compar): signature "vpiii" exceeds the 4 mixed
-- argument limit, so call through a helper or use ffi.call_i when all
-- arguments are integers:
ffi.call_i(qsort, buf, 3, 8, cmp)
print(ffi.read_i64(buf, 0), ffi.read_i64(buf, 8), ffi.read_i64(buf, 16))
ffi.free_callback(cmp)
```

For Win32-style callbacks such as a window procedure with the x64 ABI,
`ffi.callback(function(hwnd, msg, wparam, lparam) ... end, "ipppp")` produces a
function pointer usable as `WNDPROC`/`WndProc`.

## Tests

`TestFFICallbackIntegration` in `round5_integration_test.go` compiles a small C
helper shared library with the host C compiler and exercises integer, double,
string and void callbacks, multiple callbacks per signature, error capture,
GC of captured state, `qsort`, and `ffi.free_callback`.
