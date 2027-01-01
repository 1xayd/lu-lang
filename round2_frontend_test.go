package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lu/codegen"
)

func frontendNormalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}

// compileLuSource compiles Lu source through the normal frontend + C backend
// (using the host C compiler via compileC) and runs the resulting program.
func compileLuSource(t *testing.T, src string) (string, error) {
	t.Helper()
	csrc, err := codegen.CompileToC(src)
	if err != nil {
		return "", err
	}
	dir := t.TempDir()
	name := "prog"
	if runtime.GOOS == "windows" {
		name = "prog.exe"
	}
	out := filepath.Join(dir, name)
	if err := compileC(csrc, out, false); err != nil {
		return "", err
	}
	cmd := exec.Command(out)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("run failed: %v\nstderr: %s", err, stderr.String())
	}
	return stdout.String(), nil
}

func runLuExpect(t *testing.T, src, want string) {
	t.Helper()
	got, err := compileLuSource(t, src)
	if err != nil {
		t.Fatalf("source failed:\n%s\nerr: %v", src, err)
	}
	if frontendNormalize(got) != want {
		t.Fatalf("source:\n%s\nwant output %q, got %q", src, want, frontendNormalize(got))
	}
}

func TestSplitCommandLine(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"gcc", []string{"gcc"}},
		{"ccache gcc", []string{"ccache", "gcc"}},
		{"gcc -m32", []string{"gcc", "-m32"}},
		{"  gcc   -m32  ", []string{"gcc", "-m32"}},
		{`"C:\Program Files\LLVM\bin\clang.exe" -O2`, []string{`C:\Program Files\LLVM\bin\clang.exe`, "-O2"}},
		{`gcc -DNAME="a b"`, []string{"gcc", "-DNAME=a b"}},
		{`gcc -DNAME='a b'`, []string{"gcc", "-DNAME=a b"}},
		{`C:\msys64\ucrt64\bin\gcc.exe -m32`, []string{`C:\msys64\ucrt64\bin\gcc.exe`, "-m32"}},
		{`gcc -DMSG=\"hi\"`, []string{"gcc", `-DMSG="hi"`}},
		{"", nil},
		{"   \t ", nil},
	}
	for _, tc := range cases {
		got := splitCommandLine(tc.in)
		if len(got) != len(tc.want) {
			t.Errorf("splitCommandLine(%q) = %#v, want %#v", tc.in, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("splitCommandLine(%q) = %#v, want %#v", tc.in, got, tc.want)
				break
			}
		}
	}
}

func TestCompileCWithCCArguments(t *testing.T) {
	if _, err := exec.LookPath("gcc"); err != nil {
		t.Skip("gcc not available")
	}
	t.Setenv("LU_NO_PLUGIN", "1")
	src := `int main(void) {
#ifndef SUBA_CC_FLAG
#error CC_ARGS_MISSING
#endif
return 0;
}
`
	for _, cc := range []string{"gcc -DSUBA_CC_FLAG", `"gcc" -DSUBA_CC_FLAG`} {
		t.Run(cc, func(t *testing.T) {
			t.Setenv("CC", cc)
			out := filepath.Join(t.TempDir(), "ccargs.exe")
			if err := compileC(src, out, false); err != nil {
				t.Fatalf("compileC with CC=%q failed: %v", cc, err)
			}
			if _, err := os.Stat(out); err != nil {
				t.Fatalf("compileC with CC=%q did not produce output: %v", cc, err)
			}
		})
	}
}

func TestCompileCReportsRealDiagnostics(t *testing.T) {
	if _, err := exec.LookPath("gcc"); err != nil {
		t.Skip("gcc not available")
	}
	t.Setenv("CC", "")
	t.Setenv("LU_NO_PLUGIN", "1")
	out := filepath.Join(t.TempDir(), "bad.exe")
	err := compileC("int main(void) { return SUBA_REAL_COMPILER_FAILURE; }\n", out, false)
	if err == nil {
		t.Fatal("expected compileC to fail on invalid C")
	}
	msg := err.Error()
	if !strings.Contains(msg, "SUBA_REAL_COMPILER_FAILURE") {
		t.Fatalf("compiler diagnostic lost, got: %s", msg)
	}
	if !strings.Contains(msg, "gcc") {
		t.Fatalf("error should identify the failing compiler, got: %s", msg)
	}
	if strings.HasPrefix(msg, "all C compilers failed: ") &&
		!strings.Contains(msg, "C compiler gcc failed") &&
		strings.Contains(msg, "not found") {
		t.Fatalf("real compiler failure was masked by missing compiler: %s", msg)
	}
}

func TestCompileCNoCompilerFound(t *testing.T) {
	t.Setenv("CC", "")
	t.Setenv("LU_NO_PLUGIN", "1")
	t.Setenv("PATH", t.TempDir())
	out := filepath.Join(t.TempDir(), "none.exe")
	err := compileC("int main(void) { return 0; }\n", out, false)
	if err == nil {
		t.Fatal("expected failure with no compilers on PATH")
	}
	if !strings.Contains(err.Error(), "no C compiler found") {
		t.Fatalf("expected 'no C compiler found', got: %v", err)
	}
}

func TestPluginDoesNotSearchCWD(t *testing.T) {
	ext := "so"
	if runtime.GOOS == "windows" {
		ext = "dll"
	}
	if exe, err := os.Executable(); err == nil {
		adj := filepath.Join(filepath.Dir(exe), "plugin", "lu_opt."+ext)
		if _, err := os.Stat(adj); err == nil {
			t.Skip("test binary already has an adjacent plugin")
		}
	}
	tmp := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tmp, "plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Place a plugin in the current working directory; it must be ignored.
	for _, name := range []string{"lu_opt.dll", "lu_opt.so"} {
		if err := os.WriteFile(filepath.Join(tmp, "plugin", name), []byte("not a real plugin"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWD)

	t.Setenv("LU_NO_PLUGIN", "")
	t.Setenv("LU_PLUGIN", "")
	flags, explicit := luPluginFlags()
	if explicit || len(flags) != 0 {
		t.Fatalf("cwd plugin must not be discovered: flags=%v explicit=%v", flags, explicit)
	}

	// Explicit LU_PLUGIN still works.
	explicitPath := filepath.Join(tmp, "custom_plugin."+ext)
	if err := os.WriteFile(explicitPath, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LU_PLUGIN", explicitPath)
	flags, explicit = luPluginFlags()
	if !explicit {
		t.Fatalf("LU_PLUGIN should mark plugin as explicit: flags=%v", flags)
	}
	joined := strings.Join(flags, " ")
	abs, _ := filepath.Abs(explicitPath)
	if !strings.Contains(joined, "-fplugin="+abs) || !strings.Contains(joined, "-DLU_PLUGIN=1") {
		t.Fatalf("unexpected explicit plugin flags: %v", flags)
	}
}

func TestRound2R1NestedFunctionNewlines(t *testing.T) {
	runLuExpect(t, `local f = function() return
  print("A") end
f()
local t = { g = function() return
  print("B") end }
t.g()
print("ok")
`, "ok")
	runLuExpect(t, `local t = { f = function() return
  local x = 1 end }
print(t.f() == nil)
`, "true")
	runLuExpect(t, `local function invoke(fn) return fn() end
print(invoke(function() return
  print("dead") end) == nil)
`, "true")
	runLuExpect(t, `local g = function() print("G") end
local function run(cb) cb() end
run(function()
  print("A")
  (g)()
end)
`, "A\nG")
	// Newlines inside call arguments, index expressions and table constructors
	// are whitespace.
	runLuExpect(t, `local t = {
  a = 1,
  b = 2,
}
print(t[
"a"
], t.b)
`, "1.000000\t2.000000")
}

func TestRound2R12LongCommentNewlineRuntime(t *testing.T) {
	runLuExpect(t, `local function f() return --[[
comment]] print("A") end
f()
print("ok")
`, "ok")
	runLuExpect(t, `local function g() return --[=[
multi
line]=] print("B") end
print(g() == nil)
`, "true")
}

func TestRound2R14BlankLinePostfixChainRuntime(t *testing.T) {
	runLuExpect(t, `local t = { m = function(self) return 5 end }
local r = t


:m()
print(r)
`, "5.000000")
	for _, bad := range []string{
		"local x\n= 5\n",
		"local x = 1 print(x)\n",
		"print(1) print(2)\n",
		"x = 1 y = 2\n",
		"f(1,;2)\n",
		"f(1;2)\n",
		"local t = {1,;2}\n",
	} {
		if _, err := codegen.ParseSource(bad); err == nil {
			t.Errorf("expected parse error for %q", bad)
		}
	}
}

func TestRound2R15CRLineEndingsRuntime(t *testing.T) {
	runLuExpect(t, "print(1)\r-- comment\rprint(2)\r", "1.000000\n2.000000")
	runLuExpect(t, "local function f() return\rprint(\"side\") end\rprint(f() == nil)\r", "true")
}

func TestRound2R16RawNULRejected(t *testing.T) {
	for _, src := range []string{
		"print(\"a\x00b\")\n",
		"print('a\x00b')\n",
		"-- comment\x00\nprint(1)\n",
		"--[[ long\x00comment ]]\nprint(1)\n",
	} {
		_, err := codegen.ParseSource(src)
		if err == nil {
			t.Errorf("expected NUL lex error for %q", src)
			continue
		}
		if !strings.Contains(err.Error(), "NUL") {
			t.Errorf("error for %q = %q, want NUL lex error", src, err.Error())
		}
	}
	// Escaped NULs remain valid.
	runLuExpect(t, "print(#\"\\0\", #\"\\x00\")\n", "1.000000\t1.000000")
}

func TestRound2R17TokenPositionsRuntime(t *testing.T) {
	_, err := codegen.ParseSource("local\n")
	if err == nil {
		t.Fatal("expected parse error for `local` followed by newline")
	}
	if !strings.Contains(err.Error(), "1:6") {
		t.Fatalf("error %q should report line 1 column 6", err.Error())
	}
}

func TestRound2R18UnicodeIdentifiersRuntime(t *testing.T) {
	runLuExpect(t, "local café = 40\nlocal naïveté = 2\nprint(café + naïveté)\n", "42.000000")
}

func TestRound2R19Int64MinPowerRuntime(t *testing.T) {
	runLuExpect(t, `print(-2 ^ 2)
print(-9223372036854775808 ^ 2 == -(9223372036854775808 ^ 2))
print(math.type(-9223372036854775808))
`, "-4.000000\ntrue\ninteger")
}

func TestRound2R20GenericForIteratorRejected(t *testing.T) {
	for _, src := range []string{
		"local t = {1}\nfor k, v in next(t) do print(k) end\n",
		"local t = {1}\nfor k, v in foo(t) do print(k) end\n",
		"local t = {1}\nfor k, v in t do print(k) end\n",
	} {
		_, err := codegen.ParseSource(src)
		if err == nil {
			t.Errorf("expected error for %q", src)
			continue
		}
		if !strings.Contains(err.Error(), "unsupported generic-for iterator") {
			t.Errorf("error for %q = %q", src, err.Error())
		}
	}
	runLuExpect(t, "local t = {10, 20}\nfor i, v in ipairs(t) do print(i, v) end\n", "1.000000\t10.000000\n2.000000\t20.000000")
}

func TestRound2CompileTolerantInputsRuntime(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"bom", "\xef\xbb\xbfprint(\"bom\")\n", "bom"},
		{"invalid utf8 string", "local s = \"\xff\xfe\"\nprint(#s)\n", "2.000000"},
		{"crlf continuation", "print(\"a\\\r\nb\")\n", "ab"},
		{"newlines in call args", "print(1\n, 2)\n", "1.000000\t2.000000"},
		{"semicolon table fields", "local t = {1; 2; x = 3}\nprint(t[1], t[2], t.x)\n", "1.000000\t2.000000\t3.000000"},
		{"overflowing float literal", "local x = 1e999\nprint(x > 0)\n", "true"},
		{"int64 min literal", "local y = -9223372036854775808\nprint(y // 2, y & 1)\n", "-4611686018427387904.000000\t0.000000"},
		{"function roundtrip", "local f = function() return 1 end\nlocal g = f\nprint(g())\n", "1.000000"},
		{"assert returns arg", "print(assert(5))\n", "5.000000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runLuExpect(t, tc.src, tc.want)
		})
	}
}
