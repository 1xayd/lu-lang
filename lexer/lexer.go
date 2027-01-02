package lexer

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Lexer operates on raw source bytes so byte strings (including arbitrary
// bytes produced by \xHH escapes) are preserved exactly. UTF-8 BOMs are
// skipped; embedded NUL bytes are reported as errors instead of silently
// truncating the source.
type Lexer struct {
	src  []byte
	i    int // index of current byte; -1 initially
	line int
	col  int
}

func New(input string) *Lexer {
	b := []byte(input)
	// Skip a UTF-8 BOM.
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		b = b[3:]
	}
	l := &Lexer{src: b, i: -1, line: 1, col: 1}
	l.advance()
	return l
}

func (l *Lexer) eof() bool { return l.i >= len(l.src) }

// advance moves to the next source byte. l.line/l.col always describe the
// byte at l.i (1-based line and column). LF, CRLF, and lone CR all advance
// the line counter; CRLF counts as a single line break.
func (l *Lexer) advance() {
	if l.i >= 0 && l.i < len(l.src) {
		switch l.src[l.i] {
		case '\n':
			l.line++
			l.col = 1
		case '\r':
			if l.i+1 >= len(l.src) || l.src[l.i+1] != '\n' {
				l.line++
				l.col = 1
			}
		default:
			l.col++
		}
	}
	l.i++
}

func (l *Lexer) cur() byte {
	if l.eof() {
		return 0
	}
	return l.src[l.i]
}

// peekN returns the byte n positions after the current one.
func (l *Lexer) peekN(n int) (byte, bool) {
	j := l.i + n
	if j < 0 || j >= len(l.src) {
		return 0, false
	}
	return l.src[j], true
}

// peek returns the byte n positions after the current one, or 0 at EOF.
func (l *Lexer) peek(n int) byte {
	b, _ := l.peekN(n)
	return b
}

var kw = map[string]TokenType{
	"local":    KW_LOCAL,
	"if":       KW_IF,
	"then":     KW_THEN,
	"elseif":   KW_ELSEIF,
	"else":     KW_ELSE,
	"end":      KW_END,
	"true":     KW_TRUE,
	"false":    KW_FALSE,
	"nil":      KW_NIL,
	"and":      KW_AND,
	"or":       KW_OR,
	"not":      KW_NOT,
	"while":    KW_WHILE,
	"do":       KW_DO,
	"function": KW_FUNCTION,
	"return":   KW_RETURN,
	"break":    KW_BREAK,
	"continue": KW_CONTINUE,
	"for":      KW_FOR,
	"in":       KW_IN,
	"repeat":   KW_REPEAT,
	"until":    KW_UNTIL,
	"struct":   KW_STRUCT,
	"defer":    KW_DEFER,
	"goto":     KW_GOTO,
}

func (l *Lexer) NextToken() Token {
	for {
		// Skip non-newline whitespace.
		for !l.eof() {
			c := l.cur()
			if c == ' ' || c == '\t' || c == '\v' || c == '\f' {
				l.advance()
				continue
			}
			break
		}
		line, col := l.line, l.col
		if l.eof() {
			return Token{Type: EOF, Lit: "", Line: line, Col: col}
		}
		c := l.cur()
		if c == 0 {
			l.advance()
			return Token{Type: ILLEGAL, Lit: "unexpected NUL byte in source", Line: line, Col: col}
		}
		// LF, CRLF, and lone CR are all newlines. Newlines are always
		// emitted; the parser decides contextually where they are whitespace.
		if c == '\n' || c == '\r' {
			if c == '\r' && l.peek(1) == '\n' {
				l.advance()
				l.advance()
			} else {
				l.advance()
			}
			return Token{Type: NEWLINE, Lit: "\n", Line: line, Col: col}
		}
		if c == ';' {
			l.advance()
			return Token{Type: SEMI, Lit: ";", Line: line, Col: col}
		}

		// comments: -- line or --[[ long ]] / --[=[ long ]=]
		if c == '-' && l.peek(1) == '-' {
			l.advance()
			l.advance()
			if !l.eof() && l.cur() == '[' {
				eq := 0
				j := 1
				for l.peek(j) == '=' {
					eq++
					j++
				}
				if l.peek(j) == '[' {
					// consume opening bracket
					for k := 0; k < j+1; k++ {
						l.advance()
					}
					closeStr := "]" + strings.Repeat("=", eq) + "]"
					closed := false
					nlLine, nlCol := 0, 0
					for !l.eof() {
						ch := l.cur()
						if ch == 0 {
							return Token{Type: ILLEGAL, Lit: "unexpected NUL byte in comment", Line: l.line, Col: l.col}
						}
						if nlLine == 0 && (ch == '\n' || ch == '\r') {
							nlLine, nlCol = l.line, l.col
						}
						if ch == ']' {
							ok := true
							for k := 0; k < len(closeStr); k++ {
								b, valid := l.peekN(k)
								if !valid || b != closeStr[k] {
									ok = false
									break
								}
							}
							if ok {
								for range closeStr {
									l.advance()
								}
								closed = true
								break
							}
						}
						l.advance()
					}
					if !closed {
						return Token{Type: ILLEGAL, Lit: "unterminated long comment", Line: line, Col: col}
					}
					if nlLine != 0 {
						// A long comment containing newlines is whitespace that
						// still separates statements/expressions.
						return Token{Type: NEWLINE, Lit: "\n", Line: nlLine, Col: nlCol}
					}
					continue // skip whitespace after comment; may yield newline next
				}
			}
			for !l.eof() {
				ch := l.cur()
				if ch == '\n' || ch == '\r' {
					break
				}
				if ch == 0 {
					return Token{Type: ILLEGAL, Lit: "unexpected NUL byte in comment", Line: l.line, Col: l.col}
				}
				l.advance()
			}
			continue
		}

		startLine, startCol := line, col
		switch c {
		case '.':
			if l.peek(1) == '.' && l.peek(2) == '.' {
				l.advance()
				l.advance()
				l.advance()
				return Token{Type: ELLIPSIS, Lit: "...", Line: startLine, Col: startCol}
			}
			if l.peek(1) == '.' {
				if l.peek(2) == '=' {
					l.advance()
					l.advance()
					l.advance()
					return Token{Type: CONCAT_ASSIGN, Lit: "..=", Line: startLine, Col: startCol}
				}
				l.advance()
				l.advance()
				return Token{Type: CONCAT, Lit: "..", Line: startLine, Col: startCol}
			}
			if isDigit(l.peek(1)) {
				return l.lexNumberOrDot(startLine, startCol)
			}
			l.advance()
			return Token{Type: DOT, Lit: ".", Line: startLine, Col: startCol}

		case '#':
			l.advance()
			return Token{Type: HASH, Lit: "#", Line: startLine, Col: startCol}
		case '{':
			l.advance()
			return Token{Type: LBRACE, Lit: "{", Line: startLine, Col: startCol}
		case '}':
			l.advance()
			return Token{Type: RBRACE, Lit: "}", Line: startLine, Col: startCol}
		case '[':
			l.advance()
			return Token{Type: LBRACK, Lit: "[", Line: startLine, Col: startCol}
		case ']':
			l.advance()
			return Token{Type: RBRACK, Lit: "]", Line: startLine, Col: startCol}
		case '(':
			l.advance()
			return Token{Type: LPAREN, Lit: "(", Line: startLine, Col: startCol}
		case ')':
			l.advance()
			return Token{Type: RPAREN, Lit: ")", Line: startLine, Col: startCol}

		case ':':
			l.advance()
			return Token{Type: COLON, Lit: ":", Line: startLine, Col: startCol}
		case '"', '\'':
			s, err := l.readString(c)
			if err != nil {
				return Token{Type: ILLEGAL, Lit: err.Error(), Line: startLine, Col: startCol}
			}
			return Token{Type: STRING, Lit: s, Line: startLine, Col: startCol}
		case '=':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: EQ, Lit: "==", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: ASSIGN, Lit: "=", Line: startLine, Col: startCol}
		case '~':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: NEQ, Lit: "~=", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: TILDE, Lit: "~", Line: startLine, Col: startCol}
		case '<':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: LTE, Lit: "<=", Line: startLine, Col: startCol}
			}
			if l.peek(1) == '<' {
				l.advance()
				l.advance()
				return Token{Type: SHL, Lit: "<<", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: LT, Lit: "<", Line: startLine, Col: startCol}
		case '>':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: GTE, Lit: ">=", Line: startLine, Col: startCol}
			}
			if l.peek(1) == '>' {
				l.advance()
				l.advance()
				return Token{Type: SHR, Lit: ">>", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: GT, Lit: ">", Line: startLine, Col: startCol}
		case '+':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: PLUS_ASSIGN, Lit: "+=", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: PLUS, Lit: "+", Line: startLine, Col: startCol}
		case '-':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: MINUS_ASSIGN, Lit: "-=", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: MINUS, Lit: "-", Line: startLine, Col: startCol}
		case '*':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: STAR_ASSIGN, Lit: "*=", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: STAR, Lit: "*", Line: startLine, Col: startCol}
		case '/':
			if l.peek(1) == '/' {
				l.advance()
				l.advance()
				if !l.eof() && l.cur() == '=' {
					l.advance()
					return Token{Type: DSLASH_ASSIGN, Lit: "//=", Line: startLine, Col: startCol}
				}
				return Token{Type: DSLASH, Lit: "//", Line: startLine, Col: startCol}
			}
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: SLASH_ASSIGN, Lit: "/=", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: SLASH, Lit: "/", Line: startLine, Col: startCol}
		case '%':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: PERCENT_ASSIGN, Lit: "%=", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: PERCENT, Lit: "%", Line: startLine, Col: startCol}
		case '^':
			if l.peek(1) == '=' {
				l.advance()
				l.advance()
				return Token{Type: CARET_ASSIGN, Lit: "^=", Line: startLine, Col: startCol}
			}
			l.advance()
			return Token{Type: CARET, Lit: "^", Line: startLine, Col: startCol}
		case '&':
			l.advance()
			return Token{Type: AMP, Lit: "&", Line: startLine, Col: startCol}
		case '|':
			l.advance()
			return Token{Type: PIPE, Lit: "|", Line: startLine, Col: startCol}
		case ',':
			l.advance()
			return Token{Type: COMMA, Lit: ",", Line: startLine, Col: startCol}
		}

		if l.isIdentStartAt(l.i) {
			s := l.readIdent()
			if t, ok := kw[s]; ok {
				return Token{Type: t, Lit: s, Line: startLine, Col: startCol}
			}
			return Token{Type: IDENT, Lit: s, Line: startLine, Col: startCol}
		}

		if isDigit(c) {
			return l.lexNumberOrDot(startLine, startCol)
		}

		l.advance()
		if c >= 0x80 {
			return Token{Type: ILLEGAL, Lit: fmt.Sprintf("unexpected non-ASCII byte 0x%02X", c), Line: startLine, Col: startCol}
		}
		return Token{Type: ILLEGAL, Lit: string([]byte{c}), Line: startLine, Col: startCol}
	}
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isHex(b byte) bool {
	return isDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
func isIdentStart(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
func isIdent(b byte) bool { return isIdentStart(b) || isDigit(b) }

// decodeRuneAt decodes the UTF-8 rune starting at byte offset off. Invalid
// UTF-8 sequences (including lone high bytes) return ok=false.
func (l *Lexer) decodeRuneAt(off int) (rune, int, bool) {
	if off < 0 || off >= len(l.src) {
		return 0, 0, false
	}
	c := l.src[off]
	if c < 0x80 {
		return rune(c), 1, true
	}
	r, size := utf8.DecodeRune(l.src[off:])
	if r == utf8.RuneError && size == 1 {
		return 0, 0, false
	}
	return r, size, true
}

func isIdentStartRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r)
}

func isIdentContRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func (l *Lexer) isIdentStartAt(off int) bool {
	r, _, ok := l.decodeRuneAt(off)
	return ok && isIdentStartRune(r)
}

func (l *Lexer) lexNumberOrDot(line, col int) Token {
	start := l.i
	isFloat := false

	if l.cur() == '0' && (l.peek(1) == 'x' || l.peek(1) == 'X') {
		l.advance()
		l.advance()
		hs := l.i
		for !l.eof() && isHex(l.cur()) {
			l.advance()
		}
		lit := string(l.src[start:l.i])
		if l.i == hs {
			return Token{Type: ILLEGAL, Lit: "malformed number: " + lit, Line: line, Col: col}
		}
		if !l.eof() && (l.isIdentStartAt(l.i) || l.cur() == '.') {
			return Token{Type: ILLEGAL, Lit: "malformed number", Line: line, Col: col}
		}
		if _, err := strconv.ParseUint(string(l.src[hs:l.i]), 16, 64); err != nil {
			return Token{Type: ILLEGAL, Lit: fmt.Sprintf("bad hex number: %s", lit), Line: line, Col: col}
		}
		return Token{Type: INT, Lit: lit, Line: line, Col: col}
	}

	for !l.eof() && isDigit(l.cur()) {
		l.advance()
	}
	if !l.eof() && l.cur() == '.' && l.peek(1) != '.' {
		isFloat = true
		l.advance()
		for !l.eof() && isDigit(l.cur()) {
			l.advance()
		}
	}
	if !l.eof() && (l.cur() == 'e' || l.cur() == 'E') {
		isFloat = true
		l.advance()
		if !l.eof() && (l.cur() == '+' || l.cur() == '-') {
			l.advance()
		}
		ed := 0
		for !l.eof() && isDigit(l.cur()) {
			l.advance()
			ed++
		}
		if ed == 0 {
			return Token{Type: ILLEGAL, Lit: fmt.Sprintf("malformed number: %s", string(l.src[start:l.i])), Line: line, Col: col}
		}
	}
	// Reject trailing identifier characters or extra dots (12abc, 1_000, 1.5.5).
	if !l.eof() {
		c := l.cur()
		if l.isIdentStartAt(l.i) || (c == '.' && l.peek(1) != '.') {
			return Token{Type: ILLEGAL, Lit: fmt.Sprintf("malformed number: %s", string(l.src[start:l.i])), Line: line, Col: col}
		}
	}

	lit := string(l.src[start:l.i])
	if isFloat {
		if _, err := strconv.ParseFloat(lit, 64); err != nil && !errors.Is(err, strconv.ErrRange) {
			return Token{Type: ILLEGAL, Lit: fmt.Sprintf("bad number: %s", lit), Line: line, Col: col}
		}
		return Token{Type: FLOAT, Lit: lit, Line: line, Col: col}
	}
	if _, err := strconv.ParseInt(lit, 10, 64); err != nil {
		if lit == "9223372036854775808" {
			// Handled by the parser: negated it is the INT64_MIN literal,
			// otherwise it becomes a float.
			return Token{Type: INT, Lit: lit, Line: line, Col: col}
		}
		if _, err2 := strconv.ParseFloat(lit, 64); err2 == nil || errors.Is(err2, strconv.ErrRange) {
			return Token{Type: FLOAT, Lit: lit, Line: line, Col: col}
		}
		return Token{Type: ILLEGAL, Lit: fmt.Sprintf("bad number: %s", lit), Line: line, Col: col}
	}
	return Token{Type: INT, Lit: lit, Line: line, Col: col}
}

func (l *Lexer) readIdent() string {
	start := l.i
	for !l.eof() {
		c := l.cur()
		if c < 0x80 {
			if !isIdent(c) {
				break
			}
			l.advance()
			continue
		}
		r, size, ok := l.decodeRuneAt(l.i)
		if !ok || !isIdentContRune(r) {
			break
		}
		for k := 0; k < size; k++ {
			l.advance()
		}
	}
	return string(l.src[start:l.i])
}

func (l *Lexer) readString(quote byte) (string, error) {
	l.advance() // opening quote
	var sb strings.Builder
	for {
		if l.eof() {
			return "", fmt.Errorf("unterminated string")
		}
		c := l.cur()
		if c == quote {
			l.advance()
			return sb.String(), nil
		}
		if c == 0 {
			return "", fmt.Errorf("unexpected NUL byte in string")
		}
		if c == '\n' || c == '\r' {
			return "", fmt.Errorf("unterminated string")
		}
		if c == '\\' {
			l.advance()
			if l.eof() {
				return "", fmt.Errorf("unterminated string")
			}
			e := l.cur()
			switch e {
			case 'n':
				sb.WriteByte('\n')
				l.advance()
			case 't':
				sb.WriteByte('\t')
				l.advance()
			case 'r':
				sb.WriteByte('\r')
				l.advance()
			case 'a':
				sb.WriteByte(7)
				l.advance()
			case 'b':
				sb.WriteByte(8)
				l.advance()
			case 'f':
				sb.WriteByte(12)
				l.advance()
			case 'v':
				sb.WriteByte(11)
				l.advance()
			case '0':
				sb.WriteByte(0)
				l.advance()
			case '\\':
				sb.WriteByte('\\')
				l.advance()
			case '"':
				sb.WriteByte('"')
				l.advance()
			case '\'':
				sb.WriteByte('\'')
				l.advance()
			case '\n':
				// line continuation
				l.advance()
			case '\r':
				// CRLF (or lone CR) line continuation
				l.advance()
				if !l.eof() && l.cur() == '\n' {
					l.advance()
				}
			case 'x':
				b1, ok1 := l.peekN(1)
				b2, ok2 := l.peekN(2)
				if !ok1 || !ok2 || !isHex(b1) || !isHex(b2) {
					return "", fmt.Errorf("bad escape \\x")
				}
				v, _ := strconv.ParseUint(string([]byte{b1, b2}), 16, 8)
				sb.WriteByte(byte(v))
				l.advance() // x
				l.advance() // first hex digit
				l.advance() // second hex digit
			default:
				if e == 0 {
					return "", fmt.Errorf("unexpected NUL byte in string")
				}
				return "", fmt.Errorf("bad escape \\%c", e)
			}
			continue
		}
		sb.WriteByte(c)
		l.advance()
	}
}
