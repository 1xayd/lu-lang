# Lu Language Reference

Lu is a Lua-inspired, ahead-of-time compiled language with whole-program type
inference. It is not a Lua implementation: variables have inferred static
types (with a boxed dynamic `Any` fallback), integers and floats are distinct,
and there is no metatable system.

## Values and types

| Type | C representation | Notes |
|---|---|---|
| integer | `int64_t` | literals without `.`/exponent, `0xFF` hex supported |
| float | `double` | literals with `.` or exponent; `/` and `^` always produce floats |
| boolean | `bool` | `true`, `false` |
| string | `Str*` | immutable byte string; `#s`, `s[i]` (1-based) |
| table | `Tbl*` | array part (`1..n`) + hash part; mixed keys allowed |
| function | `Clo*` | closures with mutable upvalues, recursion, varargs, multiple returns |
| struct | `Tbl*` | Lua-table-like instance with hidden prototype (see Structs) |
| buffer | `Buf*` | GC-managed byte buffer with typed accessors |
| thread/mutex/channel | runtime objects | OS threads with mutexes and channels |
| nil | tagged `Val` | absence of value; falsy along with `false` |
| dynamic | `Val` | used for table elements, `Any`-typed locals, FFI handles, etc. |

Truthiness follows Lua: only `nil` and `false` are falsy.

### Number formatting

`print` and `tostring` format all numbers with exactly six decimal places
(`30.000000`, `4.000000`). This is intentional for compatibility with the
original Lu test suite. Integers retain full 64-bit precision internally.

## Variables and scope

```lua
local x = 10
local a, b = 1, 2
x = 20
```

- `local` declares a new variable in the current block. Initializer
  expressions are evaluated in the enclosing scope before the new names enter
  scope (`local x = x + 1` reads the outer `x`).
- Uninitialized locals hold `nil` until assigned. Extra initializer expressions
  beyond the number of names are still evaluated for side effects.
- Reassignment must be type-compatible; numeric `int` → `float` promotion is
  automatic, other mismatches widen the variable to dynamic `Any`.
- Blocks (`do ... end`, `if`, loops) create lexical scopes.
- Assignment to an undeclared name creates a global. Globals are statically
  typed when their type can be inferred, otherwise dynamic.
- Reading an unknown global yields `nil`. Builtin namespace names (`math`,
  `string`, `table`, `os`, `io`, `ffi`, `thread`, `gc`, `buffer`, `debug`,
  `require`, etc.) are not reserved: a local or user global with the same name
  shadows the builtin namespace for reads and calls.
- Declaring a duplicate local in the same block is a semantic error. Compile
  diagnostics from the resolver include the source file and line
  (`<file>:<line>: type/semantic error: ...`), including the failing module in
  project builds.
- Keywords: `and break do else elseif end false for function goto if in local
  nil not or repeat return then true until while` are reserved. `struct` is a
  contextual declaration keyword: at statement start followed by an identifier
  and `{`/`do`/`(`, it declares a struct; elsewhere it remains usable as an
  identifier (e.g. `local struct = 1`, `function struct()`, parameters).
  Keyword tokens are accepted as field/method names after `.`/`:` and as
  table-constructor keys (`t.end`, `{ struct = 1 }`).

## Operators

Precedence (low to high): `or`, `and`, comparisons, `|`, `~`, `&`, `<< >>`,
`..`, `+ -`, `* / // %`, unary (`not # - ~`), `^`, postfix.

| Operator | Meaning |
|---|---|
| `+ - * /` | numeric arithmetic (`/` yields float) |
| `//` | floor division (int) / floored quotient (float) |
| `%` | Lua-style modulo (sign follows divisor) |
| `^` | exponentiation (float) |
| `& \| ~ << >>` | 64-bit bitwise operations (`>>` is logical shift) |
| `== ~= < <= > >=` | comparisons; numeric cross-type compares values; strings compare lexicographically |
| `..` | string concatenation (numbers/booleans/nil convert to strings) |
| `and or` | short-circuit, return operand values (Lua semantics) |
| `not` | boolean negation of truthiness |
| `#` | string length, table array length, or buffer byte length |
| unary `-` | numeric negation |
| unary `~` | bitwise NOT |
| `+= -= *= /= //= %= ^= ..=` | compound assignment (`/=` and `^=` widen the target to float, `..=` to string) |

Numeric comparisons may mix int and float. String ordering and equality are
content-based. `nil == nil` is true. Shifts use Lua rules: negative counts
reverse direction and counts ≥ 64 produce 0. Dynamic bitwise operations on
`Any` values are boxed/unboxed safely. Ordering comparisons accept dynamic
`Any` operands against numbers or strings. `and`/`or` preserve the selected
operand's runtime type and value (e.g. `1.5 and 2` is the integer `2`).
Arithmetic and comparisons evaluate operands and call arguments left-to-right,
snapshotting each value before later side effects; builtin arguments
(including `assert`'s message and `io.write`/`string.char` arguments) are
likewise evaluated eagerly left-to-right before validation or side effects.
Integer contexts (string indices, `string.sub`/`byte`/`char`/`rep`,
`table.insert`/`remove` positions, bitwise operators, `%d`/`%c` format
conversions) accept floats that are exactly integral (`65.0`, `#s / 2`);
non-integral floats raise `number has no integer representation`.

## Control flow

```lua
if cond then
    ...
elseif other then
    ...
else
    ...
end

while cond do ... end

repeat ... until cond

for i = start, limit [, step] do ... end   -- step may be negative
for i, v in ipairs(t) do ... end           -- 1..array length
for k, v in pairs(t) do ... end            -- array entries then hash entries

do ... end
break
continue
defer f(args...)   -- run f(args) on block/function exit (LIFO); args captured now
```

- `defer` schedules a callable/argument capture that runs when the enclosing
  block or function exits normally, on `return`/`break`/`continue`, when an
  error unwinds through `pcall`, and before an uncaught error exits. Arguments
  are evaluated at the `defer` statement. See `docs/COROUTINES_AND_DEFER.md`
  for full rules (method/builtin forms, errors inside defers, loop scoping).
- `break` and `continue` work in all loops of the same function (`break`/
  `continue` inside a nested function literal are rejected even when the
  literal appears inside a loop).
- Numeric `for` bounds/step are evaluated once, left-to-right. Bounds and step
  may be statically typed or dynamic (`Any`, e.g. `tonumber(...)`, table fields,
  or locals/globals widened later); dynamic bounds are checked at runtime.
  The internal counter is separate from the loop variable, so assigning the
  loop variable does not affect iteration; integer loops stop without wrapping
  at `math.maxinteger`/`math.mininteger`; a zero step raises
  `runtime error: for step is zero`. Statically non-numeric bounds (strings,
  booleans, tables) are rejected at compile time.
- `pairs` skips nil holes in the array part and iterates a snapshot of live
  hash entries (keys and values) captured at loop start; assigning `nil` to a
  hash key during traversal marks a tombstone (the probe table is not
  rebuilt/reordered), so the active traversal still visits its captured hash
  entries and never skips surviving keys. Additions/deletions affect later
  traversals. `ipairs` iterates array indices `1..#t`. Extra loop variables
  beyond the two key/value names receive `nil`.
- Both iterate a snapshot of the table expression, so reassigning the variable
  inside the loop does not change the iterated table. Only `pairs(t)` and
  `ipairs(t)` are supported iterator expressions; other iterators are rejected
  with a semantic error. Statically non-table arguments are rejected, and
  dynamic non-table values raise `runtime error: expected table`.

## Functions and closures

```lua
local add = function(a, b)
    return a + b
end

local function fact(n)          -- recursive local function
    if n <= 1 then return 1 end
    return n * fact(n - 1)
end

function global_fn(x) return x * 2 end   -- global function

local t = {}
function t.field(x) return x + 1 end
function t:method(x) return x + self.bias end  -- self inserted

print(t:method(5))
```

- All functions are first-class closures. Each closure evaluation creates a
  distinct closure identity (`make() == make()` is false), even for
  non-capturing function literals.
- Captured variables are mutable and shared between closures. Locals (and
  loop variables) declared inside a loop body get a fresh binding per
  iteration, so closures created in different iterations capture separate
  cells; outer captured variables remain shared.
- Captured parameters/locals can be reassigned after closure creation and all
  closures observing that variable see the update.
- Every function has a single inferred signature. Passing a function where a
  different signature is expected makes the call dynamic. Unconstrained
  parameters default to dynamic `Any`; missing arguments are `nil` for
  dynamic/boxed parameters and a clean runtime error for statically typed
  parameters.
- Functions whose bodies fall through or end with a bare `return` / `return`
  without values are **zero-return** functions: in a single-value expression
  they evaluate to `nil`, while in expansion positions (last call argument,
  return list, `select("#", ...)`, `table.pack(...)`, table constructor) they
  contribute zero values. `return nil` is an explicit one-value return. If
  only some paths return values, the function can return zero values on the
  falling-through paths (`CanReturnZero`) and those paths expand to zero
  values.
- **Multiple return values** follow Lua rules:
  ```lua
  local function minmax(a, b)
      if a < b then return a, b end
      return b, a
  end
  local lo, hi = minmax(7, 3)     -- 3, 7
  print(minmax(9, 2))             -- expands both values
  local t = {1, minmax(9, 2)}     -- {1, 2, 9}
  local function forward(...) return ... end
  print(forward("a", "b"))        -- a, b
  print(select("#", 1, 2, 3))     -- 3
  print(select(2, "a", "b", "c")) -- b, c
  print(table.unpack({10, 20}))   -- 10, 20
  print(pcall(function() return 1, 2 end)) -- true, 1, 2
  ```
  - In a return list, assignment/local list, call argument list or table
    constructor, only the **last** expression expands; other expressions yield
    one value. Parentheses suppress expansion: `(f())` yields only the first
    value.
  - `return f()` and `return ...` propagate all values (up to 64 values per
    call; exceeding that raises `runtime error: too many return values (limit
    64)`). `local a, b = f()` fills missing values with `nil`. Arguments beyond
    64 (fixed or expanded) raise `runtime error: too many arguments (limit
    64)`.
  - Last-argument expansion applies to builtin calls as well as user calls:
    `math.max(table.unpack(t))`, `string.char(table.unpack(...))`,
    `io.write(f, table.unpack(...))`, `table.insert(t, ...)`, `ffi.call*` and
    others all receive every expanded value. Fixed-arity builtins evaluate
    extra expanded values for side effects, then ignore the extras.
  - `table.pack(...)` stores values in `1..n` plus the count field `n`;
    `table.unpack(t[, i[, j]])` expands `t[i..j]` (overflow-safe bounds, at
    most 64 values).
  - `pcall(f, ...)` and `xpcall(f, msgh, ...)` are protected calls. On success
    they return `true` followed by all results of `f`; on failure `pcall`
    returns `false, err` while `xpcall` calls `msgh(err)` protected and returns
    `false, handler_result` (or `false, handler_error` if the handler raises).
    In a single-value context only the boolean status is kept. The status
    value counts toward the 64-value return limit, so at most 63 results can be
    forwarded on success. See `STDLIB.md` for catchable errors and threading
    semantics.
  - Functions that can return multiple or zero values use a dedicated `Ret`
    calling convention (small inline result plus heap spill for larger return
    lists); single-return non-zero functions keep the existing fast path.
    Multi-return recursion is capped at depth 4096 with a clean
    `runtime error: stack overflow` instead of exhausting the C stack.
- **Varargs:** `...` is a list of extra arguments. In single-value positions
  it yields the first extra argument (or `nil`); as the last expression in a
  return/assignment/argument/table list it expands all extra values.
  More than 64 varargs/expanded values raise
  `runtime error: too many return values (limit 64)` instead of truncating.
  `select("#", ...)` returns the count and `select(n, ...)` returns the values
  from index `n` (negative `n` counts from the end; `n == 0` or an
  out-of-range negative index raises `select index out of range`):
  ```lua
  local function f(a, ...) return a, select("#", ...), ... end
  print(f(10, 5, 6)) -- 10, 2, 5, 6
  ```

### Structs

```lua
struct Point { x = 0, y = 0 }

function Point:sum() return self.x + self.y end
function Point:move(dx, dy)
    self.x = self.x + dx
    self.y = self.y + dy
    return self
end

local p = Point.new(3, 4)   -- omitted fields use defaults (or nil without a default)
print(p.x, p.y, p:sum())    -- 3, 4, 7
p:move(1, 2)                -- mutation, method chaining
```

- A `struct` declaration desugars into a table constructor `Point` with a
  `Point.new(...)` constructor. Instances are ordinary Lu tables with a hidden
  prototype pointing at the struct table.
- Fields are stored on the instance; reading a missing field falls back to the
  prototype, including array indices whose own slot is `nil` (own nil array
  holes do not mask prototype array entries), so methods and shared constants
  defined on the struct are visible on every instance. Writing a field always
  writes to the instance; `rawget`/`pairs`/array builtins keep own-only
  semantics.
- `pairs(instance)` iterates only the instance's own fields. `rawget(t, k)`
  and `rawset(t, k, v)` bypass prototype lookup. Identity equality (`==`)
  compares table identity.
- Constructor parameters are positional in field declaration order. Field
  defaults are evaluated at construction time when the corresponding argument
  is `nil` (no default means the field is `nil`).
- Brace/paren struct field lists accept newline-separated fields without
  commas or semicolons (separators are optional); `do ... end` keeps normal
  statement separators. Duplicate field errors point at the duplicate field.
- Struct names follow normal scoping (`local`/module file/global). Inside a
  module, return the struct table explicitly if other modules need it.

## Modules and `require`

```lua
-- project/main.lu
local mathx = require("lib/mathx")     -- project/lib/mathx.lu
print(mathx.add(2, 3))
```

- A project is a folder containing `main.lu` and any module `.lu` files.
  `lucc run project`, `lucc compile project` and `lucc build project` all
  accept the folder or a path to `main.lu`.
- `require("name")` takes a string literal (parentheses around the literal,
  e.g. `require(("name"))` or `(require)("name")`, are accepted). Within the
  requiring file's directory, resolution tries:
  1. `name.lu` (or the exact `.lu` name),
  2. dotted names as nested paths (`"a.b"` → `a/b.lu`),
  3. `name/init.lu` for folder modules;
  then repeats the same three steps in the project root. On case-insensitive
  filesystems (Windows/macOS) module identity is case-insensitive, so
  `require("X")` and `require("x")` resolve to and cache the same module.
- Each module is a chunk: its top-level code runs once on first `require`,
  its return value is cached, and later `require` calls return the same value
  (a module that returns `nil` caches `true`). Circular requires raise
  `runtime error: circular require`.
- Modules can `require` other modules with paths relative to themselves or the
  project root; missing modules are compile-time errors when building/running.
- `lucc run` and `lucc compile` embed all modules into one executable.
  `lucc build` on a project with modules compiles each module into its own
  shared library (`.dll`/`.so`/`.dylib`) plus the main executable; `require`
  then loads and caches those libraries at runtime (they must sit next to the
  executable or in the current working directory). Module library names that
  sanitize to the same file (e.g. `a/b`, `a_b`, `a.b`, or case-only differences)
  get a deterministic hash suffix so colliding modules remain distinct.

## Debugging and line reporting

- `lucc run -debug file.lu` / `lucc compile -debug file.lu` emit line
  tracking. Runtime errors then print a `stack traceback:` with
  `at function (file:line)` frames, and `debug.traceback()` /
  `debug.getinfo(level)` work. Functions defined inside embedded modules
  report the module file (`lib/m.lu:line`) in tracebacks/trace and module
  breakpoints match; table/struct methods display qualified names such as
  `M.f` / `Point.sum`, embedded module chunks display `module <id>`, and debug
  frames are per-thread so worker threads can run `-debug`/`-trace` builds
  safely.
- `lucc run -trace file.lu` prints `[trace] file:line` for each executed
  statement line (implies debug info).
- `lucc debug file.lu -break file:line` starts an interactive line debugger:
  breakpoints pause execution before the statement on that line and accept
  `c` (continue), `n`/`s` (step to the next line), `b` (backtrace), `q`
  (quit). Breakpoint paths are normalized against the entry/project root or
  module IDs (full/relative/backslash/case-insensitive); line numbers must be
  digits and unmatched breakpoints print a warning. `debug` uses the current
  line-tracking runtime; modules embedded via `run` share the same
  trace/breakpoint state, while separately built module shared libraries keep
  their own runtime state.
- Generated code carries line updates only when debug info is enabled; normal
  builds keep their previous performance.

## Tables

```lua
local arr = {10, 20, 30, x = 4, ["key"] = "value"}
print(arr[1], arr.x, arr.key)

arr[4] = 40
arr.newfield = true
print(#arr) -- 4

local d = {}
d[string.lower("K")] = 1
```

- Positional constructor items are appended at indices `1,2,3,...`.
- Integer keys in `1..arrlen` use the array part.
- Positive integer keys up to 1024 positions beyond the current array length
  extend the array and leave `nil` holes; larger jumps go to the hash part.
- Array growth doubles capacity; GC-managed memory is used for arrays/hash
  entries.
- `pairs` iterates the array part first, then live hash entries captured in a
  snapshot at loop start. Assigning `nil` to a hash key deletes that entry
  using an index-stable tombstone (rebuilt or resized only on load/probe
  degradation), so deletion during `pairs` traversal does not skip surviving
  live entries or reorder the active traversal.
- Method calls `obj:name(...)` look up `name` as a table field first for known
  tables (own fields and prototype methods) and for dynamic receivers (own
  fields; prototype fields for table method names). Builtin table/string method
  sugar is used only when no such field exists. User fields named `sort`,
  `insert`, `remove`, `concat`, `clear`, `len`, `sub`, `find`, etc. therefore
  shadow the corresponding builtin methods. For compatibility, a dynamic table
  receiver without an own `len` field still uses table length for `:len()`
  (e.g. vector instances report their component count).
- Table keys use value equality for strings and numbers, identity for
  tables/functions/handles/pointers and runtime objects (buffers, threads,
  mutexes, channels); `==`/`~=`, table keys and `table.contains`/`index_of`
  use the same identity rules. `t[nil] = v` and NaN keys raise clean runtime
  errors (`table index is nil` / `table index is NaN`).
- `table.insert(t, pos, v)` and `table.remove(t, pos)` validate position
  bounds (see `STDLIB.md`).

## Comments and literals

- Single-line comments: `-- ...` (terminated by LF, CRLF, or lone CR).
- Long comments: `--[[ ... ]]` and `--[=[ ... ]=]` (arbitrary `=` count);
  unterminated long comments are a lex error. A newline inside a long comment
  is still visible as a statement separator, so `return --[[\n]] print(...)`
  is a bare `return`.
- Single or double quoted strings with escapes:
  `\n \t \r \a \b \f \v \0 \\ \" \' \xHH`, and backslash-newline
  continuation (LF, CRLF, or lone CR). Strings are raw byte strings: invalid
  UTF-8 bytes are preserved. Lone-CR line endings are newlines, and UTF-8
  Unicode letters are accepted in identifiers.
- Source may start with a UTF-8 BOM. Raw NUL bytes in strings, comments, or
  code are rejected as lex errors instead of truncating the file (`\0`/`\x00`
  escapes remain valid).
- Numbers: decimal integers (including `-9223372036854775808` as an integer),
  `0x` hex integers, floats with `.`/exponent. Overflowing float literals such
  as `1e999` become `+inf`. Malformed numeric literals (`12abc`, `1_000`,
  `0x1G`, `1.5.5`, incomplete exponents) are lex errors.
  `-9223372036854775808 ^ 2` follows `^` precedence (`-(2^2)`).
- Statement separators: newline or `;` are required between statements;
  adjacent statements on one line without `;` (`local x = 1 print(x)`) are
  parse errors. Newlines are skipped inside expression lists delimited by
  `(...)`, `[...]`, or `{...}` (call arguments, table constructors, index and
  parameter lists), after unary operators, before `then`/`do`, after `until`,
  around comma-separated names/parameters, and before `:`/`.` in a chained
  postfix expression even across blank lines. The lexer always emits newline
  tokens, so inside a nested function body a newline still ends a bare
  `return` and separates statements (`return\nprint(...)` returns `nil`
  without calling `print`). `local x` followed by a newline and `= 5` is not
  joined across lines; `;` is not accepted inside comma-separated
  argument/name lists.
- Table constructors accept both `,` and `;` as field separators.
- Only function/method calls are valid expression statements; parenthesized
  expressions like `(x) = 1` are not assignable. Parenthesized builtins and
  namespaces work (`(print)(1)`, `(math).pi`, `(math.max)(1, 5)`,
  `((string.char))(65, 66)`).
- Top-level `return` outside any function is a semantic error
  (`return outside function`).

## Known limitations

- No user-defined metatables or operator overloading beyond the struct
  prototype mechanism.
- `require` accepts string literal module names only (no dynamic path builder).
- Standard library gaps: coroutines, `goto` and FFI callbacks are not
  implemented. `string.match`/`gmatch`/`gsub` implement Lua-style patterns;
  `json`, gzip/zlib compression, sockets/HTTP, `random`, `date`, `log`, `fs`
  and the Lu-level `test`/`argparse` preludes are available (see
  [STDLIB.md](STDLIB.md)). Unicode normalization in `utf8.normalize` covers a
  documented subset (Latin-1, Latin Extended-A, accented Greek/Cyrillic);
  `utf8.upper`/`lower` cover ASCII, Latin-1, Latin Extended-A, Greek and
  Cyrillic. HTTPS/TLS and SDL3 are not built in; SDL3 is an optional FFI
  module (`lib/sdl3.lu`).
- At most 64 return values / arguments per call; exceeding this raises a clean
  runtime error (`too many return values (limit 64)` / `too many arguments
  (limit 64)`). Multi-return recursion is limited to depth 4096 with a clean
  `runtime error: stack overflow`.
- Protected calls `pcall`/`xpcall` catch normal runtime errors (`error`,
  `assert` failures, dynamic type errors, bounds/index errors and limit
  errors) and return a status plus result/error value. Uncaught errors still
  terminate the process with `runtime error: ...` (plus a stack traceback with
  `-debug`). Protected-call frames and error state are thread-local, so worker
  threads catch errors independently. Out-of-memory and allocator failures
  remain process-fatal. See `STDLIB.md` for details.
- Native compilation is host-only and requires a host C compiler
  (`gcc`, `cc`, or `clang`).
- Threads share GC-managed objects: automatic GC is paused while worker threads
  are active and resumes after joins; use mutexes/channels to synchronize shared
  mutable data. Modules built as separate shared libraries run with automatic
  GC disabled to keep cross-library pointers valid.
- Memory safety is hardened for language operations (bounds/overflow checked
  string/table/buffer/IO/FFI handles, checked size arithmetic, no NULL
  dereferences on nil values), but unsafe host operations (`ffi.*`,
  `os.execute`, `os.remove`, `os.rename`) intentionally expose native
  functionality and must only be used with trusted input. See
  `GC_AND_RUNTIME.md`.
