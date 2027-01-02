package tests

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"lu/codegen"
)

// round4RunProgram compiles a Lu program to a native executable and returns
// its stdout, stderr and exit code without failing the test on a nonzero exit.
func round4RunProgram(t *testing.T, src string) (string, string, int) {
	t.Helper()
	csrc, err := codegen.CompileToC(src)
	if err != nil {
		t.Fatalf("compile failed: %v\nsource:\n%s", err, src)
	}
	dir := t.TempDir()
	name := "prog"
	if runtime.GOOS == "windows" {
		name = "prog.exe"
	}
	out := filepath.Join(dir, name)
	if err := testCompileC(t, csrc, out); err != nil {
		t.Fatalf("C compile failed: %v\nsource:\n%s", err, src)
	}
	cmd := exec.Command(out)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("run failed: %v\nstderr: %s", err, stderr.String())
		}
	}
	return stdout.String(), stderr.String(), code
}

func round4ManyValuesSrc(n int) string {
	parts := make([]string, n)
	for i := 1; i <= n; i++ {
		parts[i-1] = strconv.Itoa(i)
	}
	return fmt.Sprintf("local function many()\n  return %s\nend\n", strings.Join(parts, ", "))
}

func TestRound4PcallBasicRuntime(t *testing.T) {
	runLuExpect(t, `local ok, a, b = pcall(function() return 1, 2 end)
print(ok, a, b)
local ok2, e2 = pcall(function() error("boom") end)
print(ok2, e2)
local ok3, e3 = pcall(function() error({code = 7}) end)
print(ok3, type(e3), e3.code)
local ok4, e4 = pcall(function() error(42) end)
print(ok4, e4)
local ok5 = pcall(function() return 5 end)
print(ok5, type(ok5))
`, "true\t1.000000\t2.000000\nfalse\tboom\nfalse\ttable\t7.000000\nfalse\t42.000000\ntrue\tboolean")
}

func TestRound4PcallCatchesRuntimeErrors(t *testing.T) {
	runLuExpect(t, `local ok1, e1 = pcall(function() assert(false, "assert boom") end)
print(ok1, e1)
local ok2, e2 = pcall(function()
  local box = { function(x) return x + 1 end }
  return box[1]("s")
end)
print(ok2, string.find(tostring(e2), "expected integer") ~= nil)
local ok3, e3 = pcall(function() table.remove({10, 20}, 5) end)
print(ok3, string.find(tostring(e3), "position out of bounds") ~= nil)
local ok4, e4 = pcall(function()
  local t = {}
  t[nil] = 1
end)
print(ok4, string.find(tostring(e4), "table index is nil") ~= nil)
local ok5, e5 = pcall(function() return string.rep("ab", math.maxinteger) end)
print(ok5, string.find(tostring(e5), "string too long") ~= nil)
`, "false\tassert boom\nfalse\ttrue\nfalse\ttrue\nfalse\ttrue\nfalse\ttrue")
}

func TestRound4PcallExpansionAndForwarding(t *testing.T) {
	runLuExpect(t, `print(pcall(function() return 1, 2 end))
print(select("#", pcall(function() return 1, 2 end)))
local pk = table.pack(pcall(function() return 1, 2 end))
print(pk.n, pk[1], pk[2], pk[3])
print(select("#", pcall(function() end)))
local one = pcall(function() end)
print(one)
local function fwd()
  return pcall(function() return 10, 20 end)
end
print(fwd())
print(select("#", fwd()))

local function sum3(a, b, c) return a + b + c end
local ok, v = pcall(sum3, table.unpack({1, 2, 3}))
print(ok, v)
local function join3(a, b, c) return a .. ":" .. tostring(b) .. ":" .. tostring(c) end
local ok2, v2 = xpcall(join3, function(e) return e end, table.unpack({"a", 2, 3}))
print(ok2, v2)

local order = ""
local function mark(tag, val)
  order = order .. tag
  return val
end
local function target(x, y)
  order = order .. "!"
  return tostring(x) .. "+" .. tostring(y)
end
local ok3, v3 = pcall(mark("f", target), mark("1", 10), mark("2", 20))
print(ok3, v3, order)
local order2 = ""
local function mark2(tag, val)
  order2 = order2 .. tag
  return val
end
local function target2(x, y)
  order2 = order2 .. "!"
  return x + y
end
local ok4, v4 = xpcall(mark2("f", target2), mark2("h", function(e) return e end), mark2("1", 10), mark2("2", 20))
print(ok4, v4, order2)
`, "true\t1.000000\t2.000000\n3.000000\n3.000000\ttrue\t1.000000\t2.000000\n1.000000\ntrue\ntrue\t10.000000\t20.000000\n3.000000\ntrue\t6.000000\ntrue\ta:2.000000:3.000000\ntrue\t10.000000+20.000000\tf12!\ntrue\t30.000000\tfh12!")
}

func TestRound4PcallNestedAndLoop(t *testing.T) {
	runLuExpect(t, `local ok1, e1 = pcall(function()
  local ok2, e2 = pcall(function() error("inner") end)
  print("inner", ok2, e2)
  return "after"
end)
print("outer", ok1, e1)
local ok3, e3 = pcall(function()
  local ok4, e4 = pcall(function() error("inner2") end)
  error("rethrow:" .. tostring(e4))
end)
print("rethrow", ok3, e3)
for i = 1, 3 do
  local ok, e = pcall(function()
    if i == 2 then error("loop boom") end
    return i * 10
  end)
  print(i, ok, ok and tostring(e) or e)
end
`, "inner\tfalse\tinner\nouter\ttrue\tafter\nrethrow\tfalse\trethrow:inner2\n1.000000\ttrue\t10.000000\n2.000000\tfalse\tloop boom\n3.000000\ttrue\t30.000000")
}

func TestRound4XpcallRuntime(t *testing.T) {
	runLuExpect(t, `local ok, a, b = xpcall(function() return 1, 2 end, function(e) return "handled" end)
print(ok, a, b)
local ok2, e2 = xpcall(function() error("boom") end, function(e) return "handled:" .. tostring(e) end)
print(ok2, e2)
local ok3, e3 = xpcall(function() error("boom") end, function(e) return { tag = "obj", msg = e } end)
print(ok3, type(e3), e3.tag)
local ok4, e4 = xpcall(function() error("boom") end, function(e) error("handler boom") end)
print(ok4, e4)
local called = false
local ok5, v5 = xpcall(function() return "ok" end, function(e) called = true; return e end)
print(ok5, v5, called)
local ok6, e6 = pcall(5)
print(ok6, type(e6), #tostring(e6) > 0)
local ok7, e7 = xpcall(function() error("boom") end, 5)
print(ok7, type(e7), #tostring(e7) > 0)
local ok8, e8 = xpcall(function() return 1 end, 5)
print(ok8, e8)
local ok9, e9 = xpcall(5, function(e) return "h" end)
print(ok9, e9)
`, "true\t1.000000\t2.000000\nfalse\thandled:boom\nfalse\ttable\tobj\nfalse\thandler boom\ntrue\tok\tfalse\nfalse\tstring\ttrue\nfalse\tstring\ttrue\ntrue\t1.000000\nfalse\th")
}

func TestRound4PcallThreads(t *testing.T) {
	runLuExpect(t, `local t1 = thread.spawn(function()
  local ok, e = pcall(function() error("worker boom") end)
  return ok, e
end)
local ok1, e1 = thread.join(t1)
print(ok1, e1)
local t2 = thread.spawn(function()
  local ok, v = pcall(function() return 21 * 2 end)
  return ok, v
end)
local ok2, v2 = thread.join(t2)
print(ok2, v2)
print("main ok")
local mu = thread.mutex()
local ok3, e3 = pcall(function()
  thread.with(mu, function()
    error("inside with")
  end)
end)
print(ok3, e3)
thread.lock(mu)
thread.unlock(mu)
print("relocked")
`, "false\tworker boom\ntrue\t42.000000\nmain ok\nfalse\tinside with\nrelocked")
}

func TestRound4PcallShadowingRuntime(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"local scoped pcall shadow", `do
  local pcall = function(f) return "local-shadow" end
  print(pcall(function() return 1 end))
end
local ok, v = pcall(function() return 7 end)
print(ok, v)
`, "local-shadow\ntrue\t7.000000"},
		{"local xpcall shadow", `local xpcall = function(a, b) return "xsh" end
print(xpcall(1, 2))
`, "xsh"},
		{"local pcall number", `local pcall = 5
print(pcall + 1)
`, "6.000000"},
		{"global function pcall shadow", `function pcall(f) return "global-shadow" end
print(pcall(function() return 1 end))
`, "global-shadow"},
		{"global function xpcall shadow", `function xpcall(f, h) return "xg" end
print(xpcall(1, 2))
`, "xg"},
		{"global assignment shadows", `pcall = 5
print(pcall)
xpcall = 6
print(xpcall)
`, "5.000000\n6.000000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runLuExpect(t, tc.src, tc.want)
		})
	}
}

func TestRound4PcallReturnLimit(t *testing.T) {
	// 63 forwarded results + the status value = 64 total returns: allowed.
	src63 := round4ManyValuesSrc(63) + `local ok, a, b = pcall(many)
print(ok, a, b)
local pk = table.pack(pcall(many))
print(pk.n, pk[1], pk[2], pk[3], pk[64])
`
	runLuExpect(t, src63, "true\t1.000000\t2.000000\n64.000000\ttrue\t1.000000\t2.000000\t63.000000")

	// 64 forwarded results would need 65 total returns including the status:
	// it must fail cleanly with the limit message rather than truncate or crash.
	src64 := round4ManyValuesSrc(64) + `local ok, e = pcall(many)
if ok then
  print("ok")
else
  print("caught", tostring(e))
end
`
	stdout, stderr, code := round4RunProgram(t, src64)
	if code == 0 {
		if strings.Contains(stdout, "ok") || !strings.Contains(stdout, "caught") ||
			!strings.Contains(stdout, "too many return values (limit 64)") {
			t.Fatalf("64-value pcall should report a clean limit error; stdout=%q stderr=%q", stdout, stderr)
		}
	} else {
		if !strings.Contains(stderr, "too many return values (limit 64)") {
			t.Fatalf("64-value pcall exited %d without clean limit error; stdout=%q stderr=%q", code, stdout, stderr)
		}
	}
}

func TestRound4PcallUncaughtErrorRemainsFatal(t *testing.T) {
	stdout, stderr, code := round4RunProgram(t, `local ok, e = pcall(function() error("caught") end)
print(ok, e)
error("uncaught")
print("after")
`)
	if code == 0 {
		t.Fatalf("uncaught error should exit nonzero; stdout=%q stderr=%q", stdout, stderr)
	}
	if !strings.Contains(stderr, "runtime error: uncaught") {
		t.Fatalf("stderr %q missing runtime error message", stderr)
	}
	if !strings.Contains(stdout, "false") || !strings.Contains(stdout, "caught") {
		t.Fatalf("stdout %q missing prior protected-call result", stdout)
	}
	if strings.Contains(stdout, "after") {
		t.Fatalf("uncaught error did not stop execution; stdout=%q", stdout)
	}
}

