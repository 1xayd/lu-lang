package codegen

import (
	"strings"
	"testing"
)

func r4LangRunOpts(t *testing.T, src string, opts CompileOptions) (string, string, error) {
	t.Helper()
	return r3a2Run(t, src, opts)
}

func r4LangExpectOpts(t *testing.T, src string, opts CompileOptions, want string) {
	t.Helper()
	out, errb, err := r4LangRunOpts(t, src, opts)
	if err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\n\ngot:\n%s\nstderr:\n%s", want, out, errb)
	}
}

func r4LangExpect(t *testing.T, src, want string) {
	t.Helper()
	r4LangExpectOpts(t, src, CompileOptions{File: "t.lu"}, want)
}

func r4LangExpectDebug(t *testing.T, src, want string) {
	t.Helper()
	r4LangExpectOpts(t, src, CompileOptions{File: "t.lu", Debug: true}, want)
}

func r4LangCompileErr(t *testing.T, src, wantSubstr string) {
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

// N85: GC must keep live locals/registers of suspended coroutines alive across
// explicit and automatic collections and same-size allocations.
func TestR4LangCoroutineGCStress(t *testing.T) {
	src := `
local function make()
  local co = coroutine.create(function()
    local a = string.rep("A", 100)
    local b = string.rep("B", 101)
    local c = string.rep("C", 102)
    local d = { x = string.rep("D", 103), y = string.rep("E", 104) }
    local fn = function(v) return v .. a end
    local sub = coroutine.create(function()
      local inner = string.rep("Z", 80)
      coroutine.yield("sub-y")
      return #inner
    end)
    local sok, sv = coroutine.resume(sub)
    gc.collect()
    coroutine.yield("y")
    local junk = {}
    for i = 1, 15000 do junk[i] = string.rep("q", 100) end
    gc.collect()
    local r1, r2 = coroutine.resume(sub)
    return #a, #b, #c, #d.x, #d.y, #fn("x"), sok, sv, r1, r2
  end)
  return co
end
local bad = 0
for round = 1, 8 do
  local co = make()
  local ok1, v1 = coroutine.resume(co)
  if not ok1 or v1 ~= "y" then
    print("bad1", round, ok1, v1)
    bad = bad + 1
  end
  gc.collect()
  local junk = {}
  for i = 1, 60000 do junk[i] = string.rep("j", 100) end
  gc.collect()
  local ok2, a, b, c, dx, dy, fnlen, sok, sv, r1, r2 = coroutine.resume(co)
  if not ok2 or a ~= 100 or b ~= 101 or c ~= 102 or dx ~= 103 or dy ~= 104 or fnlen ~= 101 or sok ~= true or sv ~= "sub-y" or r1 ~= true or r2 ~= 80 then
    print("bad2", round, ok2, a, b, c, dx, dy, fnlen, sok, sv, r1, r2)
    bad = bad + 1
    break
  end
end
if bad == 0 then print("gc-stress-ok") end
`
	want := "gc-stress-ok"
	r4LangExpect(t, src, want)
}

// N86: tail-call returns must run pending defer cleanups.
func TestR4LangTailReturnDefer(t *testing.T) {
	src := `
local n = 0
local function id(x) return x end
local function f()
  defer function() n = n + 1 end
  return id(0)
end
local r1 = f()
print("f1", r1, n)
local r2 = f()
print("f2", r2, n)

local log = {}
local function g(x) log[#log + 1] = "g" .. tostring(x); return x * 2 end
local function h()
  defer function() log[#log + 1] = "defer" end
  log[#log + 1] = "ret"
  return g(3)
end
print("h", h(), table.concat(log, ","))

local obj = { m = function(self, x) return x + 1 end }
local function hm()
  defer function() n = n + 10 end
  return obj:m(4)
end
print("hm", hm(), n)

local function pair(x) return x, x + 1 end
local function multi()
  defer function() n = n + 100 end
  return pair(5)
end
local ma, mb = multi()
print("multi", ma, mb, n)
`
	want := strings.Join([]string{
		"f1\t0.000000\t1.000000",
		"f2\t0.000000\t2.000000",
		"h\t6.000000\tret,g3.000000,defer",
		"hm\t5.000000\t12.000000",
		"multi\t5.000000\t6.000000\t112.000000",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N88: coroutine identity, table keys and weak-table collectability.
func TestR4LangCoroutineIdentityAndWeak(t *testing.T) {
	src := `
local function scrub(n)
  local a, b, c, d, e, f, g, h = n, n + 1, n + 2, n + 3, n + 4, n + 5, n + 6, n + 7
  if n > 0 then scrub(n - 1) end
  return a + b + c + d + e + f + g + h
end
local co = coroutine.create(function() end)
print("eq", co == co, co ~= co)
local t = {}
t[co] = "v"
print("key", t[co], rawget(t, co))
print("tbl", table.contains(t, "v"), table.index_of({co}, co))
local m
local co2 = coroutine.create(function() m = coroutine.running() end)
coroutine.resume(co2)
print("running", m == co2)
local w = table.weak({}, "k")
do
  local dead = coroutine.create(function() end)
  w[dead] = "gone"
end
for i = 1, 5 do
  scrub(200)
  gc.collect()
end
local remaining = 0
for k, v in pairs(w) do remaining = remaining + 1 end
print("dead", remaining)
local live = coroutine.create(function() end)
w[live] = "keep"
gc.collect()
print("live", w[live])
`
	want := strings.Join([]string{
		"eq\ttrue\tfalse",
		"key\tv\tv",
		"tbl\ttrue\t1.000000",
		"running\ttrue",
		"dead\t0.000000",
		"live\tkeep",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N89: repeated failing coroutine unwinds must not leak call depth.
func TestR4LangCoroutineErrorDepth(t *testing.T) {
	src := `
local function bad(n)
  if n == 0 then error("x") end
  return 1 + bad(n - 1)
end
for i = 1, 3000 do
  local co = coroutine.create(function() bad(500) end)
  local ok, e = coroutine.resume(co)
  if e ~= "x" then
    print("iter", i, ok, e)
    break
  end
  if i == 3000 then print("coro-errors-ok", i) end
end
`
	r4LangExpect(t, src, "coro-errors-ok\t3000.000000")
}

// N93: ipairs/pairs array bounds use raw array storage, never __len.
func TestR4LangForInRawArrayBounds(t *testing.T) {
	src := `
local big = setmetatable({10, 20}, { __len = function() return 2000000 end })
local count = 0
for i, v in ipairs(big) do
  count = count + 1
  if count >= 1000000 then break end
end
print("big", count)
local t = setmetatable({10, 20, 30}, { __len = function() return 1 end })
local p = {}
for k, v in pairs(t) do p[#p + 1] = tostring(k) .. "=" .. tostring(v) end
print("pairs", table.concat(p, ","))
local ip = {}
for i, v in ipairs(t) do ip[#ip + 1] = tostring(v) end
print("ipairs", table.concat(ip, ","))
print("lens", rawlen(t), #t)
`
	want := strings.Join([]string{
		"big\t2.000000",
		"pairs\t1.000000=10.000000,2.000000=20.000000,3.000000=30.000000",
		"ipairs\t10.000000,20.000000,30.000000",
		"lens\t3.000000\t1.000000",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N94: table.insert with __newindex must grow the raw array safely.
func TestR4LangTableInsertNewindex(t *testing.T) {
	src := `
local store = {}
local t2 = setmetatable({}, { __newindex = store })
table.insert(t2, "y")
print("redirect", t2[1], store[1], #t2)

local calls = 0
local t3 = setmetatable({}, { __newindex = function(t, k, v) calls = calls + 1 end })
table.insert(t3, "a")
table.insert(t3, 1, "b")
print("fn", calls, t3[1], t3[2], #t3)

local full = {}
for i = 1, 8 do full[i] = i end
local m = setmetatable(full, { __newindex = function() error("no __newindex") end })
table.insert(m, 9)
table.insert(m, 2, 99)
print("full", #m, m[1], m[2], m[3], m[9])

local nilT = {1, 2}
table.insert(nilT, nil)
print("nil", #nilT)
`
	want := strings.Join([]string{
		"redirect\ty\tnil\t1.000000",
		"fn\t0.000000\tb\ta\t2.000000",
		"full\t10.000000\t1.000000\t99.000000\t2.000000\t8.000000",
		"nil\t3.000000",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N95: cyclic __index/__newindex chains raise a catchable error.
func TestR4LangMetaChainCycleGuard(t *testing.T) {
	src := `
local t = {}
setmetatable(t, { __index = t })
local ok, err = pcall(function() return t.x end)
print("index", ok, err)
local u = {}
setmetatable(u, { __newindex = u })
local ok2, err2 = pcall(function() u.x = 1 end)
print("newindex", ok2, err2)
local base = { val = 42 }
local cur = base
for i = 1, 10 do cur = setmetatable({}, { __index = cur }) end
print("chain", cur.val)
local ok3, err3 = pcall(function() return t.x end)
print("again", ok3, err3)
`
	want := strings.Join([]string{
		"index\tfalse\t'__index' chain too long; possible loop",
		"newindex\tfalse\t'__newindex' chain too long; possible loop",
		"chain\t42.000000",
		"again\tfalse\t'__index' chain too long; possible loop",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N96: dead weak tables must be unlinked from the registry before slot reuse.
func TestR4LangWeakRegistryChurn(t *testing.T) {
	src := `
local function scrub(n)
  local a, b, c, d, e, f, g, h = n, n + 1, n + 2, n + 3, n + 4, n + 5, n + 6, n + 7
  if n > 0 then scrub(n - 1) end
  return a + b + c + d + e + f + g + h
end
local ok = true
for round = 1, 30 do
  local function mkold()
    local t = table.weak({}, "k")
    t["x"] = 1
  end
  mkold()
  scrub(150)
  gc.collect()
  local c = {}
  table.weak(c, "k")
  c["y"] = 2
  gc.collect()
  if c["y"] ~= 2 then
    print("bad", round)
    ok = false
    break
  end
  table.weak(c, "k")
end
if ok then print("weak-churn-ok") end
`
	r4LangExpect(t, src, "weak-churn-ok")
}

// N97: the tail-call trampoline converts only the final value.
func TestR4LangTailTrampolineFinalConversion(t *testing.T) {
	src := `
local function sf(n)
  if n == 0 then return "done" end
  return sf(n - 1)
end
local function tf(n)
  if n == 0 then return {1, 2} end
  return tf(n - 1)
end
local function ff(n)
  if n == 0 then return function() return 7 end end
  return ff(n - 1)
end
local function c1(n) local x = sf(n); return x end
local function c2(n) local x = tf(n); return x end
local function c3(n) local x = ff(n); return x end
print("str", c1(1), c1(3))
local tbl = c2(3)
print("tbl", tbl[1], tbl[2])
print("fn", c3(3)())
local ok, v = pcall(function() return c1(4) end)
print("pcall", ok, v)
print("deep", sf(2000))
`
	want := strings.Join([]string{
		"str\tdone\tdone",
		"tbl\t1.000000\t2.000000",
		"fn\t7.000000",
		"pcall\ttrue\tdone",
		"deep\tdone",
	}, "\n")
	r4LangExpect(t, src, want)
	r4LangExpectDebug(t, src, want)
}

// N98: nil-inferred parameters and multi-assignment calls infer arguments.
func TestR4LangNilParamAndMultiAssignInference(t *testing.T) {
	src := `
local function id(v) return v end
local a, b = id("hello")
print("a", a, b)
print("select", select("#", id(nil)))
local c, d = id("world")
print("c", c, d)
local function pair(x) return x, 2 end
local e, f = pair("first")
print("pair", e, f)
print("selpair", select("#", pair(nil)))
local function try(v) return pcall(function() error(v) end) end
local ok1, e1 = try("str")
print("errstr", ok1, e1)
local et = { tag = "err" }
local ok2, e2 = try(et)
print("errtbl", ok2, e2 == et)
local function onlynil(v) return v end
print("onlynil", onlynil(nil), select("#", onlynil(nil)))
`
	want := strings.Join([]string{
		"a\thello\tnil",
		"select\t1.000000",
		"c\tworld\tnil",
		"pair\tfirst\t2.000000",
		"selpair\t2.000000",
		"errstr\tfalse\tstr",
		"errtbl\tfalse\ttrue",
		"onlynil\tnil\t1.000000",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N99: nested function literals/defer thunks must not corrupt goto label stacks.
func TestR4LangGotoNestedFunctions(t *testing.T) {
	src := `
local function g()
  local f = function() return 1 end
  goto L
  ::L::
  print("ok", f())
end
g()
local function h()
  ::A::
  do
    local f = function() end
    ::A::
    print("inner", f() == nil)
  end
end
h()
local function d()
  do
    defer function() end
    goto out
  end
  ::out::
  print("after-goto")
end
d()
`
	want := strings.Join([]string{
		"ok\t1.000000",
		"inner\ttrue",
		"after-goto",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N100: goto scope checks compare locals active at the goto/label points.
func TestR4LangGotoScopeBlockDepth(t *testing.T) {
	src := `
do
  goto done
  do
    local x = 1
  end
  ::done::
  print("ok")
end
local i = 0
do
  ::again::
  local before = i
  do
    local inner = before + 1
  end
  i = i + 1
  if i < 3 then goto again end
  print("loop", i)
end
`
	want := strings.Join([]string{"ok", "loop\t3.000000"}, "\n")
	r4LangExpect(t, src, want)
	r4LangCompileErr(t, "do\n goto done\n local x = 1\n ::done::\n print(x)\nend\n", "jumps into the scope of a local")
}

// N101: float // and % const folding matches runtime for overflow/inf.
func TestR4LangConstFloatIdModOverflow(t *testing.T) {
	src := `
const A = 1e308 // 1e-308
local x, y = 1e308, 1e-308
print("idiv", A, x // y)
const M = 1e308 % 1e-308
print("mod", M, x % y)
const B = -7.5 // 2.0
const C = -7.5 % 2.0
const D = 7.5 % -2.0
print("frac", B, -7.5 // 2.0, C, -7.5 % 2.0, D, 7.5 % -2.0)
`
	want := strings.Join([]string{
		"idiv\tinf\tinf",
		"mod\t0.000000\t0.000000",
		"frac\t-4.000000\t-4.000000\t0.500000\t0.500000\t-0.500000\t-0.500000",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N45: documented multi-name const declarations parse and fold.
func TestR4LangParserConstMultiName(t *testing.T) {
	src := `
const A, B = 1, 2
print(A, B)
if true then
  const C, D = 3, 4
  print(C, D)
end
local function f()
  const E,
    F = 5,
    6
  return E + F
end
print(f())
`
	want := strings.Join([]string{
		"1.000000\t2.000000",
		"3.000000\t4.000000",
		"11.000000",
	}, "\n")
	r4LangExpect(t, src, want)
	r4LangCompileErr(t, "const A, B, C = 1\n", "const declaration expects one value per name")
}

// N46: ordering comparisons fold in const/enum.
func TestR4LangConstOrderingCompare(t *testing.T) {
	src := `
const A = 2 > 1
const B = 1 <= 2
const C = 2 >= 1
const D = 1 < 2
const E = 1 > 2
const F = 1.5 < 2
const G = "a" < "b"
const H = "b" <= "a"
print(A, B, C, D, E, F, G, H)
enum Ord { X = 1 < 2, Y = 2 < 1 }
print(Ord.X, Ord.Y)
`
	want := strings.Join([]string{
		"true\ttrue\ttrue\ttrue\tfalse\ttrue\ttrue\tfalse",
		"true\tfalse",
	}, "\n")
	r4LangExpect(t, src, want)
}

// N102: local function declarations shadow outer constants in the parser.
func TestR4LangLocalFuncShadowsConst(t *testing.T) {
	r4LangCompileErr(t, `
const F = 5
do
  local function F() return 10 end
  const X = F
  print("constX", X)
end
`, "not a compile-time constant")
	r4LangCompileErr(t, `
const G = 5
do
  local function G() return G end
  const Y = G
end
`, "not a compile-time constant")
	src := `
const H = 5
do
  local function H() return 10 end
  print("runtime", H())
end
print("outer", H)
`
	r4LangExpect(t, src, "runtime\t10.000000\nouter\t5.000000")
}
