# Lu Standard Library

Builtins are resolved at compile time. Statically known wrong-type arguments
to both core and round-5 namespace builtins (for example `utf8.len(123)`,
`string.match("a", 1)`, `json.encode_pretty({1}, "x")`) are rejected during
type inference with a clean `type error: <builtin> argument N must be ...`
diagnostic instead of reaching the C compiler. Unknown/dynamic arguments cause
runtime errors when they reach dynamic helpers; statically invalid operations
are rejected during compilation/type inference. Call arguments follow Lua
expansion rules for every builtin: only the last argument expands if it yields
multiple values (e.g. `math.max(table.unpack(t))`, `string.char(...)`,
`io.write(f, ...)`, `table.insert(t, ...)`, `ffi.call*`); fixed-arity builtins
evaluate expanded extra values for side effects and ignore the extras. More
than 64 fixed or expanded arguments raise
`runtime error: too many arguments (limit 64)`.

## Core builtins

| Function | Notes |
|---|---|
| `print(...)` | prints arguments separated by tabs, then newline; numbers use six decimals |
| `type(v)` | `"number"`, `"string"`, `"boolean"`, `"nil"`, `"table"`, `"function"`, `"pointer"`, `"file"`, `"buffer"`, `"thread"`, `"mutex"`, `"channel"`, `"socket"`, `"watcher"` |
| `tostring(v)` | converts to `Str*` (numbers fixed six decimals) |
| `tonumber(v)` | number passthrough; parses decimal or `0x` hex integers and decimal floats from the whole string (surrounding ASCII whitespace trimmed), returns `nil` on malformed input, overflow, `inf`/`nan`, or embedded NUL |
| `assert(cond [, msg])` | raises `msg` (or `"assertion failed"`) when `cond` is falsy (catchable by `pcall`/`xpcall`); returns its first argument on success |
| `error(msg)` | raises `msg` (any value; preserved as-is for protected calls); uncaught, prints `runtime error: <msg>` to stderr (+ stack traceback with `-debug`) and exits with status 1 |
| `pcall(f, ...)` | protected call: returns `true, results...` on success, or `false, err` on failure (see Protected calls) |
| `xpcall(f, msgh, ...)` | protected call with message handler: like `pcall`, but on failure calls `msgh(err)` protected and returns `false, handler_result` (or `false, handler_error`) |
| `rawlen(v)` | string/table/buffer length (like `#`, ignoring `__len`) |
| `rawget(t, k)` | table lookup ignoring the prototype chain and `__index`; returns `nil` if absent |
| `rawset(t, k, v)` | writes an own table entry (never touches the prototype or `__newindex`); returns `nil` |
| `setmetatable(t, mt)` | attaches a metatable table (or `nil`) to `t` and returns `t`; errors if protected by `__metatable` |
| `getmetatable(t)` | returns the metatable of table `t` (or its `__metatable` field) or `nil` |
| `implements(value, iface)` | returns whether table `value` exposes every method listed by an interface table (argument order is interchangeable) |

`table.weak(t, mode)` / `table.weakmode(t)` configure and inspect weak tables
(`"k"`, `"v"`, `"kv"`, `"ephemeron"`); see `LANGUAGE.md` for semantics and the
conservative-GC caveat. `debug.traceback([msg])` returns the current traceback
(with `msg` prefixed), or the original error traceback when called inside an
`xpcall` handler or with the last caught error string.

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
- **Tracebacks:** when an error is thrown under a protected call, the runtime
  snapshots the originating stack traceback. `xpcall` handlers can call
  `debug.traceback()` / `debug.traceback(err)` to get that original trace;
  `pcall` callers can use `debug.traceback(err)` with the caught error string,
  and table error values gain a `traceback` field. Handler errors produce
  their own snapshot. Without `-debug` only the `stack traceback:` header is
  captured; module frames and line numbers appear with `-debug`.
- **Stack overflow:** single-return recursion overflow is caught as
  `false, "stack overflow"` and restores the depth counters for subsequent
  calls.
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
| `string.match(s, pat [, init])` | Lua-pattern match: all captures as multiple values (or the whole match when there are no captures); single-value contexts see the first value, `nil` when there is no match |
| `string.gmatch(s, pat [, init])` | returns a zero-argument iterator function; each call yields the next match (first capture when present, else whole match), `nil` when exhausted |
| `string.matches(s, pat [, init])` | array table of every non-overlapping match (first capture or whole match) |
| `string.gsub(s, pat, repl [, n])` | returns `new_string, count` (multi-return); `repl` is a string (`%0`..`%9`, `%%`), a table (lookup by first capture or match; `nil`/`false` keeps the original), or a function (called with captures or the whole match; `nil`/`false` keeps the original) |

Plain `string.find` remains a byte-substring search. The pattern engine
(see "Patterns" below) implements Lua patterns: character classes `. %a %c %d
%g %l %p %s %u %w %x %z`, sets `[...]`, `[^...]`, ranges, `* + - ?`, anchors
`^`/`$`, captures `(...)` and position captures `()`, back-references `%1`..`%9`,
balanced matches `%bxy` and frontier matches `%f[set]`. Malformed patterns and
invalid replacement escapes raise catchable runtime errors.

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
| `os.date(fmt [, epoch])` | `strftime` formatting in local time; prefix `fmt` with `!` for UTC, e.g. `os.date("!%Y-%m-%d", 0)` |
| `os.difftime(a, b)` | `a - b` as a float (seconds) |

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

# Round-5 standard library

The namespaces below are ordinary builtin namespaces: functions are resolved
at compile time, argument counts are checked statically, and the C runtime is
always embedded in generated programs (no extra libraries or link flags are
needed — networking dynamically loads `ws2_32.dll` on Windows and uses POSIX
sockets elsewhere). Byte-string builtins keep their original behavior; the
new Unicode-aware operations live in `utf8`.

## `utf8` — Unicode-aware strings

Lu strings remain byte strings (`#s`, `s[i]`, `string.sub`, `string.upper` and
friends are byte-oriented and unchanged). `utf8.*` adds code-point-oriented
operations. Invalid UTF-8 bytes are counted as one unit each by
`utf8.len`/`utf8.sub` (never an error); `utf8.valid` reports whether the whole
string is well-formed UTF-8 (overlong forms, surrogates and values above
U+10FFFF are rejected). `utf8.codepoint`/`utf8.char`/`utf8.normalize` raise
clean, catchable errors on invalid input.

| Function | Notes |
|---|---|
| `utf8.len(s)` | number of code points (invalid bytes count as one each) |
| `utf8.sub(s, i [, j])` | code-point substring `i..j` (1-based, negative indices count from the end, defaults `j = utf8.len(s)`) |
| `utf8.codepoint(s [, i])` | code point at code-point index `i` (default 1; negative allowed); errors on invalid UTF-8 or out-of-range index |
| `utf8.char(cp, ...)` | encodes integer code points (0..0x10FFFF, excluding surrogates) into a string; invalid code points error |
| `utf8.upper(s)`, `utf8.lower(s)` | Unicode-aware case mapping for ASCII, Latin-1 Supplement, Latin Extended-A, Greek and Cyrillic; other characters and invalid UTF-8 bytes pass through unchanged (`ß` has no uppercase expansion; `İ` lowercases to `i` + U+0307) |
| `utf8.valid(s)` | boolean: true when `s` is well-formed UTF-8 |
| `utf8.chars(s)` | array table of per-character substrings (usable with `ipairs`) |
| `utf8.codepoints(s)` | array table of code-point integers |
| `utf8.offset(s, n)` | 1-based byte offset of code point `n` (negative counts from the end); `0` when out of range |
| `utf8.reverse(s)` | reverses code points (not bytes) |
| `utf8.normalize(s [, form])` | Unicode normalization; `form` is `"NFC"` (default), `"NFD"`, `"NFKC"` or `"NFKD"`; invalid form or invalid UTF-8 errors |

Normalization is a **documented limited implementation** (not full Unicode
tables): canonical decomposition/composition covers Latin-1 Supplement, Latin
Extended-A, accented Greek and common accented Cyrillic letters, with canonical
ordering of the combining marks U+0300–U+036F (class 230 before/after U+0327,
U+0328 class 202). Composition follows canonical blocking rules: a combining
mark composes with the preceding starter only when no intervening mark has an
equal or higher combining class, so `a` + cedilla + acute normalizes to
`á` + cedilla. `NFKC`/`NFKD` additionally fold fullwidth ASCII
(U+FF01–U+FF5E), no-break/common spaces, U+2010–U+2015 hyphens, and the `ﬁ`/
`ﬂ` ligatures. Characters outside these ranges pass through unchanged.

```lua
print(utf8.len("aé中😀z"))            -- 5
print(utf8.sub("aé中😀z", 2, 4))      -- é中😀
print(utf8.upper("héllo ω"))          -- HÉLLO Ω
for i, ch in ipairs(utf8.chars("hé😀")) do print(i, ch) end
```

## Patterns — `string.match` / `gmatch` / `matches` / `gsub`

Lua-style patterns (a subset of PCRE, matching the Lua 5.3/5.4 pattern
language) are implemented in the runtime:

- **Classes:** `.` (any byte), `%a` letter, `%c` control, `%d` digit, `%g`
  printable non-space, `%l` lower, `%p` punctuation, `%s` space, `%u` upper,
  `%w` alphanumeric, `%x` hex digit, `%z` zero byte. Uppercase letters are the
  complements (`%D` = non-digit, `%S` = non-space, `%W` = non-alphanumeric,
  ...), both outside and inside `[...]` sets; `%` followed by a
  non-alphanumeric escapes that character (`%.`, `%%`, `%+`, ...).
- **Sets:** `[...]` with ranges (`[a-z]`), negation (`[^...]`), and classes
  inside sets (`[%d%s]`).
- **Quantifiers:** `*` (0+, greedy), `+` (1+, greedy), `-` (0+, lazy), `?`
  (optional).
- **Anchors:** leading `^` anchors at `init`; trailing `$` anchors at the end
  of the string. An anchor elsewhere is literal.
- **Captures:** `(...)` numbered left to right (up to 32), `()` position
  captures (1-based byte position as an integer), and back-references `%1`..`%9`.
- **Special:** `%bxy` balanced match (`%b()`), `%f[set]` frontier pattern.

Semantics:

| Call | Result |
|---|---|
| `string.match(s, pat [, init])` | all captures as multiple values (or the whole match if there are no captures); `nil` when no match. In a single-value context only the first value is visible; as the last argument of a call/`print` it expands. |
| `string.gmatch(s, pat [, init])` | a zero-argument iterator function; each call returns the first capture (or the whole match), or `nil` when exhausted. Empty matches advance by one byte. `^` is not an anchor in `gmatch`. |
| `string.matches(s, pat [, init])` | array table of all matches (convenient with `ipairs`). |
| `string.gsub(s, pat, repl [, n])` | returns `new_string, count` (always two values; expands in multi-value positions). At most `n` replacements (default all). |
| `string.find(h, n)` | unchanged: plain byte-substring search returning a 1-based index or `-1`. |

`gsub` replacement forms:

- **String:** `%0` is the whole match, `%1`..`%9` are captures, `%%` is a
  literal `%`; any other `%` usage raises an error.
- **Table:** looked up with the first capture (or the whole match when there
  are no captures). A `nil` or `false` value keeps the original match;
  strings and numbers are inserted converted to text (numbers use natural
  formatting, e.g. `5`, not `5.000000`); any other value raises
  `invalid replacement value (a ...)`.
- **Function:** called with the captures (or the whole match), up to all 32
  captures. Returning `nil` or `false` keeps the original match; returning a
  string or number inserts it; returning a boolean `true`, table or function
  raises `invalid replacement value (a ...)`.
- **Number:** a numeric replacement is formatted naturally (`5`, `1.5`).

The whole pattern is matched at each position; a leading `^` restricts the
attempt to the start position and `.` matches newline bytes (`\n` included).
`string.match`, `gmatch`, `matches` and `gsub` are also available as string
methods (`s:match(pat)`, `s:gsub(pat, repl)`, ...). Invalid patterns raise
catchable runtime errors such as `malformed pattern (ends with '%')`,
`malformed pattern (missing ']')`, `unfinished capture`,
`invalid capture index`, `malformed pattern (missing arguments to '%b')` and
`missing '[' after '%f' in pattern`.

## `json`

| Function | Notes |
|---|---|
| `json.encode(v)` | compact JSON text; accepts `nil` (`null`), booleans, integers, floats, strings, and tables. Non-finite floats, cyclic tables, functions and other unsupported values raise clean errors. |
| `json.encode_pretty(v [, indent])` | pretty-printed JSON; `indent` is the number of spaces per nesting level (default 2, clamped to 0..16; `0` emits line breaks without indentation) |
| `json.decode(s)` | parses JSON text into `nil`/boolean/integer-or-float/string/table; malformed input, trailing data, invalid escapes, lone surrogates and deeply nested input (>256) raise `json.decode: ... at position N` |

Encoding rules:

- Strings are escaped (`\" \\ \b \f \n \r \t`, other control bytes below
  0x20 as `\u00XX`); bytes ≥ 0x80 are emitted as-is (UTF-8 passthrough).
- Integers use plain decimal digits (`5`); floats use the shortest of
  `%.15g`/`%.17g` that round-trips and always contain `.` or an exponent
  (`2.0`), so float values decode back as floats. `NaN`/`Infinity` error.
- Tables with a non-empty array part and no hash entries encode as JSON
  arrays. Empty tables encode as `{}`. All other tables encode as objects:
  array indices become `"1".."N"` keys, hash keys must be strings (integer,
  float and boolean keys are converted to text), and keys are sorted
  lexicographically so output is deterministic. If two distinct table keys
  serialize to the same JSON key (for example integer `1` and string `"1"`),
  encoding raises `json.encode: duplicate object key` instead of emitting
  duplicate keys.
- Immutable value nesting is limited to 256 levels; cycles are detected and
  reported (`json.encode: cannot encode cyclic table`).

Decoding accepts standard JSON (`\uXXXX` including UTF-16 surrogate pairs,
`\/`, scientific notation, arbitrary whitespace) and returns integers for
integer literals that fit `int64` and floats otherwise.

## `compress` — gzip / zlib / raw DEFLATE

Implemented in C without external dependencies (RFC 1951 DEFLATE with
fixed-Huffman LZ77 compression and a stored-block fallback on incompressible
data, plus a full inflater for stored/fixed/dynamic blocks; RFC 1952 gzip and
RFC 1950 zlib framing with CRC32/Adler-32 verification). Output is standard
gzip/zlib data (interoperable with `gzip`, Python `gzip`/`zlib`, etc.).

| Function | Notes |
|---|---|
| `compress.gzip(data)` | gzip-compressed string; deterministic (MTIME = 0, OS = Unix) |
| `compress.gunzip(data)` | decompress gzip; errors: `compress.gunzip: invalid gzip magic`, `truncated gzip data`, `corrupt deflate stream`, `CRC32 mismatch`, `length mismatch`, ... |
| `compress.zlib(data)` | zlib-wrapped (RFC 1950) compressed string |
| `compress.unzlib(data)` | decompress zlib; verifies header check bits and Adler-32; errors `compress.unzlib: ...` |
| `compress.deflate(data)` / `compress.inflate(data)` | raw DEFLATE stream (no gzip/zlib wrapper) |
| `compress.crc32(data)` | CRC-32 (IEEE) as integer (e.g. `"123456789"` → `3421780262`) |
| `compress.adler32(data)` | Adler-32 as integer |

All errors are catchable with `pcall`. Compression ratio comes from LZ77
matches with fixed Huffman codes; it is modest compared to zlib's dynamic
Huffman/optimal parsing, and incompressible input is stored with a small
constant overhead.

## `net` — TCP/UDP sockets

Sockets are opaque handles (`type(s) == "socket"`). Operations are blocking
and raise catchable runtime errors on failure (e.g. `net: tcp_connect failed
(error 10061)`). On Windows Winsock is loaded dynamically from `ws2_32.dll` at
first use, so no extra link flags are required; if it cannot be loaded,
operations raise `net: Winsock initialization failed (ws2_32.dll unavailable)`.
On POSIX systems the standard BSD socket API is used. The GC does not close
sockets automatically — call `net.close(s)` (idempotent).

| Function | Notes |
|---|---|
| `net.tcp_listen(host, port [, backlog])` | creates a listening socket bound to `host` (empty or `""` = all interfaces, bound to the IPv4 wildcard `"0.0.0.0"` so IPv4 loopback clients connect; `"127.0.0.1"`, `"::1"`, names) and `port` (`0` picks an ephemeral port; port may be an integer or numeric string). Default backlog 16. `host` must be a string |
| `net.tcp_accept(listener)` | blocks until a connection arrives; returns a connected socket |
| `net.tcp_connect(host, port)` | connects to a TCP server (`host` must be a string; `""` means `"localhost"`); returns a connected socket |
| `net.send(sock, data)` | writes all bytes of `data` (non-strings are formatted like `log` values); returns bytes sent |
| `net.recv(sock [, maxlen])` | reads up to `maxlen` bytes (default 4096); returns `""` on orderly EOF, raises on timeout/errors (`net.recv: timeout`) |
| `net.recv_exact(sock, n)` | reads exactly `n` bytes; returns `nil` if EOF occurs early |
| `net.settimeout(sock, ms)` | sets receive/send timeouts in milliseconds (`0` = blocking); affects subsequent `recv`/`send` calls |
| `net.close(sock)` | closes the socket; subsequent calls on it raise `... socket is closed` |
| `net.address(sock)` | table `{host = "127.0.0.1", port = N}` for the local endpoint (works on listeners to learn the ephemeral port) |
| `net.peer(sock)` | table `{host, port}` for the remote endpoint |
| `net.resolve(host)` | first resolved IPv4 (else IPv6) address string, or `nil` |
| `net.udp_bind(host, port)` | binds a UDP socket and returns it (`host` must be a string; `""` binds the IPv4 wildcard `"0.0.0.0"`) |
| `net.udp_sendto(sock, host, port, data)` | sends one datagram; returns bytes sent (`host` must be a string) |
| `net.udp_recvfrom(sock [, maxlen])` | blocks for a datagram; returns `{data = "...", host = "...", port = N}` |
| `net.udp_connect(host, port)` | creates a connected UDP socket (`host` must be a string) |
| `net.udp_send(sock, data)` / `net.udp_recv(sock [, maxlen])` | send/receive on a connected UDP socket (same as `net.send`/`net.recv`) |

Servers typically run in a worker thread:

```lua
local srv = net.tcp_listen("127.0.0.1", 0)
local port = net.address(srv).port
local worker = thread.spawn(function()
  local c = net.tcp_accept(srv)
  local msg = net.recv(c, 1024)
  net.send(c, "echo:" .. msg)
  net.close(c)
end)
local c = net.tcp_connect("127.0.0.1", port)
net.send(c, "ping")
print(net.recv(c, 1024))   -- echo:ping
net.close(c)
thread.join(worker)
net.close(srv)
```

## `http` — minimal HTTP/1.1 client

Plain HTTP only (`http://`); HTTPS raises `http: https is not supported (no
TLS support)`. Requests are sent with `Connection: close` and the response is
read until the server closes the connection. Response bodies are handled for
both `Content-Length` and `Transfer-Encoding: chunked`; a truncated or
malformed chunked body raises `http: truncated chunked response body` /
`http: malformed chunked response body`. A URL with a query but no path is
sent in origin form (`GET /?x=1`), and IPv6 hosts are bracketed in the `Host`
header (`Host: [::1]:8080`). URLs containing ASCII control bytes or spaces,
methods that are not valid tokens, invalid header names/values (including raw
CR/LF), or malformed ports raise `http: ...` errors before any request is
sent. A connection reset while reading raises a catchable `http: connection
reset (error N)` error. Errors (bad URL, connection failure, timeout, reset)
are catchable runtime errors.

| Function | Result |
|---|---|
| `http.get(url [, timeout_ms])` | table `{status = <int>, body = <string>, headers = {<lowercase name> = value, ...}}` |
| `http.post(url, body [, content_type [, timeout_ms]])` | same result table; sends `Content-Type` (default `text/plain; charset=utf-8`) and `Content-Length` |
| `http.request(method, url [, body [, headers [, timeout_ms]]])` | generic request; `headers` is an optional table of extra request headers (string keys/values) |

Non-2xx responses are returned normally (status is not an error). Header names
in the result table are lowercase (`res.headers["content-type"]`); status
lines with 3-digit codes are required. The client is intentionally small: no
redirects, cookies, proxies, keep-alive, compression or TLS.

## `random`

Thread-local deterministic PRNG (xorshift64* seeded through SplitMix64).
`random.seed(n)` resets the calling thread's stream; identical seeds and call
sequences produce identical results on every platform. Each thread starts from
the same fixed default stream until it is seeded, so seed every worker thread
that needs an independent stream.

| Function | Notes |
|---|---|
| `random.seed(n)` | seed the thread's generator (integer or integral float) |
| `random.int(lo, hi)`, `random.range(lo, hi)` | uniform integer in `[lo, hi]` inclusive (unbiased rejection sampling); errors when `lo > hi` or the range spans all 2^64 values |
| `random.float()` / `random.float(hi)` / `random.float(lo, hi)` | float in `[0,1)` / `[0,hi)` / `[lo,hi)` |
| `random.bool()` | random boolean |
| `random.choice(t)` | uniform random element from the array part of table `t` (or from hash entries when the array part is empty); errors on empty tables |
| `random.shuffle(t)` | in-place Fisher-Yates shuffle of the array part; returns `t` |
| `random.bytes(n)` | string of `n` random bytes (`n >= 0`) |
| `random.next()` | raw 63-bit non-negative integer |

## `date` — dates, times, formatting

| Function | Notes |
|---|---|
| `date.now()` | current Unix time in seconds (integer) |
| `date.millis()` | wall-clock milliseconds since the Unix epoch (integer) |
| `date.format(fmt [, epoch])` | local-time `strftime` formatting of `epoch` (default now), up to 4095 result bytes |
| `date.utc(fmt [, epoch])` | same in UTC |
| `date.parts([epoch [, utc]])` | table `{year, month(1-12), day, hour, min, sec, wday(1=Sunday..7), yday(1-based), isdst, epoch}`; `utc` defaults to `false` |
| `date.from_parts(tbl [, utc])` | epoch seconds from a parts-like table (`year`, `month`, `day` required; `hour`, `min`, `sec` default 0; optional `isdst`); local time via `mktime`, or UTC via pure civil-date arithmetic. Fields are read as 64-bit integers and range-checked before use: `year` in `-9999..9999`, `month` 1..12, `day` valid for the month/leap year, `hour` 0..23, `min` 0..59, `sec` 0..60; out-of-range values raise `date.from_parts: ...` |
| `date.iso8601([epoch])` | UTC `"YYYY-MM-DDTHH:MM:SSZ"` (default now) |
| `date.parse(s)` | parses `"YYYY-MM-DD"` optionally followed by `T`/`t`/space and `"HH:MM"`, optional `":SS"`, optional fractional seconds, and optional `Z` or `±HH:MM`/`±HHMM` offset (no offset = UTC); returns epoch seconds. Calendar dates are validated against the month/leap year, offsets require hours `0..23` and minutes `0..59`, and a trailing `:` or stray characters raise `date.parse: ...` |

`os.date(fmt [, epoch])` is equivalent to `date.format` but a leading `!` in
`fmt` switches to UTC; `os.difftime(a, b)` returns `a - b` as a float.

## `log` — leveled logging

| Function | Notes |
|---|---|
| `log.set_level(level)` | `"debug"`, `"info"`, `"warn"`, `"error"`, `"off"` or integers 0..4; unknown values raise an error |
| `log.get_level()` | current level name (`"debug"`/`"info"`/`"warn"`/`"error"`/`"off"`) |
| `log.set_timestamp(on)` | enable/disable a leading UTC `YYYY-MM-DDTHH:MM:SSZ ` timestamp (default disabled for deterministic output) |
| `log.set_sink(path)` | append subsequent log lines to file `path` (opens in append mode); `nil` or `""` restores stderr |
| `log.close_sink()` | closes the file sink and restores stderr |
| `log.log(level, ...)` | emit at the given level if it passes the current threshold |
| `log.debug(...)`, `log.info(...)`, `log.warn(...)`, `log.error(...)` | emit at fixed levels; all are filtered by `set_level` and none of them throw |

Output format: `[LEVEL] arg1 arg2 ...\n` (plus timestamp prefix when enabled).
Arguments are converted with natural formatting: integers print without
decimals (`1`), floats use `%.15g`, strings are unquoted, `nil`/`true`/`false`
as-is, other values via `tostring`. The default sink is stderr and the default
level is `info`; lines are flushed immediately. `log.error` does **not** raise
an error.

## `fs` — filesystem helpers

Paths are ordinary strings; both `/` and `\` are accepted as separators on
Windows. Mutating helpers return booleans (`true` on success) unless noted;
query helpers raise clean errors when a required path is missing.

| Function | Notes |
|---|---|
| `fs.join(a, b, ...)` | joins path components with `/`, collapsing every run of `/`/`\` separators (including inside components) and skipping empty components (always concatenates; it does not discard earlier components for absolute later ones; UNC `//` prefixes are collapsed to `/`) |
| `fs.basename(p)` / `fs.dirname(p)` / `fs.ext(p)` | path parts; `ext` includes the dot (`.gz`), `""` when there is no extension (dotfiles like `.hidden` and whole components `.`/`..`/`...` have none), `dirname("a") == "."`. On Windows drive roots are handled: `basename("C:\") == ""`, `dirname("C:\") == "C:\"`, `dirname("C:\a") == "C:\"` |
| `fs.abspath(p)` | absolute path (`GetFullPathNameA` on Windows, `realpath`/cwd join on POSIX) |
| `fs.exists(p)`, `fs.is_file(p)`, `fs.is_dir(p)`, `fs.is_symlink(p)` | boolean queries (`is_symlink` uses `lstat`; symlinks to files report true for `is_file`) |
| `fs.size(p)` | size in bytes; errors if the path does not exist |
| `fs.mkdir(p)` | create a single directory; `false` if it already exists or creation fails |
| `fs.makedirs(p)` | create `p` and any missing parents; `true` if the directory exists afterward |
| `fs.remove(p)` | recursive remove of a file, symlink or directory tree; `false` if `p` does not exist or removal fails (symlinks are unlinked, never followed) |
| `fs.copy(src, dst)` | copies a file or recursively copies a directory tree; copying a file into an existing directory places it at `dst/basename(src)`; returns `false` without touching the source when `src` and `dst` resolve to the same file or directory (including hardlinks/symlinks) or when `dst` is inside the source directory tree; symlinks are recreated on POSIX and unsupported on Windows (`false`) |
| `fs.rename(src, dst)` | atomic replace-on-same-volume rename (`MoveFileExA(..., MOVEFILE_REPLACE_EXISTING)` on Windows, `rename` on POSIX) |
| `fs.atomic_write(path, data)` | writes to `path.lutmp.<rand>` in the same directory, flushes/closes, then atomically renames over `path`; returns boolean (non-string `data` is formatted like `log` values) |
| `fs.listdir(p)` | sorted array table of entry names; errors if `p` cannot be opened as a directory (including `""` and, on Windows, paths containing `*`/`?`) |
| `fs.walk(root)` | sorted array table of every entry below `root` as `/`-separated relative paths (files and directories, recursive; symlinked directories are listed but not descended into) |
| `fs.temp_file([prefix])` | creates a unique empty temporary file and returns its path (uses `GetTempFileNameA` on Windows, `$TMPDIR`/`/tmp` + `mkstemp` on POSIX) |
| `fs.temp_dir([prefix])` | creates a unique temporary directory and returns its path |
| `fs.symlink(target, link)` | creates a symlink at `link` pointing to `target` (POSIX `symlink(target, link)`, Windows `CreateSymbolicLinkA(link, target, flags)` with the directory flag when `target` is a directory; returns `false` if unavailable or privileges are missing) |
| `fs.watch(dir)` | returns a polling watcher handle (`type(w) == "watcher"`) holding a snapshot of the tree |
| `fs.watch_poll(w)` | rescans the tree and returns an array table of changes since the previous poll: `{path = <relative>, kind = "created"|"modified"|"deleted"}` sorted by path; updates the snapshot |
| `fs.watch_close(w)` | frees the watcher snapshot; later polls raise `fs.watch_poll: watcher is closed` |

The polling watcher compares size and mtime (nanosecond precision on POSIX,
100 ns FILETIME resolution on Windows) of every entry, so content changes that
preserve both size and timestamp are not reported. `fs.watch_poll` itself
blocks while scanning; combine it with `thread.sleep` in a loop.

## `test` — Lu-level test framework (prelude)

The `test` namespace is implemented in Lu as a prelude that is injected only
into programs mentioning `test` (like the vector/matrix prelude). Tests are
registered at top level and executed by `test.run()`; failures are caught with
`pcall`, reported, and do not stop the process. Output is deterministic:

```
PASS suite > adds
FAIL suite > subtracts
  "expected 2 to be 3"
test: 1 passed, 1 failed, 2 total
```

| Function | Notes |
|---|---|
| `test.describe(name, fn)` | groups tests registered by `fn` under `name` (nested names join with `" > "`); hooks registered anywhere in the block apply to every test in that block, even tests registered before the hook |
| `test.it(name, fn)`, `test.test(name, fn)` | register a test (hooks are resolved from the enclosing blocks when `test.run()` executes) |
| `test.before(fn)`, `test.after(fn)` | per-test hooks inside `describe` (run before/after each test in the block; after hooks run in reverse order even when the test fails); hook errors fail the test (`"..."` message) |
| `test.setup(fn)`, `test.teardown(fn)` | hooks run once before the first test / after the last test of `test.run()`. A setup failure skips tests, is reported as a `setup` failure and counted, and teardown hooks still run; teardown failures are reported as `teardown` failures and counted |
| `test.expect(v)` | returns an expectation object with methods: `to_be(x)`, `to_equal(x)`, `not_to_be(x)`, `to_be_truthy()`, `to_be_falsy()`, `to_be_nil()`, `to_contain(x)` (substring for strings, array value for tables), `to_be_close(x [, eps])` (default `eps = 1e-9`). Each returns the expectation for chaining and raises an assertion error on failure |
| `test.ok(cond [, msg])`, `test.eq(a, b [, msg])`, `test.neq(a, b [, msg])` | simple assertions; failures raise with the optional message plus formatted values |
| `test.raises(fn [, substr])` | asserts that `fn()` raises an error (and, when `substr` is given, that the formatted error contains it); returns the error value |
| `test.run()` | runs setup hooks, every registered test with its hooks, and teardown hooks; prints `PASS`/`FAIL` lines and the summary; returns `{passed, failed, total, failures}` where each failure is `{name, error}` |
| `test.reset()` | clears registered tests, hooks and prefixes |
| `test.benchmark(name, fn [, iterations])` | calls `fn(i)` for `i = 1..n` (default 1000), measures CPU time with `os.clock()`, prints `benchmark <name>: <n> iterations in <ms> ms (<ns>/op)` and returns `{name, iterations, seconds, ms, ns_per_op}` |

Values in assertion messages are formatted with `string.format("%q", v)` for
strings/numbers/booleans/nil and by type name otherwise (`1` prints as `1`,
`"a"` as `"a"`). Like all preludes, `test` is a global table: declare tests
before calling `test.run()`. Handlers are ordinary Lu closures, so they can
capture locals and state.

## `argparse` — argument parsing (prelude)

Also implemented as an injectable Lu prelude. `argparse.new(name,
description)` returns a parser object with prototype `argparse`; methods
return the parser for chaining.

| Method | Notes |
|---|---|
| `p:flag(short, long, help)` | boolean flag (e.g. `p:flag("-v", "--verbose", "verbose output")`; either name may be `nil`); result field is the long name (or short if no long) without leading dashes and with `-` replaced by `_`; absent flags are `false` |
| `p:option(short, long, default, help)` | value-taking option (`-o VALUE`, `--output VALUE`, `--output=VALUE`, attached short `-oVALUE`); result defaults to `default` (`nil` when omitted) |
| `p:positional(name, help [, required])` | positional argument consumed in declaration order (`required` defaults to `true`; optional positionals are `nil` when absent); field name derived like options |
| `p:parse([args])` | parses an array of argument strings (default: `os.args()` skipping `argv[0]`) and returns a result table; `--` ends option parsing; `-h`/`--help` raises an error containing the help text unless that alias is declared as a flag or option (declared aliases are parsed normally); `--flag=value` on a boolean flag raises an error; unknown options, missing values, missing required positionals and extra positionals raise errors whose message includes the usage line |
| `p:usage()` | `Usage: <name> [options] <input> [extra]` line (positional names in `<>` when required and `[]` when optional) |
| `p:help()` | full help text with description, an `Options:` section (always present, including the implicit `-h, --help`; the implicit entry is omitted for aliases the parser declared itself) and `Arguments:` |

`p:parse` errors are ordinary Lu errors, so CLI-style handling is
`local ok, err = pcall(function() return p:parse() end)` or by letting the
error terminate the program with the usage message on stderr. The parser is
strict: option values are always strings, flags are booleans, and unknown
tokens raise instead of being ignored.

## Optional SDL3 binding (`lib/sdl3.lu`)

`lib/sdl3.lu` is an optional Lu module (not built into the compiler or
runtime) that wraps a useful subset of SDL3 through `ffi.load`/`ffi.sym`/
`ffi.call`. SDL3 is **not** needed to build or test Lu; programs that never
`require("sdl3")` are unaffected. `require("sdl3")` searches the project root,
`<root>/lib`, `<exe-dir>/lib` and `LU_PATH` entries.

- If SDL3 is not installed, `require("sdl3")` raises:
  `sdl3: SDL3 library not found (install SDL3 or set SDL3_LIBRARY to the SDL3 shared library path); this module is optional and only needed for graphical programs`.
- If the library loads but a required symbol is missing, it raises
  `sdl3: required SDL3 symbol '<name>' was not found ...`.
- Library candidates: `SDL3_LIBRARY` env var, then `SDL3.dll`/`SDL3`
  (Windows), `libSDL3.dylib`/Homebrew paths (macOS), `libSDL3.so.0`/
  `libSDL3.so` (Linux).

API (handles are opaque integers, `0` means failure/NULL):

| Function | SDL3 call |
|---|---|
| `sdl3.init([flags])` / `sdl3.quit()` | `SDL_Init` (default `INIT_VIDEO + INIT_AUDIO`) / `SDL_Quit`; init raises with `SDL_GetError()` on failure |
| `sdl3.create_window(title, w, h [, flags])` / `sdl3.destroy_window(win)` | `SDL_CreateWindow` / `SDL_DestroyWindow` |
| `sdl3.create_renderer(win)` / `sdl3.destroy_renderer(ren)` | `SDL_CreateRenderer` / `SDL_DestroyRenderer` |
| `sdl3.set_draw_color(ren, r, g, b [, a])` | `SDL_SetRenderDrawColor` (alpha defaults to 255) |
| `sdl3.render_clear(ren)`, `sdl3.render_present(ren)` | `SDL_RenderClear`, `SDL_RenderPresent` |
| `sdl3.render_fill_rect(ren, x, y, w, h)` | builds an `SDL_FRect` (4 floats) in native memory and calls `SDL_RenderFillRect` |
| `sdl3.poll_event()`, `sdl3.poll_events()` | `SDL_PollEvent` into a preallocated 128-byte `SDL_Event`; returns `nil` or `{type=..., name="quit"|"key_down"|"key_up"|"other", scancode=..., key=..., down=...}` (event array for `poll_events`) |
| `sdl3.wait_event()` | `SDL_WaitEvent` (same event table shape) |
| `sdl3.key_down(scancode)` | `SDL_GetKeyboardState` polled without callbacks |
| `sdl3.mouse_state()` | `SDL_GetMouseState` → `{x, y, buttons}` (float coordinates) |
| `sdl3.audio_open([freq [, channels [, format]]])` | `SDL_OpenAudioDeviceStream(SDL_AUDIO_DEVICE_DEFAULT_PLAYBACK, &spec, NULL, NULL)` (defaults 44100 Hz, 2 channels, `AUDIO_S16LE`) |
| `sdl3.audio_resume(stream)`, `sdl3.audio_pause(stream)`, `sdl3.audio_close(stream)` | `SDL_ResumeAudioStreamDevice`, `SDL_PauseAudioStreamDevice`, `SDL_DestroyAudioStream` |
| `sdl3.audio_queue(stream, data)` | `SDL_PutAudioStreamData(stream, data, #data)` for a PCM byte string |
| `sdl3.delay(ms)`, `sdl3.ticks()`, `sdl3.get_error()` | `SDL_Delay`, `SDL_GetTicks`, `SDL_GetError` |
| constants | `INIT_*`, `WINDOW_*` (FULLSCREEN/HIDDEN/BORDERLESS/RESIZABLE), `EVENT_QUIT`/`EVENT_KEY_DOWN`/`EVENT_KEY_UP`, `AUDIO_U8`/`AUDIO_S16LE`/`AUDIO_S32LE`/`AUDIO_F32LE`, `sdl3.scancode.{A..Z,D0..D9,RETURN,ESCAPE,BACKSPACE,TAB,SPACE,LEFT,RIGHT,UP,DOWN}` |

Limitations: events are polled only (no FFI callbacks); `SDL_Event` parsing
reads the type at offset 0 and, for key events, best-effort `scancode` (offset
28) / `key` (offset 32) fields of SDL3's `SDL_KeyboardEvent` layout; only the
documented functions are bound; audio uses SDL3's stream API; there is no
window surface/vulkan/GPU binding. Tested only on the missing-library error
path in CI (SDL3 is not required to build or test Lu).
