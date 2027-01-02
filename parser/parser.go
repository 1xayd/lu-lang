package parser

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"lu/ast"
	"lu/lexer"
)

func mathPow(a, b float64) float64 { return math.Pow(a, b) }

func shiftLeft(a, b int64) int64 {
	if b < 0 {
		s := uint64(-(b + 1)) + 1
		if s >= 64 {
			return 0
		}
		return int64(uint64(a) >> s)
	}
	if uint64(b) >= 64 {
		return 0
	}
	return int64(uint64(a) << uint64(b))
}

func shiftRight(a, b int64) int64 {
	if b < 0 {
		s := uint64(-(b + 1)) + 1
		if s >= 64 {
			return 0
		}
		return int64(uint64(a) << s)
	}
	if uint64(b) >= 64 {
		return 0
	}
	return int64(uint64(a) >> uint64(b))
}

// Parser consumes a token slice produced by the lexer. Newlines are always
// emitted by the lexer; nlSpace tracks bracket/expression contexts where
// newlines are treated as whitespace. Blocks reset nlSpace to 0 because
// statement boundaries inside a function/if/loop body are significant even
// when that body is nested inside a table constructor or call argument list.
type Parser struct {
	toks        []lexer.Token
	pos         int
	nlSpace     int
	structSeq   int
	constScopes []map[string]*pconst
}

// pconst is a compile-time constant value known to the parser. It is used to
// fold enum members and const declarations, and to substitute earlier
// constants inside later initializers.
type pconst struct {
	k byte // 'i','f','s','b','n'
	i int64
	f float64
	s string
	b bool
}

func New(l *lexer.Lexer) *Parser {
	p := &Parser{}
	for {
		t := l.NextToken()
		p.toks = append(p.toks, t)
		if t.Type == lexer.EOF {
			break
		}
		if t.Type == lexer.ILLEGAL {
			p.toks = append(p.toks, lexer.Token{Type: lexer.EOF, Line: t.Line, Col: t.Col})
			break
		}
	}
	return p
}

func (p *Parser) skipIgnored() {
	if p.nlSpace > 0 {
		for p.toks[p.pos].Type == lexer.NEWLINE {
			p.pos++
		}
	}
}

func (p *Parser) cur() lexer.Token {
	p.skipIgnored()
	return p.toks[p.pos]
}

func (p *Parser) peek() lexer.Token {
	p.skipIgnored()
	j := p.pos + 1
	if j >= len(p.toks) {
		return p.toks[len(p.toks)-1]
	}
	if p.nlSpace > 0 {
		for p.toks[j].Type == lexer.NEWLINE {
			j++
			if j >= len(p.toks) {
				return p.toks[len(p.toks)-1]
			}
		}
	}
	return p.toks[j]
}

func (p *Parser) next() {
	p.skipIgnored()
	if p.toks[p.pos].Type != lexer.EOF {
		p.pos++
	}
}

// skipNL consumes newline tokens (never semicolons). Used after operators and
// inside list continuations where a trailing newline is allowed.
func (p *Parser) skipNL() {
	for p.toks[p.pos].Type == lexer.NEWLINE {
		p.pos++
	}
}

// skipSeps consumes statement separators (newlines and semicolons).
func (p *Parser) skipSeps() {
	for {
		t := p.cur()
		if t.Type == lexer.SEMI || t.Type == lexer.NEWLINE {
			p.next()
			continue
		}
		return
	}
}

func (p *Parser) errf(tok lexer.Token, format string, args ...any) error {
	if tok.Type == lexer.ILLEGAL {
		return fmt.Errorf("lex error at %d:%d: %s", tok.Line, tok.Col, tok.Lit)
	}
	return fmt.Errorf("parse error at %d:%d: %s (got %q)", tok.Line, tok.Col, fmt.Sprintf(format, args...), tok.Lit)
}

func (p *Parser) expect(t lexer.TokenType) (lexer.Token, error) {
	tok := p.cur()
	if tok.Type != t {
		return lexer.Token{}, p.errf(tok, "expected %s", t)
	}
	p.next()
	return tok, nil
}

// isKeywordToken reports whether t is a reserved keyword token. The lexer
// keeps "struct" as a keyword token, but the parser treats it as a contextual
// keyword so existing programs using `struct` as a variable/parameter/field
// name keep working; it only starts a declaration when followed by a name and
// a body.
func isKeywordToken(t lexer.TokenType) bool {
	switch t {
	case lexer.KW_LOCAL, lexer.KW_IF, lexer.KW_THEN, lexer.KW_ELSEIF, lexer.KW_ELSE,
		lexer.KW_END, lexer.KW_TRUE, lexer.KW_FALSE, lexer.KW_NIL, lexer.KW_AND,
		lexer.KW_OR, lexer.KW_NOT, lexer.KW_WHILE, lexer.KW_DO, lexer.KW_FUNCTION,
		lexer.KW_RETURN, lexer.KW_BREAK, lexer.KW_CONTINUE, lexer.KW_FOR,
		lexer.KW_IN, lexer.KW_REPEAT, lexer.KW_UNTIL, lexer.KW_STRUCT, lexer.KW_DEFER, lexer.KW_GOTO:
		return true
	}
	return false
}

// expectIdentLike accepts an identifier, including the contextual keyword
// `struct` (which is only a declaration keyword at statement start).
func (p *Parser) expectIdentLike() (lexer.Token, error) {
	tok := p.cur()
	if tok.Type != lexer.IDENT && tok.Type != lexer.KW_STRUCT {
		return lexer.Token{}, p.errf(tok, "expected IDENT")
	}
	p.next()
	return tok, nil
}

// expectFieldName accepts identifiers and reserved keywords as field/method
// names after `.`/`:` (e.g. t.struct, t.end), matching Lua's permissive field
// access where keywords are unambiguous in that position.
func (p *Parser) expectFieldName() (lexer.Token, error) {
	tok := p.cur()
	if tok.Type != lexer.IDENT && !isKeywordToken(tok.Type) {
		return lexer.Token{}, p.errf(tok, "expected field name")
	}
	p.next()
	return tok, nil
}

// structDeclAhead reports whether the current KW_STRUCT token starts a
// `struct Name { ... }` / `struct Name do ... end` / `struct Name(...)`
// declaration rather than an expression using a variable named `struct`.
func (p *Parser) structDeclAhead() bool {
	j := p.pos + 1
	if j >= len(p.toks) || p.toks[j].Type != lexer.IDENT {
		return false
	}
	j++
	if j >= len(p.toks) {
		return false
	}
	if j < len(p.toks) && p.toks[j].Type == lexer.IDENT && p.toks[j].Lit == "implements" {
		return true
	}
	switch p.toks[j].Type {
	case lexer.LBRACE, lexer.KW_DO, lexer.LPAREN:
		return true
	}
	return false
}

// stmtBoundary reports whether t can legally follow a statement without an
// explicit separator. Statements must be separated by a newline, a semicolon,
// the end of a block, or EOF.
func stmtBoundary(t lexer.TokenType) bool {
	return t == lexer.NEWLINE || t == lexer.SEMI || t == lexer.EOF || isBlockEnd(t)
}

func (p *Parser) stmtSepOK(st ast.Stmt, t lexer.Token) bool {
	if _, ok := st.(*ast.LabelStmt); ok {
		return true // Lua allows ::label:: immediately followed by a statement
	}
	return stmtBoundary(t.Type)
}

func (p *Parser) expectStmtSep(st ast.Stmt) error {
	t := p.cur()
	if p.stmtSepOK(st, t) {
		return nil
	}
	return p.errf(t, "expected newline or ';' after statement")
}

func (p *Parser) ParseProgram() (*ast.Program, error) {
	prog := &ast.Program{}
	p.pushConstScope()
	defer p.popConstScope()
	p.skipSeps()
	for p.cur().Type != lexer.EOF {
		st, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		prog.Stmts = append(prog.Stmts, st)
		if err := p.expectStmtSep(st); err != nil {
			return nil, err
		}
		p.skipSeps()
	}
	return prog, nil
}

// ---------------- compile-time constants (const / enum) ----------------

func (p *Parser) pushConstScope() {
	p.constScopes = append(p.constScopes, map[string]*pconst{})
}

func (p *Parser) popConstScope() {
	if len(p.constScopes) > 0 {
		p.constScopes = p.constScopes[:len(p.constScopes)-1]
	}
}

func (p *Parser) curConstScope() map[string]*pconst {
	if len(p.constScopes) == 0 {
		p.pushConstScope()
	}
	return p.constScopes[len(p.constScopes)-1]
}

// shadowConst records that name is bound to a non-constant (parameter, local
// or loop variable) in the current scope, so outer constants are not folded.
func (p *Parser) shadowConst(name string) {
	p.curConstScope()[name] = nil
}

func (p *Parser) lookupConst(name string) (pconst, bool) {
	for i := len(p.constScopes) - 1; i >= 0; i-- {
		if v, ok := p.constScopes[i][name]; ok {
			if v == nil {
				return pconst{}, false
			}
			return *v, true
		}
	}
	return pconst{}, false
}

// constFromExpr folds an expression to a parser constant if possible.
func (p *Parser) constFromExpr(e ast.Expr) (pconst, bool) {
	switch x := e.(type) {
	case *ast.IntLit:
		return pconst{k: 'i', i: x.Value}, true
	case *ast.FloatLit:
		return pconst{k: 'f', f: x.Value}, true
	case *ast.StringLit:
		return pconst{k: 's', s: x.Value}, true
	case *ast.BoolLit:
		return pconst{k: 'b', b: x.Value}, true
	case *ast.NilLit:
		return pconst{k: 'n'}, true
	case *ast.ParenExpr:
		return p.constFromExpr(x.X)
	case *ast.Var:
		return p.lookupConst(x.Name)
	case *ast.UnaryExpr:
		c, ok := p.constFromExpr(x.X)
		if !ok {
			return pconst{}, false
		}
		switch x.Op {
		case "-":
			if c.k == 'i' {
				return pconst{k: 'i', i: int64(0 - uint64(c.i))}, true
			}
			if c.k == 'f' {
				return pconst{k: 'f', f: -c.f}, true
			}
		case "not":
			return pconst{k: 'b', b: c.k == 'n' || (c.k == 'b' && !c.b)}, true
		case "#":
			if c.k == 's' {
				return pconst{k: 'i', i: int64(len(c.s))}, true
			}
		case "~":
			if c.k == 'i' {
				return pconst{k: 'i', i: ^c.i}, true
			}
		}
	case *ast.BinaryExpr:
		if x.Op == "and" || x.Op == "or" {
			l, ok := p.constFromExpr(x.Left)
			if !ok {
				return pconst{}, false
			}
			lt := !(l.k == 'n' || (l.k == 'b' && !l.b))
			if x.Op == "and" && !lt {
				return l, true
			}
			if x.Op == "or" && lt {
				return l, true
			}
			return p.constFromExpr(x.Right)
		}
		l, lok := p.constFromExpr(x.Left)
		r, rok := p.constFromExpr(x.Right)
		if !lok || !rok {
			return pconst{}, false
		}
		num := func(c pconst) (float64, bool) {
			if c.k == 'i' {
				return float64(c.i), true
			}
			if c.k == 'f' {
				return c.f, true
			}
			return 0, false
		}
		switch x.Op {
		case "+", "-", "*":
			if l.k == 'i' && r.k == 'i' {
				switch x.Op {
				case "+":
					return pconst{k: 'i', i: int64(uint64(l.i) + uint64(r.i))}, true
				case "-":
					return pconst{k: 'i', i: int64(uint64(l.i) - uint64(r.i))}, true
				case "*":
					return pconst{k: 'i', i: int64(uint64(l.i) * uint64(r.i))}, true
				}
			}
			lf, ok1 := num(l)
			rf, ok2 := num(r)
			if ok1 && ok2 {
				switch x.Op {
				case "+":
					return pconst{k: 'f', f: lf + rf}, true
				case "-":
					return pconst{k: 'f', f: lf - rf}, true
				case "*":
					return pconst{k: 'f', f: lf * rf}, true
				}
			}
		case "/":
			lf, ok1 := num(l)
			rf, ok2 := num(r)
			if ok1 && ok2 {
				return pconst{k: 'f', f: lf / rf}, true
			}
		case "//", "%":
			if l.k == 'i' && r.k == 'i' {
				if r.i == 0 {
					// Runtime raises division by zero; leave unfolded.
					return pconst{}, false
				}
				a, b := l.i, r.i
				if a == -9223372036854775808 && b == -1 {
					if x.Op == "//" {
						return pconst{k: 'i', i: a}, true
					}
					return pconst{k: 'i', i: 0}, true
				}
				q := a / b
				if x.Op == "//" {
					if a%b != 0 && (a < 0) != (b < 0) {
						q--
					}
				} else {
					q = a % b
					if q != 0 && (q < 0) != (b < 0) {
						q += b
					}
				}
				return pconst{k: 'i', i: q}, true
			}
			lf, ok1 := num(l)
			rf, ok2 := num(r)
			if ok1 && ok2 {
				// Match runtime float semantics without converting the quotient
				// through int64 (which overflows for huge/infinite quotients).
				if x.Op == "//" {
					return pconst{k: 'f', f: math.Floor(lf / rf)}, true
				}
				rem := math.Mod(lf, rf)
				if rem != 0 && (rem < 0) != (rf < 0) {
					rem += rf
				}
				if rem == 0 {
					rem = 0
				}
				return pconst{k: 'f', f: rem}, true
			}
		case "^":
			lf, ok1 := num(l)
			rf, ok2 := num(r)
			if ok1 && ok2 {
				return pconst{k: 'f', f: mathPow(lf, rf)}, true
			}
		case "&", "|", "~", "<<", ">>":
			if l.k == 'i' && r.k == 'i' {
				switch x.Op {
				case "&":
					return pconst{k: 'i', i: l.i & r.i}, true
				case "|":
					return pconst{k: 'i', i: l.i | r.i}, true
				case "~":
					return pconst{k: 'i', i: l.i ^ r.i}, true
				case "<<":
					return pconst{k: 'i', i: shiftLeft(l.i, r.i)}, true
				case ">>":
					return pconst{k: 'i', i: shiftRight(l.i, r.i)}, true
				}
			}
		case "..":
			if (l.k == 's' || l.k == 'i' || l.k == 'f') && (r.k == 's' || r.k == 'i' || r.k == 'f') {
				if l.k == 's' && r.k == 's' {
					return pconst{k: 's', s: l.s + r.s}, true
				}
			}
		case "==", "~=", "<", "<=", ">", ">=":
			if x.Op == "==" || x.Op == "~=" {
				eq := false
				switch {
				case l.k == 'i' && r.k == 'i':
					eq = l.i == r.i
				case (l.k == 'i' || l.k == 'f') && (r.k == 'i' || r.k == 'f'):
					lf, _ := num(l)
					rf, _ := num(r)
					eq = lf == rf
				case l.k == 's' && r.k == 's':
					eq = l.s == r.s
				case l.k == 'b' && r.k == 'b':
					eq = l.b == r.b
				case l.k == 'n' && r.k == 'n':
					eq = true
				case l.k != r.k:
					eq = false
				default:
					return pconst{}, false
				}
				if x.Op == "~=" {
					eq = !eq
				}
				return pconst{k: 'b', b: eq}, true
			}
			cmp, ok := pconstOrderCmp(l, r)
			if !ok {
				return pconst{}, false
			}
			var res bool
			switch x.Op {
			case "<":
				res = cmp == -1
			case "<=":
				res = cmp == -1 || cmp == 0
			case ">":
				res = cmp == 1
			case ">=":
				res = cmp == 1 || cmp == 0
			}
			return pconst{k: 'b', b: res}, true
		}
	}
	return pconst{}, false
}

// pconstOrderCmp compares two constants using runtime ordering semantics:
// numbers compare across int/float without precision loss, strings compare
// bytewise, and NaN sorts as unordered (cmp 2).
func pconstOrderCmp(l, r pconst) (int, bool) {
	switch {
	case l.k == 'i' && r.k == 'i':
		if l.i < r.i {
			return -1, true
		}
		if l.i > r.i {
			return 1, true
		}
		return 0, true
	case (l.k == 'i' || l.k == 'f') && (r.k == 'i' || r.k == 'f'):
		if l.k == 'f' && r.k == 'f' {
			if math.IsNaN(l.f) || math.IsNaN(r.f) {
				return 2, true
			}
			if l.f < r.f {
				return -1, true
			}
			if l.f > r.f {
				return 1, true
			}
			return 0, true
		}
		if l.k == 'i' {
			return pconstCmpIntFloat(l.i, r.f), true
		}
		c := pconstCmpIntFloat(r.i, l.f)
		if c == 2 {
			return 2, true
		}
		return -c, true
	case l.k == 's' && r.k == 's':
		return strings.Compare(l.s, r.s), true
	}
	return 0, false
}

func pconstCmpIntFloat(i int64, f float64) int {
	if math.IsNaN(f) {
		return 2
	}
	if f >= 9223372036854775808.0 {
		return -1
	}
	if f < -9223372036854775808.0 {
		return 1
	}
	if f == math.Floor(f) {
		fi := int64(f)
		if i < fi {
			return -1
		}
		if i > fi {
			return 1
		}
		return 0
	}
	if f > 0.0 {
		fi := int64(math.Floor(f))
		if i <= fi {
			return -1
		}
		return 1
	}
	fi := int64(math.Ceil(f))
	if i >= fi {
		return 1
	}
	return -1
}

func (p *Parser) foldConstExpr(e ast.Expr) (ast.Expr, pconst, bool) {
	c, ok := p.constFromExpr(e)
	if !ok {
		return nil, pconst{}, false
	}
	return pconstToExpr(c, exprLine(e)), c, true
}

func exprLine(e ast.Expr) int {
	switch x := e.(type) {
	case *ast.IntLit:
		return x.Line
	case *ast.FloatLit:
		return x.Line
	case *ast.StringLit:
		return x.Line
	case *ast.BoolLit:
		return x.Line
	case *ast.NilLit:
		return x.Line
	case *ast.ParenExpr:
		return x.Line
	case *ast.Var:
		return x.Line
	case *ast.UnaryExpr:
		return x.Line
	case *ast.BinaryExpr:
		return x.Line
	}
	return 0
}

func pconstToExpr(c pconst, line int) ast.Expr {
	switch c.k {
	case 'i':
		return &ast.IntLit{Line: line, Value: c.i}
	case 'f':
		return &ast.FloatLit{Line: line, Value: c.f}
	case 's':
		return &ast.StringLit{Line: line, Value: c.s}
	case 'b':
		return &ast.BoolLit{Line: line, Value: c.b}
	default:
		return &ast.NilLit{Line: line}
	}
}

func (p *Parser) parseConstDecl() (ast.Stmt, error) {
	line := p.cur().Line
	p.next() // const
	p.skipNL()
	var names []string
	var nameLines []int
	for {
		tok, err := p.expectIdentLike()
		if err != nil {
			return nil, err
		}
		names = append(names, tok.Lit)
		nameLines = append(nameLines, tok.Line)
		if p.cur().Type == lexer.COMMA {
			p.next()
			p.skipNL()
			continue
		}
		break
	}
	if _, err := p.expect(lexer.ASSIGN); err != nil {
		return nil, err
	}
	p.skipNL()
	var vals []ast.Expr
	for {
		v, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		vals = append(vals, v)
		if p.cur().Type == lexer.COMMA {
			p.next()
			p.skipNL()
			continue
		}
		break
	}
	if len(vals) != len(names) {
		return nil, p.errf(p.cur(), "const declaration expects one value per name")
	}
	for i, n := range names {
		for j := 0; j < i; j++ {
			if names[j] == n {
				return nil, fmt.Errorf("parse error at %d:%d: duplicate constant %q", nameLines[i], 0, n)
			}
		}
	}
	scope := p.curConstScope()
	for i, n := range names {
		if _, exists := scope[n]; exists {
			return nil, fmt.Errorf("parse error at %d: constant %q already declared in this scope", nameLines[i], n)
		}
	}
	folded := make([]ast.Expr, len(vals))
	// Initializers cannot refer to the names being declared; fold all first.
	for i, v := range vals {
		f, _, ok := p.foldConstExpr(v)
		if !ok {
			return nil, fmt.Errorf("parse error at %d: const %q initializer is not a compile-time constant", nameLines[i], names[i])
		}
		folded[i] = f
	}
	for i, n := range names {
		c, _ := p.constFromExpr(folded[i])
		scope[n] = &c
	}
	return &ast.LocalStmt{Line: line, Names: names, Values: folded, Const: true}, nil
}

func (p *Parser) parseEnumDecl() (ast.Stmt, error) {
	line := p.cur().Line
	p.next() // enum
	nameTok, err := p.expectIdentLike()
	if err != nil {
		return nil, err
	}
	enumName := nameTok.Lit
	if p.cur().Type != lexer.LBRACE {
		return nil, p.errf(p.cur(), "expected '{' after enum name")
	}
	p.next()
	// enum bodies allow newlines as separators
	oldNL := p.nlSpace
	p.nlSpace = 0
	defer func() { p.nlSpace = oldNL }()
	scope := p.curConstScope()
	if _, exists := scope[enumName]; exists {
		return nil, fmt.Errorf("parse error at %d: constant %q already declared in this scope", line, enumName)
	}
	var members []string
	var values []ast.Expr
	seen := map[string]bool{}
	var prev pconst
	havePrev := false
	skipEnumSeps := func() {
		for {
			t := p.toks[p.pos]
			if t.Type == lexer.NEWLINE || t.Type == lexer.SEMI || t.Type == lexer.COMMA {
				p.pos++
				continue
			}
			return
		}
	}
	for {
		skipEnumSeps()
		if p.cur().Type == lexer.RBRACE || p.cur().Type == lexer.EOF {
			break
		}
		memTok, err := p.expectIdentLike()
		if err != nil {
			return nil, err
		}
		if seen[memTok.Lit] {
			return nil, fmt.Errorf("parse error at %d:%d: duplicate enum member %q", memTok.Line, memTok.Col, memTok.Lit)
		}
		if _, exists := scope[memTok.Lit]; exists {
			return nil, fmt.Errorf("parse error at %d:%d: constant %q already declared in this scope", memTok.Line, memTok.Col, memTok.Lit)
		}
		var c pconst
		if p.cur().Type == lexer.ASSIGN {
			p.next()
			p.skipNL()
			ve, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			folded, cv, ok := p.foldConstExpr(ve)
			if !ok {
				return nil, fmt.Errorf("parse error at %d: enum member %q value is not a compile-time constant", memTok.Line, memTok.Lit)
			}
			c = cv
			values = append(values, folded)
		} else {
			if havePrev && prev.k == 'i' {
				c = pconst{k: 'i', i: int64(uint64(prev.i) + 1)}
			} else if havePrev {
				return nil, fmt.Errorf("parse error at %d: enum member %q needs an explicit value after a non-integer member", memTok.Line, memTok.Lit)
			} else {
				c = pconst{k: 'i', i: 0}
			}
			values = append(values, pconstToExpr(c, memTok.Line))
		}
		cc := c
		scope[memTok.Lit] = &cc
		prev = c
		havePrev = true
		seen[memTok.Lit] = true
		members = append(members, memTok.Lit)
		// optional separators; anything else is an error
		t := p.cur()
		if t.Type != lexer.RBRACE && t.Type != lexer.EOF && t.Type != lexer.COMMA && t.Type != lexer.SEMI && t.Type != lexer.NEWLINE {
			return nil, p.errf(t, "expected ',', ';', newline or '}' after enum member")
		}
	}
	if _, err := p.expect(lexer.RBRACE); err != nil {
		return nil, err
	}
	// The enum name itself shadows outer constants but is not foldable.
	scope[enumName] = nil
	var fields []ast.TableField
	var memberVals []ast.Expr
	for i, m := range members {
		fields = append(fields, ast.TableField{
			Key:   &ast.StringLit{Line: 0, Value: m},
			Value: values[i],
		})
		memberVals = append(memberVals, values[i])
	}
	stmts := []ast.Stmt{
		&ast.LocalStmt{
			Line:   line,
			Names:  []string{enumName},
			Values: []ast.Expr{&ast.TableLit{Line: line, Fields: fields}},
			Const:  true,
		},
	}
	if len(members) > 0 {
		stmts = append(stmts, &ast.LocalStmt{Line: 0, Names: members, Values: memberVals, Const: true})
	}
	return &ast.GroupStmt{Stmts: stmts}, nil
}

func (p *Parser) parseInterfaceDecl() (ast.Stmt, error) {
	line := p.cur().Line
	p.next() // interface
	nameTok, err := p.expectIdentLike()
	if err != nil {
		return nil, err
	}
	if p.cur().Type != lexer.LBRACE {
		return nil, p.errf(p.cur(), "expected '{' after interface name")
	}
	p.next()
	oldNL := p.nlSpace
	p.nlSpace = 0
	defer func() { p.nlSpace = oldNL }()
	var methods []string
	seen := map[string]bool{}
	for {
		for p.cur().Type == lexer.NEWLINE || p.cur().Type == lexer.SEMI || p.cur().Type == lexer.COMMA {
			p.next()
		}
		if p.cur().Type == lexer.RBRACE || p.cur().Type == lexer.EOF {
			break
		}
		mTok, err := p.expectIdentLike()
		if err != nil {
			return nil, err
		}
		if seen[mTok.Lit] {
			return nil, fmt.Errorf("parse error at %d:%d: duplicate interface method %q", mTok.Line, mTok.Col, mTok.Lit)
		}
		seen[mTok.Lit] = true
		methods = append(methods, mTok.Lit)
		// Optional parameter list: syntax is accepted for documentation and
		// ignored (interfaces are structural method-name contracts).
		if p.cur().Type == lexer.LPAREN {
			depth := 0
			for p.cur().Type != lexer.EOF {
				t := p.cur()
				if t.Type == lexer.LPAREN {
					depth++
				} else if t.Type == lexer.RPAREN {
					depth--
					p.next()
					if depth == 0 {
						break
					}
					continue
				}
				p.next()
			}
		}
		t := p.cur()
		if t.Type != lexer.RBRACE && t.Type != lexer.EOF && t.Type != lexer.COMMA && t.Type != lexer.SEMI && t.Type != lexer.NEWLINE {
			return nil, p.errf(t, "expected ',', ';', newline or '}' after interface method")
		}
	}
	if _, err := p.expect(lexer.RBRACE); err != nil {
		return nil, err
	}
	return &ast.InterfaceStmt{Line: line, Name: nameTok.Lit, Methods: methods}, nil
}

// declAhead reports whether the current identifier is a contextual
// declaration keyword: `enum Name {`, `const Name [, Name]* =` or
// `interface Name {`.
func (p *Parser) declAhead() string {
	if p.pos >= len(p.toks) || p.toks[p.pos].Type != lexer.IDENT {
		return ""
	}
	kw := p.toks[p.pos].Lit
	isIdentLike := func(t lexer.Token) bool {
		return t.Type == lexer.IDENT || t.Type == lexer.KW_STRUCT
	}
	get := func(i int) lexer.Token {
		for i < len(p.toks) && p.toks[i].Type == lexer.NEWLINE {
			i++
		}
		if i >= len(p.toks) {
			return p.toks[len(p.toks)-1]
		}
		return p.toks[i]
	}
	if kw == "const" {
		i := p.pos + 1
		for i < len(p.toks) && p.toks[i].Type == lexer.NEWLINE {
			i++
		}
		if i >= len(p.toks) || !isIdentLike(p.toks[i]) {
			return ""
		}
		i++
		for {
			j := i
			for j < len(p.toks) && p.toks[j].Type == lexer.NEWLINE {
				j++
			}
			if j >= len(p.toks) {
				return ""
			}
			if p.toks[j].Type == lexer.ASSIGN {
				return kw
			}
			if p.toks[j].Type != lexer.COMMA {
				return ""
			}
			j++
			for j < len(p.toks) && p.toks[j].Type == lexer.NEWLINE {
				j++
			}
			if j >= len(p.toks) || !isIdentLike(p.toks[j]) {
				return ""
			}
			i = j + 1
		}
	}
	n1 := get(p.pos + 1)
	if !isIdentLike(n1) {
		return ""
	}
	n2 := get(p.pos + 2)
	switch kw {
	case "enum":
		if n2.Type == lexer.LBRACE {
			return kw
		}
	case "interface":
		if n2.Type == lexer.LBRACE {
			return kw
		}
	}
	return ""
}

func isBlockEnd(t lexer.TokenType) bool {
	switch t {
	case lexer.KW_END, lexer.KW_ELSE, lexer.KW_ELSEIF, lexer.KW_UNTIL, lexer.EOF:
		return true
	}
	return false
}

func (p *Parser) parseStmt() (ast.Stmt, error) {
	cur := p.cur()
	if cur.Type == lexer.ILLEGAL {
		return nil, p.errf(cur, "unexpected token")
	}
	switch cur.Type {
	case lexer.KW_LOCAL:
		return p.parseLocal()
	case lexer.KW_FUNCTION:
		return p.parseFuncDecl()
	case lexer.KW_IF:
		return p.parseIf()
	case lexer.KW_DO:
		return p.parseDo()
	case lexer.KW_WHILE:
		return p.parseWhile()
	case lexer.KW_REPEAT:
		return p.parseRepeat()
	case lexer.KW_FOR:
		return p.parseFor()
	case lexer.KW_STRUCT:
		if p.structDeclAhead() {
			return p.parseStructDecl()
		}
		return p.parseExprStmt()
	case lexer.KW_RETURN:
		return p.parseReturn()
	case lexer.KW_BREAK:
		p.next()
		return &ast.BreakStmt{Line: cur.Line}, nil
	case lexer.KW_CONTINUE:
		p.next()
		return &ast.ContinueStmt{Line: cur.Line}, nil
	case lexer.KW_DEFER:
		p.next()
		p.skipNL()
		x, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		return &ast.DeferStmt{Line: cur.Line, X: x}, nil
	case lexer.KW_GOTO:
		p.next()
		nameTok, err := p.expectFieldName()
		if err != nil {
			return nil, err
		}
		return &ast.GotoStmt{Line: cur.Line, Name: nameTok.Lit}, nil
	case lexer.COLON:
		// ::label::
		p.next()
		if _, err := p.expect(lexer.COLON); err != nil {
			return nil, p.errf(cur, "expected '::' before label name")
		}
		nameTok, err := p.expectFieldName()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(lexer.COLON); err != nil {
			return nil, err
		}
		if _, err := p.expect(lexer.COLON); err != nil {
			return nil, err
		}
		return &ast.LabelStmt{Line: cur.Line, Name: nameTok.Lit}, nil
	case lexer.IDENT:
		switch p.declAhead() {
		case "enum":
			return p.parseEnumDecl()
		case "const":
			return p.parseConstDecl()
		case "interface":
			return p.parseInterfaceDecl()
		}
		return p.parseExprStmt()
	default:
		return p.parseExprStmt()
	}
}

func (p *Parser) parseExprStmt() (ast.Stmt, error) {
	line := p.cur().Line
	x, err := p.parseExpr()
	if err != nil {
		return nil, err
	}

	compound := ""
	switch p.cur().Type {
	case lexer.PLUS_ASSIGN:
		compound = "+"
	case lexer.MINUS_ASSIGN:
		compound = "-"
	case lexer.STAR_ASSIGN:
		compound = "*"
	case lexer.SLASH_ASSIGN:
		compound = "/"
	case lexer.DSLASH_ASSIGN:
		compound = "//"
	case lexer.PERCENT_ASSIGN:
		compound = "%"
	case lexer.CARET_ASSIGN:
		compound = "^"
	case lexer.CONCAT_ASSIGN:
		compound = ".."
	}
	if compound != "" {
		p.next()
		p.skipNL()
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if !isAssignable(x) {
			return nil, p.errf(p.cur(), "invalid compound assignment left-hand side")
		}
		return &ast.AssignStmt{Line: line, Targets: []ast.Expr{x}, Values: []ast.Expr{val}, Ops: []string{compound}}, nil
	}

	if p.cur().Type == lexer.ASSIGN || p.cur().Type == lexer.COMMA {
		targets := []ast.Expr{x}
		for p.cur().Type == lexer.COMMA {
			p.next()
			p.skipNL()
			t, err := p.parsePostfix()
			if err != nil {
				return nil, err
			}
			targets = append(targets, t)
		}
		// verify targets
		for _, t := range targets {
			if !isAssignable(t) {
				return nil, p.errf(p.cur(), "invalid assignment left-hand side")
			}
		}
		if _, err := p.expect(lexer.ASSIGN); err != nil {
			return nil, err
		}
		p.skipNL()
		var vals []ast.Expr
		for {
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.cur().Type == lexer.COMMA {
				p.next()
				p.skipNL()
				continue
			}
			break
		}
		return &ast.AssignStmt{Line: line, Targets: targets, Values: vals, Ops: make([]string, len(targets))}, nil
	}
	switch x.(type) {
	case *ast.CallExpr, *ast.MethodCallExpr:
		return &ast.ExprStmt{Line: line, X: x}, nil
	}
	return nil, p.errf(p.cur(), "expression is not a statement (only function calls are allowed)")
}

// parseStructDecl desugars:
//
//	struct Point { x = 0, y = 0 }
//
// into a Lua-table-like constructor table `Point` with a `.new` function whose
// instances are plain tables with a hidden prototype pointing at `Point`
// (so methods assigned to Point are visible on instances without appearing in
// pairs()).
func (p *Parser) parseStructDecl() (ast.Stmt, error) {
	line := p.cur().Line
	p.next() // struct
	nameTok, err := p.expectIdentLike()
	if err != nil {
		return nil, err
	}
	var implementsList []string
	if cur := p.cur(); cur.Type == lexer.IDENT && cur.Lit == "implements" {
		p.next()
		for {
			iface, err := p.expectIdentLike()
			if err != nil {
				return nil, err
			}
			implementsList = append(implementsList, iface.Lit)
			if p.cur().Type == lexer.COMMA {
				p.next()
				p.skipNL()
				continue
			}
			break
		}
	}
	type fieldDef struct {
		name string
		def  ast.Expr
	}
	var fields []fieldDef
	addField := func(tok lexer.Token, def ast.Expr) error {
		for _, f := range fields {
			if f.name == tok.Lit {
				return fmt.Errorf("parse error at %d:%d: duplicate struct field %q", tok.Line, tok.Col, tok.Lit)
			}
		}
		fields = append(fields, fieldDef{name: tok.Lit, def: def})
		return nil
	}
	switch p.cur().Type {
	case lexer.LBRACE:
		p.next()
		p.nlSpace++
		for p.cur().Type == lexer.SEMI {
			p.next()
		}
		for p.cur().Type != lexer.RBRACE && p.cur().Type != lexer.EOF {
			id, err := p.expectIdentLike()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			var def ast.Expr
			if p.cur().Type == lexer.ASSIGN {
				p.next()
				p.skipNL()
				def, err = p.parseExpr()
				if err != nil {
					p.nlSpace--
					return nil, err
				}
			}
			if err := addField(id, def); err != nil {
				p.nlSpace--
				return nil, err
			}
			// Commas/semicolons are optional separators in brace form:
			// newlines (trivia inside braces) and even spaces separate fields.
			if p.cur().Type == lexer.COMMA || p.cur().Type == lexer.SEMI {
				p.next()
			}
		}
		if _, err := p.expect(lexer.RBRACE); err != nil {
			p.nlSpace--
			return nil, err
		}
		p.nlSpace--
	case lexer.KW_DO:
		p.next()
		p.skipSeps()
		for p.cur().Type != lexer.KW_END && p.cur().Type != lexer.EOF {
			id, err := p.expectIdentLike()
			if err != nil {
				return nil, err
			}
			var def ast.Expr
			if p.cur().Type == lexer.ASSIGN {
				p.next()
				p.skipNL()
				def, err = p.parseExpr()
				if err != nil {
					return nil, err
				}
			}
			if err := addField(id, def); err != nil {
				return nil, err
			}
			t := p.cur()
			if t.Type == lexer.COMMA || t.Type == lexer.SEMI {
				p.next()
				p.skipSeps()
			} else if t.Type == lexer.NEWLINE {
				p.skipSeps()
			} else if t.Type == lexer.KW_END || t.Type == lexer.EOF {
				// done
			} else {
				return nil, p.errf(t, "expected newline, ',', ';' or 'end' after struct field")
			}
		}
		if _, err := p.expect(lexer.KW_END); err != nil {
			return nil, err
		}
	case lexer.LPAREN:
		p.next()
		p.nlSpace++
		for p.cur().Type != lexer.RPAREN && p.cur().Type != lexer.EOF {
			id, err := p.expectIdentLike()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			var def ast.Expr
			if p.cur().Type == lexer.ASSIGN {
				p.next()
				p.skipNL()
				def, err = p.parseExpr()
				if err != nil {
					p.nlSpace--
					return nil, err
				}
			}
			if err := addField(id, def); err != nil {
				p.nlSpace--
				return nil, err
			}
			if p.cur().Type == lexer.COMMA || p.cur().Type == lexer.SEMI {
				p.next()
			}
		}
		if _, err := p.expect(lexer.RPAREN); err != nil {
			p.nlSpace--
			return nil, err
		}
		p.nlSpace--
	default:
		return nil, p.errf(p.cur(), "expected '{', 'do' or '(' after struct name")
	}

	p.structSeq++
	suffix := fmt.Sprintf("_%d_%d", line, p.structSeq)
	ctorName := "_struct_ctor" + suffix
	objName := "_struct_obj" + suffix
	// Synthetic desugaring nodes carry Line 0 so debug trace/breakpoints never
	// fire for constructor internals; only the first statement (the real struct
	// declaration) keeps the source line so the declaration ticks once.
	lineVar := func(name string) ast.Expr { return &ast.Var{Line: 0, Name: name} }
	var stmts []ast.Stmt
	// local Point = {}
	stmts = append(stmts, &ast.LocalStmt{
		Line:   line,
		Names:  []string{nameTok.Lit},
		Values: []ast.Expr{&ast.TableLit{Line: 0}},
	})
	// Point.new = function(a0, a1, ...) ... end
	params := make([]string, len(fields))
	locals := make([]string, len(fields))
	var body []ast.Stmt
	for i, f := range fields {
		pn := fmt.Sprintf("_a%d%s", i, suffix)
		ln := fmt.Sprintf("_f%d%s", i, suffix)
		params[i] = pn
		locals[i] = ln
		// Copy the parameter into a local first: this keeps omitted arguments
		// as nil (instead of failing the typed-parameter check) and applies
		// the field default when the local is nil.
		body = append(body, &ast.LocalStmt{Line: 0, Names: []string{ln}, Values: []ast.Expr{lineVar(pn)}})
		if f.def != nil {
			cond := &ast.BinaryExpr{Line: 0, Op: "==", Left: lineVar(ln), Right: &ast.NilLit{Line: 0}}
			assign := &ast.AssignStmt{Line: 0, Targets: []ast.Expr{lineVar(ln)}, Values: []ast.Expr{f.def}, Ops: []string{""}}
			body = append(body, &ast.IfStmt{
				Line:    0,
				Clauses: []ast.IfClause{{Line: 0, Cond: cond, Body: []ast.Stmt{assign}}},
			})
		}
	}
	var tblFields []ast.TableField
	for i, f := range fields {
		tblFields = append(tblFields, ast.TableField{
			Key:   &ast.StringLit{Line: 0, Value: f.name},
			Value: lineVar(locals[i]),
		})
	}
	body = append(body, &ast.LocalStmt{
		Line:   0,
		Names:  []string{objName},
		Values: []ast.Expr{&ast.TableLit{Line: 0, Fields: tblFields}},
	})
	body = append(body, &ast.ExprStmt{
		Line: 0,
		X: &ast.CallExpr{
			Line:   0,
			Callee: lineVar("__setproto"),
			Args:   []ast.Expr{lineVar(objName), lineVar(nameTok.Lit)},
		},
	})
	body = append(body, &ast.ReturnStmt{Line: 0, Values: []ast.Expr{lineVar(objName)}})
	ctor := &ast.FuncLit{Line: 0, Params: params, Body: body}
	stmts = append(stmts, &ast.AssignStmt{
		Line:    0,
		Targets: []ast.Expr{&ast.IndexExpr{X: lineVar(nameTok.Lit), Index: &ast.StringLit{Line: 0, Value: "new"}}},
		Values:  []ast.Expr{ctor},
		Ops:     []string{""},
	})
	_ = ctorName
	if len(implementsList) > 0 {
		stmts = append(stmts, &ast.ImplementsStmt{Line: line, Struct: nameTok.Lit, Interfaces: implementsList})
	}
	return &ast.GroupStmt{Stmts: stmts}, nil
}

func isAssignable(e ast.Expr) bool {
	switch e.(type) {
	case *ast.Var, *ast.IndexExpr:
		return true
	}
	return false
}

func (p *Parser) parseLocal() (ast.Stmt, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.KW_LOCAL); err != nil {
		return nil, err
	}
	if p.cur().Type == lexer.KW_FUNCTION {
		p.next()
		nameTok, err := p.expectIdentLike()
		if err != nil {
			return nil, err
		}
		fn, err := p.parseFuncBodyNamed(nameTok.Line, nameTok.Lit)
		if err != nil {
			return nil, err
		}
		p.shadowConst(nameTok.Lit)
		return &ast.LocalFuncStmt{Line: line, Name: nameTok.Lit, Func: fn}, nil
	}
	var names []string
	for {
		nameTok, err := p.expectIdentLike()
		if err != nil {
			return nil, err
		}
		names = append(names, nameTok.Lit)
		if p.cur().Type == lexer.COMMA {
			p.next()
			p.skipNL()
			continue
		}
		break
	}
	var vals []ast.Expr
	// A newline before '=' ends the local declaration: `local x\n= 5` is not
	// `local x = 5`.
	if p.cur().Type == lexer.ASSIGN {
		p.next()
		p.skipNL()
		for {
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.cur().Type == lexer.COMMA {
				p.next()
				p.skipNL()
				continue
			}
			break
		}
	}
	for _, n := range names {
		p.shadowConst(n)
	}
	return &ast.LocalStmt{Line: line, Names: names, Values: vals}, nil
}

func (p *Parser) parseFuncDecl() (ast.Stmt, error) {
	line := p.cur().Line
	p.next() // function
	nameTok, err := p.expectIdentLike()
	if err != nil {
		return nil, err
	}
	var target ast.Expr = &ast.Var{Line: nameTok.Line, Name: nameTok.Lit}
	for p.cur().Type == lexer.DOT || p.cur().Type == lexer.COLON {
		sep := p.cur().Type
		p.next()
		f, err := p.expectFieldName()
		if err != nil {
			return nil, err
		}
		target = &ast.IndexExpr{X: target, Index: &ast.StringLit{Line: f.Line, Value: f.Lit}}
		if sep == lexer.COLON {
			// method sugar: function t:m(...) -> self is first param
			fn, err := p.parseFuncBody(f.Line)
			if err != nil {
				return nil, err
			}
			fn.Params = append([]string{"self"}, fn.Params...)
			return &ast.FuncDeclStmt{Line: line, Target: target, Func: fn}, nil
		}
	}
	fn, err := p.parseFuncBody(nameTok.Line)
	if err != nil {
		return nil, err
	}
	return &ast.FuncDeclStmt{Line: line, Target: target, Func: fn}, nil
}

func (p *Parser) parseFuncBody(line int) (*ast.FuncLit, error) {
	return p.parseFuncBodyNamed(line, "")
}

// parseFuncBodyNamed parses a function body; selfName, when non-empty, is the
// name of a local function being declared (it shadows outer constants inside
// the recursive body as well as in the enclosing scope).
func (p *Parser) parseFuncBodyNamed(line int, selfName string) (*ast.FuncLit, error) {
	if _, err := p.expect(lexer.LPAREN); err != nil {
		return nil, err
	}
	p.nlSpace++
	p.skipNL()
	var params []string
	var vararg bool

	if p.cur().Type != lexer.RPAREN {
		for {
			if p.cur().Type == lexer.ELLIPSIS {
				vararg = true
				p.next()
				break
			}
			t, err := p.expectIdentLike()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			params = append(params, t.Lit)
			if p.cur().Type == lexer.COMMA {
				p.next()
				p.skipNL()
				continue
			}
			if p.cur().Type == lexer.ELLIPSIS {
				vararg = true
				p.next()
			}
			break
		}
	}

	if _, err := p.expect(lexer.RPAREN); err != nil {
		p.nlSpace--
		return nil, err
	}
	p.nlSpace--

	// parseBlock resets nlSpace to 0 internally: newlines inside the body are
	// statement separators even when the function literal is nested in a
	// table/call/parenthesized expression.
	p.pushConstScope()
	for _, name := range params {
		p.shadowConst(name)
	}
	if selfName != "" {
		p.shadowConst(selfName)
	}
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	p.popConstScope()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(lexer.KW_END); err != nil {
		return nil, err
	}
	return &ast.FuncLit{Line: line, Params: params, Vararg: vararg, Body: body}, nil
}

func (p *Parser) parseTableLit() (ast.Expr, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.LBRACE); err != nil {
		return nil, err
	}
	p.nlSpace++
	t := &ast.TableLit{Line: line}
	for p.cur().Type == lexer.SEMI {
		p.next()
	}
	for p.cur().Type != lexer.RBRACE && p.cur().Type != lexer.EOF {
		var key ast.Expr
		var val ast.Expr

		if p.cur().Type == lexer.LBRACK {
			p.next()
			p.skipNL()
			k, err := p.parseExpr()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			key = k
			p.skipNL()
			if _, err := p.expect(lexer.RBRACK); err != nil {
				p.nlSpace--
				return nil, err
			}
			p.skipNL()
			if _, err := p.expect(lexer.ASSIGN); err != nil {
				p.nlSpace--
				return nil, err
			}
			p.skipNL()
			val, err = p.parseExpr()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
		} else if (p.cur().Type == lexer.IDENT || isKeywordToken(p.cur().Type)) && p.peek().Type == lexer.ASSIGN {
			idTok := p.cur()
			p.next() // ident
			p.next() // =
			p.skipNL()
			key = &ast.StringLit{Line: idTok.Line, Value: idTok.Lit}
			v, err := p.parseExpr()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			val = v
		} else {
			key = nil
			v, err := p.parseExpr()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			val = v
		}
		t.Fields = append(t.Fields, ast.TableField{Key: key, Value: val})

		if p.cur().Type == lexer.COMMA || p.cur().Type == lexer.SEMI {
			p.next()
			continue
		}
		break
	}
	if _, err := p.expect(lexer.RBRACE); err != nil {
		p.nlSpace--
		return nil, err
	}
	p.nlSpace--
	return t, nil
}

func (p *Parser) parseReturn() (ast.Stmt, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.KW_RETURN); err != nil {
		return nil, err
	}
	var vals []ast.Expr
	if p.cur().Type != lexer.SEMI && p.cur().Type != lexer.NEWLINE && !isBlockEnd(p.cur().Type) {
		for {
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.cur().Type == lexer.COMMA {
				p.next()
				p.skipNL()
				continue
			}
			break
		}
	}
	return &ast.ReturnStmt{Line: line, Values: vals}, nil
}

func (p *Parser) parseDo() (ast.Stmt, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.KW_DO); err != nil {
		return nil, err
	}
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(lexer.KW_END); err != nil {
		return nil, err
	}
	return &ast.DoStmt{Line: line, Body: body}, nil
}

func (p *Parser) parseWhile() (ast.Stmt, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.KW_WHILE); err != nil {
		return nil, err
	}
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	p.skipNL()
	if _, err := p.expect(lexer.KW_DO); err != nil {
		return nil, err
	}
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(lexer.KW_END); err != nil {
		return nil, err
	}
	return &ast.WhileStmt{Line: line, Cond: cond, Body: body}, nil
}

func (p *Parser) parseRepeat() (ast.Stmt, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.KW_REPEAT); err != nil {
		return nil, err
	}
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_UNTIL: true})
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(lexer.KW_UNTIL); err != nil {
		return nil, err
	}
	p.skipNL()
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return &ast.RepeatStmt{Line: line, Body: body, Cond: cond}, nil
}

func (p *Parser) parseFor() (ast.Stmt, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.KW_FOR); err != nil {
		return nil, err
	}
	nameTok, err := p.expectIdentLike()
	if err != nil {
		return nil, err
	}
	if p.cur().Type == lexer.ASSIGN {
		p.next()
		p.skipNL()
		start, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipNL()
		if _, err := p.expect(lexer.COMMA); err != nil {
			return nil, err
		}
		p.skipNL()
		limit, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipNL()
		var step ast.Expr
		if p.cur().Type == lexer.COMMA {
			p.next()
			p.skipNL()
			step, err = p.parseExpr()
			if err != nil {
				return nil, err
			}
		}
		p.skipNL()
		if _, err := p.expect(lexer.KW_DO); err != nil {
			return nil, err
		}
		p.pushConstScope()
		p.shadowConst(nameTok.Lit)
		body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
		p.popConstScope()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(lexer.KW_END); err != nil {
			return nil, err
		}
		return &ast.ForNumStmt{Line: line, Var: nameTok.Lit, Start: start, Limit: limit, Step: step, Body: body}, nil
	}

	// generic for: for a, b in pairs(t) do
	names := []string{nameTok.Lit}
	for p.cur().Type == lexer.COMMA {
		p.next()
		p.skipNL()
		t, err := p.expectIdentLike()
		if err != nil {
			return nil, err
		}
		names = append(names, t.Lit)
	}
	p.skipNL()
	if _, err := p.expect(lexer.KW_IN); err != nil {
		return nil, err
	}
	p.skipNL()
	kind := ""
	var table ast.Expr
	// Only pairs(t) / ipairs(t) iterators are supported. Arbitrary iterator
	// expressions are rejected here instead of silently compiling as pairs().
	if tok := p.cur(); tok.Type == lexer.IDENT && (tok.Lit == "pairs" || tok.Lit == "ipairs") && p.peek().Type == lexer.LPAREN {
		kind = tok.Lit
		p.next() // pairs/ipairs
		p.next() // (
		p.nlSpace++
		p.skipNL()
		table, err = p.parseExpr()
		if err != nil {
			p.nlSpace--
			return nil, err
		}
		p.skipNL()
		if _, err := p.expect(lexer.RPAREN); err != nil {
			p.nlSpace--
			return nil, err
		}
		p.nlSpace--
	} else {
		return nil, p.errf(p.cur(), "unsupported generic-for iterator (only pairs(t) and ipairs(t) are supported)")
	}
	p.skipNL()
	if _, err := p.expect(lexer.KW_DO); err != nil {
		return nil, err
	}
	p.pushConstScope()
	for _, n := range names {
		p.shadowConst(n)
	}
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	p.popConstScope()
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(lexer.KW_END); err != nil {
		return nil, err
	}
	return &ast.ForInStmt{Line: line, Names: names, Kind: kind, Table: table, Body: body}, nil
}

func (p *Parser) parseIf() (ast.Stmt, error) {
	line := p.cur().Line
	if _, err := p.expect(lexer.KW_IF); err != nil {
		return nil, err
	}
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	p.skipNL()
	if _, err := p.expect(lexer.KW_THEN); err != nil {
		return nil, err
	}

	stop := map[lexer.TokenType]bool{lexer.KW_ELSEIF: true, lexer.KW_ELSE: true, lexer.KW_END: true}
	body, err := p.parseBlock(stop)
	if err != nil {
		return nil, err
	}

	clauses := []ast.IfClause{{Line: line, Cond: cond, Body: body}}

	for p.cur().Type == lexer.KW_ELSEIF {
		cl := p.cur().Line
		p.next()
		c2, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipNL()
		if _, err := p.expect(lexer.KW_THEN); err != nil {
			return nil, err
		}
		b2, err := p.parseBlock(stop)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, ast.IfClause{Line: cl, Cond: c2, Body: b2})
	}

	var elseBody []ast.Stmt
	elseLine := line
	if p.cur().Type == lexer.KW_ELSE {
		elseLine = p.cur().Line
		p.next()
		elseBody, err = p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
		if err != nil {
			return nil, err
		}
	}

	if _, err := p.expect(lexer.KW_END); err != nil {
		return nil, err
	}
	_ = elseLine
	return &ast.IfStmt{Line: line, Clauses: clauses, Else: elseBody}, nil
}

func (p *Parser) parseBlock(stop map[lexer.TokenType]bool) ([]ast.Stmt, error) {
	// Newlines are statement separators inside a block even when the block is
	// nested inside a table constructor, call argument list, or parentheses.
	oldNL := p.nlSpace
	p.nlSpace = 0
	defer func() { p.nlSpace = oldNL }()
	p.pushConstScope()
	defer p.popConstScope()

	var out []ast.Stmt
	p.skipSeps()
	for p.cur().Type != lexer.EOF && !stop[p.cur().Type] {
		st, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		out = append(out, st)
		t := p.cur()
		if !p.stmtSepOK(st, t) {
			return nil, p.errf(t, "expected newline or ';' after statement")
		}
		p.skipSeps()
	}
	return out, nil
}

// ------- Expressions -------

func (p *Parser) parseExpr() (ast.Expr, error) { return p.parseOr() }

func (p *Parser) parseOr() (ast.Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.KW_OR {
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: "or", Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseAnd() (ast.Expr, error) {
	left, err := p.parseCompare()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.KW_AND {
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseCompare()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: "and", Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseCompare() (ast.Expr, error) {
	left, err := p.parseBitOr()
	if err != nil {
		return nil, err
	}
	for {
		var op string
		switch p.cur().Type {
		case lexer.EQ, lexer.NEQ, lexer.LT, lexer.LTE, lexer.GT, lexer.GTE:
			op = p.cur().Lit
		default:
			return left, nil
		}
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseBitOr()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: op, Left: left, Right: right}
	}
}

func (p *Parser) parseBitOr() (ast.Expr, error) {
	left, err := p.parseBitXor()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.PIPE {
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseBitXor()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: "|", Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseBitXor() (ast.Expr, error) {
	left, err := p.parseBitAnd()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.TILDE {
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseBitAnd()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: "~", Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseBitAnd() (ast.Expr, error) {
	left, err := p.parseShift()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.AMP {
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseShift()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: "&", Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseShift() (ast.Expr, error) {
	left, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.SHL || p.cur().Type == lexer.SHR {
		line, op := p.cur().Line, p.cur().Lit
		p.next()
		p.skipNL()
		right, err := p.parseConcat()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseConcat() (ast.Expr, error) {
	left, err := p.parseAddSub()
	if err != nil {
		return nil, err
	}
	if p.cur().Type == lexer.CONCAT {
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseConcat() // right-associative
		if err != nil {
			return nil, err
		}
		return &ast.BinaryExpr{Line: line, Op: "..", Left: left, Right: right}, nil
	}
	return left, nil
}

func (p *Parser) parseAddSub() (ast.Expr, error) {
	left, err := p.parseMulDiv()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.PLUS || p.cur().Type == lexer.MINUS {
		line, op := p.cur().Line, p.cur().Lit
		p.next()
		p.skipNL()
		right, err := p.parseMulDiv()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseMulDiv() (ast.Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.cur().Type == lexer.STAR || p.cur().Type == lexer.SLASH || p.cur().Type == lexer.DSLASH || p.cur().Type == lexer.PERCENT {
		line, op := p.cur().Line, p.cur().Lit
		p.next()
		p.skipNL()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseUnary() (ast.Expr, error) {
	tok := p.cur()
	switch tok.Type {
	case lexer.MINUS:
		line := tok.Line
		p.next()
		p.skipNL()
		// -9223372036854775808 is the decimal INT64_MIN literal. It still
		// takes part in power/postfix precedence like any other number, so
		// `-9223372036854775808 ^ 2` parses as `-(9223372036854775808 ^ 2)`.
		if p.cur().Type == lexer.INT && p.cur().Lit == "9223372036854775808" {
			litTok := p.cur()
			p.next()
			var base ast.Expr = &ast.FloatLit{Line: litTok.Line, Value: 9223372036854775808}
			orig := base
			var err error
			base, err = p.parsePostfixTail(base)
			if err != nil {
				return nil, err
			}
			if p.cur().Type == lexer.CARET {
				caretLine := p.cur().Line
				p.next()
				p.skipNL()
				right, err := p.parseUnary()
				if err != nil {
					return nil, err
				}
				return &ast.UnaryExpr{Line: line, Op: "-", X: &ast.BinaryExpr{Line: caretLine, Op: "^", Left: base, Right: right}}, nil
			}
			if base == orig {
				return &ast.IntLit{Line: line, Value: -9223372036854775808}, nil
			}
			return &ast.UnaryExpr{Line: line, Op: "-", X: base}, nil
		}
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.UnaryExpr{Line: line, Op: "-", X: x}, nil
	case lexer.KW_NOT:
		line := tok.Line
		p.next()
		p.skipNL()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.UnaryExpr{Line: line, Op: "not", X: x}, nil
	case lexer.HASH:
		line := tok.Line
		p.next()
		p.skipNL()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.UnaryExpr{Line: line, Op: "#", X: x}, nil
	case lexer.TILDE:
		line := tok.Line
		p.next()
		p.skipNL()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.UnaryExpr{Line: line, Op: "~", X: x}, nil
	}
	return p.parsePower()
}

func (p *Parser) parsePower() (ast.Expr, error) {
	left, err := p.parsePostfix()
	if err != nil {
		return nil, err
	}
	if p.cur().Type == lexer.CARET {
		line := p.cur().Line
		p.next()
		p.skipNL()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.BinaryExpr{Line: line, Op: "^", Left: left, Right: right}, nil
	}
	return left, nil
}

func (p *Parser) parseCallArgs() ([]ast.Expr, error) {
	// current token is LPAREN, STRING or LBRACE
	if p.cur().Type == lexer.STRING {
		t := p.cur()
		p.next()
		return []ast.Expr{&ast.StringLit{Line: t.Line, Value: t.Lit}}, nil
	}
	if p.cur().Type == lexer.LBRACE {
		x, err := p.parseTableLit()
		if err != nil {
			return nil, err
		}
		return []ast.Expr{x}, nil
	}
	if _, err := p.expect(lexer.LPAREN); err != nil {
		return nil, err
	}
	p.nlSpace++
	p.skipNL()
	var args []ast.Expr
	if p.cur().Type != lexer.RPAREN {
		for {
			e, err := p.parseExpr()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			args = append(args, e)
			if p.cur().Type == lexer.COMMA {
				p.next()
				p.skipNL()
				continue
			}
			break
		}
	}
	p.skipNL()
	if _, err := p.expect(lexer.RPAREN); err != nil {
		p.nlSpace--
		return nil, err
	}
	p.nlSpace--
	return args, nil
}

func (p *Parser) parsePostfix() (ast.Expr, error) {
	x, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	return p.parsePostfixTail(x)
}

func (p *Parser) parsePostfixTail(x ast.Expr) (ast.Expr, error) {
	for {
		// A run of newlines (including blank lines) before `.`/`:` continues
		// the postfix chain.
		if p.nlSpace == 0 && p.toks[p.pos].Type == lexer.NEWLINE {
			j := p.pos
			for p.toks[j].Type == lexer.NEWLINE {
				j++
			}
			if p.toks[j].Type == lexer.DOT ||
				(p.toks[j].Type == lexer.COLON && !(j+1 < len(p.toks) && p.toks[j+1].Type == lexer.COLON)) {
				p.pos = j
				continue
			}
		}
		cur := p.cur()
		switch {
		case cur.Type == lexer.LPAREN || cur.Type == lexer.STRING || cur.Type == lexer.LBRACE:
			args, err := p.parseCallArgs()
			if err != nil {
				return nil, err
			}
			x = &ast.CallExpr{Callee: x, Args: args}
		case cur.Type == lexer.LBRACK:
			p.next()
			p.nlSpace++
			p.skipNL()
			idx, err := p.parseExpr()
			if err != nil {
				p.nlSpace--
				return nil, err
			}
			p.skipNL()
			if _, err := p.expect(lexer.RBRACK); err != nil {
				p.nlSpace--
				return nil, err
			}
			p.nlSpace--
			x = &ast.IndexExpr{X: x, Index: idx}
		case cur.Type == lexer.DOT:
			p.next()
			idTok, err := p.expectFieldName()
			if err != nil {
				return nil, err
			}
			x = &ast.IndexExpr{X: x, Index: &ast.StringLit{Line: idTok.Line, Value: idTok.Lit}}
		case cur.Type == lexer.COLON:
			if p.pos+1 < len(p.toks) && p.toks[p.pos+1].Type == lexer.COLON {
				return x, nil // ::label:: following an expression is a new statement
			}
			p.next()
			idTok, err := p.expectFieldName()
			if err != nil {
				return nil, err
			}
			args, err := p.parseCallArgs()
			if err != nil {
				return nil, err
			}
			x = &ast.MethodCallExpr{X: x, Name: idTok.Lit, Args: args}
		default:
			return x, nil
		}
	}
}

func (p *Parser) parsePrimary() (ast.Expr, error) {
	tok := p.cur()
	switch tok.Type {
	case lexer.INT:
		p.next()
		if strings.HasPrefix(tok.Lit, "0x") || strings.HasPrefix(tok.Lit, "0X") {
			v, _ := strconv.ParseUint(tok.Lit[2:], 16, 64)
			return &ast.IntLit{Line: tok.Line, Value: int64(v)}, nil
		}
		v, err := strconv.ParseInt(tok.Lit, 10, 64)
		if err != nil {
			f, _ := strconv.ParseFloat(tok.Lit, 64)
			return &ast.FloatLit{Line: tok.Line, Value: f}, nil
		}
		return &ast.IntLit{Line: tok.Line, Value: v}, nil
	case lexer.FLOAT:
		p.next()
		f64, _ := strconv.ParseFloat(tok.Lit, 64)
		return &ast.FloatLit{Line: tok.Line, Value: f64}, nil
	case lexer.STRING:
		p.next()
		return &ast.StringLit{Line: tok.Line, Value: tok.Lit}, nil
	case lexer.KW_TRUE:
		p.next()
		return &ast.BoolLit{Value: true}, nil
	case lexer.KW_FALSE:
		p.next()
		return &ast.BoolLit{Value: false}, nil
	case lexer.KW_NIL:
		p.next()
		return &ast.NilLit{Line: tok.Line}, nil
	case lexer.IDENT:
		p.next()
		return &ast.Var{Line: tok.Line, Name: tok.Lit}, nil
	case lexer.KW_STRUCT:
		// Outside declaration position `struct` is an ordinary identifier
		// (contextual keyword).
		p.next()
		return &ast.Var{Line: tok.Line, Name: "struct"}, nil
	case lexer.ELLIPSIS:
		p.next()
		return &ast.Vararg{Line: tok.Line}, nil
	case lexer.KW_FUNCTION:
		p.next()
		return p.parseFuncBody(tok.Line)
	case lexer.LPAREN:
		line := tok.Line
		p.next()
		p.nlSpace++
		p.skipNL()
		e, err := p.parseExpr()
		if err != nil {
			p.nlSpace--
			return nil, err
		}
		p.skipNL()
		if _, err := p.expect(lexer.RPAREN); err != nil {
			p.nlSpace--
			return nil, err
		}
		p.nlSpace--
		return &ast.ParenExpr{Line: line, X: e}, nil
	case lexer.ILLEGAL:
		return nil, p.errf(tok, "unexpected token")
	case lexer.LBRACE:
		return p.parseTableLit()
	default:
		return nil, p.errf(tok, "expected expression")
	}
}
