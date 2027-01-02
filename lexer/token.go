package lexer

type TokenType int

const (
	ILLEGAL TokenType = iota
	EOF

	IDENT
	INT
	FLOAT
	STRING
	ELLIPSIS // ...
	CONCAT   // ..

	KW_LOCAL
	KW_IF
	KW_THEN
	KW_ELSEIF
	KW_ELSE
	KW_END
	KW_TRUE
	KW_FALSE
	KW_NIL
	KW_AND
	KW_OR
	KW_NOT
	KW_WHILE
	KW_DO
	KW_FUNCTION
	KW_RETURN
	KW_BREAK
	KW_CONTINUE
	KW_FOR
	KW_IN
	KW_REPEAT
	KW_UNTIL
	KW_STRUCT
	KW_DEFER
	KW_GOTO

	ASSIGN         // =
	PLUS           // +
	MINUS          // -
	STAR           // *
	SLASH          // /
	DSLASH         // //
	PERCENT        // %
	CARET          // ^
	AMP            // &
	PIPE           // |
	TILDE          // ~
	SHL            // <<
	SHR            // >>
	PLUS_ASSIGN    // +=
	MINUS_ASSIGN   // -=
	STAR_ASSIGN    // *=
	SLASH_ASSIGN   // /=
	DSLASH_ASSIGN  // //=
	PERCENT_ASSIGN // %=
	CARET_ASSIGN   // ^=
	CONCAT_ASSIGN  // ..=

	EQ  // ==
	NEQ // ~=
	LT  // <
	LTE // <=
	GT  // >
	GTE // >=

	LPAREN // (
	RPAREN // )
	COMMA  // ,
	DOT    // .
	COLON  // :
	HASH   // #
	LBRACE // {
	RBRACE // }
	LBRACK // [
	RBRACK // ]

	SEMI    // ;
	NEWLINE // \n
)

type Token struct {
	Type TokenType
	Lit  string
	Line int
	Col  int
}

var tokenNames = map[TokenType]string{
	ILLEGAL: "ILLEGAL", EOF: "EOF", IDENT: "IDENT", INT: "INT", FLOAT: "FLOAT",
	STRING: "STRING", ELLIPSIS: "...", CONCAT: "..",
	KW_LOCAL: "local", KW_IF: "if", KW_THEN: "then", KW_ELSEIF: "elseif",
	KW_ELSE: "else", KW_END: "end", KW_TRUE: "true", KW_FALSE: "false",
	KW_NIL: "nil", KW_AND: "and", KW_OR: "or", KW_NOT: "not", KW_WHILE: "while",
	KW_DO: "do", KW_FUNCTION: "function", KW_RETURN: "return", KW_BREAK: "break",
	KW_CONTINUE: "continue", KW_FOR: "for", KW_IN: "in", KW_REPEAT: "repeat",
	KW_UNTIL: "until", KW_STRUCT: "struct", KW_DEFER: "defer", KW_GOTO: "goto", ASSIGN: "=", PLUS: "+", MINUS: "-", STAR: "*",
	SLASH: "/", DSLASH: "//", PERCENT: "%", CARET: "^", AMP: "&", PIPE: "|",
	TILDE: "~", SHL: "<<", SHR: ">>", PLUS_ASSIGN: "+=", MINUS_ASSIGN: "-=",
	STAR_ASSIGN: "*=", SLASH_ASSIGN: "/=", DSLASH_ASSIGN: "//=", PERCENT_ASSIGN: "%=",
	CARET_ASSIGN: "^=", CONCAT_ASSIGN: "..=", EQ: "==", NEQ: "~=", LT: "<",
	LTE: "<=", GT: ">", GTE: ">=", LPAREN: "(", RPAREN: ")", COMMA: ",",
	DOT: ".", COLON: ":", HASH: "#", LBRACE: "{", RBRACE: "}", LBRACK: "[",
	RBRACK: "]", SEMI: ";", NEWLINE: "newline",
}

func (t TokenType) String() string {
	if s, ok := tokenNames[t]; ok {
		return s
	}
	return "token"
}
