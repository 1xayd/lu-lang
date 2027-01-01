package codegen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildRound3A4Lucc(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "lucc_r3a4.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(dir, "lucc_r3a4")
	}
	build := exec.Command("go", "build", "-o", exe, ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build temp lucc: %v\n%s", err, out)
	}
	return exe
}

func runRound3A4(t *testing.T, exe, workDir, name, src string, extraArgs ...string) (string, string, error) {
	t.Helper()
	p := filepath.Join(workDir, name+".lu")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	args := append([]string{"run", p}, extraArgs...)
	cmd := exec.Command(exe, args...)
	cmd.Dir = workDir
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

func normalizeRound3A4(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func TestRound3A4CompileShapes(t *testing.T) {
	// N1: non-expanding argument packing must bounds-check overflow positions.
	args := make([]string, 70)
	for i := range args {
		args[i] = fmt.Sprintf("%d", i+1)
	}
	c, err := CompileToC("print(" + strings.Join(args, ", ") + ")\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, "too many arguments (limit 64)") {
		t.Fatalf("expected argument limit check in generated code")
	}
	// N36: Ret uses the small inline representation and accessors.
	if !strings.Contains(c, "RT_RET_INLINE") || !strings.Contains(c, "rt_ret_push") {
		t.Fatalf("expected small inline Ret representation helpers")
	}
	// N3: expanded builtin calls use the eager expansion path.
	c, err = CompileToC("print(math.max(table.unpack({3, 7})))\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, "rt_minmax_checked") {
		t.Fatalf("expected expanded math.max runtime min/max call")
	}
	// N39: multi-value thread.with uses the Ret-returning helper.
	c, err = CompileToC("local m = thread.mutex()\nlocal function f() return 1, 2 end\nprint(thread.with(m, f))\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, "rt_thread_with_ret") {
		t.Fatalf("expected rt_thread_with_ret in multi-value thread.with")
	}
	// N7/N9: dynamic string-method dispatch is used for table receivers.
	c, err = CompileToC("local v = vec3.new(1, 2, 3)\nprint(v:len(), v:sub(vec3.new(1, 1, 1)).x)\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, "rt_dyn_string_method") {
		t.Fatalf("expected runtime dynamic method dispatch")
	}
}

func TestRound3A4Runtime(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping runtime round-3 A4 tests in short mode")
	}
	exe := buildRound3A4Lucc(t)
	dir := t.TempDir()

	t.Run("N1 fixed args limit", func(t *testing.T) {
		for _, n := range []int{64, 65, 70} {
			vals := make([]string, n)
			for i := range vals {
				vals[i] = fmt.Sprintf("%d", i+1)
			}
			list := strings.Join(vals, ", ")
			fmts := make([]string, n)
			for i := range fmts {
				fmts[i] = "%d"
			}
			cases := []struct {
				name string
				src  string
			}{
				{"print", "print(" + list + ")\n"},
				{"pack", "local t = table.pack(" + list + ")\nprint(t.n)\n"},
				{"select", "print(select(\"#\", " + list + "))\n"},
				{"format", "print(string.format(\"" + strings.Join(fmts, ",") + "\", " + list + "))\n"},
			}
			for _, tc := range cases {
				out, errb, err := runRound3A4(t, exe, dir, fmt.Sprintf("n1_%s_%d", tc.name, n), tc.src)
				if n <= 64 {
					if err != nil {
						t.Fatalf("%s/%d failed: %v stderr=%q", tc.name, n, err, errb)
					}
					if tc.name == "pack" || tc.name == "select" {
						if !strings.Contains(out, "64.000000") {
							t.Fatalf("%s/%d output=%q", tc.name, n, out)
						}
					}
				} else {
					if err == nil {
						t.Fatalf("%s/%d expected runtime error, got stdout=%q", tc.name, n, out)
					}
					if !strings.Contains(errb, "too many arguments (limit 64)") {
						t.Fatalf("%s/%d stderr=%q missing argument limit error", tc.name, n, errb)
					}
				}
			}
		}
	})

	t.Run("N3 builtin argument expansion", func(t *testing.T) {
		src := `assert(math.max(table.unpack({3, 7})) == 7)
assert(math.min(table.unpack({3, 7, -1})) == -1)
assert(string.char(table.unpack({65, 66})) == "AB")
assert(string.sub(table.unpack({"abcdef", 2, 4})) == "bcd")
assert(("abcdef"):sub(table.unpack({2, 4})) == "bcd")
assert(string.replace(table.unpack({"aXbX", "X", "-"})) == "a-b-")
assert(string.pad_left(table.unpack({"ab", 4, "*"})) == "**ab")
assert(math.clamp(table.unpack({5, 1, 10})) == 5)
local t = {}
table.insert(t, table.unpack({1, 2}))
assert(#t == 1 and t[1] == 2)
local t2 = {10, 20, 30}
assert(table.remove(table.unpack({t2, 2})) == 20 and #t2 == 2)
assert(table.concat(table.unpack({{"a", "b"}, "-"})) == "a-b")
local b = buffer.from_string("hello")
assert(buffer.to_string(buffer.slice(table.unpack({b, 1, 3}))) == "ell")
local f = io.open("ioexp.tmp", "w")
io.write(f, table.unpack({"A", "B", "C"}))
io.close(f)
assert(io.readfile("ioexp.tmp") == "ABC")
local seen = {}
local function side(tag, ret)
  seen[#seen + 1] = tag
  return ret
end
assert(math.max(side("a", 4), table.unpack({side("b", 8), side("c", 2)})) == 8)
assert(table.concat(seen, ",") == "a,b,c")
local function two() return 65, 66 end
assert(string.char(two()) == "AB")
print("ok")
`
		out, errb, err := runRound3A4(t, exe, dir, "n3_expand", src)
		if err != nil {
			t.Fatalf("failed: %v stderr=%q out=%q", err, errb, out)
		}
		if strings.TrimSpace(normalizeRound3A4(out)) != "ok" {
			t.Fatalf("unexpected output %q", out)
		}
	})

	t.Run("N14 vararg expansion limit", func(t *testing.T) {
		okSrc := `local function count(...) return select("#", ...) end
local function packn(...) return table.pack(...).n end
local a = {}
for i = 1, 64 do a[i] = i end
assert(count(table.unpack(a)) == 64)
assert(packn(table.unpack(a)) == 64)
assert(select("#", table.unpack(a)) == 64)
local box = {count}
assert(box[1](table.unpack(a)) == 64)
print("ok")
`
		out, errb, err := runRound3A4(t, exe, dir, "n14_ok", okSrc)
		if err != nil {
			t.Fatalf("64 varargs failed: %v stderr=%q", err, errb)
		}
		if strings.TrimSpace(normalizeRound3A4(out)) != "ok" {
			t.Fatalf("unexpected output %q", out)
		}
		badCases := map[string]string{
			"direct": `local function count(...) return select("#", ...) end
local a = {}
for i = 1, 65 do a[i] = i end
print(count(table.unpack(a)))
`,
			"pack": `local function packn(...) return table.pack(...).n end
local a = {}
for i = 1, 100 do a[i] = i end
print(packn(table.unpack(a)))
`,
			"select": `local function sel(...) return select("#", ...) end
local a = {}
for i = 1, 65 do a[i] = i end
print(sel(table.unpack(a)))
`,
			"dynamic": `local function count(...) return select("#", ...) end
local box = {count}
local a = {}
for i = 1, 65 do a[i] = i end
print(box[1](table.unpack(a)))
`,
		}
		for name, bad := range badCases {
			_, errb, err := runRound3A4(t, exe, dir, "n14_bad_"+name, bad)
			if err == nil {
				t.Fatalf("%s: expected runtime error", name)
			}
			if !strings.Contains(errb, "too many return values (limit 64)") {
				t.Fatalf("%s: stderr=%q missing return limit error", name, errb)
			}
		}
	})

	t.Run("N19 zero returns", func(t *testing.T) {
		src := `local function a() end
local function b() return end
local function c() return nil end
local function g(flag)
  if flag then return 5 end
end
assert(select("#", a()) == 0)
assert(select("#", b()) == 0)
assert(select("#", c()) == 1)
assert(select("#", g(false)) == 0)
assert(select("#", g(true)) == 1)
assert(table.pack(a()).n == 0)
assert(table.pack(b()).n == 0)
assert(table.pack(c()).n == 1)
local function count(...) return select("#", ...) end
assert(count(a()) == 0)
assert(count(g(false)) == 0)
assert(count(1, a()) == 1)
assert(count(1, a()) == 1)
local function z() end
local function w() return z() end
assert(select("#", w()) == 0)
local T = {}
function T:f() end
assert(select("#", T:f()) == 0)
local box = {a}
assert(select("#", box[1]()) == 0 and count(box[1]()) == 0)
print("a:")
print(a())
print("c:")
print(c())
`
		out, errb, err := runRound3A4(t, exe, dir, "n19_zero", src)
		if err != nil {
			t.Fatalf("failed: %v stderr=%q out=%q", err, errb, out)
		}
		want := "a:\n\nc:\nnil"
		if got := strings.TrimSpace(normalizeRound3A4(out)); got != want {
			t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, got)
		}
	})

	t.Run("N36 multi-return recursion", func(t *testing.T) {
		src := `local function f(n)
  if n <= 0 then return 0, 1 end
  local a, b = f(n - 1)
  return a + 1, b
end
local function single(n)
  if n <= 0 then return 0 end
  return 1 + single(n - 1)
end
local function many() return 1,2,3,4,5,6,7,8 end
local a,b,c,d,e,f2,g,h = many()
assert(a == 1 and h == 8)
assert(#({many()}) == 8)
print(f(2000))
print(single(50000))
`
		out, errb, err := runRound3A4(t, exe, dir, "n36_deep", src)
		if err != nil {
			t.Fatalf("failed: %v stderr=%q out=%q", err, errb, out)
		}
		lines := strings.Split(strings.TrimSpace(normalizeRound3A4(out)), "\n")
		if len(lines) != 2 || lines[0] != "2000.000000\t1.000000" || lines[1] != "50000.000000" {
			t.Fatalf("unexpected output %q", out)
		}
		// Excessive multi-return recursion raises a clean error, not a crash.
		deep := `local function f(n)
  if n <= 0 then return 0, 1 end
  local a, b = f(n - 1)
  return a + 1, b
end
print(f(20000))
`
		_, errb, err = runRound3A4(t, exe, dir, "n36_guard", deep)
		if err == nil {
			t.Fatalf("expected stack overflow error at excessive depth")
		}
		if !strings.Contains(errb, "stack overflow") {
			t.Fatalf("stderr=%q missing clean stack overflow", errb)
		}
	})

	t.Run("N39 thread.with returns", func(t *testing.T) {
		src := `local m = thread.mutex()
local function multi(a) return a, a * 2, a * 3 end
local function many() return 1,2,3,4,5,6 end
local function none() end
local a, b, c = thread.with(m, multi, 7)
assert(a == 7 and b == 14 and c == 21)
local x1, x2, x3, x4, x5, x6 = thread.with(m, many)
assert(x1 == 1 and x6 == 6)
assert(select("#", thread.with(m, none)) == 0)
assert(table.pack(thread.with(m, multi, 3)).n == 3)
print("ok")
`
		out, errb, err := runRound3A4(t, exe, dir, "n39_with", src)
		if err != nil {
			t.Fatalf("failed: %v stderr=%q out=%q", err, errb, out)
		}
		if strings.TrimSpace(normalizeRound3A4(out)) != "ok" {
			t.Fatalf("unexpected output %q", out)
		}
	})

	t.Run("N7 N9 method dispatch", func(t *testing.T) {
		src := `local v = vec3.new(1, 2, 3)
local w = vec3.new(4, 5, 6)
local t = { v }
local a = vec2.new(3, 4)
assert(math.abs(v:len() - vec3.len(v)) < 0.000001)
assert(math.abs(vec3.len(v) - 3.74165738677) < 0.000001)
assert(math.abs(t[1]:len() - 3.74165738677) < 0.000001)
assert(a:len() == 5)
local d = v:sub(w)
assert(d.x == -3 and d.y == -3 and d.z == -3)
local plain = {1, 2, 3}
assert(plain:len() == 3)
assert(({"a", "b", "c"}):concat("-") == "a-b-c")
plain:insert(4)
assert(#plain == 4)
assert(plain:remove() == 4)
struct V { x = 1 }
function V:len() return 42 end
function V:values() return 77 end
function V:sort() return "mine" end
function V:insert() return "ins" end
function V:clone() return "cl" end
local inst = V.new()
assert(inst:len() == 42)
assert(inst:values() == 77)
assert(inst:sort() == "mine")
assert(inst:insert() == "ins")
assert(inst:clone() == "cl")
local own = { len = function(self) return "own" end }
assert(own:len() == "own")
local p = {}
__setproto(p, { len = function(self) return "proto" end })
assert(p:len() == "proto")
assert(("abc"):len() == 3 and ("abc"):sub(2) == "bc")
local str = "abcdef"
assert(str:upper() == "ABCDEF")
assert(t[1] ~= nil)
print("ok")
`
		out, errb, err := runRound3A4(t, exe, dir, "n7_n9_methods", src)
		if err != nil {
			t.Fatalf("failed: %v stderr=%q out=%q", err, errb, out)
		}
		if strings.TrimSpace(normalizeRound3A4(out)) != "ok" {
			t.Fatalf("unexpected output %q", out)
		}
	})

	t.Run("N26 frame display names", func(t *testing.T) {
		src := `local M = {}
function M.fail()
  error("boom")
end
M.fail()
`
		_, errb, err := runRound3A4(t, exe, dir, "n26_names", src, "-debug")
		if err == nil {
			t.Fatalf("expected error")
		}
		stderr := normalizeRound3A4(errb)
		if !strings.Contains(stderr, "at M.fail") {
			t.Fatalf("stderr=%q missing named M.fail frame", errb)
		}
		if strings.Contains(stderr, "anonymous") {
			t.Fatalf("stderr=%q should not contain synthetic anonymous frame", errb)
		}
	})
}
