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
	if toks[0].Lit != "ABC" {
		// sanity for other escape placement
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
	toks := lexAll("(\n)\n;\n")
	types := make([]TokenType, 0, len(toks))
	for _, tok := range toks {
		types = append(types, tok.Type)
	}
	want := []TokenType{LPAREN, RPAREN, NEWLINE, SEMI, NEWLINE, EOF}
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
