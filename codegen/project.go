package codegen

import (
	"fmt"
	"hash/fnv"
	"os"
	"path"
	"path/filepath"
	"runtime"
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
	RootDir      string // absolute directory containing the entry file
	Debug        bool
	Trace        bool
	Interactive  bool
	Breakpoints  []DebugBreakpoint
}

// foldModuleCase reports whether file identities and module IDs for goos must
// be compared case-insensitively (Windows and macOS default filesystems).
func foldModuleCase(goos string) bool {
	return goos == "windows" || goos == "darwin"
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
	rootDir  string
	fold     bool
	byPath   map[string]*ModuleSource
	seen     map[string]bool
	loading  map[string]bool
	order    []string
	manifest *Manifest // lu.project in rootDir, when present
}

// key canonicalises a file path for identity/caching on case-insensitive
// filesystems (Windows/macOS), so require("X") and require("x") resolve to the
// same module and execute it once.
func (ml *moduleLoader) key(absPath string) string {
	k := filepath.Clean(absPath)
	if ml.fold {
		k = strings.ToLower(k)
	}
	return k
}

// stdlibSearchDirs lists extra directories searched by require() after the
// requiring file's directory and the project root: <root>/lib, the lib
// folder next to the lucc executable, and entries of the LU_PATH environment
// variable (separated by os.PathListSeparator).
func stdlibSearchDirs(rootDir string) []string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		key := clean
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		dirs = append(dirs, clean)
	}
	add(filepath.Join(rootDir, "lib"))
	if exe, err := os.Executable(); err == nil {
		add(filepath.Join(filepath.Dir(exe), "lib"))
	}
	for _, p := range filepath.SplitList(os.Getenv("LU_PATH")) {
		add(p)
	}
	return dirs
}

func (ml *moduleLoader) resolveName(raw, fromDir string) (string, string, error) {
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
	dotted := ""
	hasDotted := strings.Contains(raw, ".") && !strings.HasSuffix(strings.ToLower(raw), ".lu")
	if hasDotted {
		// Lua-style dotted module names -> nested paths.
		dotted = filepath.FromSlash(strings.ReplaceAll(raw, ".", "/"))
	}
	rawNoExt := strings.TrimSuffix(slashRaw, ".lu")
	// Resolution order (relative to the requiring file's directory first, then
	// the project root): 1. name.lu, 2. dotted name as nested path,
	// 3. name/init.lu.
	addBase(filepath.Join(fromDir, slashRaw))
	if hasDotted {
		addBase(filepath.Join(fromDir, dotted))
	}
	cands = append(cands, filepath.Join(fromDir, rawNoExt, "init.lu"))
	addBase(filepath.Join(ml.rootDir, slashRaw))
	if hasDotted {
		addBase(filepath.Join(ml.rootDir, dotted))
	}
	cands = append(cands, filepath.Join(ml.rootDir, rawNoExt, "init.lu"))
	// Managed package candidates: <root>/.lu/packages/<dep>[/<subpath>].
	// `require("dep")` selects the package entry point; `require("dep.sub")`
	// or `require("dep/sub")` loads a module inside the installed package.
	rawSlash := filepath.ToSlash(raw)
	rawTrim := strings.TrimSuffix(rawSlash, ".lu")
	first := rawTrim
	rest := ""
	if i := strings.IndexAny(rawTrim, "./"); i >= 0 {
		first = rawTrim[:i]
		rest = rawTrim[i+1:]
	}
	if first != "" && !strings.ContainsAny(first, `\:`) {
		pkgDir := filepath.Join(ml.rootDir, ".lu", "packages", filepath.FromSlash(first))
		if st, serr := os.Stat(pkgDir); serr == nil && st.IsDir() {
			if rest == "" {
				// Entry-point order: init.lu, main.lu, <name>.lu, src/init.lu, src/<name>.lu.
				cands = append(cands,
					filepath.Join(pkgDir, "init.lu"),
					filepath.Join(pkgDir, "main.lu"),
					filepath.Join(pkgDir, first+".lu"),
					filepath.Join(pkgDir, "src", "init.lu"),
					filepath.Join(pkgDir, "src", first+".lu"),
				)
			} else {
				restSlash := filepath.FromSlash(rest)
				restDotted := filepath.FromSlash(strings.ReplaceAll(rest, ".", "/"))
				for _, r := range []string{restSlash, restDotted} {
					base := filepath.Join(pkgDir, r)
					cands = append(cands, base+".lu", filepath.Join(base, "init.lu"))
					sbase := filepath.Join(pkgDir, "src", r)
					cands = append(cands, sbase+".lu", filepath.Join(sbase, "init.lu"))
				}
			}
		}
	}
	// Standard-library module search path: <root>/lib, <exe>/lib, then LU_PATH.
	for _, dir := range stdlibSearchDirs(ml.rootDir) {
		addBase(filepath.Join(dir, slashRaw))
		if hasDotted {
			addBase(filepath.Join(dir, dotted))
		}
		cands = append(cands, filepath.Join(dir, rawNoExt, "init.lu"))
	}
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
			if ml.fold {
				rel = strings.ToLower(rel)
			}
			return abs, rel, nil
		}
	}
	if ml.manifest != nil && ml.manifest.HasDependency(rawTrim) {
		return "", "", fmt.Errorf("module %q is declared in lu.project but is not installed; run `lucc install`", raw)
	}
	return "", "", fmt.Errorf("module %q not found (from %s)", raw, fromDir)
}

func (ml *moduleLoader) loadFile(absPath, id string) error {
	k := ml.key(absPath)
	if ml.seen[k] {
		return nil
	}
	if ml.loading[k] {
		return nil // circular references are caught at runtime
	}
	ml.loading[k] = true
	srcBytes, err := os.ReadFile(absPath)
	if err != nil {
		ml.loading[k] = false
		return err
	}
	src := string(srcBytes)
	prog, err := ParseSource(src)
	if err != nil {
		ml.loading[k] = false
		return fmt.Errorf("%s: %w", absPath, err)
	}
	reqs := map[string]string{}
	names := collectRequireNames(prog)
	for _, raw := range names {
		p, depID, err := ml.resolveName(raw, filepath.Dir(absPath))
		if err != nil {
			ml.loading[k] = false
			return fmt.Errorf("%s: %w", absPath, err)
		}
		reqs[raw] = depID
		if err := ml.loadFile(p, depID); err != nil {
			ml.loading[k] = false
			return err
		}
	}
	ml.byPath[k] = &ModuleSource{ID: id, Src: src, Requires: reqs}
	ml.seen[k] = true
	ml.loading[k] = false
	ml.order = append(ml.order, k)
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
	manifest, merr := loadProjectManifest(rootDir)
	if merr != nil {
		return nil, merr
	}
	ml := &moduleLoader{
		rootDir:  rootDir,
		fold:     foldModuleCase(runtime.GOOS),
		byPath:   map[string]*ModuleSource{},
		seen:     map[string]bool{},
		loading:  map[string]bool{},
		manifest: manifest,
	}
	// Discovery on the main source (not stored as a module).
	mainProg, err := ParseSource(string(srcBytes))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", absEntry, err)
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
		RootDir:      rootDir,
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
		return nil, fmt.Errorf("main.lu: %w", err)
	}
	manifest, merr := loadProjectManifest(absDir)
	if merr != nil {
		return nil, merr
	}
	ml := &moduleLoader{
		rootDir:  absDir,
		fold:     foldModuleCase(runtime.GOOS),
		byPath:   map[string]*ModuleSource{},
		seen:     map[string]bool{},
		loading:  map[string]bool{},
		manifest: manifest,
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
		RootDir:      absDir,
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
		case *ast.DeferStmt:
			walkExpr(s.X)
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
		case *ast.DeferStmt:
			return walkExpr(s.X)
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

// tagModuleFuncs marks every function literal in a module AST (including
// nested functions and desugared struct constructors) with the module ID so
// debug frames, tracebacks and breakpoints identify the module source file.
func tagModuleFuncs(prog *ast.Program, moduleID string) {
	var walkExpr func(ast.Expr)
	var walkStmt func(ast.Stmt)
	var walkList func([]ast.Stmt)
	walkList = func(stmts []ast.Stmt) {
		for _, st := range stmts {
			walkStmt(st)
		}
	}
	walkExpr = func(e ast.Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *ast.ParenExpr:
			walkExpr(x.X)
		case *ast.FuncLit:
			if moduleID != "" {
				x.ModuleID = moduleID
			}
			walkList(x.Body)
		case *ast.CallExpr:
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
		case *ast.TableLit:
			for _, f := range x.Fields {
				walkExpr(f.Key)
				walkExpr(f.Value)
			}
		}
	}
	walkStmt = func(st ast.Stmt) {
		if st == nil {
			return
		}
		switch s := st.(type) {
		case *ast.LocalStmt:
			for _, v := range s.Values {
				walkExpr(v)
			}
		case *ast.LocalFuncStmt:
			walkExpr(s.Func)
		case *ast.FuncDeclStmt:
			walkExpr(s.Target)
			walkExpr(s.Func)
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
			walkList(s.Stmts)
		case *ast.DoStmt:
			walkList(s.Body)
		case *ast.DeferStmt:
			walkExpr(s.X)
		case *ast.WhileStmt:
			walkExpr(s.Cond)
			walkList(s.Body)
		case *ast.RepeatStmt:
			walkList(s.Body)
			walkExpr(s.Cond)
		case *ast.ForNumStmt:
			walkExpr(s.Start)
			walkExpr(s.Limit)
			walkExpr(s.Step)
			walkList(s.Body)
		case *ast.ForInStmt:
			walkExpr(s.Table)
			walkList(s.Body)
		case *ast.IfStmt:
			for _, c := range s.Clauses {
				walkExpr(c.Cond)
				walkList(c.Body)
			}
			walkList(s.Else)
		}
	}
	walkList(prog.Stmts)
}

// startsWithPosPrefix reports whether msg begins with "line:col:" so that a
// file prefix can be glued directly in front of it ("m.lu:6:13: ...").
func startsWithPosPrefix(msg string) bool {
	i := 0
	for i < len(msg) && msg[i] >= '0' && msg[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(msg) || msg[i] != ':' {
		return false
	}
	i++
	j := i
	for j < len(msg) && msg[j] >= '0' && msg[j] <= '9' {
		j++
	}
	return j > i && j < len(msg) && msg[j] == ':'
}

// prefixDiag adds source file context to a diagnostic that lacks it, without
// duplicating a prefix the resolver already added.
func prefixDiag(file string, err error) error {
	if err == nil {
		return nil
	}
	if file == "" {
		file = "main.lu"
	}
	msg := err.Error()
	if strings.HasPrefix(msg, file+":") {
		return err
	}
	if startsWithPosPrefix(msg) {
		return fmt.Errorf("%s:%s", file, msg)
	}
	return fmt.Errorf("%s: %w", file, err)
}

func validateMainUnit(file string, prog *ast.Program) error {
	full, err := withPrelude(prog)
	if err != nil {
		return err
	}
	if _, err := ResolveProgram(full); err != nil {
		return prefixDiag(file, err)
	}
	return nil
}

func validateModuleUnit(id string, prog *ast.Program) error {
	// Modules are executed as a function body in the combined program, so
	// wrap them the same way (allows top-level `return`).
	wrap := &ast.Program{Stmts: []ast.Stmt{
		&ast.LocalFuncStmt{Line: 0, Name: "__lu_validate_module", Func: &ast.FuncLit{Line: 0, Body: prog.Stmts, ModuleID: id}},
	}}
	full, err := withPrelude(wrap)
	if err != nil {
		return err
	}
	if _, err := ResolveProgram(full); err != nil {
		return prefixDiag(id+".lu", err)
	}
	return nil
}

// combined builds the single AST program (module loader functions first, then
// main statements) and rewrites require() arguments to canonical module IDs.
func (p *Project) combined() (*ast.Program, []EmbeddedModuleRef, error) {
	mainFile := p.MainFile
	if mainFile == "" {
		mainFile = "main.lu"
	}
	mainProg, err := ParseSource(p.Main)
	if err != nil {
		return nil, nil, prefixDiag(mainFile, err)
	}
	if err := rewriteRequires(mainProg, p.MainRequires); err != nil {
		return nil, nil, prefixDiag(mainFile, err)
	}
	if err := validateMainUnit(mainFile, mainProg); err != nil {
		return nil, nil, err
	}
	prog := &ast.Program{}
	var refs []EmbeddedModuleRef
	for i, mod := range p.Modules {
		modFile := mod.ID + ".lu"
		modProg, err := ParseSource(mod.Src)
		if err != nil {
			return nil, nil, prefixDiag(modFile, err)
		}
		if err := rewriteRequires(modProg, mod.Requires); err != nil {
			return nil, nil, prefixDiag(modFile, err)
		}
		tagModuleFuncs(modProg, mod.ID)
		if err := validateModuleUnit(mod.ID, modProg); err != nil {
			return nil, nil, err
		}
		fn := &ast.FuncLit{Line: 0, Body: modProg.Stmts, ModuleID: mod.ID}
		name := fmt.Sprintf("__lu_module_%d", i)
		prog.Stmts = append(prog.Stmts, &ast.LocalFuncStmt{
			Line: 0,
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
	if _, err := ResolveProgram(prog); err != nil {
		return prefixDiag(p.MainFile, err)
	}
	return nil
}

// CompileProjectToC compiles a project (main + modules) to a single C file
// with modules embedded in the same executable.
func CompileProjectToC(p *Project) (string, error) {
	prog, refs, err := p.combined()
	if err != nil {
		return "", err
	}
	csrc, err := CompileASTToC(prog, CompileOptions{Debug: p.Debug, File: p.MainFile, EmbeddedModules: refs, Trace: p.Trace, Interactive: p.Interactive, Breakpoints: p.Breakpoints})
	if err != nil {
		return "", prefixDiag(p.MainFile, err)
	}
	return csrc, nil
}

// CompileProjectEmbedToC compiles a project into a self-contained C translation
// unit exporting the embeddable C host API (see EmbedHeader) instead of main().
func CompileProjectEmbedToC(p *Project) (string, error) {
	prog, refs, err := p.combined()
	if err != nil {
		return "", err
	}
	csrc, err := CompileASTToC(prog, CompileOptions{Debug: p.Debug, File: p.MainFile, EmbeddedModules: refs, EmbedMode: true})
	if err != nil {
		return "", prefixDiag(p.MainFile, err)
	}
	return csrc, nil
}

// CompileModuleToC compiles one module into a standalone shared-library unit.
// The resulting C file exports lu_module_init() and lu_module_sethost().
func CompileModuleToC(mod ModuleSource, opts CompileOptions) (string, error) {
	modFile := mod.ID + ".lu"
	modProg, err := ParseSource(mod.Src)
	if err != nil {
		return "", prefixDiag(modFile, err)
	}
	if err := rewriteRequires(modProg, mod.Requires); err != nil {
		return "", prefixDiag(modFile, err)
	}
	tagModuleFuncs(modProg, mod.ID)
	if err := validateModuleUnit(mod.ID, modProg); err != nil {
		return "", err
	}
	fn := &ast.FuncLit{Line: 0, Body: modProg.Stmts, ModuleID: mod.ID}
	call := &ast.CallExpr{Line: 0, Callee: fn}
	prog := &ast.Program{Stmts: []ast.Stmt{
		&ast.LocalStmt{Line: 0, Names: []string{"__lu_module_result"}, Values: []ast.Expr{call}},
	}}
	opts.ModuleMode = true
	opts.ModuleID = mod.ID
	opts.DLLMode = false
	opts.EmbeddedModules = nil
	if opts.File == "" || opts.File == "main.lu" {
		opts.File = mod.ID + ".lu"
	}
	csrc, err := CompileASTToC(prog, opts)
	if err != nil {
		return "", prefixDiag(modFile, err)
	}
	return csrc, nil
}

// CompileProjectMainDLLToC compiles only the main chunk of a project; every
// require() is routed to the registered module shared libraries.
func CompileProjectMainDLLToC(p *Project, refs []ModuleDLLRef) (string, error) {
	mainFile := p.MainFile
	if mainFile == "" {
		mainFile = "main.lu"
	}
	mainProg, err := ParseSource(p.Main)
	if err != nil {
		return "", prefixDiag(mainFile, err)
	}
	if err := rewriteRequires(mainProg, p.MainRequires); err != nil {
		return "", prefixDiag(mainFile, err)
	}
	if err := validateMainUnit(mainFile, mainProg); err != nil {
		return "", err
	}
	csrc, err := CompileASTToC(mainProg, CompileOptions{
		Debug:       p.Debug,
		File:        p.MainFile,
		DLLMode:     true,
		Modules:     refs,
		Trace:       p.Trace,
		Interactive: p.Interactive,
		Breakpoints: p.Breakpoints,
	})
	if err != nil {
		return "", prefixDiag(mainFile, err)
	}
	return csrc, nil
}

func sanitizeModuleID(id string) string {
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
	return name
}

func moduleDLLExt(goos string) string {
	switch goos {
	case "windows":
		return ".dll"
	case "darwin":
		return ".dylib"
	default:
		return ".so"
	}
}

// ModuleDLLName returns the shared-library file name used for a module ID.
func ModuleDLLName(id, goos string) string {
	return sanitizeModuleID(id) + moduleDLLExt(goos)
}

// ModuleDLLFileNames returns one shared-library file name per module in the
// same order as mods. Lossy sanitisation can map distinct module IDs to the
// same file name (a/b, a_b and a.b all sanitise to a_b); collisions are
// detected case-insensitively and resolved deterministically by appending a
// short FNV-1a hash of the canonical module ID, so distinct modules never
// overwrite each other's DLL.
func ModuleDLLFileNames(mods []ModuleSource, goos string) []string {
	ext := moduleDLLExt(goos)
	bases := make([]string, len(mods))
	counts := map[string]int{}
	for i, mod := range mods {
		b := sanitizeModuleID(mod.ID)
		bases[i] = b
		counts[strings.ToLower(b)]++
	}
	names := make([]string, len(mods))
	used := map[string]bool{}
	for i, mod := range mods {
		b := bases[i]
		name := b
		if counts[strings.ToLower(b)] > 1 {
			h := fnv.New32a()
			_, _ = h.Write([]byte(mod.ID))
			name = fmt.Sprintf("%s_%08x", b, h.Sum32())
		}
		if used[strings.ToLower(name)] {
			for n := 2; ; n++ {
				cand := fmt.Sprintf("%s_%d", name, n)
				if !used[strings.ToLower(cand)] {
					name = cand
					break
				}
			}
		}
		used[strings.ToLower(name)] = true
		names[i] = name + ext
	}
	return names
}

// ResolveBreakpointFile maps a user-supplied breakpoint file (base name,
// project-relative path, full path, backslash-separated Windows path, module
// ID or module ID + ".lu") to the canonical name used by runtime debug frames
// (the entry file's base name for main, "<module-ID>.lu" for modules).
func (p *Project) ResolveBreakpointFile(file string) (string, bool) {
	type knownFile struct {
		runtime string
		id      string
		abs     string
		base    string
	}
	fold := foldModuleCase(runtime.GOOS)
	norm := func(s string) string {
		if fold {
			return strings.ToLower(s)
		}
		return s
	}
	mainFile := p.MainFile
	if mainFile == "" {
		mainFile = "main.lu"
	}
	known := []knownFile{{runtime: mainFile, base: path.Base(mainFile)}}
	if p.RootDir != "" {
		known[0].abs = filepath.ToSlash(filepath.Clean(filepath.Join(p.RootDir, mainFile)))
	}
	for _, m := range p.Modules {
		rt := m.ID + ".lu"
		k := knownFile{runtime: rt, id: m.ID, base: path.Base(rt)}
		if p.RootDir != "" {
			k.abs = filepath.ToSlash(filepath.Clean(filepath.Join(p.RootDir, filepath.FromSlash(rt))))
		}
		known = append(known, k)
	}

	raw := strings.ReplaceAll(strings.TrimSpace(file), "\\", "/")
	if raw == "" {
		return "", false
	}
	userClean := path.Clean(raw)
	userBase := path.Base(userClean)
	var absForms []string
	fromSlash := filepath.FromSlash(raw)
	if a, err := filepath.Abs(fromSlash); err == nil {
		absForms = append(absForms, filepath.ToSlash(filepath.Clean(a)))
	}
	if p.RootDir != "" && !filepath.IsAbs(fromSlash) {
		if a, err := filepath.Abs(filepath.Join(p.RootDir, fromSlash)); err == nil {
			absForms = append(absForms, filepath.ToSlash(filepath.Clean(a)))
		}
	}
	baseCount := map[string]int{}
	for _, k := range known {
		baseCount[norm(k.base)]++
	}
	bestIdx, bestScore := -1, 0
	for i, k := range known {
		score := 0
		if norm(userClean) == norm(k.runtime) || (k.id != "" && norm(userClean) == norm(k.id)) {
			score = 3
		}
		if score < 2 && k.abs != "" {
			for _, af := range absForms {
				if norm(af) == norm(k.abs) {
					score = 2
					break
				}
			}
		}
		if score == 0 && baseCount[norm(userBase)] == 1 && norm(userBase) == norm(k.base) {
			score = 1
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestScore > 0 && bestIdx >= 0 {
		return known[bestIdx].runtime, true
	}
	return "", false
}

// CompileUnits is the driver/IR entry point.
func CompileUnits(main, mainFile string, mainReq map[string]string, modules []ModuleSource, debug bool) (string, error) {
	p := &Project{Main: main, MainFile: mainFile, MainRequires: mainReq, Modules: modules, Debug: debug}
	return CompileProjectToC(p)
}

var _ = sort.Strings
