package ir

import (
	"errors"

	"lu/ast"
)

// FromSource wraps source text as a portable Program.
func FromSource(src string) *Program { return &Program{Source: src} }

// FromAST is kept for API compatibility. AST-to-bytecode serialization is not
// supported by this container; callers must go through FromSource.
func FromAST(_ *ast.Program) (*Program, error) {
	return nil, errors.New("ir.FromAST: AST serialization is not supported; use FromSource")
}
