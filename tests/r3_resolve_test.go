package tests

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lu/codegen"
)

func r3a3RunC(t *testing.T, csrc string) (string, string, bool) {
	t.Helper()
	dir := t.TempDir()
	name := "prog"
	if runtime.GOOS == "windows" {
		name = "prog.exe"
	}
	out := filepath.Join(dir, name)
	if err := testCompileC(t, csrc, out); err != nil {
		t.Fatalf("compile C failed: %v", err)
	}
	cmd := exec.Command(out)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err == nil
}

func r3a3RunSource(t *testing.T, src string) (string, string, bool) {
	t.Helper()
	csrc, err := codegen.CompileToC(src)
	if err != nil {
		t.Fatalf("compile Lu failed: %v\nsource:\n%s", err, src)
	}
	return r3a3RunC(t, csrc)
}

func r3a3Normalize(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
}

func r3a3Expect(t *testing.T, src, want string) {
	t.Helper()
	out, stderr, ok := r3a3RunSource(t, src)
	if !ok {
		t.Fatalf("program failed:\n%s\nstderr: %s", src, stderr)
	}
	if got := r3a3Normalize(out); got != want {
		t.Fatalf("source:\n%s\nwant output:\n%s\ngot:\n%s", src, want, got)
	}
}

func r3a3ExpectRunError(t *testing.T, src, wantErr string) {
	t.Helper()
	_, stderr, ok := r3a3RunSource(t, src)
	if ok {
		t.Fatalf("expected runtime error containing %q for source:\n%s", wantErr, src)
	}
	if !strings.Contains(stderr, wantErr) {
		t.Fatalf("stderr %q does not contain %q", stderr, wantErr)
	}
}

func TestRound3A3RuntimeMathClamp(t *testing.T) {
	r3a3Expect(t, `local r = math.clamp(5, 1.0, 10.5)
print(r, math.type(r))
local r2 = math.clamp(5, 5.5, 10.5)
print(r2, math.type(r2))
local r3 = math.clamp(15, 0, 10)
print(r3, math.type(r3))
local r4 = math.clamp(5, 1.0, 10)
print(r4, math.type(r4))
local t = {1.5}
local r5 = math.clamp(0, t[1], 10)
print(r5, math.type(r5))
local t2 = {5, 1, 10}
local r6 = math.clamp(t2[1], t2[2], t2[3])
print(r6, math.type(r6))
`, "5.000000\tfloat\n5.500000\tfloat\n10.000000\tinteger\n5.000000\tfloat\n1.500000\tfloat\n5.000000\tinteger")
}

func TestRound3A3RuntimeGlobalBuiltinShadow(t *testing.T) {
	r3a3Expect(t, `function debug(x) return x + 1 end
print("debug", debug(4))
buffer = 5; print("buffer", buffer)
thread = {}; thread.x = 5; print("thread", thread.x)
gc = 5; gc = gc + 1; print("gc", gc)
require = 5; print("require", require)
local debug = function(x) return x * 2 end
print("local", debug(4))
local buffer = 7
print("localbuf", buffer)
`, "debug\t5.000000\nbuffer\t5.000000\nthread\t5.000000\ngc\t6.000000\nrequire\t5.000000\nlocal\t8.000000\nlocalbuf\t7.000000")

	r3a3Expect(t, `print("before", debug)
debug = 5
print("after", debug)
`, "before\tnil\nafter\t5.000000")

	r3a3Expect(t, `math = 1; string = 2; table = 3; os = 4; io = 5; ffi = 6
print(math + string + table + os + io + ffi)
`, "21.000000")
}

func TestRound3A3RuntimeDynamicCallbacks(t *testing.T) {
	r3a3Expect(t, `local r = table.reduce({1.5, 2.5}, function(a, b) return a + b end, 0.0)
print(r)
local r2 = table.reduce({1, 2, 3}, function(a, b)
  if a == nil then return b end
  return a + b
end)
print(r2)
print(table.map({1.5, 2.5}, function(v) return v * 2 end)[1])
print(#table.filter({1.5, 2.5, 3.5}, function(v) return v > 2 end))
local w = thread.spawn(function(x) return x + 1 end, 1.5)
print(thread.join(w))
local m = thread.mutex()
local wx = thread.with(m, function(x) return x + 2 end, 1.5)
print(wx)
local function dbl(v) return v * 2 end
print(table.map({1.5, 2.5}, dbl)[2])
local function reducer(a, b) return a + b end
print(table.reduce({1.5, 2.5}, reducer, 0.0))
print(table.map({"a", "b"}, function(s) return s .. "!" end)[2])
print(table.reduce({"a", "b"}, function(a, b)
  if a == nil then return b end
  return a .. b
end))
`, "4.000000\n6.000000\n3.000000\n2.000000\n2.500000\n3.500000\n5.000000\n4.000000\nb!\nab")
}

func TestRound3A3RuntimeBufferFromStringRejectsDynamicNonString(t *testing.T) {
	r3a3ExpectRunError(t, `local t = {123}
local b = buffer.from_string(t[1])
print("unreachable")
`, "expected string")
	r3a3ExpectRunError(t, `local t = {nil}
local b = buffer.from_string(t[1])
print("unreachable")
`, "expected string")
	r3a3Expect(t, `local b = buffer.from_string("abc")
print(#b, buffer.to_string(b))
`, "3.000000\tabc")
}

func TestRound3A3RuntimeRotationMatrices(t *testing.T) {
	r3a3Expect(t, `local function near(a, b) return math.abs(a - b) < 1e-6 end
local rx = mat4.rotate_x(math.pi / 2):transform_point(vec3.new(0, 1, 0))
print("rx+", near(rx.x, 0), near(rx.y, 0), near(rx.z, 1))
local rxn = mat4.rotate_x(-math.pi / 2):transform_point(vec3.new(0, 1, 0))
print("rx-", near(rxn.x, 0), near(rxn.y, 0), near(rxn.z, -1))
local ry = mat4.rotate_y(math.pi / 2):transform_point(vec3.new(1, 0, 0))
print("ry+", near(ry.x, 0), near(ry.y, 0), near(ry.z, -1))
local ryn = mat4.rotate_y(-math.pi / 2):transform_point(vec3.new(1, 0, 0))
print("ry-", near(ryn.x, 0), near(ryn.y, 0), near(ryn.z, 1))
local rz = mat4.rotate_z(math.pi / 2):transform_point(vec3.new(1, 0, 0))
print("rz+", near(rz.x, 0), near(rz.y, 1), near(rz.z, 0))
local rzn = mat4.rotate_z(-math.pi / 2):transform_point(vec3.new(1, 0, 0))
print("rz-", near(rzn.x, 0), near(rzn.y, -1), near(rzn.z, 0))
local c1 = mat4.mul(mat4.rotate_x(math.pi / 2), mat4.rotate_z(math.pi / 2)):transform_point(vec3.new(1, 0, 0))
print("compose", near(c1.x, 0), near(c1.y, 0), near(c1.z, 1))
local c2 = mat4.mul(mat4.translate(1, 0, 0), mat4.rotate_z(math.pi / 2)):transform_point(vec3.new(1, 0, 0))
print("compose2", near(c2.x, 1), near(c2.y, 1), near(c2.z, 0))
`, "rx+\ttrue\ttrue\ttrue\nrx-\ttrue\ttrue\ttrue\nry+\ttrue\ttrue\ttrue\nry-\ttrue\ttrue\ttrue\nrz+\ttrue\ttrue\ttrue\nrz-\ttrue\ttrue\ttrue\ncompose\ttrue\ttrue\ttrue\ncompose2\ttrue\ttrue\ttrue")
}

func TestRound3A3RuntimeVectorAliasCopies(t *testing.T) {
	// Lu tables cannot synchronize named fields with array slots (no
	// metatables), so x/y/z/w and [1]..[4] are independent copies initialized
	// together; vector methods use the named fields. Pinned here so the
	// documented behavior cannot change accidentally.
	r3a3Expect(t, `local v = vec3.new(1, 2, 3)
print("init", v.x == v[1], v.y == v[2], v.z == v[3])
v.x = 99
print("named", v.x, v[1], v.y, v[2], v.z, v[3])
v[2] = 0
print("indexed", v.x, v[1], v.y, v[2], v.z, v[3])
print("lenNamed", math.abs(v:length() - math.sqrt(99 * 99 + 2 * 2 + 3 * 3)) < 1e-6)
v.y = 4
print("named2", v.y, v[2], math.abs(v:length() - math.sqrt(99 * 99 + 4 * 4 + 3 * 3)) < 1e-6)
local p = vec3.from({ [1] = 7, [2] = 8, [3] = 9 })
print("fromArray", p.x, p.y, p.z)
local q = vec3.from({ x = 7, y = 8, z = 9 })
print("fromNamed", q[1], q[2], q[3])
`, "init\ttrue\ttrue\ttrue\nnamed\t99.000000\t1.000000\t2.000000\t2.000000\t3.000000\t3.000000\nindexed\t99.000000\t1.000000\t2.000000\t0.000000\t3.000000\t3.000000\nlenNamed\ttrue\nnamed2\t4.000000\t0.000000\ttrue\nfromArray\t7.000000\t8.000000\t9.000000\nfromNamed\t7.000000\t8.000000\t9.000000")
}

func TestRound3A3RuntimeMethodTracebackNames(t *testing.T) {
	runDebug := func(src string) (string, string, bool) {
		t.Helper()
		prog, err := codegen.ParseSource(src)
		if err != nil {
			t.Fatal(err)
		}
		csrc, err := codegen.CompileASTToC(prog, codegen.CompileOptions{Debug: true, File: "n26.lu"})
		if err != nil {
			t.Fatal(err)
		}
		return r3a3RunC(t, csrc)
	}

	_, stderr, ok := runDebug("local M = {}\nfunction M.fail() error(\"boom\") end\nM.fail()\n")
	if ok {
		t.Fatal("expected runtime error")
	}
	if !strings.Contains(stderr, "at M.fail (n26.lu:2)") || strings.Contains(stderr, "anonymous") {
		t.Fatalf("unexpected traceback for M.fail: %s", stderr)
	}

	_, stderr, ok = runDebug("local M = {}\nfunction M:meth() error(\"boom\") end\nM:meth()\n")
	if ok {
		t.Fatal("expected runtime error")
	}
	if !strings.Contains(stderr, "at M.meth (n26.lu:2)") || strings.Contains(stderr, "anonymous") {
		t.Fatalf("unexpected traceback for M.meth: %s", stderr)
	}

	_, stderr, ok = runDebug("struct P { x = 1 }\nfunction P:sum() error(\"bad\") end\nlocal p = P.new()\np:sum()\n")
	if ok {
		t.Fatal("expected runtime error")
	}
	if !strings.Contains(stderr, "at P.sum (n26.lu:2)") || strings.Contains(stderr, "anonymous") {
		t.Fatalf("unexpected traceback for P.sum: %s", stderr)
	}
}

func TestRound3A3ProjectRequireParen(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.lu"), []byte("local M = {}\nM.v = 42\nreturn M\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	main := `local a = require(("x"))
local b = (require)("x")
local c = require((("x")))
print(a.v, b.v, c.v)
`
	if err := os.WriteFile(filepath.Join(dir, "main.lu"), []byte(main), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, err := codegen.LoadProject(dir)
	if err != nil {
		t.Fatalf("LoadProject failed: %v", err)
	}
	csrc, err := codegen.CompileProjectToC(proj)
	if err != nil {
		t.Fatalf("CompileProjectToC failed: %v", err)
	}
	out, stderr, ok := r3a3RunC(t, csrc)
	if !ok {
		t.Fatalf("project run failed: %s", stderr)
	}
	if got := r3a3Normalize(out); got != "42.000000\t42.000000\t42.000000" {
		t.Fatalf("unexpected project output %q", got)
	}
}

func TestRound3A3ProjectModuleChunkTracebackName(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t.lu"), []byte("error(\"top boom\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.lu"), []byte("require(\"t\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, err := codegen.LoadProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	proj.Debug = true
	csrc, err := codegen.CompileProjectToC(proj)
	if err != nil {
		t.Fatal(err)
	}
	_, stderr, ok := r3a3RunC(t, csrc)
	if ok {
		t.Fatal("expected runtime error")
	}
	if !strings.Contains(stderr, "at module t (") || strings.Contains(stderr, "__lu_module") {
		t.Fatalf("unexpected module traceback: %s", stderr)
	}
}

