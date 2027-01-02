package tests

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// N87, N89 (callback frame), N90, N92: FFI callback protected error/conversion
// boundary, callback defer/yield blocking, and ffi.call return-type coverage.
func TestR4LangFFICallbackBoundary(t *testing.T) {
	cc := findTestCC(t)
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	libName := "r4_lang_cb_helper" + sharedExtForTest()
	helper := `#include <stdint.h>
#ifdef _WIN32
#define EXP __declspec(dllexport)
#else
#define EXP __attribute__((visibility("default")))
#endif
EXP double call_cbd1(double (*cb)(double), double x) { return cb(x); }
EXP int64_t call_cb2(int64_t (*cb)(int64_t, int64_t), int64_t a, int64_t b) { return cb(a, b); }
EXP double call_cb8d(double (*cb)(int64_t,int64_t,int64_t,int64_t,int64_t,int64_t,int64_t,int64_t)) { return cb(1,2,3,4,5,6,7,8); }
EXP double f8d(int64_t a, int64_t b, int64_t c, int64_t d, int64_t e, int64_t f, int64_t g, int64_t h) { return (double)(a+b+c+d+e+f+g+h); }
EXP int64_t call_cb5di(int64_t (*cb)(double,double,double,double,double)) { return cb(1,2,3,4,5); }
EXP int64_t f5di(double a, double b, double c, double d, double e) { return (int64_t)(a+b+c+d+e); }
`
	writeFileT(t, filepath.Join(dir, "helper.c"), helper)
	cmd := exec.Command(cc, "-shared", "-O2", "helper.c", "-o", libName)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile helper: %v\n%s", err, out)
	}
	writeFileT(t, filepath.Join(dir, "main.lu"), `local lib = ffi.load("`+libName+`")
local function sym(n) return ffi.sym(lib, n) end

-- N87: invalid return conversions are caught inside the callback frame.
local cbNil = ffi.callback(function(x) end, "dd")
print("nilcb", ffi.call(sym("call_cbd1"), "dpd", cbNil, 4.0))
local cbStr = ffi.callback(function(x) return "not a number" end, "dd")
local okStr, rStr = pcall(function() return ffi.call(sym("call_cbd1"), "dpd", cbStr, 4.0) end)
print("strcb", okStr, rStr)
local cbTbl = ffi.callback(function(x) return {} end, "dd")
print("tblcb", ffi.call(sym("call_cbd1"), "dpd", cbTbl, 4.0))
local cbBool = ffi.callback(function(x) return true end, "dd")
print("boolcb", ffi.call(sym("call_cbd1"), "dpd", cbBool, 4.0))
local boom = setmetatable({}, { __tostring = function() error("tostring boom") end })
local cbTostr = ffi.callback(function(x) error(boom) end, "dd")
print("tostr", ffi.call(sym("call_cbd1"), "dpd", cbTostr, 4.0))

-- N90: callback defers cannot yield across the C boundary.
local cbDefer = ffi.callback(function(a, b)
  defer function()
    print("defer-yieldable", coroutine.isyieldable())
    coroutine.yield("bad-yield")
  end
  error("callback body error")
end, "iii")
local co = coroutine.create(function()
  local r = ffi.call(sym("call_cb2"), "ipii", cbDefer, 1, 2)
  print("co-return", r)
  return "co-end"
end)
print("res1", coroutine.resume(co))
print("status1", coroutine.status(co))
print("res2", coroutine.resume(co))
print("status2", coroutine.status(co))

-- N92: ffi.call supports the same ABI shapes as ffi.callback.
local cb8 = ffi.callback(function(a, b, c, d, e, f, g, h) return a + h end, "diiiiiiii")
print("cb8d", ffi.call(sym("call_cb8d"), "dp", cb8))
print("call8d", ffi.call(sym("f8d"), "diiiiiiii", 1, 2, 3, 4, 5, 6, 7, 8))
local cb5d = ffi.callback(function(a, b, c, d, e) return a + b + c + d + e end, "iddddd")
print("cb5di", ffi.call(sym("call_cb5di"), "ip", cb5d))
print("call5di", ffi.call(sym("f5di"), "iddddd", 1.0, 2.0, 3.0, 4.0, 5.0))

-- N89 callback protected frame restores call depth after recursive errors.
local cbDeep = ffi.callback(function(a, b)
  local function rec(n)
    if n == 0 then error("deep") end
    return 1 + rec(n - 1)
  end
  for i = 1, a do pcall(function() rec(100) end) end
  return 5
end, "iii")
print("deepcb", ffi.call(sym("call_cb2"), "ipii", cbDeep, 10, 0))
`)
	stdout, stderr, err := runCaptured(t, dir, lucc, "", "run", "main.lu")
	if err != nil {
		t.Fatalf("callback script failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	want := strings.Join([]string{
		"nilcb\t0.000000",
		"strcb\ttrue\t0.000000",
		"tblcb\t0.000000",
		"boolcb\t0.000000",
		"tostr\t0.000000",
		"defer-yieldable\tfalse",
		"co-return\t0.000000",
		"res1\ttrue\tco-end",
		"status1\tdead",
		"res2\tfalse\tcannot resume dead coroutine",
		"status2\tdead",
		"cb8d\t9.000000",
		"call8d\t36.000000",
		"cb5di\t15.000000",
		"call5di\t15.000000",
		"deepcb\t5.000000",
	}, "\n")
	if strings.TrimSpace(stdout) != want {
		t.Fatalf("callback stdout mismatch\nwant:\n%s\n\ngot:\n%s\nstderr:\n%s", want, stdout, stderr)
	}
	for _, sub := range []string{
		"runtime error in ffi callback: expected number",
		"runtime error in ffi callback: error object tostring failed",
		"runtime error in ffi callback: attempt to yield across a C-call boundary",
	} {
		if !strings.Contains(stderr, sub) {
			t.Fatalf("stderr missing %q: %s", sub, stderr)
		}
	}
	if strings.Contains(stderr, "callback body error") {
		t.Fatalf("defer yield error should replace the body error, stderr: %s", stderr)
	}
}

