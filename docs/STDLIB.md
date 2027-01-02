# Lu Standard Library

Builtins are resolved at compile time. Unknown arguments cause runtime errors
when they reach dynamic helpers; statically invalid operations are rejected
during compilation/type inference. Call arguments follow Lua expansion rules
for every builtin: only the last argument expands if it yields multiple
values (e.g. `math.max(table.unpack(t))`, `string.char(...)`, `io.write(f, ...)`,
`table.insert(t, ...)`, `ffi.call*`); fixed-arity builtins evaluate expanded
extra values for side effects and ignore the extras. More than 64 fixed or
expanded arguments raise `runtime error: too many arguments (limit 64)`.

## Core builtins

| Function | Notes |
|---|---|
| `print(...)` | prints arguments separated by tabs, then newline; numbers use six decimals |
| `type(v)` | `"number"`, `"string"`, `"boolean"`, `"nil"`, `"table"`, `"function"`, `"pointer"`, `"file"`, `"buffer"`, `"thread"`, `"mutex"`, `"channel"` |
| `tostring(v)` | converts to `Str*` (numbers fixed six decimals) |
| `tonumber(v)` | number passthrough; parses decimal or `0x` hex integers and decimal floats from the whole string (surrounding ASCII whitespace trimmed), returns `nil` on malformed input, overflow, `inf`/`nan`, or embedded NUL |
| `assert(cond [, msg])` | raises `msg` (or `"assertion failed"`) when `cond` is falsy (catchable by `pcall`/`xpcall`); returns its first argument on success |
| `error(msg)` | raises `msg` (any value; preserved as-is for protected calls); uncaught, prints `runtime error: <msg>` to stderr (+ stack traceback with `-debug`) and exits with status 1 |
| `pcall(f, ...)` | protected call: returns `true, results...` on success, or `false, err` on failure (see Protected calls) |
| `xpcall(f, msgh, ...)` | protected call with message handler: like `pcall`, but on failure calls `msgh(err)` protected and returns `false, handler_result` (or `false, handler_error`) |
| `rawlen(v)` | string/table/buffer length (like `#`) |
| `rawget(t, k)` | table lookup ignoring the prototype chain (struct methods); returns `nil` if absent |
| `rawset(t, k, v)` | writes an own table entry (never touches the prototype); returns `nil` |

### Protected calls

`pcall(f, ...)` and `xpcall(f, msgh, ...)` run a call under a protected-call
frame:

- **Return shapes:** on success `pcall` returns `true` followed by every value
  returned by `f`. On failure it returns `false` followed by the error value.
  `xpcall` has the same success shape; on failure it calls
  `msgh(err)` protected and returns `false` followed by the handler's result.
  If the handler itself raises an error, `xpcall` returns `false` followed by
  the handler's error value.
- **Expression context:** in a single-value context (e.g. `local ok = pcall(f)`)
  only the boolean status is visible; the status is the first result. In
  multi-value positions (assignment/return lists, `print(...)`,
  `select("#", ...)`, `table.pack(...)`, last call argument) all results
  expand. The status counts toward the 64-value return limit: a successful
  protected call may forward at most 63 values; exceeding the limit raises a
  clean `runtime error: too many return values (limit 64)`.
- **Evaluation:** `f`, `msgh` and any forwarded arguments are evaluated eagerly
  left-to-right before the protected call begins; the last argument expands
  into forwarded arguments like any other call. Argument errors raised while
  evaluating the arguments themselves are outside the protected call.
- **Catchable errors:** normal runtime errors are catchable: `error(v)` with
  any value (tables, numbers, `nil` and strings are preserved), `assert`
  failures, type errors in dynamic operations, bounds/index errors, limit
  errors (`too many return values`, `too many arguments`, `string too long`,
  etc.), and calls to non-function values (including a non-function `f` or
  `msgh`). The resolver does not statically reject non-function `f`/`msgh`;
  it only checks arity (`pcall` needs at least 1 argument, `xpcall` at least
  2).
- **Not catchable:** out-of-memory and other allocator failures remain
  process-fatal. Uncaught errors still terminate the process with
  `runtime error: ...` and exit status 1 (plus a stack traceback with
  `-debug`).
- **Threads and nesting:** protected-call frames and pending error state are
  thread-local, so nested calls and worker threads are independent. Helpers
  that hold resources (such as `thread.with`) release them on error so a
  caught failure leaves the mutex unlocked.
- **Shadowing:** `pcall` and `xpcall` are ordinary builtin names and can be
  shadowed by locals or globals like any other builtin.

## `math`

All accept int/float where numeric (int inputs may be promoted to float for
transcendental functions). `math.sqrt` etc. use libm.

| Function | Result |
|---|---|
| `math.abs(x)` | same numeric type as input (`math.abs(math.mininteger)` wraps to itself) |
| `math.floor(x)`, `math.ceil(x)`, `math.sign(x)`, `math.round(x)` | integer; `floor`/`ceil`/`round` raise a clean runtime error if the result has no int64 representation (non-finite or out of range) |
| `math.tointeger(x)` | integer value when `x` is an integral number representable as int64, otherwise `nil` |
| `math.type(x)` | `"integer"`, `"float"`, or `nil` for non-numbers |
| `math.ult(a, b)` | unsigned 64-bit comparison of integer arguments |
| `math.sqrt(x)`, `sin`, `cos`, `tan`, `asin`, `acos`, `atan`, `exp`, `log` | float |
| `math.min(...)`, `math.max(...)` | numeric winner; result type joins argument types; dynamic arguments must hold numbers (strings raise a runtime error) |
| `math.pow(x, y)` | float |
| `math.fmod(x, y)` | float |
| `math.deg(x)`, `math.rad(x)` | float |
| `math.atan2(y, x)`, `math.hypot(x, y)`, `math.lerp(a, b, t)`, `math.log2(x)`, `math.log10(x)`, `math.cbrt(x)` | float |
| `math.clamp(x, lo, hi)` | clamps `x` into `[lo, hi]` (integer result when all three are integers, otherwise float) |
| `math.isnan(x)`, `math.isinf(x)` | boolean predicates |
| `math.pi` | float constant `3.14159265358979323846` |
| `math.huge` | `INFINITY` |
| `math.maxinteger` / `math.mininteger` | `INT64_MAX` / `INT64_MIN` |

Not implemented: `math.random`, `math.randomseed`.

## `string`

Strings are byte strings; indices are 1-based, negative indices count from the
end for `sub`.

| Function / method | Result |
|---|---|
| `string.len(s)` / `s:len()` | integer byte length |
| `string.sub(s, i [, j])` / `s:sub(...)` | substring `i..j` (default `j = #s`) |
| `string.upper(s)`, `string.lower(s)` | byte-wise ASCII case conversion |
| `string.rep(s, n)` | repeat string `n` times |
| `string.reverse(s)` | reversed bytes |
| `string.byte(s [, i])` | byte value at `i` (default 1), `-1` if out of range |
| `string.char(n, ...)` | one-byte string per argument (each in `0..255`, runtime error otherwise; integral floats such as `65.0` accepted), concatenated |
| `string.find(haystack, needle)` | 1-based plain substring index, `-1` if absent, `1` for empty needle |
| `string.format(fmt, ...)` | safe C-style formatting: `%d %i %u %o %x %X %f %F %e %E %g %G %c %s %q %%` with flags `-+ #0` and bounded width/precision; integer conversions require integral values (`number has no integer representation` for fractional floats), `%c` requires `0..255` (`value out of range`), and invalid/unsupported conversions (including length modifiers) raise a runtime error. `%q` emits valid Lu literals: quoted strings with `\a \b \f \v \t \r \n \0` (or `\xHH` when needed) escapes, and bare `nil`/`true`/`false`/number forms for non-strings |
| `string.split(s, sep)` / `s:split(sep)` | split `s` on literal `sep`; returns an array table (an empty `sep` splits into single bytes; trailing empty pieces are kept) |
| `string.trim(s [, chars])` / `s:trim(...)` | trim leading/trailing whitespace when `chars` is omitted or `nil`; otherwise trim bytes in `chars` from both ends (an explicit empty `""` trims nothing) |
| `string.starts_with(s, p)` / `ends_with(s, p)` / `contains(s, p)` | boolean prefix/suffix/substring tests (also as methods) |
| `string.replace(s, old, new)` / `s:replace(...)` | replace all non-overlapping occurrences of literal `old` (empty `old` returns `s`) |
| `string.pad_left(s, width [, pad])` / `pad_right` | pad to `width` bytes with the first byte of `pad` (default space) |
| `string.hex(s)` / `string.unhex(s)` | lowercase hex encoding of bytes / decode hex string (returns `nil` on odd length or non-hex characters) |

Not implemented: pattern matching (`string.match`, `gmatch`, `gsub`).

## `table`

| Function / method | Result |
|---|---|
| `table.insert(t, v)` / `t:insert(v)` | append `v` at `#t + 1` (appending `nil` still extends the array length, like the positional form) |
| `table.insert(t, pos, v)` | insert at `pos` (`1..#t+1`; runtime error out of bounds), shifting elements right |
| `table.remove(t)` / `t:remove()` | remove and return last array element (`nil` if empty) |
| `table.remove(t, pos)` | remove and return element at `pos` (`1..#t+1`; `#t+1` returns `nil`; out of bounds is a runtime error) |
| `table.concat(t [, sep])` / `t:concat(sep)` | concatenate array elements using `tostring` (`nil` separator means empty) |
| `table.clear(t)` / `t:clear()` | clear array length and hash entries |
| `table.sort(t [, comp])` | in-place heapsort of the array part; default numeric/string order, optional comparator function `comp(a, b)` returning truthy when `a` should come before `b` |
| `table.unpack(t [, i [, j]])` | returns values `t[i..j]` as multiple return values (defaults `i=1`, `j=#t`, at most 64 values) |
| `table.pack(...)` | returns a new array table of all arguments with field `n` set to the argument count |
| `table.clone(t)` / `t:clone()` | shallow copy of own array/hash entries preserving array length, trailing/interior `nil` holes and compact bool arrays; the prototype is preserved |
| `table.contains(t, v)` | boolean, true when any own array/hash value equals `v` |
| `table.index_of(t, v)` | first 1-based array index whose value equals `v`, or `nil` |
| `table.reverse(t)` | reverses the array part in place; returns `nil` |
| `table.slice(t [, i [, j]])` | new array table with elements `i..j` (negative indices count from the end) |
| `table.keys(t)` / `table.values(t)` | new array tables of live own keys / values (array part then hash entries) |
| `table.map(t, fn)` / `table.filter(t, fn)` | `fn(value, index)` over the array part; `map` returns a table of transformed values, `filter` keeps truthy results |
| `table.reduce(t, fn [, init])` | folds the array part: `acc = fn(acc, value)` left-to-right, starting from `init` (default `nil`) |

`select(index, ...)` returns all arguments from `index` onward as multiple
values (`select("#", ...)` returns the count; negative indices count from the
end). Index `0` or a negative index outside the argument range raises
`runtime error: select index out of range`; a positive index beyond the end
returns zero values.

## `io`

File handles are tagged values (`type(f) == "file"`) stored in a GC-managed
handle cell. Closing clears the cell in place: a closed handle compares equal
to `nil` (and to itself), double-close returns `false`, and read/write/flush on
a closed handle raise a clean runtime error instead of using freed memory.
The GC does not close file handles automatically — call `io.close(f)`.

| Function | Notes |
|---|---|
| `io.open(path, mode)` | `fopen`; returns file handle or `nil` on failure. Modes follow C (`"r"`, `"w"`, `"a"`, `"rb"`, `"wb"`, `"r+"`, ...) |
| `io.close(f)` | returns `true` on success, clears the handle |
| `io.flush(f)` | `fflush`, returns boolean |
| `io.read(f, fmt)` | `"l"`/`"*l"` line (without newline, `nil` at EOF), `"a"`/`"*a"` all remaining bytes, integer N reads up to N bytes (`nil` if no bytes could be read); default is line |
| `io.write(f, ...)` | writes all values after `f` via `tostring`; returns boolean of last write |
| `io.readfile(path)` | reads whole file into a string, or `nil` on failure |
| `io.writefile(path, data)` | writes string/data to file, returns boolean |
| `io.appendfile(path, data)` | appends string/data to file, returns boolean |
| `io.exists(path)` | boolean, whether `path` can be opened for reading |
| `io.size(path)` | file size in bytes (integer), or `nil` on failure |

`io.write` requires an explicit file handle; it does not write to stdout
without one. Use `print` for stdout.

## `os`

| Function | Notes |
|---|---|
| `os.time()` | current Unix time in seconds (integer) |
| `os.clock()` | CPU time in seconds (`double`) |
| `os.exit([code])` | exits immediately (default 0) |
| `os.getenv(name)` | environment variable as string, or `nil` if unset |
| `os.execute(cmd)` | runs shell command via C `system`, returns integer status |
| `os.remove(path)` | boolean success |
| `os.rename(old, new)` | boolean success |
| `os.sleep(seconds)` | sleeps (float seconds allowed; non-finite values raise an error and huge finite values are safely clamped) |
| `os.getcwd()` | current working directory string, or `nil` on failure (statically typed dynamic `Any`) |
| `os.platform()` | `"windows"`, `"linux"`, `"macos"`, `"freebsd"`, or `"unix"` |
| `os.args()` | new table with `argv[1..#]` (index 1 is `argv[0]`, the executable path). Arguments only reach the program when running the compiled executable directly; `lucc run` does not forward extra arguments |
| `os.timestamp()` | Unix epoch time in milliseconds (integer) |
| `os.mkdir(path)` | creates a directory, returns boolean success |
| `os.listdir(path)` | array table of directory entry names (excluding `.`/`..`), or `nil` on failure |

## `buffer` — byte buffers

Buffers are GC-managed fixed-size byte arrays (`type(buf) == "buffer"`).
`#buf` and `buffer.len(buf)` return the byte length; `buf[i]` gets byte `i`
(0-based) and `buf[i] = v` sets it. Multi-byte accessors use explicit offsets
(0-based) and little-endian byte order; out-of-range access raises a clean
runtime error.

| Function | Notes |
|---|---|
| `buffer.new(size [, fill])` | new zeroed buffer (or filled with `fill & 0xff`) |
| `buffer.from_string(s)` | copy string bytes into a new buffer (`s` must be a string; static type error / runtime `expected string` otherwise) |
| `buffer.to_string(buf [, off [, len]])` | copy a byte range into a string |
| `buffer.len(buf)` | byte length |
| `buffer.slice(buf [, off [, len]])` | new buffer copy of a range |
| `buffer.fill(buf, value [, off [, len]])` | fill bytes with `value & 0xff` |
| `buffer.copy(dst, dstOff, src, srcOff, len)` | copy between buffers (`memmove` semantics) |
| `buffer.get_u8/i8/u16/i16/u32/i32/i64/u64(buf, off)` | integer reads (signed kinds sign-extend) |
| `buffer.get_f32/f64(buf, off)` | float reads |
| `buffer.set_u8/i8/u16/i16/u32/i32/i64/u64(buf, off, value)` | integer writes |
| `buffer.set_f32/f64(buf, off, value)` | float writes |

## `vec2`, `vec3`, `vec4`, `mat4`

These builtins are implemented by a small Lu prelude injected only into
programs that mention them. Vectors are tables with fields `x`,`y`,`z`,`w` and
numeric aliases `[1]..[4]`; matrices store 16 numbers in row-major order at
indices `1..16`. Because Lu has no user metatables, the named fields and
numeric aliases are independent copies initialized together: mutating `v.x`
does not update `v[1]` (or vice versa), and all vector methods (`length`,
`dot`, `unpack`, `tostring`, etc.) read the named fields. `vecN.from(v)` reads
named fields with array-index fallback.

- Vectors: `vecN.new(...)`, `zero()`, `one()`, `from(v)`, `add(a,b)`,
  `sub(a,b)`, `mul(a,b)`, `div(a,b)` (component-wise when `b` is a table,
  otherwise scalar), `scale(a,s)`, `neg(a)`, `dot(a,b)` (`vec3.cross(a,b)`),
  `len(a)`/`length(a)`, `normalize(a)`, `lerp(a,b,t)`, `dist(a,b)` (vec2/vec3),
  `unpack(a)` (multiple returns), `tostring(a)`.
- Matrices: `mat4.identity()`, `mat4.new(...)`, `translate(x,y,z)`,
  `scale(x,y,z)`, `rotate_x/y/z(angle)`, `mul(a,b)`/`multiply(a,b)`,
  `transpose(a)`, `transform_point(m, v|x,y,z)`, `transform_dir(m, v)`,
  `perspective(fov, aspect, near, far)`, `look_at(eye, target, up)`,
  `tostring(m)`.
- Every namespace function also works as a method: `v:add(w)`, `v:dot(w)`,
  `v:len()`, `v:sub(w)`, `m:transform_point(p)` (the receiver becomes the first
  argument). Prototype methods take precedence over builtin method names, so
  `v:len()` returns the Euclidean length (e.g. `vec3.new(1,2,3):len()` is
  `sqrt(14)`), not table array length.
- Rotation matrices use the standard right-handed column-vector convention
  consistent with `transform_point`, `look_at` and `perspective`
  (`rotate_x/y/z(angle)` rotate by the specified angle).

## `thread` — OS threads, mutexes, channels

| Function | Notes |
|---|---|
| `thread.spawn(fn, ...)` | starts `fn` with the given arguments in a new OS thread; returns a thread handle |
| `thread.join(t)` | waits for completion and returns all values returned by `fn` as multiple returns |
| `thread.detach(t)`, `thread.is_done(t)` | detach (fire-and-forget) / poll completion |
| `thread.yield()`, `thread.sleep(ms)`, `thread.id()`, `thread.count()` | scheduler hints, current thread id, active worker count (non-finite sleeps rejected, huge finite values clamped) |
| `thread.mutex()` | create a non-reentrant mutex object |
| `thread.lock(m)`, `thread.unlock(m)` | lock/unlock; locking the same mutex again from the same thread raises `runtime error: ... mutex is not reentrant` |
| `thread.with(m, fn, ...)` | run `fn(...)` while holding `m`, unlock even on success, return all values returned by `fn` |
| `thread.channel()` | create an unbounded FIFO channel; optional capacity arguments are rejected (compile/runtime error) |
| `thread.send(ch, v)`, `thread.recv(ch)`, `thread.try_recv(ch)` | enqueue, blocking dequeue (returns `nil` after close+drain), non-blocking dequeue (`nil` if empty); queued `nil` values are delivered in FIFO order and consumed slots are released for GC |
| `thread.close(ch)`, `thread.is_closed(ch)` | close (wakes waiters) / query closed state |

All runtime allocations are mutex-protected (including module/DLL runtime
copies when foreign threads call module functions). Automatic GC collection is
paused while any worker thread is active (`gc_active_threads > 0`) and resumes
after all threads finish and are joined/detached; shared mutable tables still
need user-level synchronization via mutexes/channels. Debug line frames are
per-thread, so `-debug`/`-trace` builds can run worker threads safely.

## `coroutine` - stackful coroutines / generators

See `docs/COROUTINES_AND_DEFER.md` for full semantics. Summary:

| Function | Notes |
|---|---|
| `coroutine.create(f)` | create a suspended coroutine running `f` (`type(co) == "thread"`) |
| `coroutine.resume(co, ...)` | returns `true, values...` on yield/completion, `false, err` on error or dead/running coroutine |
| `coroutine.yield(...)` | suspend the running coroutine; returns values passed to the next `resume` |
| `coroutine.status(co)` | `"suspended"`, `"running"`, `"normal"`, or `"dead"` |
| `coroutine.wrap(f)` | function-style coroutine; errors propagate to the caller |
| `coroutine.running()` | returns `currentCoroutine, isMain` |
| `coroutine.isyieldable()` | `true` inside a non-main coroutine outside C callbacks |

## `gc`

| Function | Notes |
|---|---|
| `gc.collect()` / `gc.step()` | run a full mark-sweep collection now (returns `false` in DLL-module mode or while threads are active) |
| `gc.count()` | live heap bytes |
| `gc.stats()` | table: `allocated`, `freed`, `collections`, `threshold`, `paused`, `threads` |
| `gc.pause()` / `gc.resume()` / `gc.is_paused()` | pause/resume automatic threshold-triggered collection (manual `gc.collect()` still works) |
| `gc.threshold([bytes])` | get/set the collection threshold (minimum 4096), returns the previous value |

## `debug`

| Function | Notes |
|---|---|
| `debug.traceback()` | current stack traceback string (populated when compiled with `-debug`) |
| `debug.getinfo([level])` | table with `name`, `file`, `line`, `level` for the stack frame at `level` (1 = current function), or `nil` |

## Modules and `require`

`require("name")` is a compile-time-resolved builtin that loads a module file
once and returns its cached value. See `LANGUAGE.md` for resolution rules and
`BUILDING.md` for project folder and shared-library build details.

## `ffi` — DLL / shared library access

Uses `LoadLibraryA` / `GetProcAddress` / `FreeLibrary` on Windows and
`dlopen` / `dlsym` / `dlclose` on Unix. All FFI results are boxed dynamic
values (`pointer`, `nil`, `number`).

| Function | Notes |
|---|---|
| `ffi.load(path)` | loads library; returns pointer handle or `nil` |
| `ffi.sym(lib, name)` | resolves symbol; returns function/data pointer or `nil` |
| `ffi.close(lib)` | unloads library handle and clears the handle cell in place; later `ffi.sym` on it raises a clean runtime error |
| `ffi.call_i(fn, ...)` | calls function with up to 8 integer/pointer arguments; returns integer (pointer-returning APIs return their address bits as integer). String arguments are passed as `char*` to NUL-terminated bytes. Integer, float (truncated), boolean, string, pointer, buffer, and file arguments are accepted |
| `ffi.call_d(fn, ...)` | calls double function with up to 6 double arguments (numeric args converted with int→double) |
| `ffi.call(fn, signature, ...)` | typed generic call. First signature character is the return type, remaining characters are argument types: `i`/`u` int64, `p` pointer (string/buffer/handle/pointer/integer accepted), `s` string pointer, `d` double, `v` void return. Supports up to 4 mixed arguments (31 integer + double combinations), or 8 integer/pointer arguments, or 6 double arguments. Returns integer/pointer/double/string or `nil` according to the return type |
| `ffi.ptr_add(ptr, offset)`, `ffi.ptr_diff(a, b)` | pointer arithmetic / byte difference (integer) |
| `ffi.alloc(size)`, `ffi.free(ptr)` | GC-allocated zeroed native memory (a `pointer` value); `free` is a no-op marker (memory is GC-managed) |
| `ffi.string(ptr [, len])` | copy a NUL-terminated C string (or up to `len` bytes, stopping at NUL) into a Lu string; `nil` for NULL |
| `ffi.errno()` | current C `errno` value as integer |
| `ffi.read_u8/i8/u16/i16/u32/i32/i64/f32/f64(ptr [, off])` | read a value from a native pointer + byte offset (little-endian) |
| `ffi.write_u8/i8/u16/i16/u32/i32/i64/f32/f64(ptr, value [, off])` | write a value through a native pointer + byte offset |
| `ffi.callback(fn, signature)` | create a native C function pointer that calls the Lu function `fn` (argument order `(signature, fn)` is also accepted). The signature uses `ffi.call` encoding (return type first). See `docs/FFI_CALLBACKS.md` |
| `ffi.free_callback(ptr)` | release a callback slot and drop the closure reference; returns `true` if the slot was active |

Examples:

```lua
local k = ffi.load("kernel32.dll")
local tick = ffi.sym(k, "GetTickCount64")
local t = ffi.call_i(tick)

local lstrlen = ffi.sym(k, "lstrlenA")
print(ffi.call_i(lstrlen, "hello")) -- 5.000000
print(ffi.call(lstrlen, "ip", "hello")) -- 5.000000
local mem = ffi.alloc(8)
ffi.write_i32(mem, 42, 0)
print(ffi.read_i32(mem, 0)) -- 42.000000
ffi.free(mem)
ffi.close(k)
```

```lua
-- Windows message box
local user32 = ffi.load("user32.dll")
local mb = ffi.sym(user32, "MessageBoxA")
ffi.call_i(mb, 0, "Hello from Lu", "Lu", 0)
ffi.close(user32)
```

Limits:
- No C struct/union declarations, variadic C functions, or by-reference out
  parameters; use `ffi.alloc`/`ffi.read_*`/`ffi.write_*` and explicit layouts
  for structs.
- No automatic marshalling of wide strings (`wchar_t*`).
- Passing `NULL` as a string pointer (use `ffi.call` with integer `0`/pointer)
  is recommended for optional C string outputs; Lu strings are always
  NUL-terminated but immutable.
- FFI callbacks: see `docs/FFI_CALLBACKS.md` for supported callback signatures
  (up to 8 integer/pointer args, 4 mixed args, or 6 double args; int/pointer/
  void/double/string returns), the 16-slot-per-signature limit, error capture
  at the C boundary, GC rooting and lifetime rules, `ffi.free_callback`, and
  thread/coroutine restrictions (no yielding across a callback).
- `ffi.call_i` treats argument/return types as 64-bit integers; for 32-bit
  Windows APIs this is normally fine for `DWORD`/`BOOL`/handles, but not for
  `float`/`double` parameters or 128-bit returns. Use `ffi.call` for mixed
  integer/double signatures (max 4 mixed arguments, or 8 integer / 6 double,
  and no variadic functions).
- Symbol names must be the exported C names (e.g. `MessageBoxA`, not
  `MessageBoxW` on ANSI builds).
- No automatic marshalling of wide strings (`wchar_t*`).
- Passing `NULL` as a string pointer (use `ffi.call` with integer `0`/pointer)
  is recommended for optional C string outputs; Lu strings are always
  NUL-terminated but immutable.
