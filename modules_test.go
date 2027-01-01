package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func buildTestCompiler(t *testing.T) string {
	t.Helper()
	name := "lucc_test_tmp.exe"
	if runtime.GOOS != "windows" {
		name = "lucc_test_tmp"
	}
	if out, err := exec.Command("go", "build", "-o", name, ".").CombinedOutput(); err != nil {
		t.Fatalf("build lucc: %v\n%s", err, string(out))
	}
	t.Cleanup(func() { _ = os.Remove(name) })
	abs, err := filepath.Abs(name)
	if err != nil {
		return name
	}
	return abs
}

func runCaptured(t *testing.T, dir, exe string, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	return normalizeOutput(out.String()), normalizeOutput(errb.String()), err
}

func TestModuleProjectAndDLLBuild(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(rel, content string) {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("lib/util.lu", `
local M = {}
local calls = 0
function M.bump(n)
  calls = calls + 1
  return calls, n * 2
end
function M.origin() return vec3.new(1, 2, 3) end
return M
`)
	write("geo.lu", `
local util = require("lib/util")
local G = {}
struct Circle { r = 1 }
function Circle:area() return 3 * self.r * self.r end
function G.info()
  local o = util.origin()
  local c = Circle.new(2)
  local calls, doubled = util.bump(5)
  return o:len(), c:area(), calls, doubled
end
return G
`)
	write("main.lu", `
local geo = require("geo")
local util = require("lib/util")
local a, b, c, d = geo.info()
print("geo", a, b, c, d)
local calls, doubled = util.bump(10)
print("util", calls, doubled)
local buf = buffer.new(4)
buffer.set_i32(buf, 0, 777)
print("buf", buffer.get_i32(buf, 0), #buf)
`)
	want := "geo\t3.741657\t12.000000\t1.000000\t10.000000\nutil\t2.000000\t20.000000\nbuf\t777.000000\t4.000000"

	out, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err != nil {
		t.Fatalf("embedded run failed: %v\nstderr: %s", err, errb)
	}
	if out != want {
		t.Fatalf("embedded run output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	outDir := filepath.Join(t.TempDir(), "out")
	out, errb, err = runCaptured(t, "", lucc, "", "build", dir, "-o", outDir)
	if err != nil {
		t.Fatalf("build failed: %v\nstdout: %s\nstderr: %s", err, out, errb)
	}
	dllExt := ".so"
	exeName := "main.out"
	if runtime.GOOS == "windows" {
		dllExt = ".dll"
		exeName = "main.exe"
	}
	for _, f := range []string{"geo" + dllExt, "lib_util" + dllExt, exeName} {
		if _, err := os.Stat(filepath.Join(outDir, f)); err != nil {
			t.Fatalf("expected build output %s: %v\nstdout:\n%s", f, err, out)
		}
	}
	exePath := filepath.Join(outDir, exeName)
	out, errb, err = runCaptured(t, "", exePath, "")
	if err != nil {
		t.Fatalf("built DLL executable failed: %v\nstderr: %s", err, errb)
	}
	if out != want {
		t.Fatalf("DLL build output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	// Missing module is reported at compile/load time.
	missing := t.TempDir()
	if err := os.WriteFile(filepath.Join(missing, "main.lu"), []byte(`require("nope")`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, errb, err = runCaptured(t, "", lucc, "", "run", missing)
	if err == nil || !strings.Contains(errb, "not found") {
		t.Fatalf("expected missing module error, got err=%v stderr=%q", err, errb)
	}

	// A directory without main.lu is rejected.
	empty := t.TempDir()
	_, errb, err = runCaptured(t, "", lucc, "", "run", empty)
	if err == nil || !strings.Contains(errb, "main.lu") {
		t.Fatalf("expected main.lu error, got err=%v stderr=%q", err, errb)
	}

	// Circular requires fail cleanly at runtime.
	circ := t.TempDir()
	_ = os.WriteFile(filepath.Join(circ, "a.lu"), []byte("local b = require(\"b\")\nreturn {}"), 0o644)
	_ = os.WriteFile(filepath.Join(circ, "b.lu"), []byte("local a = require(\"a\")\nreturn {}"), 0o644)
	_ = os.WriteFile(filepath.Join(circ, "main.lu"), []byte("local a = require(\"a\")\nprint(a)"), 0o644)
	_, errb, err = runCaptured(t, "", lucc, "", "run", circ)
	if err == nil || !strings.Contains(errb, "circular require") {
		t.Fatalf("expected circular require error, got err=%v stderr=%q", err, errb)
	}
}

func TestDebuggerLineReporting(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Stack trace with file:line for runtime errors.
	errFile := write("err.lu", `local function inner(x)
  error("boom " .. tostring(x))
end
local function outer(a)
  return inner(a)
end
outer(7)
`)
	_, errb, err := runCaptured(t, "", lucc, "", "run", "-debug", errFile)
	if err == nil {
		t.Fatal("expected error-program to exit non-zero")
	}
	for _, want := range []string{"stack traceback", "inner (err.lu:2)", "outer (err.lu:5)", "main (err.lu:7)"} {
		if !strings.Contains(errb, want) {
			t.Fatalf("stderr missing %q:\n%s", want, errb)
		}
	}

	// -trace prints executed source lines with file:line.
	traceFile := write("trace.lu", `local function f(x)
  local y = x * 2
  return y + 1
end
print(f(5))
`)
	out, errb, err := runCaptured(t, "", lucc, "", "run", "-trace", traceFile)
	if err != nil {
		t.Fatalf("trace run failed: %v\nstderr: %s", err, errb)
	}
	if out != "11.000000" {
		t.Fatalf("unexpected trace output %q", out)
	}
	for _, want := range []string{"[trace] trace.lu:1", "[trace] trace.lu:2", "[trace] trace.lu:5"} {
		if !strings.Contains(errb, want) {
			t.Fatalf("trace stderr missing %q:\n%s", want, errb)
		}
	}

	// Interactive debugger: breakpoint, backtrace, continue.
	bpFile := write("bp.lu", `local function add(a, b)
  local s = a + b
  return s
end
local r = add(2, 3)
print(r)
`)
	out, errb, err = runCaptured(t, "", lucc, "b\nc\n", "debug", bpFile, "-break", "bp.lu:5")
	if err != nil {
		t.Fatalf("debug run failed: %v\nstderr: %s", err, errb)
	}
	if out != "5.000000" {
		t.Fatalf("unexpected debug output %q", out)
	}
	for _, want := range []string{"[breakpoint] bp.lu:5", "at main (bp.lu:5)"} {
		if !strings.Contains(errb, want) {
			t.Fatalf("debug stderr missing %q:\n%s", want, errb)
		}
	}
}
