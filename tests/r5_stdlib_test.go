package tests

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func r5RootWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func r5RootRun(t *testing.T, exe, dir string, env []string, args ...string) (string, string, error) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var so, se bytes.Buffer
	cmd.Stdout = &so
	cmd.Stderr = &se
	err := cmd.Run()
	return normalizeOutput(so.String()), normalizeOutput(se.String()), err
}

// TestRound5ArgparseCLIAndSDLModule builds a native project that uses the
// argparse prelude (reading real process arguments via os.args) and embeds
// the optional lib/sdl3.lu module. It checks the module's clear error path
// when SDL3 is not installed (or its load path when SDL3 happens to exist).
func TestRound5ArgparseCLIAndSDLModule(t *testing.T) {
	lucc := buildTestCompiler(t)
	sdlSrc, err := os.ReadFile(filepath.Join("..", "lib", "sdl3.lu"))
	if err != nil {
		t.Fatalf("read lib/sdl3.lu: %v", err)
	}
	if !strings.Contains(string(sdlSrc), "SDL3 library not found") {
		t.Fatalf("lib/sdl3.lu missing clear missing-library error")
	}
	dir := t.TempDir()
	r5RootWrite(t, filepath.Join(dir, "lib", "sdl3.lu"), string(sdlSrc))
	r5RootWrite(t, filepath.Join(dir, "main.lu"), `
local p = argparse.new("demo", "demo cli")
p:flag("-v", "--verbose", "verbose output")
p:option("-o", "--out", "out.txt", "output path")
p:positional("file", "input file")
local opts = p:parse()
print("opts", opts.verbose, opts.out, opts.file)
local sdl = require("sdl3")
print("sdl", sdl.library)
`)
	outDir := filepath.Join(t.TempDir(), "out")
	out, errb, err := runCaptured(t, "", lucc, "", "build", dir, "-o", outDir)
	if err != nil {
		t.Fatalf("build failed: %v\nstdout:\n%s\nstderr:\n%s", err, out, errb)
	}
	exe := filepath.Join(outDir, "main.out")
	if runtime.GOOS == "windows" {
		exe = filepath.Join(outDir, "main.exe")
	}
	stdout, stderr, runErr := r5RootRun(t, exe, outDir, nil, "-v", "--out", "report.txt", "input.dat")
	if !strings.Contains(stdout, "opts\ttrue\treport.txt\tinput.dat") {
		t.Fatalf("argparse CLI output missing expected line:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	if runErr != nil {
		// SDL3 is optional: requiring sdl3 without the library installed must
		// fail with a clear error message and a non-zero exit code.
		if !strings.Contains(stderr, "sdl3:") ||
			!(strings.Contains(stderr, "SDL3 library not found") || strings.Contains(stderr, "required SDL3 symbol")) {
			t.Fatalf("unexpected sdl3 error path:\nstderr:\n%s", stderr)
		}
	} else if !strings.Contains(stdout, "sdl\t") {
		t.Fatalf("expected sdl3 library line on success, got:\n%s", stdout)
	}

	// require("sdl3") also resolves through LU_PATH (no local lib/ folder).
	absLib, err := filepath.Abs(filepath.Join("..", "lib"))
	if err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	r5RootWrite(t, filepath.Join(proj, "main.lu"), `local sdl = require("sdl3")
print("loaded", sdl.library)
`)
	stdout, stderr, runErr = r5RootRun(t, lucc, "", []string{"LU_PATH=" + absLib}, "run", proj)
	if runErr != nil {
		if !strings.Contains(stderr, "sdl3:") || !strings.Contains(stderr, "SDL3 library not found") {
			t.Fatalf("LU_PATH sdl3 error path unexpected:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
		}
	} else if !strings.Contains(stdout, "loaded\t") {
		t.Fatalf("expected loaded line, got:\n%s", stdout)
	}
}

// TestRound5TestPreludeCLI checks the Lu-level test framework through the CLI.
func TestRound5TestPreludeCLI(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r5RootWrite(t, filepath.Join(dir, "main.lu"), `
test.describe("cli", function()
  test.it("adds", function()
    test.expect(2 + 2).to_be(4)
  end)
  test.it("intentional failure", function()
    test.expect("a").to_be("b")
  end)
end)
local r = test.run()
print("passed", r.passed, r.failed, r.total)
test.benchmark("loop", function(i) local x = i * 2 end, 500)
`)
	out, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err != nil {
		t.Fatalf("test prelude run failed: %v\nstderr:\n%s\nstdout:\n%s", err, errb, out)
	}
	for _, want := range []string{
		"PASS cli > adds",
		"FAIL cli > intentional failure",
		`"expected \"a\" to be \"b\""`,
		"test: 1 passed, 1 failed, 2 total",
		"passed\t1.000000\t1.000000\t2.000000",
		"benchmark loop: 500 iterations in ",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

// TestRound5ArityErrorLine checks compile-time diagnostics include file:line for
// the new standard library namespaces.
func TestRound5ArityErrorLine(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r5RootWrite(t, filepath.Join(dir, "main.lu"), "print(utf8.len())\n")
	_, errb, err := runCaptured(t, "", lucc, "", "run", dir)
	if err == nil {
		t.Fatalf("expected compile error for utf8.len()")
	}
	if !strings.Contains(errb, "utf8.len expects 1 argument(s), got 0") || !strings.Contains(errb, "main.lu:1") {
		t.Fatalf("unexpected diagnostic:\n%s", errb)
	}
}

