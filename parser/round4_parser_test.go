package parser

import (
	"math"
	"strings"
	"testing"

	"lu/ast"
	"lu/lexer"
)

func r4ParseSrc(src string) (*ast.Program, error) {
	return New(lexer.New(src)).ParseProgram()
}

func r4MustParse(t *testing.T, src string) *ast.Program {
	t.Helper()
	prog, err := r4ParseSrc(src)
	if err != nil {
		t.Fatalf("parse %q: unexpected error: %v", src, err)
	}
	return prog
}

func r4ParseErr(t *testing.T, src, want string) {
	t.Helper()
	_, err := r4ParseSrc(src)
	if err == nil {
		t.Fatalf("parse %q: expected error containing %q, got success", src, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("parse %q: error %q does not contain %q", src, err, want)
	}
}

func r4ConstLocal(t *testing.T, st ast.Stmt) *ast.LocalStmt {
	t.Helper()
	ls, ok := st.(*ast.LocalStmt)
	if !ok || !ls.Const {
		t.Fatalf("expected const LocalStmt, got %T", st)
	}
	return ls
}

func TestR4ParserConstMultiName(t *testing.T) {
	prog := r4MustParse(t, "const A, B = 1, 2\nconst C,\n D = 3, 4\n")
	if len(prog.Stmts) != 2 {
		t.Fatalf("expected 2 statements, got %d", len(prog.Stmts))
	}
	a := r4ConstLocal(t, prog.Stmts[0])
	if len(a.Names) != 2 || a.Names[0] != "A" || a.Names[1] != "B" {
		t.Fatalf("unexpected names %v", a.Names)
	}
	if len(a.Values) != 2 {
		t.Fatalf("unexpected values %d", len(a.Values))
	}
	if v, ok := a.Values[0].(*ast.IntLit); !ok || v.Value != 1 {
		t.Fatalf("A value = %#v", a.Values[0])
	}
	if v, ok := a.Values[1].(*ast.IntLit); !ok || v.Value != 2 {
		t.Fatalf("B value = %#v", a.Values[1])
	}
	c := r4ConstLocal(t, prog.Stmts[1])
	if len(c.Names) != 2 || c.Names[0] != "C" || c.Names[1] != "D" {
		t.Fatalf("unexpected newline names %v", c.Names)
	}
	r4ParseErr(t, "const A, B, C = 1\n", "const declaration expects one value per name")
}

func TestR4ParserConstOrdering(t *testing.T) {
	prog := r4MustParse(t, "const A = 2 > 1\nconst B = 1 <= 2\nconst C = 1 > 2\nconst D = \"a\" < \"b\"\n")
	want := []bool{true, true, false, true}
	for i, w := range want {
		ls := r4ConstLocal(t, prog.Stmts[i])
		b, ok := ls.Values[0].(*ast.BoolLit)
		if !ok || b.Value != w {
			t.Fatalf("stmt %d: got %#v, want bool %v", i, ls.Values[0], w)
		}
	}
}

func TestR4ParserConstFloatIdModOverflow(t *testing.T) {
	prog := r4MustParse(t, "const A = 1e308 // 1e-308\nconst M = 1e308 % 1e-308\n")
	a := r4ConstLocal(t, prog.Stmts[0])
	af, ok := a.Values[0].(*ast.FloatLit)
	if !ok || !math.IsInf(af.Value, 1) {
		t.Fatalf("A = %#v, want +Inf", a.Values[0])
	}
	m := r4ConstLocal(t, prog.Stmts[1])
	mf, ok := m.Values[0].(*ast.FloatLit)
	if !ok || math.Abs(mf.Value) > 1e-300 {
		t.Fatalf("M = %#v, want ~0", m.Values[0])
	}
}

func TestR4ParserLocalFuncShadowsConst(t *testing.T) {
	r4ParseErr(t, "const F = 5\ndo\n local function F() end\n const X = F\nend\n", "const \"X\" initializer is not a compile-time constant")
	r4ParseErr(t, "const F = 5\ndo\n local function F()\n  const X = F\n end\nend\n", "const \"X\" initializer is not a compile-time constant")
	// The local function name is also not folded inside its own body.
	prog := r4MustParse(t, "const F = 5\nlocal function outer()\n local function F() return F end\n return F()\nend\n")
	if len(prog.Stmts) != 2 {
		t.Fatalf("expected 2 statements, got %d", len(prog.Stmts))
	}
}

func TestR4ParserReservedDeferContinue(t *testing.T) {
	r4ParseErr(t, "local defer = 1\n", "expected IDENT")
	r4ParseErr(t, "local continue = 1\n", "expected IDENT")
}
