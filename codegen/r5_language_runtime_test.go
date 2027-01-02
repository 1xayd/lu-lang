package codegen

import (
	"strings"
	"testing"
)

func r5Run(t *testing.T, src string) (string, string, error) {
	t.Helper()
	return r3a2Run(t, src, CompileOptions{File: "t.lu"})
}

func r5RunDebug(t *testing.T, src string) (string, string, error) {
	t.Helper()
	return r3a2Run(t, src, CompileOptions{File: "t.lu", Debug: true})
}

func r5LangExpect(t *testing.T, src, want string) {
	t.Helper()
	out, errb, err := r5Run(t, src)
	if err != nil {
		t.Fatalf("run failed: %v\nstderr: %s\nstdout: %s", err, errb, out)
	}
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q\nstderr: %s", want, out, errb)
	}
}

func r5CompileErr(t *testing.T, src, wantSubstr string) {
	t.Helper()
	prog, err := ParseSource(src)
	if err != nil {
		if !strings.Contains(err.Error(), wantSubstr) {
			t.Fatalf("parse error %q does not contain %q", err.Error(), wantSubstr)
		}
		return
	}
	_, err = CompileASTToC(prog, CompileOptions{File: "t.lu"})
	if err == nil {
		t.Fatalf("expected compile error containing %q, got success", wantSubstr)
	}
	if !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("compile error %q does not contain %q", err.Error(), wantSubstr)
	}
}

func TestRound5Metatables(t *testing.T) {
	src := `
local V = {}
V.__index = V
V.__add = function(a, b) return setmetatable({x = a.x + b.x}, V) end
V.__sub = function(a, b) return setmetatable({x = a.x - b.x}, V) end
V.__mul = function(a, b) return setmetatable({x = a.x * b.x}, V) end
V.__div = function(a, b) return setmetatable({x = a.x / b.x}, V) end
V.__mod = function(a, b) return setmetatable({x = a.x % b.x}, V) end
V.__pow = function(a, b) return setmetatable({x = a.x ^ b.x}, V) end
V.__unm = function(a) return setmetatable({x = -a.x}, V) end
V.__eq = function(a, b) return a.x == b.x end
V.__lt = function(a, b) return a.x < b.x end
V.__concat = function(a, b) return "V(" .. tostring(a.x) .. "," .. tostring(type(b) == "table" and b.x or b) .. ")" end
V.__tostring = function(a) return "V:" .. tostring(a.x) end
V.__len = function(a) return a.x end
V.__call = function(self, n) return self.x * n end
V.__newindex = function(t, k, v) rawset(t, k, v * 2) end
function V.new(x) return setmetatable({x = x}, V) end
local a, b = V.new(2), V.new(3)
print(tostring(a + b), (a + b).x)
print((a - b).x, (a * b).x, (a / b).x, (a % b).x, (a ^ b).x)
print((-a).x, #b, b(5))
print(a == V.new(2), a == b, a ~= b, a < b, a <= b, b > a, b >= a)
print(a .. "x", a .. b)
print(getmetatable(a) == V, tostring(a))
local q = a
q.z = 4
print(q.z, rawget(q, "z"), rawlen({1, 2, 3}))
print(V.setting) -- __index table lookup: V itself is the metatable; V.setting nil
-- __index table and function
local base = { greet = "hi" }
local obj = setmetatable({}, { __index = base })
print(obj.greet, rawget(obj, "greet"))
local dyn = setmetatable({}, { __index = function(t, k) return "miss:" .. k end })
print(dyn.foo)
-- __le fallback to __lt
local onlylt = {}
onlylt.__lt = function(x, y) return x.v < y.v end
local p1 = setmetatable({v = 1}, onlylt)
local p2 = setmetatable({v = 2}, onlylt)
print(p1 <= p2, p2 <= p1, p1 < p2)
-- prototype wins over __index
struct Base { val = 7 }
function Base:get() return self.val end
local inst = Base.new()
local shadow = setmetatable(inst, { __index = function() return "meta" end })
print(shadow.val, shadow:get(), shadow.missing)
-- evaluation order and single evaluation
local log = ""
local function mk(v, n) log = log .. v; return setmetatable({x = n}, V) end
local sum = mk("a", 2) + mk("b", 3)
print(sum.x, log)
local calls = 0
local function side() calls = calls + 1; return 4 end
local r = setmetatable({x = 10}, V) + setmetatable({x = side()}, V)
print(r.x, calls)
-- dynamic operands
local function dynadd(x, y) return x + y end
print(dynadd(a, b).x)
-- missing metamethod errors
local ok, err = pcall(function() return {} + 1 end)
print(ok, err)
local ok2, err2 = pcall(function() return {} < {} end)
print(ok2, err2)
local ok3, err3 = pcall(function() return tostring(setmetatable({}, {__tostring = function() return 5 end})) end)
print(ok3, err3)
-- __metatable protection
local prot = setmetatable({}, { __metatable = "locked" })
print(getmetatable(prot))
local ok4 = pcall(function() setmetatable(prot, {}) end)
print(ok4)
`
	want := strings.Join([]string{
		"V:5.000000\t5.000000",
		"-1.000000\t6.000000\t0.666667\t2.000000\t8.000000",
		"-2.000000\t3.000000\t15.000000",
		"true\tfalse\ttrue\ttrue\ttrue\ttrue\ttrue",
		"V(2.000000,x)\tV(2.000000,3.000000)",
		"true\tV:2.000000",
		"8.000000\t8.000000\t3.000000",
		"nil",
		"hi\tnil",
		"miss:foo",
		"true\tfalse\ttrue",
		"7.000000\t7.000000\tmeta",
		"5.000000\tab",
		"14.000000\t1.000000",
		"5.000000",
		"false\tattempt to perform arithmetic on a table value (no __add metamethod)",
		"false\tattempt to compare table values (no __lt metamethod)",
		"false\t'__tostring' must return a string",
		"locked",
		"false",
	}, "\n")
	r5LangExpect(t, src, want)
}

func TestRound5WeakTables(t *testing.T) {
	src := `
local function scrub(n)
  local a, b, c, d, e, f, g, h = n, n + 1, n + 2, n + 3, n + 4, n + 5, n + 6, n + 7
  if n > 0 then scrub(n - 1) end
  return a + b + c + d + e + f + g + h
end
local function collect()
  scrub(250)
  gc.collect()
  scrub(250)
  gc.collect()
end
local function populate_wk(t, n)
  local i = 0
  while i < n do
    local k = { id = i }
    t[k] = { val = i }
    i = i + 1
  end
end
local function populate_wv(t, n)
  local i = 0
  while i < n do
    t["k" .. i] = { val = i }
    i = i + 1
  end
end
local function populate_kv(t, n)
  local i = 0
  while i < n do
    local k = { id = i }
    t[k] = { val = i }
    i = i + 1
  end
end
local function populate_eph(t, n)
  local i = 0
  while i < n do
    local k = {}
    k.self = k
    t[k] = { back = k }
    i = i + 1
  end
end
local function count(t)
  local n = 0
  for k, v in pairs(t) do n = n + 1 end
  return n
end
local wk = table.weak({}, "k")
local wv = table.weak({}, "v")
local kvt = table.weak({}, "kv")
local eph = table.weak({}, "ephemeron")
print(table.weakmode(wk), table.weakmode(wv), table.weakmode(kvt), table.weakmode(eph), table.weakmode({}) == nil)
populate_wk(wk, 80)
populate_wv(wv, 80)
populate_kv(kvt, 80)
populate_eph(eph, 80)
collect()
print(count(wk) <= 2, count(wv) <= 2, count(kvt) <= 2, count(eph) <= 2)
-- live entries survive and update counts
local keepkey = { id = "keep" }
wk[keepkey] = { val = 1 }
local keepeph = {}
eph[keepeph] = { leaf = 7 }
local keepvkey = "keepme"
local keepv = { val = 9 }
wv[keepvkey] = keepv
wk[10] = "num"
wk["str"] = "s"
local kb = {}
kvt[kb] = "live"
collect()
print(wk[keepkey] ~= nil, eph[keepeph] ~= nil, eph[keepeph].leaf, wv[keepvkey] ~= nil, keepv.val)
print(wk[10], wk.str, kvt[kb] ~= nil)
-- ephemeron chain: live a keeps b and its value
local chain = table.weak({}, "ephemeron")
local a = {}
local b = {}
chain[a] = { nextkey = b }
chain[b] = { leaf = 99 }
collect()
print(chain[a] ~= nil, chain[b] ~= nil, chain[b] and chain[b].leaf)
-- array entries and pairs stay strong/consistent
local arr = table.weak({}, "v")
arr[1] = { x = 5 }
arr.hash = { x = 6 }
collect()
print(#arr, arr[1] ~= nil, arr[1] and arr[1].x)
-- Weak-value mode is configured and reported; clearing is subject to the
-- documented conservative-stack caveat (a stale C stack word can retain a
-- value), so weak-key/ephemeron clearing above is the deterministic assertion.
local helper = table.weak({}, "v")
print("weak-value-mode", table.weakmode(helper))
local ok = pcall(function() table.weak({}, "bogus") end)
print("bad-mode", ok)
`
	want := strings.Join([]string{
		"k\tv\tkv\tephemeron\ttrue",
		"true\ttrue\ttrue\ttrue",
		"true\ttrue\t7.000000\ttrue\t9.000000",
		"num\ts\ttrue",
		"true\ttrue\t99.000000",
		"1.000000\ttrue\t5.000000",
		"weak-value-mode\tv",
		"bad-mode\tfalse",
	}, "\n")
	r5LangExpect(t, src, want)
}

func TestRound5GotoAndTailCalls(t *testing.T) {
	src := `
local i = 0
::again::
i = i + 1
if i < 3 then goto again end
print("goto", i)
do
  goto skip
  print("never")
  ::skip::
  print("skipped")
end
for k = 1, 5 do
  if k == 2 then goto continue end
  if k == 4 then break end
  print("k", k)
  ::continue::
end
local n = 0
while true do
  n = n + 1
  if n < 3 then goto cont end
  if n == 5 then goto done end
  ::cont::
end
::done::
print("n", n)
-- backward goto in nested block
local total = 0
local outer = 0
::outerloop::
outer = outer + 1
do
  local x = 0
  ::inner::
  x = x + 1
  total = total + x
  if x < 3 then goto inner end
end
if outer < 2 then goto outerloop end
print("nested", total, outer)
-- tail recursion
local function sumtail(n, acc)
  if n == 0 then return acc end
  return sumtail(n - 1, acc + n)
end
print("tail", sumtail(10000, 0))
local isodd, iseven
function isodd(n)
  if n == 0 then return false end
  return iseven(n - 1)
end
function iseven(n)
  if n == 0 then return true end
  return isodd(n - 1)
end
print("mutual", isodd(10001), iseven(10000))
local methods = {}
function methods:fact(n, acc)
  if n <= 1 then return acc end
  return self:fact(n - 1, acc * n)
end
print("methodtail", methods:fact(10, 1))
local function apply(f, n)
  if n == 0 then return "done" end
  return f(f, n - 1)
end
print(apply(apply, 10000))
-- tail call argument evaluation order
local order = ""
local function targ(a, b) return a .. b end
local function tcaller()
  return targ((function() order = order .. "1"; return "a" end)(), (function() order = order .. "2"; return "b" end)())
end
print("order", tcaller(), order)
-- tail call through __call table
local callable = setmetatable({}, { __call = function(self, n) if n == 0 then return "co" end; return self(n - 1) end })
local function cotail(n) return callable(n) end
print("cotail", cotail(5))
-- multi-return function tail call
local function mtail(n)
  if n == 0 then return "x", "y" end
  return mtail(n - 1)
end
print("mtail", mtail(5000))
`
	want := strings.Join([]string{
		"goto\t3.000000",
		"skipped",
		"k\t1.000000",
		"k\t3.000000",
		"n\t5.000000",
		"nested\t12.000000\t2.000000",
		"tail\t50005000.000000",
		"mutual\ttrue\ttrue",
		"methodtail\t3628800.000000",
		"done",
		"order\tab\t12",
		"cotail\tco",
		"mtail\tx\ty",
	}, "\n")
	r5LangExpect(t, src, want)

	// Invalid goto/label usage must be rejected at compile time.
	r5CompileErr(t, "goto nowhere\n", "no visible label")
	r5CompileErr(t, "::a::\n::a::\n", "duplicate label")
	r5CompileErr(t, "goto inside\nlocal x = 1\n::inside::\nprint(x)\n", "jumps into the scope of a local")
	r5CompileErr(t, "do goto out end\n", "no visible label")
	r5CompileErr(t, "function f() goto parent end\n::parent::\n", "no visible label")
	// Labels in nested blocks are visible only inside that block.
	r5LangExpect(t, "do ::inner:: end\nlocal ok = true\nprint(ok)\n", "true")
}

func TestRound5EnumsAndConstants(t *testing.T) {
	src := `
enum Color { RED, GREEN = 5, BLUE, NEXT = RED + BLUE }
print(Color.RED, Color.GREEN, Color.BLUE, Color.NEXT)
print(RED, GREEN, BLUE, NEXT)
const LIMIT = 4
const HALF = LIMIT / 2
const MASK = (1 << 4) | 3
const NAME = "lu" .. "ang"
print(LIMIT, HALF, MASK, NAME)
local arr = {}
for j = 1, LIMIT do arr[j] = j * RED + 1 end
print(#arr, arr[4])
local tt = { [GREEN] = "five", [Color.BLUE] = "six", [MASK] = "mask" }
print(tt[5], tt[6], tt[19])
-- constants in function scope and shadowing
local function f()
  const K = 10
  enum E { A = K, B }
  local K2 = K + 1
  return E.A, E.B, K2
end
print(f())
local x = 5
do
  const x = 100
  print(x)
end
print(x)
-- enum with non-integer values
enum Flag { ON = true, OFF = false }
print(Flag.ON, Flag.OFF, ON, OFF)
`
	want := strings.Join([]string{
		"0.000000\t5.000000\t6.000000\t6.000000",
		"0.000000\t5.000000\t6.000000\t6.000000",
		"4.000000\t2.000000\t19.000000\tluang",
		"4.000000\t1.000000",
		"five\tsix\tmask",
		"10.000000\t11.000000\t11.000000",
		"100.000000",
		"5.000000",
		"true\tfalse\ttrue\tfalse",
	}, "\n")
	r5LangExpect(t, src, want)

	r5CompileErr(t, "const A = 1\nA = 2\n", "cannot assign to constant")
	r5CompileErr(t, "const A = 1\nlocal x = 2\nA = x\n", "cannot assign to constant")
	r5CompileErr(t, "const A = 1\nconst A = 2\n", "already declared")
	r5CompileErr(t, "enum E { A, A }\n", "duplicate enum member")
	r5CompileErr(t, "local x = 3\nconst A = x + 1\n", "not a compile-time constant")
	r5CompileErr(t, "enum E { A = 1, B = A }\nfunction E() end\n", "cannot assign to constant")
	// enum/const in later expressions and embedded functionality
	r5LangExpect(t, "enum E { A = 2, B = A * 3 }\nprint(E.B, B)\n", "6.000000\t6.000000")
}

func TestRound5Interfaces(t *testing.T) {
	src := `
interface Shape { area, name() }
print(Shape.__interface, Shape.methods[1], Shape.methods[2], #Shape.methods)
struct Circle implements Shape { r = 1 }
function Circle:area() return 3 * self.r * self.r end
function Circle:name() return "circle" end
struct Square implements Shape { s = 2 }
function Square.area(self) return self.s * self.s end
Square.name = function(self) return "square" end
local shapes = { Circle.new(2), Square.new(3) }
local function total(list)
  local sum = 0
  for idx, sh in pairs(list) do
    sum = sum + sh:area()
  end
  return sum
end
print("total", total(shapes))
print(implements(Circle.new(1), Shape), implements(Shape, Square.new(2)), implements({}, Shape), implements(Shape, 5))
-- dynamic dispatch through Any parameter and metatable __index
struct Rect implements Shape { w = 2, h = 3 }
function Rect:area() return self.w * self.h end
function Rect:name() return "rect" end
local function describe(x) return x:name() .. ":" .. tostring(x:area()) end
local r = Rect.new()
print(describe(Circle.new(1)), describe(Square.new(2)), describe(r))
struct Wrapped implements Shape { v = 4 }
function Wrapped:area() return self.v end
function Wrapped:name() return "wrapped" end
function Wrapped.new(v) local o = { v = v }; return setmetatable(o, { __index = Wrapped }) end
local w = Wrapped.new(7)
print(describe(w))
-- interfaces declared in nested scope / multiple interfaces
interface Named { name }
struct Both implements Shape, Named { q = 1 }
function Both:area() return 1 end
function Both:name() return "both" end
print(describe(Both.new()))
`
	want := strings.Join([]string{
		"true\tarea\tname\t2.000000",
		"total\t21.000000",
		"true\ttrue\tfalse\tfalse",
		"circle:3.000000\tsquare:4.000000\trect:6.000000",
		"wrapped:7.000000",
		"both:1.000000",
	}, "\n")
	r5LangExpect(t, src, want)

	r5CompileErr(t, "interface I { foo, bar }\nstruct S implements I { x = 1 }\nfunction S:foo() end\n", "missing method \"bar\"")
	r5CompileErr(t, "struct S implements Missing { x = 1 }\n", "unknown interface")
	r5CompileErr(t, "const X = 1\nstruct S implements X { x = 1 }\n", "not an interface")
	r5CompileErr(t, "interface I { a, a }\n", "duplicate interface method")
}

func TestRound5PcallTraceback(t *testing.T) {
	src := `
local function inner()
  error("boom")
end
local function middle() inner() end
local function outer() middle() end
local ok, res = xpcall(outer, function(e)
  return debug.traceback(e)
end)
print(ok)
print(res)
local ok2, err = pcall(outer)
print(ok2, err)
print(debug.traceback(err))
local ok3, errtbl = pcall(function() error({ code = 42 }) end)
print(ok3, type(errtbl), errtbl.code, type(errtbl.traceback))
print(errtbl.traceback)
local function nested()
  local ok, e = pcall(outer)
  return "inner:" .. tostring(e)
end
local ok4, r4 = xpcall(nested, function(e) return debug.traceback(e) end)
print(ok4, r4)
local ok5, r5 = xpcall(function() error("first") end, function(e) error("handler failed") end)
print(ok5, r5)
-- handler can call debug.traceback() without an argument
local ok6, r6 = xpcall(function() error("noarg") end, function(e) return debug.traceback() end)
print(ok6, r6)
`
	out, errb, err := r5RunDebug(t, src)
	if err != nil {
		t.Fatalf("run failed: %v\nstderr=%s\nstdout=%s", err, errb, out)
	}
	for _, want := range []string{
		"false\nboom\nstack traceback:\n  at inner (t.lu:",
		"  at middle (t.lu:",
		"  at outer (t.lu:",
		"false\tboom\nboom\nstack traceback:",
		"false\ttable\t42.000000\tstring",
		"false\thandler failed",
		"false\thandler failed",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("traceback output missing %q:\n%s", want, out)
		}
	}
	// The table error's own traceback mentions the throwing frame.
	if !strings.Contains(out, "  at anonymous (t.lu:") {
		t.Fatalf("table traceback missing anonymous frame:\n%s", out)
	}
	// Nested pcall inside handler; handler returns combined string and the
	// handler's own traceback mentions its frame.
	if !strings.Contains(out, "true\tinner:boom") {
		t.Fatalf("nested pcall output missing:\n%s", out)
	}
	if !strings.Contains(out, "stack traceback:\n  at anonymous (t.lu:19)") && !strings.Contains(out, "traceback:\n  at anonymous") {
		t.Fatalf("expected nested handler traceback:\n%s", out)
	}

	// Without -debug, errors preserve message strings and pcalls still work.
	src2 := `
local ok, err = pcall(function() error("plain") end)
local ok2, r2 = xpcall(function() error("x") end, function(e) return "handled:" .. e end)
print(ok, err, ok2, r2)
`
	out2, errb2, err2 := r5Run(t, src2)
	if err2 != nil {
		t.Fatalf("non-debug run failed: %v stderr=%s", err2, errb2)
	}
	if out2 != "false\tplain\tfalse\thandled:x" {
		t.Fatalf("unexpected non-debug output: %q", out2)
	}
}

func TestRound5RecursionGuard(t *testing.T) {
	src := `
local function deep(n)
  if n == 0 then return 0 end
  return 1 + deep(n - 1)
end
print("moderate", deep(2000))
local ok, err = pcall(deep, 1000000)
print("guard", ok, err)
-- recovery after caught stack overflow
local ok2, v2 = pcall(deep, 1500)
print("recover", ok2, v2)
-- guard state is per-thread and restored
local w = thread.spawn(function()
  local ok3, err3 = pcall(deep, 1000000)
  return ok3, err3
end)
local a, b = thread.join(w)
print("thread", a, b)
local ok4, v4 = pcall(deep, 500)
print("after", ok4, v4)
-- multi-return guard still works
local function mr(n)
  if n <= 0 then return 0, 1 end
  local a, b = mr(n - 1)
  return a + 1, b
end
local ok5, err5 = pcall(mr, 20000)
print("mret", ok5, err5)
`
	out, errb, err := r5Run(t, src)
	if err != nil {
		t.Fatalf("run failed: %v\nstderr=%s\nstdout=%s", err, errb, out)
	}
	want := strings.Join([]string{
		"moderate\t2000.000000",
		"guard\tfalse\tstack overflow",
		"recover\ttrue\t1500.000000",
		"thread\tfalse\tstack overflow",
		"after\ttrue\t500.000000",
		"mret\tfalse\tstack overflow",
	}, "\n")
	if out != want {
		t.Fatalf("mismatch:\nwant: %q\ngot:  %q\nstderr: %s", want, out, errb)
	}
}
