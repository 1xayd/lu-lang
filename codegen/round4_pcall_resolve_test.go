package codegen

import (
	"strings"
	"testing"

	"lu/ast"
)

func round4Resolve(t *testing.T, src string) (*resolver, *ast.Program) {
	t.Helper()
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatalf("parse failed: %v\nsource:\n%s", err, src)
	}
	r, err := ResolveProgram(prog)
	if err != nil {
		t.Fatalf("resolve failed: %v\nsource:\n%s", err, src)
	}
	return r, prog
}

func round4ResolveErr(t *testing.T, src, want string) {
	t.Helper()
	prog, err := ParseSource(src)
	if err != nil {
		t.Fatalf("parse failed: %v\nsource:\n%s", err, src)
	}
	_, err = ResolveProgram(prog)
	if err == nil {
		t.Fatalf("expected resolve error containing %q\nsource:\n%s", want, src)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q\nsource:\n%s", err.Error(), want, src)
	}
}

func round4LocalType(t *testing.T, fn *FuncInfo, name string) Type {
	t.Helper()
	for _, s := range fn.Locals {
		if s.Name == name {
			return s.Type
		}
	}
	t.Fatalf("local %q not found in function %q", name, fn.Name)
	return Type{}
}

func round4FuncInfo(t *testing.T, r *resolver, name string) *FuncInfo {
	t.Helper()
	for _, fn := range r.funcs {
		if fn.Name == name && !fn.IsMain {
			return fn
		}
	}
	t.Fatalf("function %q not found (have %d functions)", name, len(r.funcs))
	return nil
}

func round4BuiltinRefCount(r *resolver, name string) int {
	n := 0
	for _, bn := range r.builtinRef {
		if bn == name {
			n++
		}
	}
	return n
}

func round4LocalSym(t *testing.T, fn *FuncInfo, name string) *Symbol {
	t.Helper()
	for _, s := range fn.Locals {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("local %q not found in function %q", name, fn.Name)
	return nil
}

func round4LocalInitCall(t *testing.T, r *resolver, localName string) *ast.CallExpr {
	t.Helper()
	for _, st := range r.mainFn.Body {
		ls, ok := st.(*ast.LocalStmt)
		if !ok {
			continue
		}
		for i, n := range ls.Names {
			if n != localName || i >= len(ls.Values) {
				continue
			}
			if call, ok := unwrapParen(ls.Values[i]).(*ast.CallExpr); ok {
				return call
			}
		}
	}
	t.Fatalf("initializer call for local %q not found", localName)
	return nil
}

func TestRound4PcallResolveBuiltinsArityAndTypes(t *testing.T) {
	t.Run("recognized builtins", func(t *testing.T) {
		src := `local ok, a, b = pcall(function() return 1, 2 end)
xpcall(function() return 1 end, function(e) return e end)
local status = pcall(function() end)
print(ok, a, b, status)
`
		r, _ := round4Resolve(t, src)
		if got := round4BuiltinRefCount(r, "pcall"); got != 2 {
			t.Fatalf("pcall builtin refs = %d, want 2", got)
		}
		if got := round4BuiltinRefCount(r, "xpcall"); got != 1 {
			t.Fatalf("xpcall builtin refs = %d, want 1", got)
		}
		for _, name := range []string{"ok", "a", "b", "status"} {
			if typ := round4LocalType(t, r.mainFn, name); typ.K != KAny {
				t.Fatalf("local %q type = %v, want any", name, typ)
			}
		}
	})

	t.Run("arity errors", func(t *testing.T) {
		round4ResolveErr(t, "pcall()\n", "type error: pcall expects at least 1 argument(s), got 0")
		round4ResolveErr(t, "xpcall()\n", "type error: xpcall expects at least 2 argument(s), got 0")
		round4ResolveErr(t, "xpcall(function() end)\n", "type error: xpcall expects at least 2 argument(s), got 1")
	})

	t.Run("non-function values accepted", func(t *testing.T) {
		for _, src := range []string{
			"local ok = pcall(5)\nprint(ok)\n",
			"local ok = pcall(\"nope\")\nprint(ok)\n",
			"local t = {}\nlocal ok, e = pcall(t.missing)\nprint(ok, e)\n",
			"local ok = xpcall(5, 6)\nprint(ok)\n",
			"local ok = xpcall(function() end, \"not a function\")\nprint(ok)\n",
			"local ok = xpcall({}, function(e) return e end)\nprint(ok)\n",
		} {
			r, _ := round4Resolve(t, src)
			if typ := round4LocalType(t, r.mainFn, "ok"); typ.K != KAny {
				t.Fatalf("source %q: ok type = %v, want any", src, typ)
			}
		}
	})

	t.Run("argument expressions still validated", func(t *testing.T) {
		round4ResolveErr(t, "local ok = pcall(1 + \"x\")\nprint(ok)\n", "type error: arithmetic on integer and string")
		round4ResolveErr(t, "pcall(function() end, string.sub(\"a\", true))\n", "type error: string.sub argument 2 must be an integer")
		round4ResolveErr(t, "xpcall(function() end, 1 + \"x\")\n", "type error: arithmetic on integer and string")
		round4ResolveErr(t, "xpcall(function() end, function(e) return e end, 1 + \"x\")\n", "type error: arithmetic on integer and string")
	})

	t.Run("expanded last argument accepted", func(t *testing.T) {
		for _, src := range []string{
			"local function f(a, b) return a + b end\nlocal t = {1, 2}\nlocal ok, v = pcall(f, table.unpack(t))\nprint(ok, v)\n",
			"local function f(a, b) return a + b end\nlocal h = function(e) return e end\nlocal t = {1, 2}\nlocal ok, v = xpcall(f, h, table.unpack(t))\nprint(ok, v)\n",
			"local function f(...) return ... end\nlocal ok = pcall(table.unpack({f, 1, 2}))\nprint(ok)\n",
		} {
			round4Resolve(t, src)
		}
	})

	t.Run("error values accepted", func(t *testing.T) {
		for _, src := range []string{
			"local ok, e = pcall(function() error({code = 7}) end)\nprint(ok, e)\n",
			"local ok, e = pcall(function() error(42) end)\nprint(ok, e)\n",
			"local ok, e = pcall(function() error(nil) end)\nprint(ok, e)\n",
			"local ok, e = pcall(function() error(\"boom\") end)\nprint(ok, e)\n",
		} {
			round4Resolve(t, src)
		}
	})
}

func TestRound4PcallResolveReturnShape(t *testing.T) {
	src := `local function retPcall()
  local ok, a = pcall(function() return 1 end)
  return pcall(function() return 1, 2 end)
end
local function retXpcall()
  return xpcall(function() return 1 end, function(e) return e end)
end
local function mixed()
  return 1, pcall(function() return 2 end)
end
local function single()
  local ok = pcall(function() end)
  return 1
end
`
	r, _ := round4Resolve(t, src)

	for _, name := range []string{"retPcall", "retXpcall", "mixed"} {
		fn := round4FuncInfo(t, r, name)
		if !fn.Multi {
			t.Fatalf("%s should use multi-value return ABI", name)
		}
		if fn.ReturnCount != maxReturnValues {
			t.Fatalf("%s ReturnCount = %d, want %d", name, fn.ReturnCount, maxReturnValues)
		}
		if len(fn.ReturnTypes) != maxReturnValues {
			t.Fatalf("%s len(ReturnTypes) = %d, want %d", name, len(fn.ReturnTypes), maxReturnValues)
		}
		for i, typ := range fn.ReturnTypes {
			if typ.K != KAny {
				t.Fatalf("%s return type %d = %v, want any", name, i, typ)
			}
		}
		if fn.CanReturnZero {
			t.Fatalf("%s must not be marked zero-return: pcall/xpcall always yield a status value", name)
		}
		if fn.ReturnType.K != KAny {
			t.Fatalf("%s ReturnType = %v, want any", name, fn.ReturnType)
		}
	}

	single := round4FuncInfo(t, r, "single")
	if single.Multi {
		t.Fatal("single-return function containing pcall should keep fast single-return ABI")
	}
	if single.ReturnCount != 1 || single.ReturnType.K != KInt {
		t.Fatalf("single shape = count %d type %v, want count 1 int", single.ReturnCount, single.ReturnType)
	}
	if typ := round4LocalType(t, single, "ok"); typ.K != KAny {
		t.Fatalf("single ok type = %v, want any", typ)
	}

	// pcall/xpcall as the expanded last argument expand dynamically.
	expSrc := `local function take(a, b) return a end
take(pcall(function() return 1 end, function() return 2 end))
take(xpcall(function() return 1 end, function(e) return e end))
`
	rexp, _ := round4Resolve(t, expSrc)
	// Both statements call the same callee; inspect each call in source order.
	var calls []*ast.CallExpr
	for _, st := range rexp.mainFn.Body {
		if es, ok := st.(*ast.ExprStmt); ok {
			if call, ok := es.X.(*ast.CallExpr); ok {
				calls = append(calls, call)
			}
		}
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 take() calls, found %d", len(calls))
	}
	for i, call := range calls {
		if !rexp.lastArgExpands(rexp.mainFn, call.Args) {
			t.Fatalf("take() call %d last argument should expand", i)
		}
		ts, unbounded := rexp.inferLastValueTypes(rexp.mainFn, call.Args[len(call.Args)-1])
		if !unbounded || ts != nil {
			t.Fatalf("take() call %d inferred (%v, %v), want (nil, true)", i, ts, unbounded)
		}
	}
}

func TestRound4PcallResolveShadowing(t *testing.T) {
	t.Run("local shadow", func(t *testing.T) {
		src := `local pcall = function(f) return "shadow" end
local r = pcall(function() return 1 end)
print(r)
`
		r, _ := round4Resolve(t, src)
		if round4BuiltinRefCount(r, "pcall") != 0 {
			t.Fatal("local pcall shadow still left builtin refs")
		}
		if r.globals["pcall"] != nil {
			t.Fatal("local pcall shadow created a global")
		}
		if typ := round4LocalType(t, r.mainFn, "r"); typ.K != KString {
			t.Fatalf("shadowed pcall result type = %v, want string", typ)
		}
		call := round4LocalInitCall(t, r, "r")
		if got := r.builtinCallName(r.mainFn, call); got != "" {
			t.Fatalf("shadowed local pcall still mapped to builtin %q", got)
		}
		if v, ok := unwrapParen(call.Callee).(*ast.Var); !ok || r.varSym[v] != round4LocalSym(t, r.mainFn, "pcall") {
			t.Fatal("shadowed local pcall call did not resolve to the local symbol")
		}

		srcX := `local xpcall = function(f, h) return 7 end
local r = xpcall(1, 2)
print(r)
`
		rx, _ := round4Resolve(t, srcX)
		if round4BuiltinRefCount(rx, "xpcall") != 0 {
			t.Fatal("local xpcall shadow still left builtin refs")
		}
		if rx.globals["xpcall"] != nil {
			t.Fatal("local xpcall shadow created a global")
		}
		if typ := round4LocalType(t, rx.mainFn, "r"); typ.K != KInt {
			t.Fatalf("shadowed xpcall result type = %v, want integer", typ)
		}
	})

	t.Run("global function shadow", func(t *testing.T) {
		src := `function pcall(f) return "global" end
local r = pcall(function() return 1 end)
print(r)
`
		r, _ := round4Resolve(t, src)
		if r.globals["pcall"] == nil {
			t.Fatal("global function pcall declaration did not create a global")
		}
		if round4BuiltinRefCount(r, "pcall") != 0 {
			t.Fatal("global function pcall shadow still left builtin refs")
		}
		call := round4LocalInitCall(t, r, "r")
		if got := r.builtinCallName(r.mainFn, call); got != "" {
			t.Fatalf("global-shadowed pcall still mapped to builtin %q", got)
		}
		if v, ok := unwrapParen(call.Callee).(*ast.Var); !ok || r.varSym[v] != r.globals["pcall"] {
			t.Fatal("global-shadowed pcall call did not resolve to the user global")
		}

		srcX := `function xpcall(f, h) return false end
local r = xpcall(function() end, function(e) return e end)
print(r)
`
		rx, _ := round4Resolve(t, srcX)
		if rx.globals["xpcall"] == nil {
			t.Fatal("global function xpcall declaration did not create a global")
		}
		if round4BuiltinRefCount(rx, "xpcall") != 0 {
			t.Fatal("global function xpcall shadow still left builtin refs")
		}
	})

	t.Run("global assignment shadow", func(t *testing.T) {
		for _, src := range []string{
			"pcall = 5\nlocal r = pcall\nprint(r)\n",
			"print(pcall)\npcall = 5\n",
			"xpcall = 5\nlocal r = xpcall\nprint(r)\n",
			"local ok = pcall(function() end)\nfunction pcall() return 1 end\n",
		} {
			r, _ := round4Resolve(t, src)
			name := "pcall"
			if strings.Contains(src, "xpcall") {
				name = "xpcall"
			}
			if r.globals[name] == nil {
				t.Fatalf("source %q: global %q was not created", src, name)
			}
			if round4BuiltinRefCount(r, name) != 0 {
				t.Fatalf("source %q: builtin refs for %q still present after global shadow", src, name)
			}
		}
	})

	t.Run("inner scope shadow does not leak", func(t *testing.T) {
		src := `do
  local pcall = function() return 0 end
  print(pcall())
end
local ok = pcall(function() end)
print(ok)
`
		r, _ := round4Resolve(t, src)
		if r.globals["pcall"] != nil {
			t.Fatal("scoped pcall shadow created a global")
		}
		if round4BuiltinRefCount(r, "pcall") != 1 {
			t.Fatalf("outer pcall call should resolve to the builtin once, got %d refs", round4BuiltinRefCount(r, "pcall"))
		}
		if typ := round4LocalType(t, r.mainFn, "ok"); typ.K != KAny {
			t.Fatalf("outer pcall status type = %v, want any", typ)
		}
	})
}
