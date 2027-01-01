package ir

// Program is the portable compilation unit. Lu's optimizing backend compiles
// directly from the parsed/type-inferred AST, so the bytecode container stores
// the source text together with a format marker. This keeps `build` and
// `runbytecode` fully functional and portable across targets.
type Program struct {
	Source string
}
