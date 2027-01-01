package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lu/ast"
)

func round3LocalType(t *testing.T, src, name string) Type {
	t.Helper()
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range r.mainFn.Locals {
		if s.Name == name {
			return s.Type
		}
	}
	t.Fatalf("local %q not found in resolved program", name)
	return Type{}
}

func TestRound3A3ClampInference(t *testing.T) {
	I, F, A, U := Type{K: KInt}, Type{K: KFloat}, Type{K: KAny}, Type{K: KUnknown}
	cases := []struct {
		name string
		ts   []Type
		want TypeKind
	}{
		{"all ints", []Type{I, I, I}, KInt},
		{"first int rest float", []Type{I, F, F}, KFloat},
		{"first int lo float hi int", []Type{I, F, I}, KFloat},
		{"float middle", []Type{I, F, I}, KFloat},
		{"float high", []Type{I, I, F}, KFloat},
		{"float first", []Type{F, I, I}, KFloat},
		{"any first", []Type{A, I, I}, KAny},
		{"any middle", []Type{I, A, I}, KAny},
		{"any high", []Type{I, F, A}, KAny},
		{"unknown high", []Type{I, I, U}, KAny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := builtinReturn("math.clamp", tc.ts)
			if got.K != tc.want {
				t.Fatalf("builtinReturn(math.clamp, %v) = %v, want %v", tc.ts, got, Type{K: tc.want})
			}
		})
	}

	if got := round3LocalType(t, "local r = math.clamp(5, 1.0, 10.5)\nprint(r)\n", "r"); got.K != KFloat {
		t.Fatalf("mixed clamp local type = %v, want float", got)
	}
	if got := round3LocalType(t, "local r = math.clamp(15, 0, 10)\nprint(r)\n", "r"); got.K != KInt {
		t.Fatalf("integer clamp local type = %v, want integer", got)
	}
	if got := round3LocalType(t, "local t = {1.5}\nlocal r = math.clamp(0, t[1], 10)\nprint(r)\n", "r"); got.K != KAny {
		t.Fatalf("dynamic clamp local type = %v, want any", got)
	}
}

func TestRound3A3GlobalBuiltinShadow(t *testing.T) {
	src := `function debug(x) return x + 1 end
print(debug(4))
buffer = 5; print(buffer)
thread = {}; thread.x = 5; print(thread.x)
gc = 5; gc = gc + 1; print(gc)
require = 5; print(require)
`
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	for _, name := range []string{"debug", "buffer", "thread", "gc", "require"} {
		if r.globals[name] == nil {
			t.Fatalf("global %q was not created", name)
		}
	}
	for v, name := range r.builtinRef {
		if name == "debug" || name == "buffer" || name == "thread" || name == "gc" || name == "require" {
			t.Fatalf("builtinRef still marks %q at %v", name, v)
		}
	}
	if _, err := CompileToC(src); err != nil {
		t.Fatalf("compile failed: %v", err)
	}

	// All builtin namespace names can be shadowed by user globals.
	all := "math = 1; string = 2; table = 3; os = 4; io = 5; ffi = 6\nprint(math + string + table + os + io + ffi)\n"
	if _, err := CompileToC(all); err != nil {
		t.Fatalf("compile with shadowed namespaces failed: %v", err)
	}

	// Read-before-assignment resolves to the user global (nil before assignment).
	before := "print(debug)\ndebug = 5\nprint(debug)\n"
	prog, err = ParseSource(before)
	if err != nil {
		t.Fatal(err)
	}
	r, err = ResolveProgram(prog)
	if err != nil {
		t.Fatalf("resolve read-before-assign failed: %v", err)
	}
	if r.globals["debug"] == nil {
		t.Fatal("global debug missing after later assignment")
	}
	if _, err := CompileToC(before); err != nil {
		t.Fatalf("compile read-before-assign failed: %v", err)
	}

	// Local shadow still works and does not create a global.
	sh := `local debug = function(x) return x * 2 end
local require = 7
print(debug(4), require)
`
	prog, err = ParseSource(sh)
	if err != nil {
		t.Fatal(err)
	}
	r, err = ResolveProgram(prog)
	if err != nil {
		t.Fatalf("resolve local shadow failed: %v", err)
	}
	if r.globals["debug"] != nil || r.globals["require"] != nil {
		t.Fatalf("local shadow created globals: debug=%v require=%v", r.globals["debug"], r.globals["require"])
	}
	if _, err := CompileToC(sh); err != nil {
		t.Fatalf("compile local shadow failed: %v", err)
	}
}

func TestRound3A3ValidationPositions(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"main arithmetic", "local a = 1\nlocal x = a + \"oops\"\nprint(x)\n", "main.lu:2: type error: arithmetic on integer and string"},
		{"nested function", "local f = function()\n  return 1 + \"x\"\nend\nprint(f())\n", "main.lu:2: type error: arithmetic on integer and string"},
		{"local function", "local function g()\n  return 1 + \"x\"\nend\nprint(g())\n", "main.lu:2: type error: arithmetic on integer and string"},
		{"builtin arg", "print(string.sub(\"a\", true))\n", "main.lu:1: type error: string.sub argument 2 must be an integer, got boolean"},
		{"break outside loop", "print(1)\nbreak\n", "main.lu:2: semantic error: break outside loop"},
		{"duplicate local", "local x = 1\nlocal x = 2\n", "main.lu:2: semantic error: local \"x\" already declared"},
		{"top-level return", "print(1)\nreturn\n", "main.lu:2: semantic error: return outside function"},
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

	// Custom file name passed via CompileOptions is used for diagnostics.
	prog, err := ParseSource("local a = 1\nlocal x = a + \"bad\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CompileASTToC(prog, CompileOptions{File: "custom/path.lu"}); err == nil ||
		!strings.Contains(err.Error(), "custom/path.lu:2: type error: arithmetic on integer and string") {
		t.Fatalf("custom-file diagnostic = %v", err)
	}

	// Multi-module project diagnostics identify the failing module file/line.
	dir := t.TempDir()
	mSrc := "local a = 1\nlocal b = 2\nlocal c = 3\nlocal d = 4\nlocal e = 5\nlocal x = 1 + \"oops\"\nreturn {}\n"
	if err := os.WriteFile(filepath.Join(dir, "m.lu"), []byte(mSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	mainSrc := "local m = require(\"m\")\nprint(m)\n"
	if err := os.WriteFile(filepath.Join(dir, "main.lu"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, err := LoadProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CompileProjectToC(proj); err == nil ||
		!strings.Contains(err.Error(), "m.lu:6: type error: arithmetic on integer and string") {
		t.Fatalf("module diagnostic = %v, want m.lu:6 type error", err)
	}

	// Module diagnostic for an error inside a nested function in the module.
	dir2 := t.TempDir()
	mSrc2 := "local M = {}\nfunction M.fail()\n  return 1 + \"oops\"\nend\nreturn M\n"
	if err := os.WriteFile(filepath.Join(dir2, "lib.lu"), []byte(mSrc2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "main.lu"), []byte("require(\"lib\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj2, err := LoadProject(dir2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CompileProjectToC(proj2); err == nil ||
		!strings.Contains(err.Error(), "lib.lu:3: type error: arithmetic on integer and string") {
		t.Fatalf("nested module function diagnostic = %v, want lib.lu:3 type error", err)
	}
}

func TestRound3A3CallbackParameterInference(t *testing.T) {
	src := `local function add(a, b) return a + b end
print(add(1, 2))
local function reducer(a, b) return a + b end
print(table.reduce({1.5, 2.5}, reducer, 0.0))
local r = table.reduce({1, 2, 3}, function(a, b)
  if a == nil then return b end
  return a + b
end)
print(r)
local w = thread.spawn(function(x) return x + 1 end, 1.5)
print(thread.join(w))
`
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	var add, reducer *FuncInfo
	var anon []*FuncInfo
	for _, fn := range r.funcs {
		switch {
		case fn.Name == "add":
			add = fn
		case fn.Name == "reducer":
			reducer = fn
		case fn.Parent == r.mainFn && len(fn.Params) >= 1:
			anon = append(anon, fn)
		}
	}
	if add == nil {
		t.Fatal("add not found")
	}
	for i, p := range add.Params {
		if p.Type.K != KInt {
			t.Fatalf("direct specialized add param %d type = %v, want integer", i, p.Type)
		}
	}
	if reducer == nil || !reducer.Escaped {
		t.Fatalf("reducer should be marked escaped")
	}
	for i, p := range reducer.Params {
		if p.Type.K != KAny {
			t.Fatalf("callback reducer param %d type = %v, want any", i, p.Type)
		}
	}
	if len(anon) < 2 {
		t.Fatalf("expected anonymous callback functions, found %d", len(anon))
	}
	for _, fn := range anon {
		if !fn.Escaped {
			t.Fatalf("callback literal at line %d should be escaped", fn.Lit.Line)
		}
		for i, p := range fn.Params {
			if p.Type.K != KAny {
				t.Fatalf("callback literal param %d type = %v, want any", i, p.Type)
			}
		}
	}
}

func TestRound3A3MethodDisplayNames(t *testing.T) {
	src := `local M = {}
function M.fail() return 1 end
local Point = {}
function Point:sum() return 2 end
function A.B.c() return 3 end
`
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, fn := range r.funcs {
		names[fn.Name] = true
	}
	for _, want := range []string{"M.fail", "Point.sum", "A.B.c"} {
		if !names[want] {
			t.Fatalf("missing function display name %q (have %v)", want, names)
		}
	}
	if names[""] || names["anonymous"] {
		t.Fatalf("method declarations leaked an empty/anonymous name: %v", names)
	}

	dbgSrc := `local M = {}
function M.fail() error("boom") end
struct P { x = 1 }
function P:sum() error("bad") end
local p = P.new()
`
	prog, err = ParseSource(dbgSrc)
	if err != nil {
		t.Fatal(err)
	}
	c, err := CompileASTToC(prog, CompileOptions{Debug: true, File: "n26.lu"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"M.fail"`, `"P.sum"`} {
		if !strings.Contains(c, want) {
			t.Fatalf("debug C output missing frame name %s", want)
		}
	}

	// Embedded module chunk frames use the module ID instead of __lu_module_N.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "t.lu"), []byte("error(\"top boom\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.lu"), []byte("require(\"t\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, err := LoadProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	proj.Debug = true
	c, err = CompileProjectToC(proj)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c, `"module t"`) || strings.Contains(c, `"__lu_module_0"`) {
		t.Fatalf("module chunk display name not derived from module ID")
	}
}

func TestRound3A3UnsupportedNamespaceFields(t *testing.T) {
	cases := []struct {
		src  string
		want string
	}{
		{`print(os.rmdir("x"))`, `unsupported os field "rmdir"`},
		{`print(os.nosuch("x"))`, `unsupported os field "nosuch"`},
		{`print(string.nosuch("a"))`, `unsupported string field "nosuch"`},
		{`print(table.nosuch({}))`, `unsupported table field "nosuch"`},
		{`print(io.nosuch())`, `unsupported io field "nosuch"`},
		{`print(ffi.nosuch())`, `unsupported ffi field "nosuch"`},
		{`print(gc.nosuch())`, `unsupported gc field "nosuch"`},
		{`print(debug.nosuch())`, `unsupported debug field "nosuch"`},
		{`print(thread.nosuch())`, `unsupported thread field "nosuch"`},
		{`print(buffer.nosuch())`, `unsupported buffer field "nosuch"`},
		{`print(os["nosuch"])`, `unsupported os field "nosuch"`},
	}
	for _, tc := range cases {
		_, err := CompileToC(tc.src)
		if err == nil {
			t.Fatalf("expected error for %s", tc.src)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("error for %s = %q, want %q", tc.src, err.Error(), tc.want)
		}
		if !strings.Contains(err.Error(), "main.lu:1:") {
			t.Fatalf("error for %s missing file/line: %q", tc.src, err.Error())
		}
		if strings.Contains(err.Error(), "used as a value") {
			t.Fatalf("error for %s still misleading: %q", tc.src, err.Error())
		}
	}
	// math behavior is preserved.
	if _, err := CompileToC("print(math.nosuch(1))\n"); err == nil ||
		!strings.Contains(err.Error(), "unsupported math field") {
		t.Fatalf("math unsupported field diagnostic changed: %v", err)
	}
	// Supported namespace fields still compile.
	ok := `print(os.time() >= 0, string.len("a"), table.keys({})[1] == nil)
local os = { nosuch = 1 }
print(os.nosuch)
`
	if _, err := CompileToC(ok); err != nil {
		t.Fatalf("valid/shadowed namespace usage failed: %v", err)
	}
}

func TestRound3A3RequireParen(t *testing.T) {
	for _, src := range []string{
		"local a = require((\"x\"))\nprint(a)\n",
		"local a = require(((\"x\")))\nprint(a)\n",
		"local a = (require)(\"x\")\nprint(a)\n",
	} {
		c, err := CompileToC(src)
		if err != nil {
			t.Fatalf("compile %q failed: %v", src, err)
		}
		if !strings.Contains(c, `rt_require("x", 1)`) {
			t.Fatalf("generated C for %q did not emit rt_require(\"x\")", src)
		}
	}
	for _, src := range []string{
		"local a = require((\"x\" .. \"y\"))\nprint(a)\n",
		"local n = {x = \"x\"}\nlocal a = require((n.x))\nprint(a)\n",
	} {
		if _, err := CompileToC(src); err == nil ||
			!strings.Contains(err.Error(), "require expects a string literal module name") {
			t.Fatalf("expected literal-module error for %q, got %v", src, err)
		}
	}
}

func TestRound3A3BufferFromStringValidation(t *testing.T) {
	for _, arg := range []string{"123", "nil", "true", "{}"} {
		src := "local b = buffer.from_string(" + arg + ")\nprint(#b)\n"
		_, err := CompileToC(src)
		if err == nil {
			t.Fatalf("buffer.from_string(%s) should fail to compile", arg)
		}
		if !strings.Contains(err.Error(), "buffer.from_string argument 1 must be a string") {
			t.Fatalf("error for %q = %q", src, err.Error())
		}
		if !strings.Contains(err.Error(), "main.lu:1:") {
			t.Fatalf("error for %q missing position: %q", src, err.Error())
		}
	}
	// Dynamic values pass static validation and are checked at runtime.
	c, err := CompileToC("local t = {123}\nlocal b = buffer.from_string(t[1])\nprint(#b)\n")
	if err != nil {
		t.Fatalf("dynamic buffer.from_string should compile: %v", err)
	}
	if !strings.Contains(c, "Str* s = rt_unbox_s(sv);") {
		t.Fatalf("rt_buffer_from_string must reject non-strings with rt_unbox_s")
	}
	if _, err := CompileToC("local b = buffer.from_string(\"abc\")\nprint(#b)\n"); err != nil {
		t.Fatalf("valid buffer.from_string failed: %v", err)
	}
}

func TestRound3A3VectorMethodRouting(t *testing.T) {
	// Prelude defines sub/len on every vector namespace.
	for _, want := range []string{"function vec2.sub", "function vec2.len", "function vec3.sub", "function vec3.len", "function vec4.sub", "function vec4.len"} {
		if !strings.Contains(preludeSrc, want) {
			t.Fatalf("prelude missing %q", want)
		}
	}
	src := `local v = vec3.new(1, 2, 3)
local w = vec3.new(4, 5, 6)
v:len()
v:sub(w)
`
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]*ast.MethodCallExpr{}
	for _, st := range r.mainFn.Body {
		if es, ok := st.(*ast.ExprStmt); ok {
			if mc, ok := es.X.(*ast.MethodCallExpr); ok {
				found[mc.Name] = mc
			}
		}
	}
	for _, name := range []string{"len", "sub"} {
		mc := found[name]
		if mc == nil {
			t.Fatalf("method call %q not found in parsed program", name)
		}
		if !r.isDynStrMethod(r.mainFn, mc) {
			t.Fatalf("dynamic vector method %q must route through dynamic runtime dispatch", name)
		}
		if got := r.exprType(r.mainFn, mc.X); got.K != KAny {
			t.Fatalf("vector receiver of %q has type %v, want any", name, got)
		}
	}
	if _, err := CompileToC("local v = vec3.new(1, 2, 3)\nlocal w = vec3.new(4, 5, 6)\nprint(v:len(), v:sub(w).x)\n"); err != nil {
		t.Fatalf("vector method call should compile: %v", err)
	}
}

func TestRound3A3StructBuiltinMethodNames(t *testing.T) {
	src := `struct V { x = 1 }
function V:len() return 42 end
function V:values() return 77 end
function V:sort() return "mine" end
local v = V.new()
v:len()
v:values()
v:sort()
`
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, fn := range r.funcs {
		names[fn.Name] = true
	}
	for _, want := range []string{"V.len", "V.values", "V.sort"} {
		if !names[want] {
			t.Fatalf("missing struct method display name %q (have %v)", want, names)
		}
	}
	calls := map[string]*ast.MethodCallExpr{}
	for _, st := range r.mainFn.Body {
		if es, ok := st.(*ast.ExprStmt); ok {
			if mc, ok := es.X.(*ast.MethodCallExpr); ok {
				calls[mc.Name] = mc
			}
		}
	}
	if len(calls) != 3 {
		t.Fatalf("expected 3 method call statements, got %d", len(calls))
	}
	if !r.isDynStrMethod(r.mainFn, calls["len"]) {
		t.Fatal("v:len() must route through dynamic runtime dispatch, not the len builtin")
	}
	for _, name := range []string{"values", "sort"} {
		if r.builtinCallName(r.mainFn, calls[name]) != "" {
			t.Fatalf("struct method %q must not be mapped to a builtin call", name)
		}
	}
	if _, err := CompileToC(src); err != nil {
		t.Fatalf("struct builtin-named methods should compile: %v", err)
	}
}
