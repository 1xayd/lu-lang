package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"lu/codegen"
	"lu/ir"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	switch os.Args[1] {
	case "run":
		runCmd(os.Args[2:])
	case "compile":
		compileCmd(os.Args[2:])
	case "build":
		buildCmd(os.Args[2:])
	case "runbytecode":
		runBytecodeCmd(os.Args[2:])
	case "debug":
		debugCmd(os.Args[2:])
	case "embed":
		embedCmd(os.Args[2:])
	case "install", "sync":
		installCmd(os.Args[2:], false)
	case "update":
		installCmd(os.Args[2:], true)
	case "add":
		addCmd(os.Args[2:])
	case "remove", "rm":
		removeCmd(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintln(os.Stderr, "error: unknown command:", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `lucc - Lu compiler
Usage:
  lucc run <file.lu> [-target linux|windows]
  lucc compile <file.lu> [-target linux|windows] [-o output]
  lucc build <file.lu|folder> [-o output] [-debug]
  lucc runbytecode <file.lubc> [-target linux|windows] [-debug] [-trace]
  lucc debug <file.lu|folder> [-break file:line]...
  lucc embed <file.lu|folder> [-o outdir] [-debug]
        build a native shared library exporting the C embedding API plus
        lu_embed.h (see docs/EMBEDDING.md)
  lucc install|sync [project-dir] [-update]
        resolve lu.project dependencies (local paths and git) into
        .lu/packages and write a deterministic lu.lock
  lucc add <name> <path|git-url> [--path p | --git url] [--tag t] [--branch b]
           [--rev r] [--version constraint] [--dir project-dir] [-update]
  lucc remove <name> [--dir project-dir] [-update]

Notes:
  - <file.lu> may also be a project folder containing main.lu and modules;
    require("name") resolves modules relative to the requiring file.
  - build on a project with modules writes one shared library (.dll/.so) per
    module plus the main executable into the output directory.
  - run -debug emits line info and stack traces; run -trace prints lines;
    debug starts an interactive line debugger.
  - Default target is the host (windows on Windows, linux otherwise).
  - Native compilation uses the host C compiler (gcc/cc/clang) as the
    optimizing backend, so the target must match the host platform.
  - Default compile outputs:
      Windows: <input-base>.exe
      Linux:   <input-base>.out
  - Default bytecode output: <input-base>.lubc
  - Bytecode stores only source text; pass -debug/-trace to runbytecode when
    running a .lubc to emit stack traces or line traces.
  - run/runbytecode execute via a temporary file and delete it afterwards.
`)
}

func hostTarget() string {
	if runtime.GOOS == "windows" {
		return "windows"
	}
	return "linux"
}

func exeExt(target string) string {
	if target == "windows" {
		return ".exe"
	}
	return ".out"
}

// derivedBaseName returns the file or directory name of inputPath, resolving
// "." and ".." to the real directory name first so dot inputs never produce
// names like "..exe" or "._build". Roots and unresolvable names fall back to
// "main".
func derivedBaseName(inputPath string, stripExt bool) string {
	abs, err := filepath.Abs(inputPath)
	if err != nil {
		abs = inputPath
	}
	base := filepath.Base(filepath.Clean(abs))
	if stripExt {
		ext := filepath.Ext(base)
		base = base[:len(base)-len(ext)]
	}
	if base == "" || base == "." || base == ".." ||
		base == string(filepath.Separator) || strings.ContainsAny(base, `/\:`) {
		return "main"
	}
	return base
}

// isDirPath reports whether p resolves to an existing directory.
func isDirPath(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func defaultExeName(inputPath, target string) string {
	return derivedBaseName(inputPath, true) + exeExt(target)
}

func defaultDirExeName(dirPath, target string) string {
	return derivedBaseName(dirPath, false) + exeExt(target)
}

func defaultBCName(inputPath string) string {
	return derivedBaseName(inputPath, true) + ".lubc"
}

// isBoolFlag reports whether the named flag in fs is a boolean flag (such
// flags never consume the following positional argument).
func isBoolFlag(fs *flag.FlagSet, name string) bool {
	if fs == nil {
		return false
	}
	f := fs.Lookup(name)
	if f == nil {
		return false
	}
	bf, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && bf.IsBoolFlag()
}

// reorderFlags makes flags accepted both before and after positional
// arguments (Go's flag package stops at the first non-flag by default).
// Boolean flags are recognised via the flag set so they do not swallow the
// following positional argument.
func reorderFlags(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			if strings.Contains(a, "=") || a == "--" {
				continue
			}
			name := strings.TrimLeft(a, "-")
			if isBoolFlag(fs, name) {
				continue
			}
			if i+1 < len(args) && (len(args[i+1]) == 0 || args[i+1][0] != '-') {
				flags = append(flags, args[i+1])
				i++
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

// ---------------- commands ----------------

func runCmd(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	target := fs.String("target", "", "target: linux or windows (default: host)")
	debug := fs.Bool("debug", false, "emit debug line information and runtime stack traces")
	trace := fs.Bool("trace", false, "trace executed source lines")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc run <file.lu|folder> [-target linux|windows] [-debug] [-trace]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(fs, args))

	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	srcPath := fs.Arg(0)

	t := *target
	if t == "" {
		t = hostTarget()
	}
	// Running requires a host-compatible binary.
	if t != hostTarget() {
		fatal(fmt.Errorf("run target %q does not match host %q", t, hostTarget()))
	}

	proj, err := codegen.LoadProject(srcPath)
	if err != nil {
		fatal(err)
	}
	proj.Debug = *debug || *trace
	proj.Trace = *trace
	csrc, err := codegen.CompileProjectToC(proj)
	if err != nil {
		fatal(err)
	}
	if err := runCSource(csrc, t); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(exitCodeFromExitError(ee))
		}
		fatal(err)
	}
}

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func debugCmd(args []string) {
	fs := flag.NewFlagSet("debug", flag.ExitOnError)
	var breaks stringList
	fs.Var(&breaks, "break", "breakpoint as file:line (repeatable), e.g. -break main.lu:12")
	trace := fs.Bool("trace", false, "also print executed lines")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc debug <file.lu|folder> [-break file:line]... [-trace]")
		fmt.Fprintln(os.Stderr, "debugger commands at a breakpoint: c(continue) n(next) s(step) b(backtrace) q(quit)")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(fs, args))
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	srcPath := fs.Arg(0)
	t := hostTarget()
	proj, err := codegen.LoadProject(srcPath)
	if err != nil {
		fatal(err)
	}
	proj.Debug = true
	proj.Interactive = true
	proj.Trace = *trace
	for _, b := range breaks {
		i := strings.LastIndex(b, ":")
		if i <= 0 {
			fatal(fmt.Errorf("invalid breakpoint %q (expected file:line)", b))
		}
		file := b[:i]
		lineStr := b[i+1:]
		valid := lineStr != ""
		for k := 0; k < len(lineStr) && valid; k++ {
			if lineStr[k] < '0' || lineStr[k] > '9' {
				valid = false
			}
		}
		line, aerr := strconv.Atoi(lineStr)
		if !valid || aerr != nil || line <= 0 {
			fatal(fmt.Errorf("invalid breakpoint line in %q", b))
		}
		resolved, ok := proj.ResolveBreakpointFile(file)
		if !ok {
			fmt.Fprintf(os.Stderr, "warning: breakpoint %q does not match any loaded source file; it will never trigger\n", b)
			resolved = file
		}
		proj.Breakpoints = append(proj.Breakpoints, codegen.DebugBreakpoint{File: resolved, Line: line})
	}
	csrc, err := codegen.CompileProjectToC(proj)
	if err != nil {
		fatal(err)
	}
	if err := runCSource(csrc, t); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(exitCodeFromExitError(ee))
		}
		fatal(err)
	}
}

// sanitizeEmbedName turns a file/folder base name into a portable library
// name (letters, digits, underscore, dash).
func sanitizeEmbedName(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	name := sb.String()
	if name == "" || name == "." || name == ".." {
		name = "lu_embed"
	}
	return name
}

// EmbedLibraryName returns the shared-library file name produced by `lucc embed`.
func EmbedLibraryName(base, goos string) string {
	name := sanitizeEmbedName(base)
	switch goos {
	case "windows":
		return name + ".dll"
	case "darwin":
		return "lib" + name + ".dylib"
	default:
		return "lib" + name + ".so"
	}
}

func embedCmd(args []string) {
	fs := flag.NewFlagSet("embed", flag.ExitOnError)
	out := fs.String("o", "", "output directory for the shared library and lu_embed.h")
	debug := fs.Bool("debug", false, "emit debug line information")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc embed <file.lu|folder> [-o outdir] [-debug]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(fs, args))
	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	srcPath := fs.Arg(0)
	entry, err := codegen.ResolveEntryPath(srcPath)
	if err != nil {
		fatal(err)
	}
	proj, err := codegen.LoadProject(entry)
	if err != nil {
		fatal(err)
	}
	proj.Debug = *debug
	csrc, err := codegen.CompileProjectEmbedToC(proj)
	if err != nil {
		fatal(err)
	}
	outDir := *out
	if outDir == "" {
		outDir = derivedBaseName(srcPath, false) + "_embed"
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		fatal(err)
	}
	libName := EmbedLibraryName(derivedBaseName(srcPath, !isDirPath(srcPath)), runtime.GOOS)
	libPath := filepath.Join(outDir, libName)
	if err := compileC(csrc, libPath, true); err != nil {
		fatal(err)
	}
	headerPath := filepath.Join(outDir, "lu_embed.h")
	if err := os.WriteFile(headerPath, []byte(codegen.EmbedHeader), 0o644); err != nil {
		fatal(err)
	}
	fmt.Println("wrote", libPath)
	fmt.Println("wrote", headerPath)
}

func compileCmd(args []string) {
	fs := flag.NewFlagSet("compile", flag.ExitOnError)
	target := fs.String("target", "", "target: linux or windows (default: host)")
	out := fs.String("o", "", "output executable")
	debug := fs.Bool("debug", false, "emit debug line information")
	noCache := fs.Bool("no-cache", false, "disable the build cache (.lu-cache)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc compile <file.lu|folder> [-target linux|windows] [-o output] [-debug] [-no-cache]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(fs, args))

	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	srcPath := fs.Arg(0)

	t := *target
	if t == "" {
		t = hostTarget()
	}
	if t != hostTarget() {
		fatal(fmt.Errorf("cross-target %q is not available on host %q (use a native compiler on the target platform)", t, hostTarget()))
	}

	if *out == "" {
		if st, err := os.Stat(srcPath); err == nil && st.IsDir() {
			*out = defaultDirExeName(srcPath, t)
		} else {
			*out = defaultExeName(srcPath, t)
		}
	}

	proj, err := codegen.LoadProject(srcPath)
	if err != nil {
		fatal(err)
	}
	proj.Debug = *debug
	csrc, err := codegen.CompileProjectToC(proj)
	if err != nil {
		fatal(err)
	}
	if err := compileCCached(csrc, *out, false, t, newBuildCache(*noCache)); err != nil {
		fatal(err)
	}
	fmt.Println("wrote", *out)
}

func buildCmd(args []string) {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	out := fs.String("o", "", "output directory for module .dlls/exe in project mode, or .lubc for single files")
	debug := fs.Bool("debug", false, "emit debug line information")
	noCache := fs.Bool("no-cache", false, "disable the build cache (.lu-cache)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc build <file.lu|folder> [-o output] [-debug] [-no-cache]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(fs, args))

	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	srcPath := fs.Arg(0)

	entry, err := codegen.ResolveEntryPath(srcPath)
	if err != nil {
		fatal(err)
	}
	st, _ := os.Stat(srcPath)
	isDir := st != nil && st.IsDir()
	proj, err := codegen.LoadProject(entry)
	if err != nil {
		fatal(err)
	}
	proj.Debug = *debug

	cache := newBuildCache(*noCache)
	if len(proj.Modules) > 0 || isDir {
		outDir := *out
		if outDir == "" {
			outDir = derivedBaseName(srcPath, !isDir) + "_build"
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			fatal(err)
		}
		dllNames := codegen.ModuleDLLFileNames(proj.Modules, runtime.GOOS)
		refs := make([]codegen.ModuleDLLRef, len(proj.Modules))
		for i, mod := range proj.Modules {
			refs[i] = codegen.ModuleDLLRef{ID: mod.ID, File: dllNames[i]}
		}
		var mainC string
		if len(proj.Modules) > 0 {
			mainC, err = codegen.CompileProjectMainDLLToC(proj, refs)
		} else {
			mainC, err = codegen.CompileProjectToC(proj)
		}
		if err != nil {
			fatal(err)
		}
		exeName := filepath.Base(proj.MainFile)
		ext := filepath.Ext(exeName)
		exeName = exeName[:len(exeName)-len(ext)]
		if runtime.GOOS == "windows" {
			exeName += ".exe"
		} else {
			exeName += ".out"
		}
		exePath := filepath.Join(outDir, exeName)

		// Generate module C sources and compile all module libraries plus the
		// main executable in parallel. Outputs are collected by index so the
		// printed order and error selection stay deterministic.
		type buildResult struct {
			outPath string
			err     error
		}
		results := make([]buildResult, len(proj.Modules)+1)
		var wg sync.WaitGroup
		nworkers := runtime.NumCPU()
		if nworkers < 2 {
			nworkers = 2
		}
		if nworkers > 8 {
			nworkers = 8
		}
		sem := make(chan struct{}, nworkers)
		launch := func(slot int, outPath string, run func() error) {
			results[slot].outPath = outPath
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[slot].err = run()
			}()
		}
		for i, mod := range proj.Modules {
			i, mod := i, mod
			dllPath := filepath.Join(outDir, dllNames[i])
			launch(i, dllPath, func() error {
				csrc, err := codegen.CompileModuleToC(mod, codegen.CompileOptions{Debug: proj.Debug})
				if err != nil {
					return fmt.Errorf("module %s: %w", mod.ID, err)
				}
				if err := compileCCached(csrc, dllPath, true, hostTarget(), cache); err != nil {
					return fmt.Errorf("module %s: %w", mod.ID, err)
				}
				return nil
			})
		}
		launch(len(proj.Modules), exePath, func() error {
			return compileCCached(mainC, exePath, false, hostTarget(), cache)
		})
		wg.Wait()
		for i := range results {
			if results[i].err != nil {
				fatal(results[i].err)
			}
			fmt.Println("wrote", results[i].outPath)
		}
		return
	}

	if *out == "" {
		*out = defaultBCName(srcPath)
	}
	if *debug {
		fmt.Fprintln(os.Stderr, "warning: bytecode does not store debug info; pass -debug to `lucc runbytecode` to emit tracebacks")
	}
	var bcKey string
	// Bytecode stores source text, so run the same semantic validation used by
	// native builds now rather than deferring type errors to runbytecode. This
	// also runs on a cache hit so invalid sources never produce "success".
	if err := codegen.CheckProject(proj); err != nil {
		fatal(err)
	}
	if cache.enabled {
		if srcBytes, rerr := os.ReadFile(srcPath); rerr == nil {
			bcKey = cache.Key("bytecode", srcBytes, "target="+hostTarget())
			if cache.Get(bcKey, "bytecode", *out) {
				fmt.Println("wrote bytecode", *out)
				return
			}
		}
	}

	prog, err := compileToIR(srcPath)
	if err != nil {
		fatal(err)
	}
	if err := saveBytecode(*out, prog); err != nil {
		fatal(err)
	}
	if cache.enabled && bcKey != "" {
		_ = cache.Put(bcKey, "bytecode", *out)
	}
	fmt.Println("wrote bytecode", *out)
}

func runBytecodeCmd(args []string) {
	fs := flag.NewFlagSet("runbytecode", flag.ExitOnError)
	target := fs.String("target", "", "target: linux or windows (default: host)")
	debug := fs.Bool("debug", false, "emit debug line information and runtime stack traces")
	trace := fs.Bool("trace", false, "trace executed source lines")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc runbytecode <file.lubc> [-target linux|windows] [-debug] [-trace]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(fs, args))

	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	bcPath := fs.Arg(0)

	t := *target
	if t == "" {
		t = hostTarget()
	}
	if t != hostTarget() {
		fatal(fmt.Errorf("runbytecode target %q does not match host %q", t, hostTarget()))
	}

	prog, err := loadBytecode(bcPath)
	if err != nil {
		fatal(err)
	}

	if err := runProgram(prog, t, *debug || *trace, *trace); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(exitCodeFromExitError(ee))
		}
		fatal(err)
	}
}

// ---------------- package manager commands ----------------

func resolveProjectDir(dirArg string) (string, error) {
	if dirArg == "" {
		dirArg = "."
	}
	if st, err := os.Stat(dirArg); err == nil && st.IsDir() {
		if _, err := os.Stat(filepath.Join(dirArg, codegen.ManifestFileName)); err == nil {
			return filepath.Abs(dirArg)
		}
	}
	return codegen.FindProjectRoot(dirArg)
}

func printInstallSummary(root string, lf *codegen.LockFile) {
	fmt.Printf("installed %d package(s) into %s\n", len(lf.Packages), codegen.PackagesDir(root))
	for _, p := range lf.Packages {
		ver := p.Version
		if ver == "" {
			ver = "(no version)"
		}
		extra := ""
		if p.Commit != "" {
			c := p.Commit
			if len(c) > 12 {
				c = c[:12]
			}
			extra = " @ " + c
		}
		fmt.Printf("  %s %s%s  [%s]\n", p.Name, ver, extra, p.Source)
	}
	fmt.Println("wrote", filepath.Join(root, codegen.LockFileName))
}

func installCmd(args []string, forceUpdate bool) {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	update := fs.Bool("update", false, "re-resolve git references instead of honoring lu.lock pins")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc install|sync [project-dir] [-update]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(fs, args))
	if fs.NArg() > 1 {
		fs.Usage()
		os.Exit(2)
	}
	dirArg := ""
	if fs.NArg() == 1 {
		dirArg = fs.Arg(0)
	}
	root, err := resolveProjectDir(dirArg)
	if err != nil {
		fatal(err)
	}
	lf, err := codegen.InstallProject(root, *update || forceUpdate)
	if err != nil {
		fatal(err)
	}
	printInstallSummary(root, lf)
}

func addCmd(args []string) {
	dep := codegen.Dependency{}
	dirFlag := ""
	update := false
	name := ""
	source := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			key := strings.TrimLeft(a, "-")
			val := ""
			hasVal := false
			if eq := strings.IndexByte(key, '='); eq >= 0 {
				val = key[eq+1:]
				key = key[:eq]
				hasVal = true
			}
			need := func() string {
				if hasVal {
					return val
				}
				if i+1 >= len(args) {
					fatal(fmt.Errorf("add: flag --%s requires a value", key))
				}
				i++
				return args[i]
			}
			switch key {
			case "path":
				dep.Path = need()
			case "git":
				dep.Git = need()
			case "tag":
				dep.Tag = need()
			case "branch":
				dep.Branch = need()
			case "rev":
				dep.Rev = need()
			case "version":
				dep.Version = need()
			case "dir":
				dirFlag = need()
			case "update":
				update = true
			default:
				fatal(fmt.Errorf("add: unknown flag %q", a))
			}
			continue
		}
		if name == "" {
			name = a
		} else if source == "" {
			source = a
		} else {
			fatal(fmt.Errorf("add: unexpected extra argument %q", a))
		}
	}
	if name == "" {
		fmt.Fprintln(os.Stderr, "usage: lucc add <name> [source|path|git-url] [--path p | --git url] [--tag t|--branch b|--rev r] [--version constraint] [--dir project-dir] [-update]")
		os.Exit(2)
	}
	dep.Name = name
	if dep.Path == "" && dep.Git == "" && source != "" {
		ls := strings.ToLower(source)
		if strings.Contains(source, "://") || strings.HasPrefix(ls, "git@") || strings.HasSuffix(ls, ".git") {
			dep.Git = source
		} else {
			dep.Path = source
		}
	}
	if dep.Path == "" && dep.Git == "" {
		fatal(fmt.Errorf("add: missing dependency source (pass a path, git URL, --path or --git)"))
	}
	root, err := resolveProjectDir(dirFlag)
	if err != nil {
		fatal(err)
	}
	if dep.Path != "" {
		p := dep.Path
		if !filepath.IsAbs(p) {
			if abs, aerr := filepath.Abs(p); aerr == nil {
				p = abs
			}
		}
		// Store the path relative to the project directory when possible.
		if rel, rerr := filepath.Rel(root, p); rerr == nil {
			dep.Path = filepath.ToSlash(rel)
		} else {
			dep.Path = filepath.ToSlash(p)
		}
	}
	// Local git repository paths are stored relative to the project directory,
	// like path dependencies; remote URLs are kept verbatim.
	if dep.Git != "" && !looksLikeRemoteGit(dep.Git) {
		p := dep.Git
		if !filepath.IsAbs(p) {
			if abs, aerr := filepath.Abs(p); aerr == nil {
				p = abs
			}
		}
		if rel, rerr := filepath.Rel(root, p); rerr == nil {
			dep.Git = filepath.ToSlash(rel)
		} else {
			dep.Git = filepath.ToSlash(p)
		}
	}
	lf, err := codegen.AddDependency(root, dep, update)
	if err != nil {
		fatal(err)
	}
	printInstallSummary(root, lf)
}

func looksLikeRemoteGit(s string) bool {
	ls := strings.ToLower(s)
	if strings.Contains(ls, "://") || strings.HasPrefix(ls, "git@") || strings.HasPrefix(ls, "ssh:") {
		return true
	}
	if i := strings.IndexByte(s, ':'); i > 1 && !strings.ContainsAny(s[:i], `/\`) {
		return true
	}
	return false
}
func removeCmd(args []string) {
	fs := flag.NewFlagSet("remove", flag.ExitOnError)
	dirFlag := fs.String("dir", "", "project directory (default: search upward from cwd)")
	update := fs.Bool("update", false, "re-resolve all git references")
	_ = fs.Parse(reorderFlags(fs, args))
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: lucc remove <name> [--dir project-dir] [-update]")
		os.Exit(2)
	}
	root, err := resolveProjectDir(*dirFlag)
	if err != nil {
		fatal(err)
	}
	lf, err := codegen.RemoveDependency(root, fs.Arg(0), *update)
	if err != nil {
		fatal(err)
	}
	printInstallSummary(root, lf)
}

// ---------------- helpers ----------------

// buildNative lowers Lu to C and compiles it with the host C compiler
// (gcc/clang/zig cc) at -O2. The generated C is single-assignment and
// type-specialized, so the C optimizer produces tight native code.
func buildNative(prog *ir.Program, target, outPath string, debug, trace bool) error {
	if target == "" {
		target = hostTarget()
	}
	if target != hostTarget() {
		return fmt.Errorf("cross-target %q is not available on host %q (use a native compiler on the target platform)", target, hostTarget())
	}
	parsed, err := codegen.ParseSource(prog.Source)
	if err != nil {
		return err
	}
	csrc, err := codegen.CompileASTToC(parsed, codegen.CompileOptions{Debug: debug, Trace: trace})
	if err != nil {
		return err
	}
	return compileC(csrc, outPath, false)
}

// ccCandidate is one C compiler command: an executable plus optional leading
// arguments (from CC="ccache gcc", CC="gcc -m32", ...).
type ccCandidate struct {
	exe  string
	args []string
}

func (c ccCandidate) String() string {
	if len(c.args) == 0 {
		return c.exe
	}
	return c.exe + " " + strings.Join(c.args, " ")
}

// splitCommandLine splits a CC-style command line into arguments. Single and
// double quotes group words; backslashes escape quotes, whitespace and other
// backslashes but are otherwise kept literally so Windows paths survive.
func splitCommandLine(s string) []string {
	var out []string
	var b strings.Builder
	quote := byte(0)
	started := false
	flush := func() {
		if started {
			out = append(out, b.String())
			b.Reset()
			started = false
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			n := s[i+1]
			if n == '"' || n == '\'' || n == '\\' || n == ' ' || n == '\t' || n == '\r' || n == '\n' {
				b.WriteByte(n)
				started = true
				i++
				continue
			}
		}
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			b.WriteByte(c)
			started = true
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			started = true
		case ' ', '\t', '\r', '\n':
			flush()
		default:
			b.WriteByte(c)
			started = true
		}
	}
	flush()
	return out
}

// compileC compiles generated C to an executable or shared library using the
// host C compiler (gcc/clang/cc). Shared libraries are used for module DLLs.
func compileC(csrc, outPath string, shared bool) error {
	dir, err := os.MkdirTemp("", "lucc-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	cpath := filepath.Join(dir, "prog.c")
	if err := os.WriteFile(cpath, []byte(csrc), 0o644); err != nil {
		return err
	}
	pluginArgs, explicitPlugin := luPluginFlags()
	if shared {
		pluginArgs = nil
		explicitPlugin = false
	}
	var ccs []ccCandidate
	if cc := os.Getenv("CC"); cc != "" {
		if parts := splitCommandLine(cc); len(parts) > 0 {
			ccs = append(ccs, ccCandidate{exe: parts[0], args: parts[1:]})
		}
	}
	if len(pluginArgs) > 0 && runtime.GOOS == "windows" && os.Getenv("CC") == "" {
		// When the Lu plugin is available, make it the default by preferring a
		// plugin-capable GCC over a PATH gcc that cannot load plugins (e.g.
		// WinLibs).
		for _, g := range pluginCapableGCCs() {
			ccs = append(ccs, ccCandidate{exe: g})
		}
	}
	for _, name := range []string{"gcc", "cc", "clang"} {
		ccs = append(ccs, ccCandidate{exe: name})
	}
	var missing []string
	var runErrs []string
	for _, cand := range ccs {
		if _, err := exec.LookPath(cand.exe); err != nil {
			missing = append(missing, fmt.Sprintf("%s: %v", cand, err))
			continue
		}
		ccPluginArgs := pluginArgs
		if len(ccPluginArgs) > 0 && !explicitPlugin && runtime.GOOS == "windows" {
			if !compilerHasPluginImportLib(cand.exe, cand.args...) {
				ccPluginArgs = nil
			}
		}
		withFile := func(prefix, extra []string) []string {
			a := append([]string{}, prefix...)
			if shared {
				a = append(a, "-shared")
				if runtime.GOOS != "windows" {
					a = append(a, "-fPIC")
				}
			} else if runtime.GOOS == "windows" {
				// Give generated executables a larger stack reserve so deep
				// recursion with the stack-size guard remains usable.
				a = append(a, "-Wl,--stack,16777216")
			}
			a = append(a, extra...)
			a = append(a, cpath, "-o", outPath, "-lm")
			if runtime.GOOS != "windows" {
				a = append(a, "-ldl", "-pthread")
			}
			return a
		}
		o3 := []string{"-O3", "-march=native", "-fomit-frame-pointer", "-fwrapv", "-std=gnu11", "-fno-ident", "-s"}
		o2 := []string{"-O2", "-fwrapv", "-std=gnu11"}
		if shared {
			o3 = []string{"-O3", "-fwrapv", "-std=gnu11", "-fno-ident", "-s"}
			o2 = []string{"-O2", "-fwrapv", "-std=gnu11"}
		}
		var attempts [][]string
		if len(ccPluginArgs) > 0 {
			attempts = append(attempts, withFile(o3, ccPluginArgs))
			if explicitPlugin {
				attempts = append(attempts, withFile(o2, ccPluginArgs))
			} else {
				attempts = append(attempts, withFile(o3, nil), withFile(o2, nil))
			}
		} else {
			attempts = append(attempts, withFile(o3, nil), withFile(o2, nil))
		}
		var errs []string
		for _, args := range attempts {
			full := append(append([]string{}, cand.args...), args...)
			cmd := exec.Command(cand.exe, full...)
			cmd.Env = compilerEnv(cand.exe)
			out, err := cmd.CombinedOutput()
			if err == nil {
				return nil
			}
			errs = append(errs, fmt.Sprintf("%v\n%s", err, string(out)))
		}
		runErrs = append(runErrs, fmt.Sprintf("C compiler %s failed:\n%s", cand, strings.Join(errs, "\n")))
		continue
	}
	// A real compiler failure must not be hidden by a later candidate that is
	// simply not installed; report only the actual diagnostics. Only report
	// "no compiler found" when every candidate was absent.
	if len(runErrs) > 0 {
		return fmt.Errorf("all C compilers failed:\n%s", strings.Join(runErrs, "\n"))
	}
	if len(missing) > 0 {
		return fmt.Errorf("no C compiler found: %s", strings.Join(missing, "; "))
	}
	return fmt.Errorf("no C compiler found")
}

// runCSource compiles generated C into a temporary executable and runs it.
func runCSource(csrc, target string) error {
	f, err := os.CreateTemp("", "lucc-run-*")
	if err != nil {
		return err
	}
	path := f.Name()
	_ = f.Close()
	_ = os.Remove(path)
	if target == "windows" {
		path += ".exe"
	}
	defer os.Remove(path)
	if err := compileC(csrc, path, false); err != nil {
		return err
	}
	cmd := exec.Command(path)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// compilerEnv returns the current environment with the compiler's own
// directory prepended to PATH. This lets a compiler selected by absolute
// path (e.g. MSYS2 UCRT64 gcc) find its runtime DLLs and plugin dependencies
// even when that directory is not on the user's PATH.
func compilerEnv(cc string) []string {
	p, err := exec.LookPath(cc)
	if err != nil {
		return nil
	}
	dir := filepath.Dir(p)
	oldPath := os.Getenv("PATH")
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if len(kv) >= 5 && strings.EqualFold(kv[:5], "PATH=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "PATH="+dir+string(os.PathListSeparator)+oldPath)
	return env
}

// pluginCapableGCCs finds GCC executables on Windows that ship the plugin
// import library (MSYS2 UCRT64/MINGW64 and any plugin-capable gcc on PATH).
func pluginCapableGCCs() []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			return
		}
		if !compilerHasPluginImportLib(p) {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir != "" {
			add(filepath.Join(dir, "gcc.exe"))
		}
	}
	add(`C:\msys64\ucrt64\bin\gcc.exe`)
	add(`C:\msys64\mingw64\bin\gcc.exe`)
	add(`C:\msys64\clang64\bin\gcc.exe`)
	if root := os.Getenv("MSYS2_ROOT"); root != "" {
		add(filepath.Join(root, "ucrt64", "bin", "gcc.exe"))
		add(filepath.Join(root, "mingw64", "bin", "gcc.exe"))
	}
	return out
}

// compilerHasPluginImportLib reports whether cc's GCC plugin directory ships
// the cc1.exe import library required for Windows GCC plugins. extra holds any
// leading arguments from CC="ccache gcc".
func compilerHasPluginImportLib(cc string, extra ...string) bool {
	args := append(append([]string{}, extra...), "-print-file-name=plugin")
	out, err := exec.Command(cc, args...).Output()
	if err != nil {
		return false
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" || dir == "plugin" {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, "cc1.exe.a"))
	return err == nil && !st.IsDir()
}

// luPluginFlags returns compiler flags for the optional Lu-specific GCC
// plugin, plus whether the plugin was explicitly requested via LU_PLUGIN.
// Set LU_PLUGIN=/path/to/lu_opt.dll (or .so) to force a specific build, or
// place the plugin in plugin/ next to the lucc executable. The current
// working directory is deliberately not searched so that running lucc inside
// an untrusted directory cannot load attacker-controlled native code.
// Set LU_NO_PLUGIN=1 to disable plugin loading.
func luPluginFlags() ([]string, bool) {
	if os.Getenv("LU_NO_PLUGIN") != "" {
		return nil, false
	}
	path := os.Getenv("LU_PLUGIN")
	explicit := path != ""
	if path == "" {
		ext := "so"
		if runtime.GOOS == "windows" {
			ext = "dll"
		}
		name := "lu_opt." + ext
		if exe, err := os.Executable(); err == nil {
			c := filepath.Join(filepath.Dir(exe), "plugin", name)
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				path = c
			}
		}
	}
	if path == "" {
		return nil, false
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	flags := []string{"-DLU_PLUGIN=1", "-fplugin=" + path}
	if extra := strings.TrimSpace(os.Getenv("LU_PLUGIN_ARGS")); extra != "" {
		flags = append(flags, strings.Fields(extra)...)
	}
	return flags, explicit
}

func runProgram(prog *ir.Program, target string, debug, trace bool) error {
	f, err := os.CreateTemp("", "lucc-run-*")
	if err != nil {
		return err
	}
	path := f.Name()
	_ = f.Close()
	_ = os.Remove(path)
	if target == "windows" {
		path += ".exe"
	}
	defer os.Remove(path)
	if err := buildNative(prog, target, path, debug, trace); err != nil {
		return err
	}
	cmd := exec.Command(path)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func compileToIR(path string) (*ir.Program, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Validate the front-end eagerly so `build` reports syntax errors now.
	if _, err := codegen.ParseSource(string(src)); err != nil {
		return nil, err
	}
	return ir.FromSource(string(src)), nil
}

func loadBytecode(path string) (*ir.Program, error) {
	b, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	return ir.Decode(b)
}

func saveBytecode(path string, prog *ir.Program) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return ir.Encode(f, prog)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
