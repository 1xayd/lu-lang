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
| function | `Clo*` | closures with mutable upvalues and recursion |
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
- Reading an unknown global yields `nil`.
- Declaring a duplicate local in the same block is a semantic error.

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
| `#` | string length or table array length |
| unary `-` | numeric negation |
| unary `~` | bitwise NOT |
| `+= -= *= /= //= %= ^= ..=` | compound assignment (`/=` and `^=` widen the target to float, `..=` to string) |

Numeric comparisons may mix int and float. String ordering and equality are
content-based. `nil == nil` is true. Shifts use Lua rules: negative counts
reverse direction and counts ≥ 64 produce 0. Dynamic bitwise operations on
`Any` values are boxed/unboxed safely. Ordering comparisons accept dynamic
`Any` operands against numbers or strings. Arithmetic and comparisons evaluate
operands and call arguments left-to-right, snapshotting each value before
later side effects.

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
```

- `break` and `continue` work in all loops of the same function (`break`/
  `continue` inside a nested function literal are rejected even when the
  literal appears inside a loop).
- Numeric `for` bounds/step are evaluated once, left-to-right. The internal
  counter is separate from the loop variable, so assigning the loop variable
  does not affect iteration; integer loops stop without wrapping at
  `math.maxinteger`/`math.mininteger`; a zero step raises
  `runtime error: for step is zero`.
- `pairs` skips nil holes in the array part and iterates live hash entries
  (`t.k = nil` deletes hash entries).
- `ipairs` iterates array indices `1..#t`.
- Both iterate a snapshot of the table expression, so reassigning the variable
  inside the loop does not change the iterated table.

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
- Assignment/return without a value returns `nil` implicitly. If any path can
  fall through, the function's return type is widened to include `nil`
  (boxed `Val`) and the implicit return yields `nil`.
- **Multiple return values are not implemented.** Only the first expression
  in `return a, b` and `local a, b = f()` is used.
- **Varargs:** `...` expands to the first extra argument (typed/boxed as
  inferred); additional extra arguments are evaluated but ignored:
  ```lua
  local function f(a, ...) return a + ... end
  print(f(10, 5)) -- 15.000000
  ```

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
- `pairs` iterates the array part first, then hash entries. Assigning `nil`
  to a hash key deletes that entry.
- Table keys use value equality for strings and numbers, identity for
  tables/functions/handles/pointers. `t[nil] = v` and NaN keys raise clean
  runtime errors (`table index is nil` / `table index is NaN`).
- `table.insert(t, pos, v)` and `table.remove(t, pos)` validate position
  bounds (see `STDLIB.md`).

## Comments and literals

- Single-line comments: `-- ...`
- Long comments: `--[[ ... ]]` and `--[=[ ... ]=]` (arbitrary `=` count);
  unterminated long comments are a lex error.
- Single or double quoted strings with escapes:
  `\n \t \r \a \b \f \v \0 \\ \" \' \xHH`, and backslash-newline
  continuation (LF, CRLF, or lone CR). Strings are raw byte strings: invalid
  UTF-8 bytes are preserved.
- Source may start with a UTF-8 BOM. Embedded NUL bytes are rejected as lex
  errors instead of truncating the file.
- Numbers: decimal integers (including `-9223372036854775808` as an integer),
  `0x` hex integers, floats with `.`/exponent. Overflowing float literals such
  as `1e999` become `+inf`. Malformed numeric literals (`12abc`, `1_000`,
  `0x1G`, `1.5.5`, incomplete exponents) are lex errors.
- Statement separators: newline or `;`. Newlines are treated as whitespace
  inside `(...)`, `[...]`, and `{...}`, after unary operators, before
  `then`/`do`, after `until`, around comma-separated names/parameters, and
  before `:`/`.` in a chained postfix expression.
- Table constructors accept both `,` and `;` as field separators.
- Only function/method calls are valid expression statements; parenthesized
  expressions like `(x) = 1` are not assignable.

## Known limitations

- No multiple returns / multiple assignment from calls (see above).
- No user-defined metatables or operator overloading.
- No modules/`require`/`import`; a program is a single source file.
- Standard library omissions: `table.unpack`, `select`, `string.gsub`,
  pattern matching, `pcall`/`xpcall`, coroutines, `goto`.
- Runtime type errors inside dynamic operations terminate the process with
  `runtime error: ...`; there is no exception handling.
- Native compilation is host-only and requires a host C compiler
  (`gcc`, `cc`, or `clang`).
- Memory safety is hardened for language operations (bounds/overflow checked
  string/table/IO/FFI handles, checked size arithmetic, no NULL dereferences
  on nil values), but unsafe host operations (`ffi.*`, `os.execute`,
  `os.remove`, `os.rename`) intentionally expose native functionality and
  must only be used with trusted input. See `GC_AND_RUNTIME.md`.
