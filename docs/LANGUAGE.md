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

- `local` declares a new variable in the current block.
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
| `+= -= *= /= //= %= ^=` | compound assignment |

Numeric comparisons may mix int and float. String ordering and equality are
content-based. `nil == nil` is true.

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

- `break` and `continue` work in all loops.
- Numeric `for` bounds/step are evaluated once. Loop variables are scoped to
  the loop body.
- `pairs` skips nil holes in the array part and iterates live hash entries.
- `ipairs` iterates array indices `1..#t`.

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

- All functions are first-class closures.
- Captured variables are mutable and shared between closures.
- Every function has a single inferred signature. Passing a function where a
  different signature is expected makes the call dynamic.
- Assignment/return without a value returns `nil` implicitly.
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
- `pairs` iterates the array part first, then hash entries.
- Table keys use value equality for strings and numbers, identity for
  tables/functions.

## Comments and literals

- Single-line comments: `-- ...`
- Long comments: `--[[ ... ]]` and `--[=[ ... ]=]` (arbitrary `=` count)
- Single or double quoted strings with escapes:
  `\n \t \r \a \b \f \v \0 \\ \" \' \xHH`, and backslash-newline continuation.
- Numbers: decimal integers, `0x` hex integers, floats with `.`/exponent.
- Statement separators: newline or `;`; newlines are ignored inside table
  constructors and function call argument lists.

## Known limitations

- No multiple returns / multiple assignment from calls (see above).
- No user-defined metatables or operator overloading.
- No modules/`require`/`import`; a program is a single source file.
- Standard library omissions: `string.format`, `table.sort`, `string.gsub`,
  `pcall`/`xpcall`, coroutines, `goto`.
- Runtime type errors inside dynamic operations terminate the process with
  `runtime error: ...`; there is no exception handling.
- Native compilation is host-only and requires a host C compiler
  (`gcc`, `cc`, or `clang`).
- Memory safety is not guaranteed (nullable/internal pointers, unchecked
  allocation sizes, no stack-overflow guards); see `GC_AND_RUNTIME.md`.
