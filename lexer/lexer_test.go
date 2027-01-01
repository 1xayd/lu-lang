package lexer

import (
	"bytes"
	"strings"
	"testing"
)

func lexAll(src string) []Token {
	l := New(src)
	var toks []Token
	for {
		t := l.NextToken()
		toks = append(toks, t)
		if t.Type == EOF {
			return toks
		}
		if len(toks) > 10000 {
			return toks
		}
	}
}

func TestHexEscapes(t *testing.T) {
	toks := lexAll(`"\x41\x42"`)
	if toks[0].Type != STRING || toks[0].Lit != "AB" {
		t.Fatalf("hex escape: got %v %q", toks[0].Type, toks[0].Lit)
	}
	if len(toks) != 2 || toks[1].Type != EOF {
		t.Fatalf("hex escape: unexpected trailing tokens %#v", toks)
	}
	toks = lexAll(`"A\x42C"`)
	if toks[0].Type != STRING || toks[0].Lit != "ABC" {
		t.Fatalf("hex escape mid-string: got %q", toks[0].Lit)
	}
}

func TestMalformedNumbers(t *testing.T) {
	for _, src := range []string{"12abc", "1_000", "0x1G", "1.5.5", "1e", "1e+", "0x", "1e-"} {
		toks := lexAll(src)
		if toks[0].Type != ILLEGAL {
			t.Errorf("%q: expected ILLEGAL, got %v %q", src, toks[0].Type, toks[0].Lit)
		}
	}
	// Valid concat must still lex.
	toks := lexAll("1..2")
	if toks[0].Type != INT || toks[1].Type != CONCAT || toks[2].Type != INT {
		t.Fatalf("1..2 lexed as %#v", toks[:3])
	}
}

func TestLongCommentEOF(t *testing.T) {
	toks := lexAll("--[[ unterminated\nprint(1)\n")
	if toks[0].Type != ILLEGAL || !strings.Contains(toks[0].Lit, "unterminated long comment") {
		t.Fatalf("unterminated long comment: got %v %q", toks[0].Type, toks[0].Lit)
	}
}

func TestCRLFContinuation(t *testing.T) {
	toks := lexAll("\"a\\\r\nb\"")
	if toks[0].Type != STRING || toks[0].Lit != "ab" {
		t.Fatalf("CRLF continuation: got %v %q", toks[0].Type, toks[0].Lit)
	}
	toks = lexAll("\"a\\\rb\"")
	if toks[0].Type != STRING || toks[0].Lit != "ab" {
		t.Fatalf("CR continuation: got %v %q", toks[0].Type, toks[0].Lit)
	}
}

func TestFloatOverflowAndBigInt(t *testing.T) {
	toks := lexAll("1e999 9223372036854775808")
	if toks[0].Type != FLOAT || toks[0].Lit != "1e999" {
		t.Fatalf("1e999: got %v %q", toks[0].Type, toks[0].Lit)
	}
	if toks[1].Type != INT || toks[1].Lit != "9223372036854775808" {
		t.Fatalf("9223372036854775808 should reach parser as INT: got %v %q", toks[1].Type, toks[1].Lit)
	}
}

func TestBOMInvalidUTF8NUL(t *testing.T) {
	toks := lexAll("\xef\xbb\xbfprint")
	if toks[0].Type != IDENT || toks[0].Lit != "print" {
		t.Fatalf("BOM: got %v %q", toks[0].Type, toks[0].Lit)
	}
	// Raw invalid UTF-8 bytes inside a string literal must be preserved.
	src := "\"\xff\xfe\""
	toks = lexAll(src)
	if toks[0].Type != STRING || !bytes.Equal([]byte(toks[0].Lit), []byte{0xff, 0xfe}) {
		t.Fatalf("invalid UTF-8 string: got %v %q", toks[0].Type, []byte(toks[0].Lit))
	}
	toks = lexAll("print(1)\x00print(2)")
	found := false
	for _, tok := range toks {
		if tok.Type == ILLEGAL && strings.Contains(tok.Lit, "NUL") {
			found = true
		}
	}
	if !found {
		t.Fatalf("embedded NUL should be ILLEGAL, got %#v", toks)
	}
}

func TestNewlineNestingAndSemi(t *testing.T) {
	// Newlines are always emitted, including inside (), [], {}; the parser
	// decides contextually where they are whitespace.
	toks := lexAll("(\n)\n;\n")
	types := make([]TokenType, 0, len(toks))
	for _, tok := range toks {
		types = append(types, tok.Type)
	}
	want := []TokenType{LPAREN, NEWLINE, RPAREN, NEWLINE, SEMI, NEWLINE, EOF}
	if len(types) != len(want) {
		t.Fatalf("tokens %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Fatalf("token %d = %v, want %v", i, types[i], want[i])
		}
	}
	toks = lexAll("a ..= b")
	if toks[1].Type != CONCAT_ASSIGN {
		t.Fatalf("..= token: got %v", toks[1].Type)
	}
}

func TestNewlinesPreservedInNesting(t *testing.T) {
	cases := []struct {
		src       string
		expectNL  int
		checkPair string
	}{
		{"{\n1\n}", 2, "RBRACE"},
		{"f(\n1,\n2\n)", 3, "RPAREN"},
		{"t[\n1\n]", 2, "RBRACK"},
		{"{\n g = function() return\nprint(\"B\") end\n}", 3, "KW_END"},
		{"(function() return\n99 end)()", 1, "RPAREN"},
	}
	for _, tc := range cases {
		toks := lexAll(tc.src)
		n := 0
		for _, tok := range toks {
			if tok.Type == NEWLINE {
				n++
			}
		}
		if n != tc.expectNL {
			t.Errorf("%q: got %d NEWLINE tokens, want %d", tc.src, n, tc.expectNL)
		}
	}
	// A newline token must sit between `return` and the next line inside a
	// table-nested function literal.
	toks := lexAll("{\n g = function() return\nprint(\"B\") end\n}")
	sawReturnThenNL := false
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Type == KW_RETURN && toks[i+1].Type == NEWLINE {
			sawReturnThenNL = true
		}
	}
	if !sawReturnThenNL {
		t.Fatalf("expected NEWLINE right after return inside nested function: %#v", toks)
	}
}

func TestLongCommentNewline(t *testing.T) {
	toks := lexAll("return --[[\ncomment]] print(1)")
	if toks[0].Type != KW_RETURN || toks[1].Type != NEWLINE {
		t.Fatalf("long comment newline: got %v %v", toks[0].Type, toks[1].Type)
	}
	if toks[1].Line != 1 || toks[1].Col != 12 {
		t.Fatalf("long comment newline position = %d:%d, want 1:12", toks[1].Line, toks[1].Col)
	}
	if toks[2].Type != IDENT || toks[2].Lit != "print" || toks[2].Line != 2 || toks[2].Col != 11 {
		t.Fatalf("token after long comment = %#v", toks[2])
	}
	// Single-line long comment produces no NEWLINE.
	toks = lexAll("return --[[x]] 1")
	if toks[1].Type != INT {
		t.Fatalf("single-line long comment: got %v %q", toks[1].Type, toks[1].Lit)
	}
}

func TestLoneCRNewlinesAndComments(t *testing.T) {
	toks := lexAll("print(1)\r-- comment\rprint(2)\r")
	idents := 0
	newlines := 0
	for _, tok := range toks {
		if tok.Type == IDENT && tok.Lit == "print" {
			idents++
		}
		if tok.Type == NEWLINE {
			newlines++
		}
	}
	if idents != 2 || newlines != 3 {
		t.Fatalf("lone CR file: idents=%d newlines=%d tokens=%#v", idents, newlines, toks)
	}
	toks = lexAll("return\rprint(\"side\")")
	if toks[0].Type != KW_RETURN || toks[1].Type != NEWLINE || toks[2].Type != IDENT {
		t.Fatalf("lone CR after return: %#v", toks[:3])
	}
	// CRLF counts as a single newline.
	toks = lexAll("a\r\nb\r\n")
	if toks[0].Type != IDENT || toks[1].Type != NEWLINE || toks[2].Type != IDENT || toks[3].Type != NEWLINE {
		t.Fatalf("CRLF lexing: %#v", toks[:4])
	}
}

func TestNULInStringAndComment(t *testing.T) {
	illegal := []string{
		"\"a\x00b\"",
		"'a\x00b'",
		"-- a\x00 b\n",
		"--[[ a\x00 b ]]",
	}
	for _, src := range illegal {
		toks := lexAll(src)
		if toks[0].Type != ILLEGAL || !strings.Contains(toks[0].Lit, "NUL") {
			t.Errorf("%q: expected NUL lex error, got %v %q", src, toks[0].Type, toks[0].Lit)
		}
	}
	// Escaped NULs are still valid.
	for _, src := range []string{`"\0"`, `"\x00"`} {
		toks := lexAll(src)
		if toks[0].Type != STRING || !bytes.Equal([]byte(toks[0].Lit), []byte{0}) {
			t.Errorf("%s: escaped NUL should work, got %v %q", src, toks[0].Type, []byte(toks[0].Lit))
		}
	}
}

func TestTokenPositions(t *testing.T) {
	toks := lexAll("local\n")
	if toks[0].Type != KW_LOCAL || toks[0].Line != 1 || toks[0].Col != 1 {
		t.Fatalf("local token = %#v", toks[0])
	}
	if toks[1].Type != NEWLINE || toks[1].Line != 1 || toks[1].Col != 6 {
		t.Fatalf("NEWLINE token = %#v, want 1:6", toks[1])
	}
	if toks[2].Type != EOF || toks[2].Line != 2 || toks[2].Col != 1 {
		t.Fatalf("EOF token = %#v, want 2:1", toks[2])
	}
	toks = lexAll("local x = 1\nprint(x)")
	if toks[4].Type != NEWLINE || toks[4].Line != 1 || toks[4].Col != 12 {
		t.Fatalf("NEWLINE after stmt = %#v, want 1:12", toks[4])
	}
	if toks[5].Type != IDENT || toks[5].Line != 2 || toks[5].Col != 1 {
		t.Fatalf("token on line 2 = %#v", toks[5])
	}
	toks = lexAll("(\n)")
	if toks[1].Type != NEWLINE || toks[1].Line != 1 || toks[1].Col != 2 {
		t.Fatalf("nested NEWLINE = %#v, want 1:2", toks[1])
	}
}

func TestUnicodeIdentifiers(t *testing.T) {
	toks := lexAll("local café = 1")
	if toks[0].Type != KW_LOCAL {
		t.Fatalf("expected local, got %v", toks[0].Type)
	}
	if toks[1].Type != IDENT || toks[1].Lit != "café" {
		t.Fatalf("unicode ident = %v %q", toks[1].Type, toks[1].Lit)
	}
	if toks[2].Type != ASSIGN || toks[3].Type != INT {
		t.Fatalf("tokens after unicode ident = %#v", toks[2:4])
	}
	toks = lexAll("naïve_2 = π + 1")
	if toks[0].Type != IDENT || toks[0].Lit != "naïve_2" {
		t.Fatalf("ident start/continue = %v %q", toks[0].Type, toks[0].Lit)
	}
	if toks[2].Type != IDENT || toks[2].Lit != "π" {
		t.Fatalf("unicode symbol ident = %v %q", toks[2].Type, toks[2].Lit)
	}
	// Non-letter non-ASCII bytes are still rejected.
	toks = lexAll("local € = 1")
	if toks[1].Type != ILLEGAL {
		t.Fatalf("expected ILLEGAL for €, got %v %q", toks[1].Type, toks[1].Lit)
	}
}
