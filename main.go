package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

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
  lucc build <file.lu> [-o output.lubc]
  lucc runbytecode <file.lubc> [-target linux|windows]

Notes:
  - Default target is the host (windows on Windows, linux otherwise).
  - Native compilation uses the host C compiler (gcc/cc/clang) as the
    optimizing backend, so the target must match the host platform.
  - Default compile outputs:
      Windows: <input-base>.exe
      Linux:   <input-base>.out
  - Default bytecode output: <input-base>.lubc
  - run/runbytecode execute via a temporary file and delete it afterwards.
`)
}

func hostTarget() string {
	if runtime.GOOS == "windows" {
		return "windows"
	}
	return "linux"
}

func defaultExeName(inputPath, target string) string {
	base := filepath.Base(inputPath)
	ext := filepath.Ext(base)
	name := base[:len(base)-len(ext)]

	if target == "windows" {
		return name + ".exe"
	}
	return name + ".out"
}

func defaultBCName(inputPath string) string {
	base := filepath.Base(inputPath)
	ext := filepath.Ext(base)
	name := base[:len(base)-len(ext)]
	return name + ".lubc"
}

// reorderFlags makes flags accepted both before and after positional
// arguments (Go's flag package stops at the first non-flag by default).
func reorderFlags(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if len(a) > 1 && a[0] == '-' {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && i+1 < len(args) && (len(args[i+1]) == 0 || args[i+1][0] != '-') {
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
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc run <file.lu> [-target linux|windows]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(args))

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

	prog, err := compileToIR(srcPath)
	if err != nil {
		fatal(err)
	}
	if err := runProgram(prog, t); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		fatal(err)
	}
}

func compileCmd(args []string) {
	fs := flag.NewFlagSet("compile", flag.ExitOnError)
	target := fs.String("target", "", "target: linux or windows (default: host)")
	out := fs.String("o", "", "output executable")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc compile <file.lu> [-target linux|windows] [-o output]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(args))

	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	srcPath := fs.Arg(0)

	t := *target
	if t == "" {
		t = hostTarget()
	}

	if *out == "" {
		*out = defaultExeName(srcPath, t)
	}

	prog, err := compileToIR(srcPath)
	if err != nil {
		fatal(err)
	}

	if err := buildNative(prog, t, *out); err != nil {
		fatal(err)
	}
	fmt.Println("wrote", *out)
}

func buildCmd(args []string) {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	out := fs.String("o", "", "output .lubc bytecode file")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc build <file.lu> [-o output.lubc]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(args))

	if fs.NArg() != 1 {
		fs.Usage()
		os.Exit(2)
	}
	srcPath := fs.Arg(0)

	if *out == "" {
		*out = defaultBCName(srcPath)
	}

	prog, err := compileToIR(srcPath)
	if err != nil {
		fatal(err)
	}
	if err := saveBytecode(*out, prog); err != nil {
		fatal(err)
	}
	fmt.Println("wrote bytecode", *out)
}

func runBytecodeCmd(args []string) {
	fs := flag.NewFlagSet("runbytecode", flag.ExitOnError)
	target := fs.String("target", "", "target: linux or windows (default: host)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lucc runbytecode <file.lubc> [-target linux|windows]")
		fs.PrintDefaults()
	}
	_ = fs.Parse(reorderFlags(args))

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

	if err := runProgram(prog, t); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		fatal(err)
	}
}

// ---------------- helpers ----------------

// buildNative lowers Lu to C and compiles it with the host C compiler
// (gcc/clang/zig cc) at -O2. The generated C is single-assignment and
// type-specialized, so the C optimizer produces tight native code.
func buildNative(prog *ir.Program, target, outPath string) error {
	if target == "" {
		target = hostTarget()
	}
	if target != hostTarget() {
		return fmt.Errorf("cross-target %q is not available on host %q (use a native compiler on the target platform)", target, hostTarget())
	}
	csrc, err := codegen.CompileToC(prog.Source)
	if err != nil {
		return err
	}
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
	var ccs []string
	if cc := os.Getenv("CC"); cc != "" {
		ccs = append(ccs, cc)
	}
	if len(pluginArgs) > 0 && runtime.GOOS == "windows" && os.Getenv("CC") == "" {
		// When the Lu plugin is available, make it the default by preferring a
		// plugin-capable GCC over a PATH gcc that cannot load plugins (e.g.
		// WinLibs) .
		ccs = append(ccs, pluginCapableGCCs()...)
	}
	ccs = append(ccs, "gcc", "cc", "clang")
	var lastErr error
	for _, cc := range ccs {
		if _, err := exec.LookPath(cc); err != nil {
			lastErr = err
			continue
		}
		ccPluginArgs := pluginArgs
		if len(ccPluginArgs) > 0 && !explicitPlugin && runtime.GOOS == "windows" {
			// MinGW builds without plugin support (e.g. WinLibs) lack the
			// cc1.exe import library and exported cc1 symbols. Skip the
			// auto-detected plugin instead of paying for a failed attempt.
			if !compilerHasPluginImportLib(cc) {
				ccPluginArgs = nil
			}
		}
		withFile := func(prefix, extra []string) []string {
			a := append([]string{}, prefix...)
			a = append(a, extra...)
			a = append(a, cpath, "-o", outPath, "-lm")
			return a
		}
		o3 := []string{"-O3", "-march=native", "-fomit-frame-pointer", "-fwrapv", "-std=gnu11", "-fno-ident", "-s"}
		o2 := []string{"-O2", "-fwrapv", "-std=gnu11"}
		var attempts [][]string
		if len(ccPluginArgs) > 0 {
			attempts = append(attempts, withFile(o3, ccPluginArgs))
			if explicitPlugin {
				// An explicitly requested plugin must not be silently skipped.
				attempts = append(attempts, withFile(o2, ccPluginArgs))
			} else {
				// Auto-detected plugin may be incompatible with the host cc1
				// (e.g. MinGW without exported cc1 symbols): fall back cleanly.
				attempts = append(attempts, withFile(o3, nil), withFile(o2, nil))
			}
		} else {
			attempts = append(attempts, withFile(o3, nil), withFile(o2, nil))
		}
		var errs []string
		for _, args := range attempts {
			cmd := exec.Command(cc, args...)
			cmd.Env = compilerEnv(cc)
			out, err := cmd.CombinedOutput()
			if err == nil {
				return nil
			}
			errs = append(errs, fmt.Sprintf("%v\n%s", err, string(out)))
		}
		return fmt.Errorf("C compiler %s failed:\n%s", cc, strings.Join(errs, "\n"))
	}
	return fmt.Errorf("no C compiler found (tried gcc, cc, clang): %v", lastErr)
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
// the cc1.exe import library required for Windows GCC plugins.
func compilerHasPluginImportLib(cc string) bool {
	out, err := exec.Command(cc, "-print-file-name=plugin").Output()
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
// place the plugin in plugin/ next to lucc or in the current directory.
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
		var candidates []string
		if exe, err := os.Executable(); err == nil {
			candidates = append(candidates, filepath.Join(filepath.Dir(exe), "plugin", name))
		}
		candidates = append(candidates, filepath.Join("plugin", name))
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				path = c
				break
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

func runProgram(prog *ir.Program, target string) error {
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
	if err := buildNative(prog, target, path); err != nil {
		return err
	}
	cmd := exec.Command(path)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// runTempBinary writes bin to a temporary executable, runs it with inherited stdio,
// then deletes it after execution.
func runTempBinary(bin []byte, target string) error {
	pattern := "lucc-*"
	if target == "windows" {
		pattern = "lucc-*.exe"
	} else {
		pattern = "lucc-*.out"
	}

	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return err
	}
	tmpPath := f.Name()

	// Ensure cleanup (Windows can't delete while process is running, so we remove after run)
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	if _, err := f.Write(bin); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}

	if target != "windows" {
		if err := os.Chmod(tmpPath, 0o755); err != nil {
			return err
		}
	}

	cmd := exec.Command(tmpPath)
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
