package parser

import (
	"strings"
	"testing"

	"lu/ast"
	"lu/lexer"
)

func parseSrc(t *testing.T, src string) (*ast.Program, error) {
	t.Helper()
	return New(lexer.New(src)).ParseProgram()
}

func mustParse(t *testing.T, src string) *ast.Program {
	t.Helper()
	prog, err := parseSrc(t, src)
	if err != nil {
		t.Fatalf("parse %q: unexpected error: %v", src, err)
	}
	return prog
}

func parseErr(t *testing.T, src, want string) {
	t.Helper()
	_, err := parseSrc(t, src)
	if err == nil {
		t.Fatalf("parse %q: expected error containing %q, got success", src, want)
	}
	if want != "" && !strings.Contains(err.Error(), want) {
		t.Fatalf("parse %q: error %q does not contain %q", src, err.Error(), want)
	}
}

func firstFuncLit(e ast.Expr) *ast.FuncLit {
	switch x := e.(type) {
	case *ast.FuncLit:
		return x
	case *ast.ParenExpr:
		return firstFuncLit(x.X)
	case *ast.CallExpr:
		if f := firstFuncLit(x.Callee); f != nil {
			return f
		}
		for _, a := range x.Args {
			if f := firstFuncLit(a); f != nil {
				return f
			}
		}
	case *ast.TableLit:
		for _, f := range x.Fields {
			if fl := firstFuncLit(f.Value); fl != nil {
				return fl
			}
		}
	}
	return nil
}

func assertBareReturnInNestedFunc(t *testing.T, src string) {
	t.Helper()
	prog := mustParse(t, src)
	var fn *ast.FuncLit
	var findStmt func(st ast.Stmt)
	findStmt = func(st ast.Stmt) {
		if fn != nil {
			return
		}
		switch s := st.(type) {
		case *ast.LocalStmt:
			for _, v := range s.Values {
				if fn = firstFuncLit(v); fn != nil {
					return
				}
			}
		case *ast.ExprStmt:
			if fn = firstFuncLit(s.X); fn != nil {
				return
			}
		case *ast.AssignStmt:
			for _, v := range s.Values {
				if fn = firstFuncLit(v); fn != nil {
					return
				}
			}
		}
	}
	for _, st := range prog.Stmts {
		findStmt(st)
	}
	if fn == nil {
		t.Fatalf("no function literal found in %q", src)
	}
	if len(fn.Body) < 1 {
		t.Fatalf("empty nested function body in %q", src)
	}
	ret, ok := fn.Body[0].(*ast.ReturnStmt)
	if !ok {
		t.Fatalf("first nested statement = %T, want bare return in %q", fn.Body[0], src)
	}
	if len(ret.Values) != 0 {
		t.Fatalf("nested return has %d values, want bare return in %q", len(ret.Values), src)
	}
	if len(fn.Body) < 2 {
		t.Fatalf("expected statement after bare return in %q", src)
	}
	switch fn.Body[1].(type) {
	case *ast.ExprStmt, *ast.LocalStmt:
	default:
		t.Fatalf("statement after bare return = %T, want call or local statement in %q", fn.Body[1], src)
	}
}

func TestR1BareReturnInNestedFunctionBodies(t *testing.T) {
	cases := []string{
		"local t = { g = function() return\n  print(\"B\") end }\nt.g()\n",
		"local t = { f = function() return\n  local x = 1 end }\n",
		"print((function() return\n  print(\"X\") end)())",
		"f(function() return\n  print(\"cb\") end)",
		"f({ function() return\n  print(\"in table arg\") end })",
		"local t = { f = function() return\n  print(\"A\") end, g = 2 }\n",
	}
	for _, src := range cases {
		assertBareReturnInNestedFunc(t, src)
	}
}

func TestR1NewlinesAsWhitespaceInBrackets(t *testing.T) {
	// Newlines are whitespace inside (), [], {} even before operators.
	srcs := []string{
		"local t = {\n  a = 1,\n  b = 2,\n}\n",
		"local t = { a = 1\n , b = 2 }\n",
		"local t = { [\n1\n] = 2 }\n",
		"local t = { a\n = 1 }\n",
		"f(\n1,\n2\n)\n",
		"f(1\n+ 2)\n",
		"local x = (\n1\n+ 2\n)\n",
		"local x = t[\n1\n]\n",
		"local function f(\na,\nb\n)\n  return a + b\nend\n",
		"local t = { f = function(a,\n b)\n return a + b\n end }\n",
		"local x = {\n  f = function()\n    local y = 1\n    return y\n  end,\n}\n",
	}
	for _, src := range srcs {
		mustParse(t, src)
	}
	// A field key can be followed by a newline before '=' inside a table.
	prog := mustParse(t, "local t = { a\n = 1 }\n")
	loc := prog.Stmts[0].(*ast.LocalStmt)
	tbl := loc.Values[0].(*ast.TableLit)
	if len(tbl.Fields) != 1 || tbl.Fields[0].Key == nil {
		t.Fatalf("table field with newline before = not parsed: %#v", tbl.Fields)
	}
}

func TestR14StatementSeparationAndLists(t *testing.T) {
	// Adjacent statements require a newline or ';'.
	parseErr(t, "local x = 1 print(x)", "expected newline or ';' after statement")
	parseErr(t, "local x = 1 local y = 2", "expected newline or ';' after statement")
	parseErr(t, "x = 1 y = 2", "expected newline or ';' after statement")
	parseErr(t, "print(1) print(2)", "expected newline or ';' after statement")
	parseErr(t, "if true then x = 1 end print(x)", "expected newline or ';' after statement")
	// ... but ';' is a valid separator.
	mustParse(t, "local x = 1; print(x)")
	mustParse(t, "local x = 1;;; print(x)")
	mustParse(t, "x = 1; y = 2")
	mustParse(t, "if true then x = 1 end; print(x)")
	// Adjacent statements require a newline or ';' even after assignments.
	parseErr(t, "for i = 1, 3 do i = i + 10 print(i) end\n", "expected newline or ';' after statement")
	parseErr(t, "local function f() x = 1 return x end\n", "expected newline or ';' after statement")
	mustParse(t, "for i = 1, 3 do i = i + 10; print(i) end\n")
	mustParse(t, "local function f() x = 1; return x end\n")

	// Newline before '=' is not allowed for local declarations.
	parseErr(t, "local x\n= 5", "expected expression")
	parseErr(t, "local x, y\n= 1, 2", "")
	// Newline after '=' is fine.
	prog := mustParse(t, "local x =\n5\n")
	if len(prog.Stmts) != 1 {
		t.Fatalf("local with newline after = parsed as %d stmts", len(prog.Stmts))
	}
	// Semicolons are not accepted in comma-separated lists.
	parseErr(t, "f(1,;2)", "expected expression")
	parseErr(t, "f(1;2)", "expected )")
	parseErr(t, "local a,; b = 1", "expected IDENT")
	parseErr(t, "local t = {1,;2}", "expected expression")
	parseErr(t, "local function f(a,; b) end", "expected IDENT")
	mustParse(t, "f(1, 2)")
	mustParse(t, "local a, b = 1, 2")
	mustParse(t, "local t = {1; 2; x = 3}")
	mustParse(t, "local a = 1,\n2")
}

func TestR14PostfixChainsAcrossBlankLines(t *testing.T) {
	src := `local t = { m = function(self) return 5 end, sub = { k = 7 } }
local r = t


:m()
local k = t.sub


.k
local p = t
	: m ( )
`
	prog := mustParse(t, src)
	if len(prog.Stmts) != 4 {
		t.Fatalf("expected 4 statements, got %d", len(prog.Stmts))
	}
	r := prog.Stmts[1].(*ast.LocalStmt)
	mc, ok := r.Values[0].(*ast.MethodCallExpr)
	if !ok || mc.Name != "m" {
		t.Fatalf("blank-line method chain = %T %#v", r.Values[0], r.Values[0])
	}
	k := prog.Stmts[2].(*ast.LocalStmt)
	if _, ok := k.Values[0].(*ast.IndexExpr); !ok {
		t.Fatalf("blank-line dot chain = %T", k.Values[0])
	}
	p := prog.Stmts[3].(*ast.LocalStmt)
	if _, ok := p.Values[0].(*ast.MethodCallExpr); !ok {
		t.Fatalf("tab/space method chain = %T", p.Values[0])
	}
	// A blank line before an ordinary statement does not chain.
	mustParse(t, "local t = {}\nlocal y = t\n\nlocal z = 2\n")
}

func TestR12LongCommentNewlineSeparatesReturn(t *testing.T) {
	prog := mustParse(t, "local function f() return --[[\ncomment]] print(\"A\") end\nf()\n")
	fn := prog.Stmts[0].(*ast.LocalFuncStmt)
	if len(fn.Func.Body) < 2 {
		t.Fatalf("expected return plus dead call, got %d statements", len(fn.Func.Body))
	}
	ret, ok := fn.Func.Body[0].(*ast.ReturnStmt)
	if !ok || len(ret.Values) != 0 {
		t.Fatalf("long comment return = %#v, want bare return", fn.Func.Body[0])
	}
	// Same inside a call/table context.
	prog = mustParse(t, "f(function() return --[[\ncomment]] print(\"B\") end)")
	// Successfully parsed and the callback's return must be bare.
	var findLit func(st ast.Stmt) *ast.FuncLit
	findLit = func(st ast.Stmt) *ast.FuncLit {
		switch s := st.(type) {
		case *ast.ExprStmt:
			return firstFuncLit(s.X)
		}
		return nil
	}
	lit := findLit(prog.Stmts[0])
	if lit == nil {
		dead := prog.Stmts[0].(*ast.ExprStmt)
		lit = firstFuncLit(dead.X)
	}
	if lit == nil {
		t.Fatalf("callback literal not found: %#v", prog.Stmts[0])
	}
	ret, ok = lit.Body[0].(*ast.ReturnStmt)
	if !ok || len(ret.Values) != 0 {
		t.Fatalf("callback return after long comment = %#v, want bare return", lit.Body[0])
	}
}

func TestR19Int64MinPowerPrecedence(t *testing.T) {
	prog := mustParse(t, "print(-9223372036854775808 ^ 2)")
	call := prog.Stmts[0].(*ast.ExprStmt).X.(*ast.CallExpr)
	arg := call.Args[0]
	un, ok := arg.(*ast.UnaryExpr)
	if !ok || un.Op != "-" {
		t.Fatalf("expected unary minus around power, got %T %#v", arg, arg)
	}
	pow, ok := un.X.(*ast.BinaryExpr)
	if !ok || pow.Op != "^" {
		t.Fatalf("expected ^ inside unary -, got %T %#v", un.X, un.X)
	}
	if _, ok := pow.Left.(*ast.FloatLit); !ok {
		t.Fatalf("expected float magnitude on left of ^, got %T", pow.Left)
	}
	if _, ok := pow.Right.(*ast.IntLit); !ok {
		t.Fatalf("expected int 2 on right of ^, got %T", pow.Right)
	}
	// Plain INT64_MIN literal stays an exact integer.
	prog = mustParse(t, "local x = -9223372036854775808\n")
	loc := prog.Stmts[0].(*ast.LocalStmt)
	lit, ok := loc.Values[0].(*ast.IntLit)
	if !ok || lit.Value != -9223372036854775808 {
		t.Fatalf("INT64_MIN literal = %#v", loc.Values[0])
	}
	// Regular power precedence unchanged: -2 ^ 2 is -(2 ^ 2).
	prog = mustParse(t, "local x = -2 ^ 2\n")
	loc = prog.Stmts[0].(*ast.LocalStmt)
	un, ok = loc.Values[0].(*ast.UnaryExpr)
	if !ok || un.Op != "-" {
		t.Fatalf("-2 ^ 2 = %T, want unary minus", loc.Values[0])
	}
	if _, ok := un.X.(*ast.BinaryExpr); !ok {
		t.Fatalf("-2 ^ 2 operand = %T, want power", un.X)
	}
}

func TestR20GenericForIteratorValidation(t *testing.T) {
	for _, src := range []string{
		"for k, v in next(t) do print(k) end",
		"for k, v in foo(t) do print(k) end",
		"for k, v in t do print(k) end",
	} {
		parseErr(t, src, "unsupported generic-for iterator")
	}
	src := "for k, v in pairs(t) do print(k) end\nfor i, v in ipairs(\n t\n) do print(i) end\n"
	prog := mustParse(t, src)
	if len(prog.Stmts) != 2 {
		t.Fatalf("expected 2 for-in statements, got %d", len(prog.Stmts))
	}
	first := prog.Stmts[0].(*ast.ForInStmt)
	if first.Kind != "pairs" {
		t.Fatalf("first for-in kind = %q", first.Kind)
	}
	second := prog.Stmts[1].(*ast.ForInStmt)
	if second.Kind != "ipairs" {
		t.Fatalf("second for-in kind = %q", second.Kind)
	}
}

func TestR17ParseErrorPositions(t *testing.T) {
	_, err := parseSrc(t, "local\n")
	if err == nil {
		t.Fatal("expected parse error for `local` followed by newline")
	}
	msg := err.Error()
	if !strings.Contains(msg, "1:6") {
		t.Fatalf("error %q should point at line 1 column 6", msg)
	}
	if !strings.Contains(msg, `got "\n"`) {
		t.Fatalf("error %q should mention newline token", msg)
	}
}

func TestR18UnicodeIdentifiersParse(t *testing.T) {
	prog := mustParse(t, "local café = 1\nprint(café)\n")
	loc := prog.Stmts[0].(*ast.LocalStmt)
	if len(loc.Names) != 1 || loc.Names[0] != "café" {
		t.Fatalf("unicode local name = %#v", loc.Names)
	}
	call := prog.Stmts[1].(*ast.ExprStmt).X.(*ast.CallExpr)
	v := call.Args[0].(*ast.Var)
	if v.Name != "café" {
		t.Fatalf("unicode var = %q", v.Name)
	}
}
