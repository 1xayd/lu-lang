# Lu Standard Library

Builtins are resolved at compile time. Unknown arguments cause runtime errors
when they reach dynamic helpers; statically invalid operations are rejected
during compilation/type inference.

## Core builtins

| Function | Notes |
|---|---|
| `print(...)` | prints arguments separated by tabs, then newline; numbers use six decimals |
| `type(v)` | `"number"`, `"string"`, `"boolean"`, `"nil"`, `"table"`, `"function"`, `"pointer"`, `"file"` |
| `tostring(v)` | converts to `Str*` (numbers fixed six decimals) |
| `tonumber(v)` | number passthrough; parses decimal or `0x` hex integers and decimal floats from the whole string (surrounding ASCII whitespace trimmed), returns `nil` on malformed input, overflow, `inf`/`nan`, or embedded NUL |
| `assert(cond [, msg])` | exits with `msg` (or `"assertion failed"`) when `cond` is falsy; returns its first argument on success |
| `error(msg)` | prints `runtime error: <msg>` to stderr and exits with status 1 |
| `rawlen(v)` | string/table length (like `#`) |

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
| `math.min(...)`, `math.max(...)` | numeric winner; result type joins argument types (dynamic values compare with `rt_lt`) |
| `math.pow(x, y)` | float |
| `math.fmod(x, y)` | float |
| `math.deg(x)`, `math.rad(x)` | float |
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
| `string.char(n, ...)` | one-byte string per argument (each in `0..255`, runtime error otherwise), concatenated |
| `string.find(haystack, needle)` | 1-based plain substring index, `-1` if absent, `1` for empty needle |
| `string.format(fmt, ...)` | safe C-style formatting: `%d %i %u %o %x %X %f %F %e %E %g %G %c %s %q %%` with flags `-+ #0` and bounded width/precision; invalid or unsupported conversions (including length modifiers) raise a runtime error |

Not implemented: pattern matching (`string.match`, `gmatch`, `gsub`).

## `table`

| Function / method | Result |
|---|---|
| `table.insert(t, v)` / `t:insert(v)` | append `v` at `#t + 1` |
| `table.insert(t, pos, v)` | insert at `pos` (`1..#t+1`; runtime error out of bounds), shifting elements right |
| `table.remove(t)` / `t:remove()` | remove and return last array element (`nil` if empty) |
| `table.remove(t, pos)` | remove and return element at `pos` (`1..#t+1`; `#t+1` returns `nil`; out of bounds is a runtime error) |
| `table.concat(t [, sep])` / `t:concat(sep)` | concatenate array elements using `tostring` (`nil` separator means empty) |
| `table.clear(t)` / `t:clear()` | clear array length and hash entries |
| `table.sort(t [, comp])` | in-place heapsort of the array part; default numeric/string order, optional comparator function `comp(a, b)` returning truthy when `a` should come before `b` |

Not implemented: `table.unpack` (multiple return values are not supported),
`select`.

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
| `os.sleep(seconds)` | sleeps (float seconds allowed) |
| `os.getcwd()` | current working directory string, or `nil` |
| `os.platform()` | `"windows"`, `"linux"`, `"macos"`, `"freebsd"`, or `"unix"` |
| `os.args()` | new table with `argv[1..#]` (index 1 is `argv[0]`, the executable path). Arguments only reach the program when running the compiled executable directly; `lucc run` does not forward extra arguments |

## `ffi` — DLL / shared library access

Uses `LoadLibraryA` / `GetProcAddress` / `FreeLibrary` on Windows and
`dlopen` / `dlsym` / `dlclose` on Unix. All FFI results are boxed dynamic
values (`pointer`, `nil`, `number`).

| Function | Notes |
|---|---|
| `ffi.load(path)` | loads library; returns pointer handle or `nil` |
| `ffi.sym(lib, name)` | resolves symbol; returns function/data pointer or `nil` |
| `ffi.close(lib)` | unloads library handle and clears the handle cell in place; later `ffi.sym` on it raises a clean runtime error |
| `ffi.call_i(fn, ...)` | calls function with up to 6 integer/pointer arguments; returns integer (pointer-returning APIs return their address bits as integer). String arguments are passed as `char*` to NUL-terminated bytes. Integer, float (truncated), boolean, string, pointer, and file arguments are accepted |
| `ffi.call_d(fn, ...)` | calls double function with up to 4 double arguments (numeric args converted with int→double) |

Examples:

```lua
local k = ffi.load("kernel32.dll")
local tick = ffi.sym(k, "GetTickCount64")
local t = ffi.call_i(tick)

local lstrlen = ffi.sym(k, "lstrlenA")
print(ffi.call_i(lstrlen, "hello")) -- 5.000000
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
- No structs, unions, variadic C functions, callbacks, or by-reference out
  parameters.
- `ffi.call_i` treats argument/return types as 64-bit integers; for 32-bit
  Windows APIs this is normally fine for `DWORD`/`BOOL`/handles, but not for
  `float`/`double` parameters or 128-bit returns.
- Symbol names must be the exported C names (e.g. `MessageBoxA`, not
  `MessageBoxW` on ANSI builds).
- No automatic marshalling of wide strings (`wchar_t*`).
