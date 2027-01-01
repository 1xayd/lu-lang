package codegen

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lu/ast"
)

// ModuleSource is a resolved module (ID relative to the project root, without
// the .lu extension, plus the source and raw-name -> canonical-ID map).
type ModuleSource struct {
	ID       string
	Src      string
	Requires map[string]string
}

// Project is a multi-module Lu compilation unit.
type Project struct {
	Main         string
	MainFile     string
	MainRequires map[string]string
	Modules      []ModuleSource
	Debug        bool
	Trace        bool
	Interactive  bool
	Breakpoints  []DebugBreakpoint
}

// ResolveEntryPath accepts a .lu file or a directory containing main.lu.
func ResolveEntryPath(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		p := filepath.Join(path, "main.lu")
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("directory %s has no main.lu", path)
		}
		return p, nil
	}
	return path, nil
}

type moduleLoader struct {
	rootDir string
	byPath  map[string]*ModuleSource
	seen    map[string]bool
	loading map[string]bool
	order   []string
}

func (ml *moduleLoader) resolveName(raw, fromDir string) (path string, id string, err error) {
	if raw == "" {
		return "", "", fmt.Errorf("empty module name")
	}
	var cands []string
	addBase := func(base string) {
		clean := filepath.Clean(base)
		if strings.HasSuffix(strings.ToLower(clean), ".lu") {
			cands = append(cands, clean)
		} else {
			cands = append(cands, clean+".lu")
		}
	}
	slashRaw := filepath.FromSlash(raw)
	addBase(filepath.Join(fromDir, slashRaw))
	addBase(filepath.Join(ml.rootDir, slashRaw))
	// Lua-style dotted module names -> nested paths.
	if strings.Contains(raw, ".") && !strings.HasSuffix(strings.ToLower(raw), ".lu") {
		dotted := filepath.FromSlash(strings.ReplaceAll(raw, ".", "/"))
		addBase(filepath.Join(fromDir, dotted))
		addBase(filepath.Join(ml.rootDir, dotted))
	}
	// folder/init.lu fallback
	rawNoExt := strings.TrimSuffix(slashRaw, ".lu")
	cands = append(cands,
		filepath.Join(fromDir, rawNoExt, "init.lu"),
		filepath.Join(ml.rootDir, rawNoExt, "init.lu"),
	)
	for _, c := range cands {
		st, serr := os.Stat(c)
		if serr == nil && !st.IsDir() {
			abs, aerr := filepath.Abs(c)
			if aerr != nil {
				return "", "", aerr
			}
			rel, rerr := filepath.Rel(ml.rootDir, abs)
			if rerr != nil {
				rel = abs
			}
			rel = filepath.ToSlash(rel)
			rel = strings.TrimSuffix(rel, ".lu")
			return abs, rel, nil
		}
	}
	return "", "", fmt.Errorf("module %q not found (from %s)", raw, fromDir)
}

func (ml *moduleLoader) loadFile(absPath, id string) error {
	if ml.seen[absPath] {
		return nil
	}
	if ml.loading[absPath] {
		return nil // circular references are caught at runtime
	}
	ml.loading[absPath] = true
	srcBytes, err := os.ReadFile(absPath)
	if err != nil {
		ml.loading[absPath] = false
		return err
	}
	src := string(srcBytes)
	prog, err := ParseSource(src)
	if err != nil {
		ml.loading[absPath] = false
		return fmt.Errorf("%s: %w", absPath, err)
	}
	reqs := map[string]string{}
	names := collectRequireNames(prog)
	for _, raw := range names {
		p, depID, err := ml.resolveName(raw, filepath.Dir(absPath))
		if err != nil {
			ml.loading[absPath] = false
			return fmt.Errorf("%s: %w", absPath, err)
		}
		reqs[raw] = depID
		if err := ml.loadFile(p, depID); err != nil {
			ml.loading[absPath] = false
			return err
		}
	}
	ml.byPath[absPath] = &ModuleSource{ID: id, Src: src, Requires: reqs}
	ml.seen[absPath] = true
	ml.loading[absPath] = false
	ml.order = append(ml.order, absPath)
	return nil
}

// LoadProject reads the entry file and recursively resolves every require()
// string literal relative to the requiring file and the entry directory.
func LoadProject(entryPath string) (*Project, error) {
	entry, err := ResolveEntryPath(entryPath)
	if err != nil {
		return nil, err
	}
	absEntry, err := filepath.Abs(entry)
	if err != nil {
		return nil, err
	}
	srcBytes, err := os.ReadFile(absEntry)
	if err != nil {
		return nil, err
	}
	rootDir := filepath.Dir(absEntry)
	ml := &moduleLoader{
		rootDir: rootDir,
		byPath:  map[string]*ModuleSource{},
		seen:    map[string]bool{},
		loading: map[string]bool{},
	}
	// Discovery on the main source (not stored as a module).
	mainProg, err := ParseSource(string(srcBytes))
	if err != nil {
		return nil, err
	}
	mainReqs := map[string]string{}
	names := collectRequireNames(mainProg)
	for _, raw := range names {
		p, depID, err := ml.resolveName(raw, rootDir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", absEntry, err)
		}
		mainReqs[raw] = depID
		if err := ml.loadFile(p, depID); err != nil {
			return nil, err
		}
	}
	// Also try relative to cwd for single-file invocations from another dir?
	// (Already covered by rootDir for main; nested modules use their own dirs.)
	var mods []ModuleSource
	// order is post-order (dependencies before dependants)
	for _, ap := range ml.order {
		m := ml.byPath[ap]
		if m != nil {
			mods = append(mods, *m)
		}
	}
	return &Project{
		Main:         string(srcBytes),
		MainFile:     filepath.Base(entry),
		MainRequires: mainReqs,
		Modules:      mods,
	}, nil
}

// LoadProjectSource builds a Project from in-memory main source using baseDir
// (defaults to cwd) for resolving require() paths.
func LoadProjectSource(src, baseDir string) (*Project, error) {
	if baseDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		baseDir = wd
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	mainProg, err := ParseSource(src)
	if err != nil {
		return nil, err
	}
	ml := &moduleLoader{
		rootDir: absDir,
		byPath:  map[string]*ModuleSource{},
		seen:    map[string]bool{},
		loading: map[string]bool{},
	}
	mainReqs := map[string]string{}
	for _, raw := range collectRequireNames(mainProg) {
		p, depID, err := ml.resolveName(raw, absDir)
		if err != nil {
			return nil, err
		}
		mainReqs[raw] = depID
		if err := ml.loadFile(p, depID); err != nil {
			return nil, err
		}
	}
	var mods []ModuleSource
	for _, ap := range ml.order {
		if m := ml.byPath[ap]; m != nil {
			mods = append(mods, *m)
		}
	}
	return &Project{
		Main:         src,
		MainFile:     "main.lu",
		MainRequires: mainReqs,
		Modules:      mods,
	}, nil
}

func unwrapParen(e ast.Expr) ast.Expr {
	for {
		if pe, ok := e.(*ast.ParenExpr); ok {
			e = pe.X
			continue
		}
		return e
	}
}

func collectRequireNames(p *ast.Program) []string {
	seen := map[string]bool{}
	var names []string
	var walkExpr func(ast.Expr)
	var walkStmt func(ast.Stmt)
	walkExpr = func(e ast.Expr) {
		switch x := e.(type) {
		case nil:
		case *ast.CallExpr:
			if v, ok := unwrapParen(x.Callee).(*ast.Var); ok && v.Name == "require" && len(x.Args) >= 1 {
				if sl, ok := unwrapParen(x.Args[0]).(*ast.StringLit); ok {
					if !seen[sl.Value] {
						seen[sl.Value] = true
						names = append(names, sl.Value)
					}
				}
			}
			walkExpr(x.Callee)
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *ast.MethodCallExpr:
			walkExpr(x.X)
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *ast.UnaryExpr:
			walkExpr(x.X)
		case *ast.BinaryExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *ast.IndexExpr:
			walkExpr(x.X)
			walkExpr(x.Index)
		case *ast.ParenExpr:
			walkExpr(x.X)
		case *ast.TableLit:
			for _, f := range x.Fields {
				walkExpr(f.Key)
				walkExpr(f.Value)
			}
		case *ast.FuncLit:
			for _, st := range x.Body {
				walkStmt(st)
			}
		}
	}
	walkStmt = func(st ast.Stmt) {
		switch s := st.(type) {
		case *ast.LocalStmt:
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *ast.LocalFuncStmt:
			for _, b := range s.Func.Body {
				walkStmt(b)
			}
		case *ast.FuncDeclStmt:
			for _, b := range s.Func.Body {
				walkStmt(b)
			}
		case *ast.AssignStmt:
			for _, t := range s.Targets {
				walkExpr(t)
			}
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *ast.ExprStmt:
			walkExpr(s.X)
		case *ast.ReturnStmt:
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *ast.GroupStmt:
			for _, b := range s.Stmts {
				walkStmt(b)
			}
		case *ast.DoStmt:
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.WhileStmt:
			walkExpr(s.Cond)
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.RepeatStmt:
			for _, b := range s.Body {
				walkStmt(b)
			}
			walkExpr(s.Cond)
		case *ast.ForNumStmt:
			walkExpr(s.Start)
			walkExpr(s.Limit)
			walkExpr(s.Step)
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.ForInStmt:
			walkExpr(s.Table)
			for _, b := range s.Body {
				walkStmt(b)
			}
		case *ast.IfStmt:
			for _, c := range s.Clauses {
				walkExpr(c.Cond)
				for _, b := range c.Body {
					walkStmt(b)
				}
			}
			for _, b := range s.Else {
				walkStmt(b)
			}
		}
	}
	for _, st := range p.Stmts {
		walkStmt(st)
	}
	return names
}

func rewriteRequires(p *ast.Program, mapping map[string]string) error {
	var walkExpr func(ast.Expr) error
	var walkStmt func(ast.Stmt) error
	rewriteCall := func(x *ast.CallExpr) error {
		if v, ok := unwrapParen(x.Callee).(*ast.Var); ok && v.Name == "require" && len(x.Args) >= 1 {
			if sl, ok := unwrapParen(x.Args[0]).(*ast.StringLit); ok {
				id, found := mapping[sl.Value]
				if !found {
					return fmt.Errorf("semantic error: module %q was not resolved", sl.Value)
				}
				sl.Value = id
			}
		}
		return nil
	}
	walkExpr = func(e ast.Expr) error {
		switch x := e.(type) {
		case nil:
			return nil
		case *ast.CallExpr:
			if err := rewriteCall(x); err != nil {
				return err
			}
			if err := walkExpr(x.Callee); err != nil {
				return err
			}
			for _, a := range x.Args {
				if err := walkExpr(a); err != nil {
					return err
				}
			}
		case *ast.MethodCallExpr:
			if err := walkExpr(x.X); err != nil {
				return err
			}
			for _, a := range x.Args {
				if err := walkExpr(a); err != nil {
					return err
				}
			}
		case *ast.UnaryExpr:
			return walkExpr(x.X)
		case *ast.BinaryExpr:
			if err := walkExpr(x.Left); err != nil {
				return err
			}
			return walkExpr(x.Right)
		case *ast.IndexExpr:
			if err := walkExpr(x.X); err != nil {
				return err
			}
			return walkExpr(x.Index)
		case *ast.ParenExpr:
			return walkExpr(x.X)
		case *ast.TableLit:
			for _, f := range x.Fields {
				if err := walkExpr(f.Key); err != nil {
					return err
				}
				if err := walkExpr(f.Value); err != nil {
					return err
				}
			}
		case *ast.FuncLit:
			for _, st := range x.Body {
				if err := walkStmt(st); err != nil {
					return err
				}
			}
		}
		return nil
	}
	walkStmt = func(st ast.Stmt) error {
		switch s := st.(type) {
		case *ast.LocalStmt:
			for _, v := range s.Values {
				if err := walkExpr(v); err != nil {
					return err
				}
			}
		case *ast.LocalFuncStmt:
			for _, b := range s.Func.Body {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		case *ast.FuncDeclStmt:
			for _, b := range s.Func.Body {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		case *ast.AssignStmt:
			for _, t := range s.Targets {
				if err := walkExpr(t); err != nil {
					return err
				}
			}
			for _, v := range s.Values {
				if err := walkExpr(v); err != nil {
					return err
				}
			}
		case *ast.ExprStmt:
			return walkExpr(s.X)
		case *ast.ReturnStmt:
			for _, v := range s.Values {
				if err := walkExpr(v); err != nil {
					return err
				}
			}
		case *ast.GroupStmt:
			for _, b := range s.Stmts {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		case *ast.DoStmt:
			for _, b := range s.Body {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		case *ast.WhileStmt:
			if err := walkExpr(s.Cond); err != nil {
				return err
			}
			for _, b := range s.Body {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		case *ast.RepeatStmt:
			for _, b := range s.Body {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
			return walkExpr(s.Cond)
		case *ast.ForNumStmt:
			if err := walkExpr(s.Start); err != nil {
				return err
			}
			if err := walkExpr(s.Limit); err != nil {
				return err
			}
			if err := walkExpr(s.Step); err != nil {
				return err
			}
			for _, b := range s.Body {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		case *ast.ForInStmt:
			if err := walkExpr(s.Table); err != nil {
				return err
			}
			for _, b := range s.Body {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		case *ast.IfStmt:
			for _, c := range s.Clauses {
				if err := walkExpr(c.Cond); err != nil {
					return err
				}
				for _, b := range c.Body {
					if err := walkStmt(b); err != nil {
						return err
					}
				}
			}
			for _, b := range s.Else {
				if err := walkStmt(b); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, st := range p.Stmts {
		if err := walkStmt(st); err != nil {
			return err
		}
	}
	return nil
}

// combined builds the single AST program (module loader functions first, then
// main statements) and rewrites require() arguments to canonical module IDs.
func (p *Project) combined() (*ast.Program, []EmbeddedModuleRef, error) {
	mainProg, err := ParseSource(p.Main)
	if err != nil {
		return nil, nil, err
	}
	if err := rewriteRequires(mainProg, p.MainRequires); err != nil {
		return nil, nil, err
	}
	prog := &ast.Program{}
	var refs []EmbeddedModuleRef
	for i, mod := range p.Modules {
		modProg, err := ParseSource(mod.Src)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", mod.ID, err)
		}
		if err := rewriteRequires(modProg, mod.Requires); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", mod.ID, err)
		}
		fn := &ast.FuncLit{Line: 1, Body: modProg.Stmts, ModuleID: mod.ID}
		name := fmt.Sprintf("__lu_module_%d", i)
		prog.Stmts = append(prog.Stmts, &ast.LocalFuncStmt{
			Line: 1,
			Name: name,
			Func: fn,
		})
		refs = append(refs, EmbeddedModuleRef{ID: mod.ID, FuncName: name})
	}
	prog.Stmts = append(prog.Stmts, mainProg.Stmts...)
	return prog, refs, nil
}

// CheckProject parses and resolves all units without generating C.
func CheckProject(p *Project) error {
	prog, _, err := p.combined()
	if err != nil {
		return err
	}
	_, err = ResolveProgram(prog)
	return err
}

// CompileProjectToC compiles a project (main + modules) to a single C file
// with modules embedded in the same executable.
func CompileProjectToC(p *Project) (string, error) {
	prog, refs, err := p.combined()
	if err != nil {
		return "", err
	}
	return CompileASTToC(prog, CompileOptions{Debug: p.Debug, File: p.MainFile, EmbeddedModules: refs, Trace: p.Trace, Interactive: p.Interactive, Breakpoints: p.Breakpoints})
}

// CompileModuleToC compiles one module into a standalone shared-library unit.
// The resulting C file exports lu_module_init() and lu_module_sethost().
func CompileModuleToC(mod ModuleSource, opts CompileOptions) (string, error) {
	modProg, err := ParseSource(mod.Src)
	if err != nil {
		return "", fmt.Errorf("%s: %w", mod.ID, err)
	}
	if err := rewriteRequires(modProg, mod.Requires); err != nil {
		return "", fmt.Errorf("%s: %w", mod.ID, err)
	}
	fn := &ast.FuncLit{Line: 1, Body: modProg.Stmts, ModuleID: mod.ID}
	call := &ast.CallExpr{Line: 1, Callee: fn}
	prog := &ast.Program{Stmts: []ast.Stmt{
		&ast.LocalStmt{Line: 1, Names: []string{"__lu_module_result"}, Values: []ast.Expr{call}},
	}}
	opts.ModuleMode = true
	opts.ModuleID = mod.ID
	opts.DLLMode = false
	opts.EmbeddedModules = nil
	if opts.File == "" || opts.File == "main.lu" {
		opts.File = mod.ID + ".lu"
	}
	return CompileASTToC(prog, opts)
}

// CompileProjectMainDLLToC compiles only the main chunk of a project; every
// require() is routed to the registered module shared libraries.
func CompileProjectMainDLLToC(p *Project, refs []ModuleDLLRef) (string, error) {
	mainProg, err := ParseSource(p.Main)
	if err != nil {
		return "", err
	}
	if err := rewriteRequires(mainProg, p.MainRequires); err != nil {
		return "", err
	}
	return CompileASTToC(mainProg, CompileOptions{
		Debug:       p.Debug,
		File:        p.MainFile,
		DLLMode:     true,
		Modules:     refs,
		Trace:       p.Trace,
		Interactive: p.Interactive,
		Breakpoints: p.Breakpoints,
	})
}

// ModuleDLLName returns the shared-library file name used for a module ID.
func ModuleDLLName(id, goos string) string {
	var sb strings.Builder
	for _, r := range id {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if ok {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	name := sb.String()
	if name == "" {
		name = "module"
	}
	switch goos {
	case "windows":
		return name + ".dll"
	case "darwin":
		return name + ".dylib"
	default:
		return name + ".so"
	}
}

// CompileUnits is the driver/IR entry point.
func CompileUnits(main, mainFile string, mainReq map[string]string, modules []ModuleSource, debug bool) (string, error) {
	p := &Project{Main: main, MainFile: mainFile, MainRequires: mainReq, Modules: modules, Debug: debug}
	return CompileProjectToC(p)
}

var _ = sort.Strings
