package tests

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lu/codegen"
)

func normalizeOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, "\n")
	return s
}

func buildTestCompiler(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	name := "lucc_test_tmp"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	cmd := exec.Command("go", "build", "-o", exe, "..")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build lucc: %v\n%s", err, string(out))
	}
	return exe
}

func runCaptured(t *testing.T, dir, exe string, stdin string, args ...string) (string, string, error) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	return normalizeOutput(out.String()), normalizeOutput(errb.String()), err
}

func frontendNormalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(s)
}

// testCompileC compiles a generated C translation unit for tests that do not
// exercise the compiler-driver fallback logic. It uses the first available
// host C compiler and the same core flags as lucc's fallback path.
func testCompileC(t *testing.T, csrc, outPath string) error {
	t.Helper()
	dir := t.TempDir()
	cpath := filepath.Join(dir, "prog.c")
	if err := os.WriteFile(cpath, []byte(csrc), 0o644); err != nil {
		return err
	}
	var last error
	for _, cc := range []string{"gcc", "cc", "clang"} {
		if _, err := exec.LookPath(cc); err != nil {
			last = err
			continue
		}
		args := []string{"-O2", "-fwrapv", "-std=gnu11"}
		if runtime.GOOS == "windows" {
			args = append(args, "-Wl,--stack,16777216")
		}
		args = append(args, cpath, "-o", outPath, "-lm")
		if runtime.GOOS != "windows" {
			args = append(args, "-ldl", "-pthread")
		}
		cmd := exec.Command(cc, args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			last = &testCompileError{cc: cc, out: string(out), err: err}
			continue
		}
		return nil
	}
	if last == nil {
		last = os.ErrNotExist
	}
	return last
}

type testCompileError struct {
	cc  string
	out string
	err error
}

func (e *testCompileError) Error() string {
	return e.cc + ": " + e.err.Error() + "\n" + e.out
}

func compileLuSource(t *testing.T, src string) (string, error) {
	t.Helper()
	csrc, err := codegen.CompileToC(src)
	if err != nil {
		return "", err
	}
	dir := t.TempDir()
	name := "prog"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	out := filepath.Join(dir, name)
	if err := testCompileC(t, csrc, out); err != nil {
		return "", err
	}
	cmd := exec.Command(out)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), &testCompileError{cc: out, out: stderr.String(), err: err}
	}
	return stdout.String(), nil
}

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

func runLuExpect(t *testing.T, src, want string) {
	t.Helper()
	got, err := compileLuSource(t, src)
	if err != nil {
		t.Fatalf("source failed:\n%s\nerr: %v", src, err)
	}
	if frontendNormalize(got) != want {
		t.Fatalf("source:\n%s\nwant output %q, got %q", src, want, frontendNormalize(got))
	}
}
