package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lu/codegen"
)

func TestBugReportCompileErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"C10 string.sub int", `print(string.sub(123, 1, 2))`, "string.sub"},
		{"C10 string.rep str count", `print(string.rep("ab", "x"))`, "string.rep"},
		{"C10 table.insert int", `print(table.insert(5, 1))`, "table.insert"},
		{"C10 math.min string", `print(math.min("a", 1))`, "math.min"},
		{"C10 string.upper nil", `print(string.upper(nil))`, "string.upper"},
		{"C10 string index", "local s = \"abc\"\nprint(s[\"x\"])", "string index"},
		{"C10 string.char arg", `print(string.char("x"))`, "string.char"},
		{"C10 table.sort comparator", `table.sort({1, 2}, 5)`, "comparator"},
		{"C10 string.format fmt", `print(string.format(123))`, "string.format"},
		{"H3 break in closure", "while true do\n local f = function() break end\n break\nend", "break outside loop"},
		{"H3 continue in closure", "for i=1,2 do\n local f = function() continue end\n break\nend", "continue outside loop"},
		{"H6 string +=", "local s = \"a\"\ns += \"b\"", "arithmetic on string"},
		{"M2 malformed 12abc", "local x = 12abc", "malformed number"},
		{"M2 malformed 1_000", "local x = 1_000", "malformed number"},
		{"M2 malformed 0x1G", "local x = 0x1G", "malformed number"},
		{"M2 malformed 1.5.5", "local x = 1.5.5", "malformed number"},
		{"M3 table error names", "local t = {1 2}", "expected }"},
		{"M5 unterminated comment", "--[[ unterminated\nprint(1)", "unterminated long comment"},
		{"M8 NUL source", "print(1)\x00print(2)", "NUL"},
		{"M9 paren target", "local x = 1\n(x) = 2", "invalid assignment"},
		{"M9 expr stmt", "1 + 2", "not a statement"},
		{"table.unpack bad index", `print(table.unpack({1, 2}, "x"))`, "integer"},
		{"select bad format", `print(select("x", 2))`, "format"},
		{"unterminated string", `print("abc)`, "unterminated string"},
		{"bad escape", `print("\q")`, "bad escape"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := codegen.CompileToC(tc.src)
			if err == nil {
				t.Fatalf("expected compile error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.want)
			}
			if tc.name == "M3 table error names" && strings.Contains(err.Error(), "expected 63") {
				t.Fatalf("diagnostic leaked numeric token id: %q", err.Error())
			}
		})
	}
}

func TestCompileTolerantInputs(t *testing.T) {
	// Inputs that must compile cleanly after the lexer/parser fixes. Execute
	// them too so wrong runtime results are caught, not just compile errors.
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"utf8 bom", "\xef\xbb\xbfprint(\"bom\")\n", "bom"},
		{"raw invalid utf8 in string", "local s = \"\xff\xfe\"\nprint(#s)\n", "2.000000"},
		{"crlf line continuation", "print(\"a\\\r\nb\")\n", "ab"},
		{"newline in call args", "print(1\n, 2)\n", "1.000000\t2.000000"},
		{"semicolon table separator", "local t = {1; 2; x = 3}\nprint(t[1], t[2], t.x)\n", "1.000000\t2.000000\t3.000000"},
		{"overflowing float literal", "local x = 1e999\nprint(x > 0)\n", "true"},
		{"int64 min literal", "local y = -9223372036854775808\nprint(y // 2, y & 1)\n", "-4611686018427387904.000000\t0.000000"},
		{"function literal roundtrip", "local f = function() return 1 end\nlocal g = f\nprint(g())\n", "1.000000"},
		{"assert return value", "print(assert(5))\n", "5.000000"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := codegen.CompileToC(tc.src); err != nil {
				t.Fatalf("failed to compile: %v", err)
			}
			got, err := compileLuSource(t, tc.src)
			if err != nil {
				t.Fatalf("failed to run: %v", err)
			}
			if normalizeOutput(got) != tc.want {
				t.Fatalf("output %q, want %q", normalizeOutput(got), tc.want)
			}
		})
	}
}

func TestBugReportRuntimeErrorsAndCLI(t *testing.T) {
	lucc := "lucc_regtest.exe"
	build := exec.Command("go", "build", "-o", lucc, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build lucc: %v\n%s", err, out)
	}
	defer os.Remove(lucc)
	luccAbs, err := filepath.Abs(lucc)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	writeSrc := func(name, src string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := func(path string) (int, string, string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, luccAbs, "run", path)
		var out, errb bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errb
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				return 1, out.String(), errb.String(), err
			}
		}
		return code, out.String(), errb.String(), nil
	}

	closedPath := filepath.ToSlash(filepath.Join(dir, "closed_io.txt"))
	runtimeCases := []struct {
		name    string
		src     string
		want    string
		wantOut string
	}{
		{"string.char range", `print(string.char(256))`, "string.char expects value in range", ""},
		{"nil table key", "local t = {}\nt[nil] = 1", "table index is nil", ""},
		{"nan table key", "local w = {}\nw[0.0/0.0] = \"nan\"", "table index is NaN", ""},
		{"zero for step", "for i = 1, 3, 0 do print(i) end", "for step is zero", ""},
		{"float zero for step", "for i = 1.0, 3.0, 0.0 do print(i) end", "for step is zero", ""},
		{"division by zero", "print(1 // 0)", "division by zero", ""},
		{"modulo zero", "print(1 % 0)", "division by zero", ""},
		{"floor out of range", "print(math.floor(1e20))", "number has no integer representation", ""},
		{"round nan", "print(math.round(0.0/0.0))", "number has no integer representation", ""},
		{"missing typed arg", "local function f(s) return #s end\nprint(f())", "bad length", ""},
		{"remove out of bounds", "local a = {10, 20}\ntable.remove(a, 5)", "position out of bounds", ""},
		{"insert out of bounds", "local a = {10, 20}\ntable.insert(a, 0, 1)", "position out of bounds", ""},
		{"string.rep overflow", `print(string.rep("ab", math.maxinteger))`, "string too long", ""},
		{"format width limit", `print(string.format("%1000000d", 1))`, "format width too large", ""},
		{"format missing arg", `print(string.format("%d"))`, "not enough arguments for format", ""},
		{"format invalid spec", `print(string.format("%y", 1))`, "invalid format conversion", ""},
		{"format length modifier", `print(string.format("%ld", 1))`, "length modifiers", ""},
		{"dynamic type error", `local box = {function(x) return x + 1 end}` + "\nprint(box[1](\"s\"))", "expected integer", ""},
		{"nil arithmetic", "local t = {}\nprint(t[1] + 1)", "expected number", ""},
		{"assert message", `assert(false, "custom msg")`, "custom msg", ""},
		{"error number", `error(123)`, "123.000000", ""},
		{"closed file read", `local p = "` + closedPath + `"
local f = io.open(p, "w")
io.close(f)
local g = io.open(p, "r")
io.close(g)
print(io.read(g, 5))`, "io.read expects an open file", ""},
	}
	for _, tc := range runtimeCases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeSrc(strings.ReplaceAll(tc.name, " ", "_")+".lu", tc.src)
			code, out, errs, err := run(p)
			if err != nil {
				t.Fatalf("run: %v stderr=%q", err, errs)
			}
			if code == 0 {
				t.Fatalf("expected nonzero exit; stdout=%q stderr=%q", out, errs)
			}
			if !strings.Contains(errs, tc.want) {
				t.Fatalf("stderr %q does not contain %q (stdout=%q)", errs, tc.want, out)
			}
			if tc.wantOut != "" && !strings.Contains(out, tc.wantOut) {
				t.Fatalf("stdout %q missing %q", out, tc.wantOut)
			}
		})
	}

	// os.exit([code]) default and explicit exit codes.
	exit0 := writeSrc("exit0.lu", "os.exit()\n")
	if code, _, errs, err := run(exit0); err != nil || code != 0 {
		t.Fatalf("os.exit() code=%d err=%v stderr=%q", code, err, errs)
	}
	exit7 := writeSrc("exit7.lu", "os.exit(7)\n")
	if code, _, _, err := run(exit7); err != nil || code != 7 {
		t.Fatalf("os.exit(7) code=%d err=%v, want 7", code, err)
	}

	// FFI handle invalidation after ffi.close.
	if runtime.GOOS == "windows" {
		ffiClose := writeSrc("ffi_close.lu", `local lib = ffi.load("kernel32.dll")
local fn = ffi.sym(lib, "GetTickCount64")
print(type(fn), ffi.call_i(fn) > 0)
ffi.close(lib)
print(ffi.sym(lib, "GetTickCount64"))
`)
		code, out, errs, err := run(ffiClose)
		if err != nil {
			t.Fatalf("run ffi_close: %v", err)
		}
		if code == 0 {
			t.Fatalf("closed ffi handle should fail; stdout=%q", out)
		}
		if !strings.Contains(errs, "ffi.sym expects a loaded library") {
			t.Fatalf("unexpected ffi error: %q (stdout=%q)", errs, out)
		}
	}

	// CLI build/runbytecode roundtrip.
	bcSrc := writeSrc("bc.lu", `print("bc-ok")`+"\n")
	bcPath := filepath.Join(dir, "bc.lubc")
	cmd := exec.Command(luccAbs, "build", bcSrc, "-o", bcPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("lucc build: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd = exec.CommandContext(ctx, luccAbs, "runbytecode", bcPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("lucc runbytecode: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "bc-ok" {
		t.Fatalf("runbytecode output %q", out)
	}

	// M15: a failing first compiler (CC) must fall back to the next candidate.
	fakeCC := "false"
	if runtime.GOOS == "windows" {
		fakeCC = "where" // exists on PATH, exits nonzero for compiler flags
	}
	fbExe := filepath.Join(dir, "fallback.exe")
	cmd = exec.Command(luccAbs, "compile", bcSrc, "-o", fbExe)
	cmd.Env = append(os.Environ(), "CC="+fakeCC)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compiler fallback failed with CC=%s: %v\n%s", fakeCC, err, out)
	}
	if _, err := os.Stat(fbExe); err != nil {
		t.Fatalf("fallback executable missing: %v", err)
	}
}
