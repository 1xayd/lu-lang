package ir

import "lu/ast"

// FromSource wraps source text as a portable Program.
func FromSource(src string) *Program { return &Program{Source: src} }

// FromAST is kept for API compatibility; it is not used by the new pipeline.
func FromAST(_ *ast.Program) (*Program, error) { return &Program{}, nil }
