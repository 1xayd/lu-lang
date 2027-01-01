package lexer

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

type Lexer struct {
	src  []rune
	i    int
	ch   rune
	line int
	col  int
}

func New(input string) *Lexer {
	l := &Lexer{src: []rune(input), i: -1, line: 1}
	l.read()
	return l
}

func (l *Lexer) read() {
	l.i++
	if l.i >= len(l.src) {
		l.ch = 0
		return
	}
	l.ch = l.src[l.i]
	if l.ch == '\n' {
		l.line++
		l.col = 0
	} else {
		l.col++
	}
}

func (l *Lexer) peekN(n int) rune {
	j := l.i + n
	if j >= len(l.src) {
		return 0
	}
	return l.src[j]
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
}

func (l *Lexer) NextToken() Token {
	l.skipWhitespace()
	line, col := l.line, l.col

	if l.ch == '\n' {
		l.read()
		return Token{Type: SEMI, Lit: "\n", Line: line, Col: col}
	}
	if l.ch == ';' {
		l.read()
		return Token{Type: SEMI, Lit: ";", Line: line, Col: col}
	}

	// comments: -- line or --[[ long ]] / --[=[ long ]=]
	if l.ch == '-' && l.peekN(1) == '-' {
		l.read()
		l.read()
		if l.ch == '[' {
			eq := 0
			j := 1
			for l.peekN(j) == '=' {
				eq++
				j++
			}
			if l.peekN(j) == '[' {
				// consume opening
				for k := 0; k < j+1; k++ {
					l.read()
				}
				closeStr := "]" + strings.Repeat("=", eq) + "]"
				for l.ch != 0 {
					if l.ch == ']' {
						ok := true
						for k, rc := range closeStr {
							if l.peekN(k) != rc {
								ok = false
								break
							}
						}
						if ok {
							for range closeStr {
								l.read()
							}
							break
						}
					}
					l.read()
				}
				return l.NextToken()
			}
		}
		for l.ch != 0 && l.ch != '\n' {
			l.read()
		}
		return l.NextToken()
	}

	switch l.ch {
	case 0:
		return Token{Type: EOF, Lit: "", Line: line, Col: col}

	case '.':
		if l.peekN(1) == '.' && l.peekN(2) == '.' {
			l.read()
			l.read()
			l.read()
			return Token{Type: ELLIPSIS, Lit: "...", Line: line, Col: col}
		}
		if l.peekN(1) == '.' {
			l.read()
			l.read()
			return Token{Type: CONCAT, Lit: "..", Line: line, Col: col}
		}
		if unicode.IsDigit(l.peekN(1)) {
			return l.lexNumberOrDot(line, col)
		}
		l.read()
		return Token{Type: DOT, Lit: ".", Line: line, Col: col}

	case '#':
		l.read()
		return Token{Type: HASH, Lit: "#", Line: line, Col: col}

	case '{':
		l.read()
		return Token{Type: LBRACE, Lit: "{", Line: line, Col: col}
	case '}':
		l.read()
		return Token{Type: RBRACE, Lit: "}", Line: line, Col: col}

	case '[':
		l.read()
		return Token{Type: LBRACK, Lit: "[", Line: line, Col: col}
	case ']':
		l.read()
		return Token{Type: RBRACK, Lit: "]", Line: line, Col: col}

	case ':':
		l.read()
		return Token{Type: COLON, Lit: ":", Line: line, Col: col}

	case '"', '\'':
		s, err := l.readString(l.ch)
		if err != nil {
			return Token{Type: ILLEGAL, Lit: err.Error(), Line: line, Col: col}
		}
		return Token{Type: STRING, Lit: s, Line: line, Col: col}

	case '=':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: EQ, Lit: "==", Line: line, Col: col}
		}
		l.read()
		return Token{Type: ASSIGN, Lit: "=", Line: line, Col: col}

	case '~':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: NEQ, Lit: "~=", Line: line, Col: col}
		}
		l.read()
		return Token{Type: TILDE, Lit: "~", Line: line, Col: col}

	case '<':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: LTE, Lit: "<=", Line: line, Col: col}
		}
		if l.peekN(1) == '<' {
			l.read()
			l.read()
			return Token{Type: SHL, Lit: "<<", Line: line, Col: col}
		}
		l.read()
		return Token{Type: LT, Lit: "<", Line: line, Col: col}

	case '>':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: GTE, Lit: ">=", Line: line, Col: col}
		}
		if l.peekN(1) == '>' {
			l.read()
			l.read()
			return Token{Type: SHR, Lit: ">>", Line: line, Col: col}
		}
		l.read()
		return Token{Type: GT, Lit: ">", Line: line, Col: col}

	case '+':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: PLUS_ASSIGN, Lit: "+=", Line: line, Col: col}
		}
		l.read()
		return Token{Type: PLUS, Lit: "+", Line: line, Col: col}
	case '-':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: MINUS_ASSIGN, Lit: "-=", Line: line, Col: col}
		}
		l.read()
		return Token{Type: MINUS, Lit: "-", Line: line, Col: col}
	case '*':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: STAR_ASSIGN, Lit: "*=", Line: line, Col: col}
		}
		l.read()
		return Token{Type: STAR, Lit: "*", Line: line, Col: col}
	case '/':
		if l.peekN(1) == '/' {
			l.read()
			l.read()
			if l.ch == '=' {
				l.read()
				return Token{Type: DSLASH_ASSIGN, Lit: "//=", Line: line, Col: col}
			}
			return Token{Type: DSLASH, Lit: "//", Line: line, Col: col}
		}
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: SLASH_ASSIGN, Lit: "/=", Line: line, Col: col}
		}
		l.read()
		return Token{Type: SLASH, Lit: "/", Line: line, Col: col}
	case '%':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: PERCENT_ASSIGN, Lit: "%=", Line: line, Col: col}
		}
		l.read()
		return Token{Type: PERCENT, Lit: "%", Line: line, Col: col}
	case '^':
		if l.peekN(1) == '=' {
			l.read()
			l.read()
			return Token{Type: CARET_ASSIGN, Lit: "^=", Line: line, Col: col}
		}
		l.read()
		return Token{Type: CARET, Lit: "^", Line: line, Col: col}
	case '&':
		l.read()
		return Token{Type: AMP, Lit: "&", Line: line, Col: col}
	case '|':
		l.read()
		return Token{Type: PIPE, Lit: "|", Line: line, Col: col}

	case '(':
		l.read()
		return Token{Type: LPAREN, Lit: "(", Line: line, Col: col}
	case ')':
		l.read()
		return Token{Type: RPAREN, Lit: ")", Line: line, Col: col}
	case ',':
		l.read()
		return Token{Type: COMMA, Lit: ",", Line: line, Col: col}
	}

	if isIdentStart(l.ch) {
		startLine, startCol := line, col
		s := l.readIdent()
		if t, ok := kw[s]; ok {
			return Token{Type: t, Lit: s, Line: startLine, Col: startCol}
		}
		return Token{Type: IDENT, Lit: s, Line: startLine, Col: startCol}
	}

	if unicode.IsDigit(l.ch) {
		return l.lexNumberOrDot(line, col)
	}

	il := l.ch
	l.read()
	return Token{Type: ILLEGAL, Lit: string(il), Line: line, Col: col}
}

func (l *Lexer) lexNumberOrDot(line, col int) Token {
	start := l.i
	isFloat := false

	if l.ch == '0' && (l.peekN(1) == 'x' || l.peekN(1) == 'X') {
		l.read()
		l.read()
		hs := l.i
		for isHex(l.ch) {
			l.read()
		}
		lit := string(l.src[start:l.i])
		if _, err := strconv.ParseUint(string(l.src[hs:l.i]), 16, 64); err != nil {
			return Token{Type: ILLEGAL, Lit: fmt.Sprintf("bad hex number: %s", lit), Line: line, Col: col}
		}
		return Token{Type: INT, Lit: lit, Line: line, Col: col}
	}

	for unicode.IsDigit(l.ch) {
		l.read()
	}
	if l.ch == '.' && l.peekN(1) != '.' {
		// consume fraction even if no digit follows (1.)
		isFloat = true
		l.read()
		for unicode.IsDigit(l.ch) {
			l.read()
		}
	}
	if l.ch == 'e' || l.ch == 'E' {
		isFloat = true
		l.read()
		if l.ch == '+' || l.ch == '-' {
			l.read()
		}
		for unicode.IsDigit(l.ch) {
			l.read()
		}
	}

	lit := string(l.src[start:l.i])
	if isFloat {
		if _, err := strconv.ParseFloat(lit, 64); err != nil {
			return Token{Type: ILLEGAL, Lit: fmt.Sprintf("bad number: %s", lit), Line: line, Col: col}
		}
		return Token{Type: FLOAT, Lit: lit, Line: line, Col: col}
	}
	if _, err := strconv.ParseInt(lit, 10, 64); err != nil {
		// overflow: fall back to float
		if _, err2 := strconv.ParseFloat(lit, 64); err2 == nil {
			return Token{Type: FLOAT, Lit: lit, Line: line, Col: col}
		}
		return Token{Type: ILLEGAL, Lit: fmt.Sprintf("bad number: %s", lit), Line: line, Col: col}
	}
	return Token{Type: INT, Lit: lit, Line: line, Col: col}
}

func isHex(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
}

func (l *Lexer) skipWhitespace() {
	for l.ch != 0 {
		if l.ch == ' ' || l.ch == '\t' || l.ch == '\r' || l.ch == '\v' || l.ch == '\f' {
			l.read()
			continue
		}
		break
	}
}

func isIdentStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func isIdent(r rune) bool      { return isIdentStart(r) || unicode.IsDigit(r) }

func (l *Lexer) readIdent() string {
	start := l.i
	for isIdent(l.ch) {
		l.read()
	}
	return string(l.src[start:l.i])
}

func (l *Lexer) readString(quote rune) (string, error) {
	l.read()
	var sb strings.Builder
	for l.ch != 0 && l.ch != quote {
		if l.ch == '\\' {
			l.read()
			switch l.ch {
			case 'n':
				sb.WriteByte('\n')
			case 't':
				sb.WriteByte('\t')
			case 'r':
				sb.WriteByte('\r')
			case 'a':
				sb.WriteByte(7)
			case 'b':
				sb.WriteByte(8)
			case 'f':
				sb.WriteByte(12)
			case 'v':
				sb.WriteByte(11)
			case '0':
				sb.WriteByte(0)
			case '\\':
				sb.WriteByte('\\')
			case '"':
				sb.WriteByte('"')
			case '\'':
				sb.WriteByte('\'')
			case '\n':
				// line continuation
			case 'x':
				h1, h2 := l.peekN(1), l.peekN(2)
				if isHex(h1) && isHex(h2) {
					l.read()
					l.read()
					v, _ := strconv.ParseUint(string([]rune{l.ch, l.peekN(1)}), 16, 8)
					sb.WriteByte(byte(v))
					l.read()
					continue
				}
				return "", fmt.Errorf("bad escape \\x")
			default:
				return "", fmt.Errorf("bad escape \\%c", l.ch)
			}
			l.read()
			continue
		}
		if l.ch == '\n' {
			return "", fmt.Errorf("unterminated string")
		}
		sb.WriteRune(l.ch)
		l.read()
	}
	if l.ch != quote {
		return "", fmt.Errorf("unterminated string")
	}
	l.read()
	return sb.String(), nil
}
