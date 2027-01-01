package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRound2CompileErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"top-level return", "print(1)\nreturn\nprint(2)", "return outside function"},
		{"pairs non-table", "local x = 5\nfor k in pairs(x) do print(k) end", "pairs() expects a table"},
		{"ipairs string", "for i, v in ipairs(\"abc\") do print(i) end", "ipairs() expects a table"},
		{"numeric for string bounds", "for i = \"a\", 3 do print(i) end", "numeric for loop requires numeric bounds"},
		{"string index bool", "local s = \"abc\"\nprint(s[true])", "string index must be an integer"},
		{"paren assignment target", "local x = 1\n(x) = 2", "invalid assignment"},
		{"string char string", "print(string.char(\"x\"))", "string.char"},
		{"string sub bool", "print(string.sub(\"abc\", true))", "string.sub"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CompileToC(tc.src)
			if err == nil {
				t.Fatalf("expected compile error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
		})
	}
}

func TestRound2GlobalsBoxedAndDynamic(t *testing.T) {
	src := "print(gi)\ngi = 5\nprint(\"pre\" .. gs)\ngs = \"a\"\nprint(gt[1])\ngt = {5}\n"
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gi", "gs", "gt"} {
		g := r.globals[name]
		if g == nil || g.Type.K != KAny {
			t.Fatalf("global %s type = %v, want any", name, g)
		}
	}
	c, err := CompileToC(src)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, "static Val g_") || strings.Contains(c, "static int64_t g_") {
		t.Fatalf("globals must be emitted as boxed Val statics")
	}
}

func TestRound2EscapedParametersStayDynamic(t *testing.T) {
	src := `local function f(x) return x + 1 end
print(f(1))
local box = {f}
print(box[1](2.5))
local function fib(n)
  if n < 2 then return n end
  return fib(n - 1) + fib(n - 2)
end
print(fib(10))
`
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	var f, fib *FuncInfo
	for _, fn := range r.funcs {
		switch fn.Name {
		case "f":
			f = fn
		case "fib":
			fib = fn
		}
	}
	if f == nil || !f.Escaped {
		t.Fatalf("f should be marked escaped")
	}
	if f.Params[0].Type.K != KAny {
		t.Fatalf("escaped f param type = %v, want any", f.Params[0])
	}
	if fib == nil || fib.Escaped {
		t.Fatalf("fib should not be marked escaped")
	}
	if fib.Params[0].Type.K != KInt {
		t.Fatalf("fib param type = %v, want integer (fast path)", fib.Params[0].Type)
	}
}

func TestRound2CodegenShapes(t *testing.T) {
	// R30: string indexing through an Any index must emit rt_str_char.
	c, err := CompileToC("local s = \"abc\"\nlocal b = {2}\nlocal i = b[1]\nprint(s[i][1])\n")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, "rt_str_char") {
		t.Fatalf("expected string indexing to emit rt_str_char")
	}
	// R24/R27: logical constant folding and heterogeneous values compile.
	for _, src := range []string{
		"local t = {}\nt[true and 1] = 5\nprint(t[1])\n",
		"local t = {}\nt[1.5 and 9007199254740993] = 7\nprint(t[9007199254740993])\n",
		"local x = 1.5\nlocal y = x and 2\nprint(math.type(y), y)\n",
		"local z = 9007199254740993\nlocal w = z or 2.5\nprint(math.type(w), w == z)\n",
	} {
		if _, err := CompileToC(src); err != nil {
			t.Fatalf("compile failed for %q: %v", src, err)
		}
	}
	// R34: table method names go through field-first runtime dispatch.
	c, err = CompileToC("local t = {sort = function(self) return 1 end}\nprint(t:sort())\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(c, "rt_table_method_dispatch") < 2 {
		t.Fatalf("expected table method call to use runtime field-first dispatch")
	}
	// R5: dynamic numeric-for compiles; static non-numeric is rejected above.
	if _, err := CompileToC("for i = 1, tonumber(\"3\") do print(i) end\n"); err != nil {
		t.Fatal(err)
	}
}

func buildRound2Lucc(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "lucc_r2b.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(dir, "lucc_r2b")
	}
	build := exec.Command("go", "build", "-o", exe, ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build temp lucc: %v\n%s", err, out)
	}
	return exe
}

func TestRound2ParenBuiltins(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping runtime paren tests in short mode")
	}
	exe := buildRound2Lucc(t)
	src := `(print)(1)
print((tostring)(5))
print((string.char)(65, 66))
print((math.max)(1, 5))
print((math).pi)
print((table.concat)({1, 2}, "-"))
print(((math)).pi)
print((((string.char)))(65, 66))
local function add(a, b) return a + b end
print((add)(2, 3), ((add))(4, 5))
print((math).maxinteger == math.maxinteger)
`
	dir := t.TempDir()
	p := filepath.Join(dir, "r2_paren.lu")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "run", p)
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("run failed: %v stderr=%q", err, errb.String())
	}
	want := "1.000000\n5.000000\nAB\n5.000000\n3.141593\n1.000000-2.000000\n3.141593\nAB\n5.000000\t9.000000\ntrue"
	if got := strings.TrimSpace(strings.ReplaceAll(out.String(), "\r\n", "\n")); got != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, got)
	}
}

func TestRound2RuntimeErrorsAndOrder(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping runtime error tests in short mode")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "lucc_r2b.exe")
	if runtime.GOOS != "windows" {
		exe = filepath.Join(dir, "lucc_r2b")
	}
	build := exec.Command("go", "build", "-o", exe, ".")
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build temp lucc: %v\n%s", err, out)
	}
	cases := []struct {
		name    string
		src     string
		wantErr string
		wantOut string
	}{
		{"R4 fractional string.sub", "local t = {1.5}\nprint(string.sub(\"abc\", t[1]))\n", "number has no integer representation", ""},
		{"R4 fractional string.char", "print(string.char(65.5))\n", "number has no integer representation", ""},
		{"R7 format %d fractional", "print(string.format(\"%d\", 3.9))\n", "number has no integer representation", ""},
		{"R7 format %c range", "print(string.format(\"%c\", 256))\n", "value out of range", ""},
		{"R7 math.ult fractional", "local t = {2.5}\nprint(math.ult(t[1], 3))\n", "number has no integer representation", ""},
		{"R21 dynamic min string", "local t = {\"a\"}\nprint(math.min(t[1], 2))\n", "math.min expects number", ""},
		{"R8 dynamic pairs non-table", "local x = 5\nlocal b = {x}\nfor k in pairs(b[1]) do print(k) end\n", "expected table", ""},
		{"R33 eager string.char error", "local function s() print(\"side\"); return 65 end\nprint(string.char(256, s()))\n", "string.char expects value in range", "side"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".lu")
			if err := os.WriteFile(p, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(exe, "run", p)
			var out, errb strings.Builder
			cmd.Stdout = &out
			cmd.Stderr = &errb
			err := cmd.Run()
			if err == nil {
				t.Fatalf("expected nonzero exit; stdout=%q stderr=%q", out.String(), errb.String())
			}
			if !strings.Contains(errb.String(), tc.wantErr) {
				t.Fatalf("stderr %q does not contain %q", errb.String(), tc.wantErr)
			}
			if tc.wantOut != "" && !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stdout %q missing %q", out.String(), tc.wantOut)
			}
		})
	}
}
