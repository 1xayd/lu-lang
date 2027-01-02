package tests

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lu/codegen"
)

func r3Write(t *testing.T, dir, rel, content string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func r3Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestRound3N4CompileOutputAndDotInputs(t *testing.T) {
	lucc := buildTestCompiler(t)
	proj := t.TempDir()
	base := filepath.Base(proj)
	r3Write(t, proj, "main.lu", "print(\"mod4\")\n")
	work := t.TempDir()
	ext := ".out"
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}

	// -o must be honoured for a directory input.
	outPath := filepath.Join(work, "cliout", "app"+ext)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	out, errb, err := runCaptured(t, work, lucc, "", "compile", proj, "-o", outPath)
	if err != nil {
		t.Fatalf("compile dir -o failed: %v\nstdout: %s\nstderr: %s", err, out, errb)
	}
	if !r3Exists(outPath) {
		t.Fatalf("-o output %s was not created\nstdout: %s\nstderr: %s", outPath, out, errb)
	}
	if r3Exists(filepath.Join(work, base+ext)) {
		t.Fatalf("compile dir -o also wrote default %s in cwd", base+ext)
	}

	// compile . derives the real directory name, not "..exe".
	out, errb, err = runCaptured(t, proj, lucc, "", "compile", ".")
	if err != nil {
		t.Fatalf("compile . failed: %v\nstdout: %s\nstderr: %s", err, out, errb)
	}
	wantDotExe := filepath.Join(proj, base+ext)
	if !r3Exists(wantDotExe) {
		t.Fatalf("compile . did not write %s\nstdout: %s\nstderr: %s", wantDotExe, out, errb)
	}
	if r3Exists(filepath.Join(proj, ".."+ext)) {
		t.Fatalf("compile . wrote ..%s", ext)
	}

	// build . derives <dirname>_build, not "._build".
	out, errb, err = runCaptured(t, proj, lucc, "", "build", ".")
	if err != nil {
		t.Fatalf("build . failed: %v\nstdout: %s\nstderr: %s", err, out, errb)
	}
	wantBuild := filepath.Join(proj, base+"_build")
	mainExe := filepath.Join(wantBuild, "main"+ext)
	if !r3Exists(mainExe) {
		t.Fatalf("build . did not write %s\nstdout: %s\nstderr: %s", mainExe, out, errb)
	}
	if r3Exists(filepath.Join(proj, "._build")) {
		t.Fatal("build . wrote ._build")
	}
}

func TestRound3N11BoolFlagReorder(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	file := r3Write(t, dir, "h.lu", "print(\"ok\")\n")
	ext := ".out"
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}

	// run -debug file -trace
	out, errb, err := runCaptured(t, dir, lucc, "", "run", "-debug", file, "-trace")
	if err != nil {
		t.Fatalf("run -debug file -trace failed: %v\nstderr: %s", err, errb)
	}
	if out != "ok" {
		t.Fatalf("run output = %q, want ok", out)
	}

	// compile -debug file -o out
	exe := filepath.Join(dir, "out"+ext)
	_, errb, err = runCaptured(t, dir, lucc, "", "compile", "-debug", file, "-o", exe)
	if err != nil {
		t.Fatalf("compile -debug file -o failed: %v\nstderr: %s", err, errb)
	}
	if !r3Exists(exe) {
		t.Fatalf("compile -debug file -o did not create %s", exe)
	}

	// build -debug file -o out.lubc
	lubc := filepath.Join(dir, "out.lubc")
	_, errb, err = runCaptured(t, dir, lucc, "", "build", "-debug", file, "-o", lubc)
	if err != nil {
		t.Fatalf("build -debug file -o failed: %v\nstderr: %s", err, errb)
	}
	if !r3Exists(lubc) {
		t.Fatalf("build -debug file -o did not create %s", lubc)
	}

	// debug -trace file -break file.lu:1
	out, errb, err = runCaptured(t, dir, lucc, "c\n", "debug", "-trace", file, "-break", "h.lu:1")
	if err != nil {
		t.Fatalf("debug -trace file -break failed: %v\nstderr: %s", err, errb)
	}
	if out != "ok" {
		t.Fatalf("debug output = %q, want ok", out)
	}
	if !strings.Contains(errb, "[breakpoint] h.lu:1") {
		t.Fatalf("debug stderr missing breakpoint:\n%s", errb)
	}
}

func TestRound3N25BytecodeDebugAndBuildValidation(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()

	// Semantic errors must fail at build time for single-file bytecode.
	bad := r3Write(t, dir, "bad.lu", "local x = 1 + \"a\"\nprint(x)\n")
	badBC := filepath.Join(dir, "bad.lubc")
	_, errb, err := runCaptured(t, dir, lucc, "", "build", bad, "-o", badBC)
	if err == nil {
		t.Fatalf("build should reject semantic error; stderr: %s", errb)
	}
	if !strings.Contains(errb, "error") {
		t.Fatalf("build semantic error stderr unexpected:\n%s", errb)
	}
	if r3Exists(badBC) {
		t.Fatal("bad.lubc was written despite semantic error")
	}

	// -debug is not stored in bytecode: warn at build, work via runbytecode.
	src := r3Write(t, dir, "boom.lu", "local function boom()\n  error(\"bcboom\")\nend\nboom()\n")
	bc := filepath.Join(dir, "boom.lubc")
	_, errb, err = runCaptured(t, dir, lucc, "", "build", src, "-o", bc, "-debug")
	if err != nil {
		t.Fatalf("build boom.lu failed: %v\nstderr: %s", err, errb)
	}
	if !strings.Contains(errb, "warning") {
		t.Fatalf("build -debug bytecode should warn, stderr:\n%s", errb)
	}
	_, errb, err = runCaptured(t, dir, lucc, "", "runbytecode", bc)
	if err == nil {
		t.Fatal("expected runtime error from runbytecode")
	}
	if !strings.Contains(errb, "runtime error: bcboom") {
		t.Fatalf("runbytecode stderr missing runtime error:\n%s", errb)
	}

	// runbytecode -debug emits a stack traceback.
	_, errb, err = runCaptured(t, dir, lucc, "", "runbytecode", bc, "-debug")
	if err == nil {
		t.Fatal("expected runtime error from runbytecode -debug")
	}
	if !strings.Contains(errb, "stack traceback") || !strings.Contains(errb, "main.lu:2") {
		t.Fatalf("runbytecode -debug stderr missing traceback:\n%s", errb)
	}

	// runbytecode -trace prints line traces.
	tr := r3Write(t, dir, "tr.lu", "print(\"hi\")\n")
	trBC := filepath.Join(dir, "tr.lubc")
	_, errb, err = runCaptured(t, dir, lucc, "", "build", tr, "-o", trBC)
	if err != nil {
		t.Fatalf("build tr.lu failed: %v\nstderr: %s", err, errb)
	}
	out, errb, err := runCaptured(t, dir, lucc, "", "runbytecode", trBC, "-trace")
	if err != nil {
		t.Fatalf("runbytecode -trace failed: %v\nstderr: %s", err, errb)
	}
	if out != "hi" {
		t.Fatalf("runbytecode -trace output = %q, want hi", out)
	}
	if !strings.Contains(errb, "[trace] main.lu:1") {
		t.Fatalf("runbytecode -trace stderr missing trace:\n%s", errb)
	}
}

func TestRound3N21ModuleResolutionOrder(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r3Write(t, dir, "a.b.lu", "return { from = \"root-flat\" }\n")
	r3Write(t, dir, "sub/a/b.lu", "return { from = \"sub-dotted\" }\n")
	r3Write(t, dir, "sub/m.lu", "local x = require(\"a.b\")\nreturn x\n")
	r3Write(t, dir, "main.lu", "local m = require(\"sub/m\")\nprint(m.from)\n")
	r3Write(t, dir, "sub2/a.b.lu", "return { from = \"same-dir-flat\" }\n")
	r3Write(t, dir, "sub2/a/b.lu", "return { from = \"same-dir-dotted\" }\n")
	r3Write(t, dir, "sub2/m.lu", "local x = require(\"a.b\")\nreturn x\n")
	r3Write(t, dir, "main2.lu", "local m = require(\"sub2/m\")\nprint(m.from)\n")

	out, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err != nil {
		t.Fatalf("run failed: %v\nstderr: %s", err, errb)
	}
	if out != "sub-dotted" {
		t.Fatalf("resolution order output = %q, want sub-dotted", out)
	}

	out, errb, err = runCaptured(t, "", lucc, "", "run", filepath.Join(dir, "main2.lu"))
	if err != nil {
		t.Fatalf("run main2 failed: %v\nstderr: %s", err, errb)
	}
	if out != "same-dir-flat" {
		t.Fatalf("same-dir flat precedence output = %q, want same-dir-flat", out)
	}
}

func TestRound3N5ModuleDLLNamePlan(t *testing.T) {
	mods := []codegen.ModuleSource{{ID: "a/b"}, {ID: "a_b"}, {ID: "a.b"}}
	names := codegen.ModuleDLLFileNames(mods, "windows")
	if len(names) != 3 {
		t.Fatalf("expected 3 names, got %v", names)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if !strings.HasSuffix(n, ".dll") {
			t.Fatalf("expected .dll suffix, got %q", n)
		}
		low := strings.ToLower(n)
		if seen[low] {
			t.Fatalf("duplicate DLL name in plan: %v", names)
		}
		seen[low] = true
	}
	again := codegen.ModuleDLLFileNames(mods, "windows")
	for i := range names {
		if names[i] != again[i] {
			t.Fatalf("DLL name plan is not deterministic: %v vs %v", names, again)
		}
	}
	// Case-insensitive collision plan.
	caseNames := codegen.ModuleDLLFileNames([]codegen.ModuleSource{{ID: "X"}, {ID: "x"}}, "windows")
	if strings.EqualFold(caseNames[0], caseNames[1]) {
		t.Fatalf("case-colliding modules got same DLL name: %v", caseNames)
	}
	// Non-colliding names keep the historical sanitisation.
	plain := codegen.ModuleDLLFileNames([]codegen.ModuleSource{{ID: "geo"}, {ID: "lib/util"}}, "linux")
	if plain[0] != "geo.so" || plain[1] != "lib_util.so" {
		t.Fatalf("unexpected plain DLL names: %v", plain)
	}
	if got := codegen.ModuleDLLName("a/b", "windows"); got != "a_b.dll" {
		t.Fatalf("ModuleDLLName(a/b) = %q", got)
	}
}

func TestRound3N5CollidingModuleDLLBuild(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r3Write(t, dir, "a/b.lu", "return { name = \"slash\" }\n")
	r3Write(t, dir, "a_b.lu", "return { name = \"underscore\" }\n")
	r3Write(t, dir, "a.b.lu", "return { name = \"flatdot\" }\n")
	r3Write(t, dir, "main.lu", `print(require("a/b").name)
print(require("a_b").name)
print(require("a.b").name)
`)
	want := "slash\nunderscore\nflatdot"
	out, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err != nil {
		t.Fatalf("embedded run failed: %v\nstderr: %s", err, errb)
	}
	if out != want {
		t.Fatalf("embedded output mismatch: %q", out)
	}
	outDir := filepath.Join(t.TempDir(), "out")
	_, errb, err = runCaptured(t, "", lucc, "", "build", dir, "-o", outDir)
	if err != nil {
		t.Fatalf("build failed: %v\nstderr: %s", err, errb)
	}
	dllExt := ".so"
	exeName := "main.out"
	if runtime.GOOS == "windows" {
		dllExt = ".dll"
		exeName = "main.exe"
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	dllCount := 0
	for _, e := range entries {
		if strings.HasSuffix(strings.ToLower(e.Name()), strings.ToLower(dllExt)) {
			dllCount++
		}
	}
	if dllCount != 3 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("expected 3 distinct module DLLs, got %d: %v", dllCount, names)
	}
	out, errb, err = runCaptured(t, "", filepath.Join(outDir, exeName), "")
	if err != nil {
		t.Fatalf("DLL build executable failed: %v\nstderr: %s", err, errb)
	}
	if out != want {
		t.Fatalf("DLL build output mismatch:\nwant %q\ngot %q", want, out)
	}
}

func TestRound3N12CaseInsensitiveModuleIdentity(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("case-insensitive filesystem behavior is Windows/macOS specific")
	}
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r3Write(t, dir, "x.lu", `print("LOAD x")
n = (global_n or 0) + 1
global_n = n
return { n = n }
`)
	r3Write(t, dir, "main.lu", `local a = require("X")
local b = require("x")
print("same", a == b, a.n, b.n, require("X") == a)
`)
	want := "LOAD x\nsame\ttrue\t1.000000\t1.000000\ttrue"
	out, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err != nil {
		t.Fatalf("embedded run failed: %v\nstderr: %s", err, errb)
	}
	if out != want {
		t.Fatalf("embedded case-insensitive require output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	outDir := filepath.Join(t.TempDir(), "out")
	_, errb, err = runCaptured(t, "", lucc, "", "build", dir, "-o", outDir)
	if err != nil {
		t.Fatalf("build failed: %v\nstderr: %s", err, errb)
	}
	dllExt := ".dll"
	exeName := "main.exe"
	if runtime.GOOS == "darwin" {
		dllExt = ".dylib"
		exeName = "main.out"
	}
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	dllCount := 0
	for _, e := range entries {
		if strings.HasSuffix(strings.ToLower(e.Name()), dllExt) {
			dllCount++
		}
	}
	if dllCount != 1 {
		t.Fatalf("expected exactly one module %s, got %d", dllExt, dllCount)
	}
	out, errb, err = runCaptured(t, "", filepath.Join(outDir, exeName), "")
	if err != nil {
		t.Fatalf("DLL build executable failed: %v\nstderr: %s", err, errb)
	}
	if out != want {
		t.Fatalf("DLL case-insensitive require output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
}

func TestRound3N6ModuleDebugInfoAndBreakpoints(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r3Write(t, dir, "lib/m.lu", `local M = {}
function M.fail()
  error("module boom")
end
return M
`)
	r3Write(t, dir, "main.lu", `local m = require("lib/m")
print("start")
m.fail()
`)

	// -debug traceback of an error inside a module function names the module file.
	_, errb, err := runCaptured(t, "", lucc, "", "run", "-debug", dir)
	if err == nil {
		t.Fatal("expected runtime error")
	}
	if !strings.Contains(errb, "runtime error: module boom") {
		t.Fatalf("missing runtime error:\n%s", errb)
	}
	if !strings.Contains(errb, "lib/m.lu:3") {
		t.Fatalf("traceback does not point at module file lib/m.lu:3:\n%s", errb)
	}
	if strings.Contains(errb, "anonymous (main.lu:3)") {
		t.Fatalf("module function frame wrongly reported main.lu:3:\n%s", errb)
	}

	// -trace lines inside the module function use the module file.
	// (The program raises "module boom" at the end, so a non-zero exit is expected.)
	out, errb, _ := runCaptured(t, "", lucc, "", "run", "-trace", dir)
	if out != "start" {
		t.Fatalf("trace run stdout = %q, want start", out)
	}
	if !strings.Contains(errb, "[trace] lib/m.lu:3") {
		t.Fatalf("trace missing module line lib/m.lu:3:\n%s", errb)
	}

	// Breakpoint on the module function hits (module ID form and backslash form).
	for _, bp := range []string{"lib/m.lu:3", `lib\m.lu:3`} {
		// The program raises "module boom" after continuing, so a non-zero exit
		// is expected; the breakpoint/backtrace output is what matters.
		out, errb, _ = runCaptured(t, "", lucc, "b\nc\n", "debug", dir, "-break", bp)
		if out != "start" {
			t.Fatalf("debug %s stdout = %q, want start", bp, out)
		}
		if !strings.Contains(errb, "[breakpoint] lib/m.lu:3") {
			t.Fatalf("debug -break %s did not pause in module:\n%s", bp, errb)
		}
		if !strings.Contains(errb, "(lib/m.lu:3)") {
			t.Fatalf("debug -break %s backtrace missing module frame:\n%s", bp, errb)
		}
	}
}

func TestRound3N20BreakpointPathNormalizationAndParsing(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	file := r3Write(t, dir, "bp.lu", "local x = 1\nprint(x)\n")
	other := t.TempDir()

	// Full path breakpoint (run from another directory).
	out, errb, err := runCaptured(t, other, lucc, "c\n", "debug", file, "-break", file+":1")
	if err != nil {
		t.Fatalf("debug full-path breakpoint failed: %v\nstderr: %s", err, errb)
	}
	if out != "1.000000" || !strings.Contains(errb, "[breakpoint] bp.lu:1") {
		t.Fatalf("full-path breakpoint did not pause: out=%q stderr:\n%s", out, errb)
	}

	// Relative "./bp.lu" breakpoint from the project directory.
	out, errb, err = runCaptured(t, dir, lucc, "c\n", "debug", "bp.lu", "-break", "./bp.lu:1")
	if err != nil {
		t.Fatalf("debug ./bp.lu breakpoint failed: %v\nstderr: %s", err, errb)
	}
	if out != "1.000000" || !strings.Contains(errb, "[breakpoint] bp.lu:1") {
		t.Fatalf("./bp.lu breakpoint did not pause: out=%q stderr:\n%s", out, errb)
	}

	// Trailing junk after the line number is rejected.
	_, errb, err = runCaptured(t, dir, lucc, "c\n", "debug", file, "-break", "bp.lu:1abc")
	if err == nil {
		t.Fatal("breakpoint with trailing junk should be rejected")
	}
	if !strings.Contains(errb, "invalid breakpoint line") {
		t.Fatalf("unexpected error for trailing junk:\n%s", errb)
	}

	// Unmatched breakpoint warns but still runs.
	out, errb, err = runCaptured(t, dir, lucc, "c\n", "debug", file, "-break", "nosuch.lu:2")
	if err != nil {
		t.Fatalf("debug with unmatched breakpoint failed: %v\nstderr: %s", err, errb)
	}
	if out != "1.000000" {
		t.Fatalf("debug unmatched stdout = %q", out)
	}
	if !strings.Contains(errb, "warning: breakpoint") {
		t.Fatalf("expected unmatched breakpoint warning:\n%s", errb)
	}
}

func TestRound3N16NoPhantomDebugTicks(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r3Write(t, dir, "unused.lu", "return 1\n")
	r3Write(t, dir, "main.lu", "local u = require(\"unused\")\nprint(\"hi\")\n")

	// Synthetic module loader must not tick main.lu:1 before the first statement.
	out, errb, err := runCaptured(t, "", lucc, "", "run", "-trace", dir)
	if err != nil {
		t.Fatalf("module trace failed: %v\nstderr: %s", err, errb)
	}
	if out != "hi" {
		t.Fatalf("module trace stdout = %q", out)
	}
	if got := strings.Count(errb, "[trace] main.lu:1"); got != 1 {
		t.Fatalf("main.lu:1 ticked %d times, want 1:\n%s", got, errb)
	}
	out, errb, err = runCaptured(t, "", lucc, "c\nc\n", "debug", dir, "-break", "main.lu:1")
	if err != nil {
		t.Fatalf("module breakpoint run failed: %v\nstderr: %s", err, errb)
	}
	if out != "hi" {
		t.Fatalf("module debug stdout = %q", out)
	}
	if got := strings.Count(errb, "[breakpoint] main.lu:1"); got != 1 {
		t.Fatalf("main.lu:1 breakpoint paused %d times, want 1:\n%s", got, errb)
	}

	// Struct declaration ticks once; constructor internals tick nothing.
	st := r3Write(t, dir, "t16.lu", `struct P { x = 1 }
local p = P.new()
print(p.x)
`)
	out, errb, err = runCaptured(t, "", lucc, "", "run", "-trace", st)
	if err != nil {
		t.Fatalf("struct trace failed: %v\nstderr: %s", err, errb)
	}
	if out != "1.000000" {
		t.Fatalf("struct trace stdout = %q", out)
	}
	for line, want := range map[string]int{
		"[trace] t16.lu:1": 1,
		"[trace] t16.lu:2": 1,
		"[trace] t16.lu:3": 1,
	} {
		if got := strings.Count(errb, line); got != want {
			t.Fatalf("%s ticked %d times, want %d:\n%s", line, got, want, errb)
		}
	}
	if got := strings.Count(errb, "[trace]"); got != 3 {
		t.Fatalf("expected 3 trace ticks, got %d:\n%s", got, errb)
	}
	out, errb, err = runCaptured(t, "", lucc, "c\nc\n", "debug", st, "-break", "t16.lu:1")
	if err != nil {
		t.Fatalf("struct breakpoint run failed: %v\nstderr: %s", err, errb)
	}
	if out != "1.000000" {
		t.Fatalf("struct debug stdout = %q", out)
	}
	if got := strings.Count(errb, "[breakpoint] t16.lu:1"); got != 1 {
		t.Fatalf("struct declaration breakpoint paused %d times, want 1:\n%s", got, errb)
	}
}

func TestRound3N22N23N28ParserStructKeywordsAndFields(t *testing.T) {
	runLuExpect(t, `local struct = 1
local t = { struct = 1, end = 2 }
t.struct = 5
t.end = 6
local function f(struct) return struct + 1 end
print(struct, t.struct, t.end, f(1))
`, "1.000000\t5.000000\t6.000000\t2.000000")
	runLuExpect(t, `function struct() return 7 end
print(struct())
`, "7.000000")
	runLuExpect(t, `struct = 3
print(struct)
`, "3.000000")
	runLuExpect(t, `struct P { struct = 4, x = 1 }
local p = P.new()
print(p.struct, p.x)
`, "4.000000\t1.000000")

	// N23: duplicate field error points at the duplicate field token.
	_, err := codegen.ParseSource("struct P {\n  x = 1,\n  y = 2,\n  x = 3\n}\n")
	if err == nil {
		t.Fatal("expected duplicate struct field error")
	}
	if !strings.Contains(err.Error(), "4:3") || !strings.Contains(err.Error(), `duplicate struct field "x"`) {
		t.Fatalf("duplicate struct field error should point at 4:3, got: %v", err)
	}

	// N28: brace/paren form fields separated by newlines without commas.
	runLuExpect(t, `struct P {
  x = 1
  y = 2
  z = 3
}
struct Q {
  a = 10,
  b = 20,
  c = 30,
}
struct R { p = 1 q = 2 }
struct S do
  x = 1
  y = 2
end
local p = P.new()
local q = Q.new()
local r = R.new()
local s = S.new()
print(p.x + p.y + p.z, q.a + q.b + q.c, r.p + r.q, s.x + s.y)
`, "6.000000\t60.000000\t3.000000\t3.000000")
}

func TestRound3N15DiagnosticFileContext(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r3Write(t, dir, "m.lu", `local M = {}
function M.f()
  return 1
end
local x = 1 + "oops"
return M
`)
	r3Write(t, dir, "main.lu", "local m = require(\"m\")\nprint(m.f())\n")

	// Compile-time type error in a module identifies the module file.
	_, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err == nil {
		t.Fatal("expected semantic error for module type error")
	}
	if !strings.Contains(errb, "m.lu") || !strings.Contains(errb, "type error") {
		t.Fatalf("module semantic error lacks module file context:\n%s", errb)
	}

	// Main-file parse errors are prefixed with the entry path.
	dir2 := t.TempDir()
	r3Write(t, dir2, "main.lu", "local = 1\n")
	_, errb, err = runCaptured(t, "", lucc, "", "run", dir2)
	if err == nil {
		t.Fatal("expected parse error")
	}
	if !strings.Contains(errb, "main.lu: parse error at 1") {
		t.Fatalf("main parse error lacks entry path prefix:\n%s", errb)
	}

	// Main-file semantic errors identify the entry file.
	dir3 := t.TempDir()
	r3Write(t, dir3, "main.lu", "local x = 1 + \"oops\"\nprint(x)\n")
	_, errb, err = runCaptured(t, "", lucc, "", "run", dir3)
	if err == nil {
		t.Fatal("expected semantic error")
	}
	if !strings.Contains(errb, "main.lu") || !strings.Contains(errb, "type error") {
		t.Fatalf("main semantic error lacks file context:\n%s", errb)
	}
}

