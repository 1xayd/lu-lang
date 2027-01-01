package parser

import (
	"fmt"
	"strconv"
	"strings"

	"lu/ast"
	"lu/lexer"
)

type Parser struct {
	l         *lexer.Lexer
	cur       lexer.Token
	peek      lexer.Token
	structSeq int
}

func New(l *lexer.Lexer) *Parser {
	p := &Parser{l: l}
	p.cur = l.NextToken()
	p.peek = l.NextToken()
	return p
}

func (p *Parser) next() {
	p.cur = p.peek
	p.peek = p.l.NextToken()
}

func (p *Parser) errf(tok lexer.Token, format string, args ...any) error {
	if tok.Type == lexer.ILLEGAL {
		return fmt.Errorf("lex error at %d:%d: %s", tok.Line, tok.Col, tok.Lit)
	}
	return fmt.Errorf("parse error at %d:%d: %s (got %q)", tok.Line, tok.Col, fmt.Sprintf(format, args...), tok.Lit)
}

func (p *Parser) expect(t lexer.TokenType) (lexer.Token, error) {
	if p.cur.Type != t {
		return lexer.Token{}, p.errf(p.cur, "expected %s", t)
	}
	tok := p.cur
	p.next()
	return tok, nil
}

func (p *Parser) skipSeps() {
	for p.cur.Type == lexer.SEMI || p.cur.Type == lexer.NEWLINE {
		p.next()
	}
}

func (p *Parser) ParseProgram() (*ast.Program, error) {
	prog := &ast.Program{}
	p.skipSeps()
	for p.cur.Type != lexer.EOF {
		st, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		prog.Stmts = append(prog.Stmts, st)
		p.skipSeps()
	}
	return prog, nil
}

func isBlockEnd(t lexer.TokenType) bool {
	switch t {
	case lexer.KW_END, lexer.KW_ELSE, lexer.KW_ELSEIF, lexer.KW_UNTIL, lexer.EOF:
		return true
	}
	return false
}

func (p *Parser) parseStmt() (ast.Stmt, error) {
	if p.cur.Type == lexer.ILLEGAL {
		return nil, p.errf(p.cur, "unexpected token")
	}
	switch p.cur.Type {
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
		return p.parseStructDecl()
	case lexer.KW_RETURN:
		return p.parseReturn()
	case lexer.KW_BREAK:
		tok := p.cur
		p.next()
		return &ast.BreakStmt{Line: tok.Line}, nil
	case lexer.KW_CONTINUE:
		tok := p.cur
		p.next()
		return &ast.ContinueStmt{Line: tok.Line}, nil
	default:
		return p.parseExprStmt()
	}
}

func (p *Parser) parseExprStmt() (ast.Stmt, error) {
	line := p.cur.Line
	x, err := p.parseExpr()
	if err != nil {
		return nil, err
	}

	compound := ""
	switch p.cur.Type {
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
		p.skipSeps()
		val, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if !isAssignable(x) {
			return nil, p.errf(p.cur, "invalid compound assignment left-hand side")
		}
		return &ast.AssignStmt{Line: line, Targets: []ast.Expr{x}, Values: []ast.Expr{val}, Ops: []string{compound}}, nil
	}

	if p.cur.Type == lexer.ASSIGN || p.cur.Type == lexer.COMMA {
		targets := []ast.Expr{x}
		for p.cur.Type == lexer.COMMA {
			p.next()
			p.skipSeps()
			t, err := p.parsePostfix()
			if err != nil {
				return nil, err
			}
			targets = append(targets, t)
		}
		// verify targets
		for _, t := range targets {
			if !isAssignable(t) {
				return nil, p.errf(p.cur, "invalid assignment left-hand side")
			}
		}
		if _, err := p.expect(lexer.ASSIGN); err != nil {
			return nil, err
		}
		p.skipSeps()
		var vals []ast.Expr
		for {
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.cur.Type == lexer.COMMA {
				p.next()
				p.skipSeps()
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
	return nil, p.errf(p.cur, "expression is not a statement (only function calls are allowed)")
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
	line := p.cur.Line
	p.next() // struct
	nameTok, err := p.expect(lexer.IDENT)
	if err != nil {
		return nil, err
	}
	type fieldDef struct {
		name string
		def  ast.Expr
	}
	var fields []fieldDef
	addField := func(name string, def ast.Expr) error {
		for _, f := range fields {
			if f.name == name {
				return fmt.Errorf("parse error at %d:%d: duplicate struct field %q", nameTok.Line, nameTok.Col, name)
			}
		}
		fields = append(fields, fieldDef{name: name, def: def})
		return nil
	}
	switch p.cur.Type {
	case lexer.LBRACE:
		p.next()
		p.skipSeps()
		for p.cur.Type != lexer.RBRACE && p.cur.Type != lexer.EOF {
			id, err := p.expect(lexer.IDENT)
			if err != nil {
				return nil, err
			}
			var def ast.Expr
			if p.cur.Type == lexer.ASSIGN {
				p.next()
				p.skipSeps()
				def, err = p.parseExpr()
				if err != nil {
					return nil, err
				}
			}
			if err := addField(id.Lit, def); err != nil {
				return nil, err
			}
			if p.cur.Type == lexer.COMMA || p.cur.Type == lexer.SEMI {
				p.next()
				p.skipSeps()
				continue
			}
			break
		}
		p.skipSeps()
		if _, err := p.expect(lexer.RBRACE); err != nil {
			return nil, err
		}
	case lexer.KW_DO:
		p.next()
		p.skipSeps()
		for p.cur.Type != lexer.KW_END && p.cur.Type != lexer.EOF {
			id, err := p.expect(lexer.IDENT)
			if err != nil {
				return nil, err
			}
			var def ast.Expr
			if p.cur.Type == lexer.ASSIGN {
				p.next()
				p.skipSeps()
				def, err = p.parseExpr()
				if err != nil {
					return nil, err
				}
			}
			if err := addField(id.Lit, def); err != nil {
				return nil, err
			}
			p.skipSeps()
			if p.cur.Type == lexer.COMMA || p.cur.Type == lexer.SEMI {
				p.next()
				p.skipSeps()
			}
		}
		if _, err := p.expect(lexer.KW_END); err != nil {
			return nil, err
		}
	case lexer.LPAREN:
		p.next()
		p.skipSeps()
		for p.cur.Type != lexer.RPAREN && p.cur.Type != lexer.EOF {
			id, err := p.expect(lexer.IDENT)
			if err != nil {
				return nil, err
			}
			var def ast.Expr
			if p.cur.Type == lexer.ASSIGN {
				p.next()
				p.skipSeps()
				def, err = p.parseExpr()
				if err != nil {
					return nil, err
				}
			}
			if err := addField(id.Lit, def); err != nil {
				return nil, err
			}
			if p.cur.Type == lexer.COMMA {
				p.next()
				p.skipSeps()
				continue
			}
			break
		}
		p.skipSeps()
		if _, err := p.expect(lexer.RPAREN); err != nil {
			return nil, err
		}
	default:
		return nil, p.errf(p.cur, "expected '{', 'do' or '(' after struct name")
	}

	p.structSeq++
	suffix := fmt.Sprintf("_%d_%d", line, p.structSeq)
	ctorName := "_struct_ctor" + suffix
	objName := "_struct_obj" + suffix
	lineVar := func(name string) ast.Expr { return &ast.Var{Line: line, Name: name} }
	var stmts []ast.Stmt
	// local Point = {}
	stmts = append(stmts, &ast.LocalStmt{
		Line:   line,
		Names:  []string{nameTok.Lit},
		Values: []ast.Expr{&ast.TableLit{Line: line}},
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
		body = append(body, &ast.LocalStmt{Line: line, Names: []string{ln}, Values: []ast.Expr{lineVar(pn)}})
		if f.def != nil {
			cond := &ast.BinaryExpr{Line: line, Op: "==", Left: lineVar(ln), Right: &ast.NilLit{Line: line}}
			assign := &ast.AssignStmt{Line: line, Targets: []ast.Expr{lineVar(ln)}, Values: []ast.Expr{f.def}, Ops: []string{""}}
			body = append(body, &ast.IfStmt{
				Line:    line,
				Clauses: []ast.IfClause{{Line: line, Cond: cond, Body: []ast.Stmt{assign}}},
			})
		}
	}
	var tblFields []ast.TableField
	for i, f := range fields {
		tblFields = append(tblFields, ast.TableField{
			Key:   &ast.StringLit{Line: line, Value: f.name},
			Value: lineVar(locals[i]),
		})
	}
	body = append(body, &ast.LocalStmt{
		Line:   line,
		Names:  []string{objName},
		Values: []ast.Expr{&ast.TableLit{Line: line, Fields: tblFields}},
	})
	body = append(body, &ast.ExprStmt{
		Line: line,
		X: &ast.CallExpr{
			Line:   line,
			Callee: lineVar("__setproto"),
			Args:   []ast.Expr{lineVar(objName), lineVar(nameTok.Lit)},
		},
	})
	body = append(body, &ast.ReturnStmt{Line: line, Values: []ast.Expr{lineVar(objName)}})
	ctor := &ast.FuncLit{Line: line, Params: params, Body: body}
	stmts = append(stmts, &ast.AssignStmt{
		Line:    line,
		Targets: []ast.Expr{&ast.IndexExpr{X: lineVar(nameTok.Lit), Index: &ast.StringLit{Line: line, Value: "new"}}},
		Values:  []ast.Expr{ctor},
		Ops:     []string{""},
	})
	_ = ctorName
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
	line := p.cur.Line
	if _, err := p.expect(lexer.KW_LOCAL); err != nil {
		return nil, err
	}
	if p.cur.Type == lexer.KW_FUNCTION {
		p.next()
		nameTok, err := p.expect(lexer.IDENT)
		if err != nil {
			return nil, err
		}
		fn, err := p.parseFuncBody(nameTok.Line)
		if err != nil {
			return nil, err
		}
		return &ast.LocalFuncStmt{Line: line, Name: nameTok.Lit, Func: fn}, nil
	}
	var names []string
	for {
		nameTok, err := p.expect(lexer.IDENT)
		if err != nil {
			return nil, err
		}
		names = append(names, nameTok.Lit)
		if p.cur.Type == lexer.COMMA {
			p.next()
			p.skipSeps()
			continue
		}
		break
	}
	var vals []ast.Expr
	p.skipSeps()
	if p.cur.Type == lexer.ASSIGN {
		p.next()
		p.skipSeps()
		for {
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.cur.Type == lexer.COMMA {
				p.next()
				p.skipSeps()
				continue
			}
			break
		}
	}
	return &ast.LocalStmt{Line: line, Names: names, Values: vals}, nil
}

func (p *Parser) parseFuncDecl() (ast.Stmt, error) {
	line := p.cur.Line
	p.next() // function
	nameTok, err := p.expect(lexer.IDENT)
	if err != nil {
		return nil, err
	}
	var target ast.Expr = &ast.Var{Line: nameTok.Line, Name: nameTok.Lit}
	for p.cur.Type == lexer.DOT || p.cur.Type == lexer.COLON {
		sep := p.cur.Type
		p.next()
		f, err := p.expect(lexer.IDENT)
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
	_, err := p.expect(lexer.LPAREN)
	if err != nil {
		return nil, err
	}
	p.skipSeps()
	var params []string
	var vararg bool

	if p.cur.Type != lexer.RPAREN {
		for {
			if p.cur.Type == lexer.ELLIPSIS {
				vararg = true
				p.next()
				break
			}
			t, err := p.expect(lexer.IDENT)
			if err != nil {
				return nil, err
			}
			params = append(params, t.Lit)
			if p.cur.Type == lexer.COMMA {
				p.next()
				p.skipSeps()
				continue
			}
			if p.cur.Type == lexer.ELLIPSIS {
				vararg = true
				p.next()
			}
			break
		}
	}

	_, err = p.expect(lexer.RPAREN)
	if err != nil {
		return nil, err
	}

	p.skipSeps()
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	if err != nil {
		return nil, err
	}
	_, err = p.expect(lexer.KW_END)
	if err != nil {
		return nil, err
	}
	return &ast.FuncLit{Line: line, Params: params, Vararg: vararg, Body: body}, nil
}

func (p *Parser) parseTableLit() (ast.Expr, error) {
	line := p.cur.Line
	_, err := p.expect(lexer.LBRACE)
	if err != nil {
		return nil, err
	}
	t := &ast.TableLit{Line: line}
	for p.cur.Type == lexer.NEWLINE || p.cur.Type == lexer.SEMI {
		p.next()
	}
	for p.cur.Type != lexer.RBRACE && p.cur.Type != lexer.EOF {
		var key ast.Expr
		var val ast.Expr

		if p.cur.Type == lexer.LBRACK {
			p.next()
			p.skipSeps()
			k, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			key = k
			p.skipSeps()
			_, err = p.expect(lexer.RBRACK)
			if err != nil {
				return nil, err
			}
			p.skipSeps()
			_, err = p.expect(lexer.ASSIGN)
			if err != nil {
				return nil, err
			}
			p.skipSeps()
			val, err = p.parseExpr()
			if err != nil {
				return nil, err
			}
		} else if p.cur.Type == lexer.IDENT && p.peek.Type == lexer.ASSIGN {
			id := p.cur.Lit
			p.next() // ident
			p.next() // =
			p.skipSeps()
			key = &ast.StringLit{Value: id}
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			val = v
		} else {
			key = nil
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			val = v
		}
		t.Fields = append(t.Fields, ast.TableField{Key: key, Value: val})

		if p.cur.Type == lexer.COMMA || p.cur.Type == lexer.SEMI {
			p.next()
			continue
		}
		break
	}
	_, err = p.expect(lexer.RBRACE)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (p *Parser) parseReturn() (ast.Stmt, error) {
	line := p.cur.Line
	_, err := p.expect(lexer.KW_RETURN)
	if err != nil {
		return nil, err
	}
	var vals []ast.Expr
	if p.cur.Type != lexer.SEMI && p.cur.Type != lexer.NEWLINE && !isBlockEnd(p.cur.Type) {
		for {
			v, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.cur.Type == lexer.COMMA {
				p.next()
				p.skipSeps()
				continue
			}
			break
		}
	}
	return &ast.ReturnStmt{Line: line, Values: vals}, nil
}

func (p *Parser) parseDo() (ast.Stmt, error) {
	line := p.cur.Line
	_, err := p.expect(lexer.KW_DO)
	if err != nil {
		return nil, err
	}
	p.skipSeps()
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	if err != nil {
		return nil, err
	}
	_, err = p.expect(lexer.KW_END)
	if err != nil {
		return nil, err
	}
	return &ast.DoStmt{Line: line, Body: body}, nil
}

func (p *Parser) parseWhile() (ast.Stmt, error) {
	line := p.cur.Line
	_, err := p.expect(lexer.KW_WHILE)
	if err != nil {
		return nil, err
	}
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	p.skipSeps()
	_, err = p.expect(lexer.KW_DO)
	if err != nil {
		return nil, err
	}
	p.skipSeps()
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	if err != nil {
		return nil, err
	}
	_, err = p.expect(lexer.KW_END)
	if err != nil {
		return nil, err
	}
	return &ast.WhileStmt{Line: line, Cond: cond, Body: body}, nil
}

func (p *Parser) parseRepeat() (ast.Stmt, error) {
	line := p.cur.Line
	_, err := p.expect(lexer.KW_REPEAT)
	if err != nil {
		return nil, err
	}
	p.skipSeps()
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_UNTIL: true})
	if err != nil {
		return nil, err
	}
	_, err = p.expect(lexer.KW_UNTIL)
	if err != nil {
		return nil, err
	}
	p.skipSeps()
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return &ast.RepeatStmt{Line: line, Body: body, Cond: cond}, nil
}

func (p *Parser) parseFor() (ast.Stmt, error) {
	line := p.cur.Line
	_, err := p.expect(lexer.KW_FOR)
	if err != nil {
		return nil, err
	}
	nameTok, err := p.expect(lexer.IDENT)
	if err != nil {
		return nil, err
	}
	if p.cur.Type == lexer.ASSIGN {
		p.next()
		p.skipSeps()
		start, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipSeps()
		if _, err := p.expect(lexer.COMMA); err != nil {
			return nil, err
		}
		p.skipSeps()
		limit, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipSeps()
		var step ast.Expr
		if p.cur.Type == lexer.COMMA {
			p.next()
			p.skipSeps()
			step, err = p.parseExpr()
			if err != nil {
				return nil, err
			}
		}
		p.skipSeps()
		if _, err := p.expect(lexer.KW_DO); err != nil {
			return nil, err
		}
		p.skipSeps()
		body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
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
	for p.cur.Type == lexer.COMMA {
		p.next()
		p.skipSeps()
		t, err := p.expect(lexer.IDENT)
		if err != nil {
			return nil, err
		}
		names = append(names, t.Lit)
	}
	p.skipSeps()
	if _, err := p.expect(lexer.KW_IN); err != nil {
		return nil, err
	}
	p.skipSeps()
	kind := ""
	var table ast.Expr
	// Recognise pairs(t), ipairs(t), and next-style generic iterators.
	if p.cur.Type == lexer.IDENT && (p.cur.Lit == "pairs" || p.cur.Lit == "ipairs") && p.peek.Type == lexer.LPAREN {
		kind = p.cur.Lit
		p.next()
		p.next()
		p.skipSeps()
		table, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipSeps()
		if _, err := p.expect(lexer.RPAREN); err != nil {
			return nil, err
		}
	} else {
		// fall back: treat as pairs(expr)
		kind = "pairs"
		table, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	p.skipSeps()
	if _, err := p.expect(lexer.KW_DO); err != nil {
		return nil, err
	}
	p.skipSeps()
	body, err := p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(lexer.KW_END); err != nil {
		return nil, err
	}
	return &ast.ForInStmt{Line: line, Names: names, Kind: kind, Table: table, Body: body}, nil
}

func (p *Parser) parseIf() (ast.Stmt, error) {
	line := p.cur.Line
	_, err := p.expect(lexer.KW_IF)
	if err != nil {
		return nil, err
	}
	cond, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	p.skipSeps()
	_, err = p.expect(lexer.KW_THEN)
	if err != nil {
		return nil, err
	}
	p.skipSeps()

	stop := map[lexer.TokenType]bool{lexer.KW_ELSEIF: true, lexer.KW_ELSE: true, lexer.KW_END: true}
	body, err := p.parseBlock(stop)
	if err != nil {
		return nil, err
	}

	clauses := []ast.IfClause{{Line: line, Cond: cond, Body: body}}

	for p.cur.Type == lexer.KW_ELSEIF {
		cl := p.cur.Line
		p.next()
		c2, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipSeps()
		_, err = p.expect(lexer.KW_THEN)
		if err != nil {
			return nil, err
		}
		p.skipSeps()
		b2, err := p.parseBlock(stop)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, ast.IfClause{Line: cl, Cond: c2, Body: b2})
	}

	var elseBody []ast.Stmt
	elseLine := line
	if p.cur.Type == lexer.KW_ELSE {
		elseLine = p.cur.Line
		p.next()
		p.skipSeps()
		elseBody, err = p.parseBlock(map[lexer.TokenType]bool{lexer.KW_END: true})
		if err != nil {
			return nil, err
		}
	}

	_, err = p.expect(lexer.KW_END)
	if err != nil {
		return nil, err
	}
	_ = elseLine
	return &ast.IfStmt{Line: line, Clauses: clauses, Else: elseBody}, nil
}

func (p *Parser) parseBlock(stop map[lexer.TokenType]bool) ([]ast.Stmt, error) {
	var out []ast.Stmt
	p.skipSeps()
	for p.cur.Type != lexer.EOF && !stop[p.cur.Type] {
		st, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		out = append(out, st)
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
	for p.cur.Type == lexer.KW_OR {
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	for p.cur.Type == lexer.KW_AND {
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
		switch p.cur.Type {
		case lexer.EQ, lexer.NEQ, lexer.LT, lexer.LTE, lexer.GT, lexer.GTE:
			op = p.cur.Lit
		default:
			return left, nil
		}
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	for p.cur.Type == lexer.PIPE {
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	for p.cur.Type == lexer.TILDE {
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	for p.cur.Type == lexer.AMP {
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	for p.cur.Type == lexer.SHL || p.cur.Type == lexer.SHR {
		line, op := p.cur.Line, p.cur.Lit
		p.next()
		p.skipSeps()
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
	if p.cur.Type == lexer.CONCAT {
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	for p.cur.Type == lexer.PLUS || p.cur.Type == lexer.MINUS {
		line, op := p.cur.Line, p.cur.Lit
		p.next()
		p.skipSeps()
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
	for p.cur.Type == lexer.STAR || p.cur.Type == lexer.SLASH || p.cur.Type == lexer.DSLASH || p.cur.Type == lexer.PERCENT {
		line, op := p.cur.Line, p.cur.Lit
		p.next()
		p.skipSeps()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = &ast.BinaryExpr{Line: line, Op: op, Left: left, Right: right}
	}
	return left, nil
}

func (p *Parser) parseUnary() (ast.Expr, error) {
	switch p.cur.Type {
	case lexer.MINUS:
		line := p.cur.Line
		p.next()
		p.skipSeps()
		// -9223372036854775808 is the decimal INT64_MIN literal.
		if p.cur.Type == lexer.INT && p.cur.Lit == "9223372036854775808" {
			p.next()
			return &ast.IntLit{Line: line, Value: -9223372036854775808}, nil
		}
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.UnaryExpr{Line: line, Op: "-", X: x}, nil
	case lexer.KW_NOT:
		line := p.cur.Line
		p.next()
		p.skipSeps()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.UnaryExpr{Line: line, Op: "not", X: x}, nil
	case lexer.HASH:
		line := p.cur.Line
		p.next()
		p.skipSeps()
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &ast.UnaryExpr{Line: line, Op: "#", X: x}, nil
	case lexer.TILDE:
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	if p.cur.Type == lexer.CARET {
		line := p.cur.Line
		p.next()
		p.skipSeps()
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
	if p.cur.Type == lexer.STRING {
		t := p.cur
		p.next()
		return []ast.Expr{&ast.StringLit{Line: t.Line, Value: t.Lit}}, nil
	}
	if p.cur.Type == lexer.LBRACE {
		x, err := p.parseTableLit()
		if err != nil {
			return nil, err
		}
		return []ast.Expr{x}, nil
	}
	if _, err := p.expect(lexer.LPAREN); err != nil {
		return nil, err
	}
	p.skipSeps()
	var args []ast.Expr
	if p.cur.Type != lexer.RPAREN {
		for {
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			args = append(args, e)
			if p.cur.Type == lexer.COMMA {
				p.next()
				p.skipSeps()
				continue
			}
			break
		}
	}
	p.skipSeps()
	if _, err := p.expect(lexer.RPAREN); err != nil {
		return nil, err
	}
	return args, nil
}

func (p *Parser) parsePostfix() (ast.Expr, error) {
	x, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for {
		if p.cur.Type == lexer.NEWLINE && (p.peek.Type == lexer.COLON || p.peek.Type == lexer.DOT) {
			p.skipSeps()
			continue
		}
		switch {
		case p.cur.Type == lexer.LPAREN || p.cur.Type == lexer.STRING || p.cur.Type == lexer.LBRACE:
			args, err := p.parseCallArgs()
			if err != nil {
				return nil, err
			}
			x = &ast.CallExpr{Callee: x, Args: args}
		case p.cur.Type == lexer.LBRACK:
			p.next()
			p.skipSeps()
			idx, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			p.skipSeps()
			if _, err := p.expect(lexer.RBRACK); err != nil {
				return nil, err
			}
			x = &ast.IndexExpr{X: x, Index: idx}
		case p.cur.Type == lexer.DOT:
			p.next()
			idTok, err := p.expect(lexer.IDENT)
			if err != nil {
				return nil, err
			}
			x = &ast.IndexExpr{X: x, Index: &ast.StringLit{Line: idTok.Line, Value: idTok.Lit}}
		case p.cur.Type == lexer.COLON:
			p.next()
			idTok, err := p.expect(lexer.IDENT)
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
	switch p.cur.Type {
	case lexer.INT:
		t := p.cur
		p.next()
		if strings.HasPrefix(t.Lit, "0x") || strings.HasPrefix(t.Lit, "0X") {
			v, _ := strconv.ParseUint(t.Lit[2:], 16, 64)
			return &ast.IntLit{Line: t.Line, Value: int64(v)}, nil
		}
		v, err := strconv.ParseInt(t.Lit, 10, 64)
		if err != nil {
			f, _ := strconv.ParseFloat(t.Lit, 64)
			return &ast.FloatLit{Line: t.Line, Value: f}, nil
		}
		return &ast.IntLit{Line: t.Line, Value: v}, nil
	case lexer.FLOAT:
		t := p.cur
		p.next()
		f64, _ := strconv.ParseFloat(t.Lit, 64)
		return &ast.FloatLit{Line: t.Line, Value: f64}, nil
	case lexer.STRING:
		t := p.cur
		p.next()
		return &ast.StringLit{Line: t.Line, Value: t.Lit}, nil
	case lexer.KW_TRUE:
		p.next()
		return &ast.BoolLit{Value: true}, nil
	case lexer.KW_FALSE:
		p.next()
		return &ast.BoolLit{Value: false}, nil
	case lexer.KW_NIL:
		t := p.cur
		p.next()
		return &ast.NilLit{Line: t.Line}, nil
	case lexer.IDENT:
		t := p.cur
		p.next()
		return &ast.Var{Line: t.Line, Name: t.Lit}, nil
	case lexer.ELLIPSIS:
		t := p.cur
		p.next()
		return &ast.Vararg{Line: t.Line}, nil
	case lexer.KW_FUNCTION:
		t := p.cur
		p.next()
		return p.parseFuncBody(t.Line)
	case lexer.LPAREN:
		line := p.cur.Line
		p.next()
		p.skipSeps()
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		p.skipSeps()
		_, err = p.expect(lexer.RPAREN)
		if err != nil {
			return nil, err
		}
		return &ast.ParenExpr{Line: line, X: e}, nil
	case lexer.ILLEGAL:
		return nil, p.errf(p.cur, "unexpected token")
	case lexer.LBRACE:
		return p.parseTableLit()
	default:
		return nil, p.errf(p.cur, "expected expression")
	}
}
