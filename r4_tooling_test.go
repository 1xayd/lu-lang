package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func findTestCC(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"gcc", "cc", "clang"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	t.Skip("no C compiler (gcc/cc/clang) found on PATH")
	return ""
}

func r4ToolWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// N69: cache entries are wrapped with magic/version/kind/SHA-256 and a
// corrupted entry is a miss for both native and bytecode artifacts.
func TestR4BuildCacheCorruptionUnit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LU_CACHE_DIR", filepath.Join(dir, "cache"))
	c := newBuildCache(false)
	for _, kind := range []string{"native", "bytecode"} {
		src := filepath.Join(dir, kind+"-artifact.bin")
		payload := []byte("valid-" + kind + "-payload")
		r4ToolWrite(t, src, string(payload))
		key := c.Key(kind, []byte("source"), "target=test")
		if err := c.Put(key, kind, src); err != nil {
			t.Fatalf("%s Put: %v", kind, err)
		}
		out := filepath.Join(dir, kind+"-out.bin")
		if !c.Get(key, kind, out) {
			t.Fatalf("%s: valid entry should hit", kind)
		}
		got, err := os.ReadFile(out)
		if err != nil || string(got) != string(payload) {
			t.Fatalf("%s: cached payload mismatch: %q %v", kind, got, err)
		}
		// Wrong kind must not decode even with a valid digest.
		if c.Get(key, "wrong-kind", filepath.Join(dir, kind+"-bad-kind.bin")) {
			t.Fatalf("%s: entry accepted under the wrong kind", kind)
		}
		// Corrupt the on-disk entry; Get must reject it, not copy it.
		entry := c.entryPath(key)
		if err := os.WriteFile(entry, []byte("CORRUPTED"), 0o644); err != nil {
			t.Fatal(err)
		}
		badOut := filepath.Join(dir, kind+"-corrupt-out.bin")
		if c.Get(key, kind, badOut) {
			t.Fatalf("%s: corrupted entry should be a miss", kind)
		}
		if _, err := os.Stat(badOut); !os.IsNotExist(err) {
			t.Fatalf("%s: corrupted entry produced an output (err=%v)", kind, err)
		}
		// Payload tampering with a still-valid header is also rejected.
		r4ToolWrite(t, src, string(payload))
		if err := c.Put(key, kind, src); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(entry)
		raw[len(raw)-1] ^= 0xFF
		if err := os.WriteFile(entry, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		if c.Get(key, kind, filepath.Join(dir, kind+"-tamper-out.bin")) {
			t.Fatalf("%s: tampered payload should be a miss", kind)
		}
	}
}

func r4ToolCompileHost(t *testing.T, dir, hostSrc, libName string) string {
	t.Helper()
	cc := findTestCC(t)
	src := filepath.Join(dir, "host.c")
	r4ToolWrite(t, src, hostSrc)
	exe := filepath.Join(dir, "host")
	args := []string{"-O2", "host.c", libName, "-o", "host"}
	if runtime.GOOS != "windows" {
		args = []string{"-O2", "host.c", filepath.Join(dir, libName), "-Wl,-rpath," + dir, "-o", "host"}
	}
	cmd := exec.Command(cc, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile embed host: %v\n%s", err, out)
	}
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	return exe
}

// N69 (CLI): a corrupted on-disk cache entry must be rebuilt rather than
// copied into the requested executable or .lubc output.
func TestR4BuildCacheCorruptionCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping CLI cache corruption test in short mode")
	}
	findTestCC(t)
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	r4ToolWrite(t, filepath.Join(dir, "main.lu"), "print(\"cache\", 6 * 7)\n")
	cacheDir := filepath.Join(dir, ".lu-cache")
	t.Setenv("LU_CACHE_DIR", cacheDir)
	exe := "app.exe"
	if runtime.GOOS != "windows" {
		exe = "app"
	}
	if stdout, stderr, err := runCaptured(t, dir, lucc, "", "compile", "main.lu", "-o", exe); err != nil {
		t.Fatalf("first compile: %v\n%s\n%s", err, stdout, stderr)
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("cache entries missing: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".bin") {
			r4ToolWrite(t, filepath.Join(cacheDir, e.Name()), "CORRUPTED")
		}
	}
	if stdout, stderr, err := runCaptured(t, dir, lucc, "", "compile", "main.lu", "-o", "app2.exe"); err != nil {
		t.Fatalf("compile after corruption: %v\n%s\n%s", err, stdout, stderr)
	}
	out, errOut, err := runCaptured(t, dir, filepath.Join(dir, "app2.exe"), "")
	if err != nil || out != "cache\t42.000000" {
		t.Fatalf("rebuilt executable output %q err %v stderr=%s", out, err, errOut)
	}

	r4ToolWrite(t, filepath.Join(dir, "main.lu"), "print(\"bc\", 7)\n")
	if stdout, stderr, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", "app.lubc"); err != nil {
		t.Fatalf("first bytecode build: %v\n%s\n%s", err, stdout, stderr)
	}
	if entries, err := os.ReadDir(cacheDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".bin") {
				r4ToolWrite(t, filepath.Join(cacheDir, e.Name()), "CORRUPTED")
			}
		}
	}
	if stdout, stderr, err := runCaptured(t, dir, lucc, "", "build", "main.lu", "-o", "app2.lubc"); err != nil {
		t.Fatalf("bytecode build after corruption: %v\n%s\n%s", err, stdout, stderr)
	}
	out, errOut, err = runCaptured(t, dir, lucc, "", "runbytecode", "app2.lubc")
	if err != nil || out != "bc\t7.000000" {
		t.Fatalf("rebuilt bytecode output %q err %v stderr=%s", out, err, errOut)
	}
}

// N65/N70/N76/N77: caught embed errors restore call depth, bool arguments use
// u.b, every lu_call failure updates lu_last_error, and a failed top-level
// chunk is visible to fresh states.
func TestR4EmbedStateIsolationAndErrors(t *testing.T) {
	findTestCC(t)
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	outDir := filepath.Join(dir, "embed_out")
	r4ToolWrite(t, filepath.Join(dir, "lib.lu"), `function add(a, b) return a + b end
function deep2(n)
  if n <= 0 then error("bottom") end
  return deep2(n - 1) + 1
end
function boolret(x) return x end
function boom() error("exploded") end
`)
	if stdout, stderr, err := runCaptured(t, dir, lucc, "", "embed", "lib.lu", "-o", outDir); err != nil {
		t.Fatalf("lucc embed: %v\n%s\n%s", err, stdout, stderr)
	}
	host := `#include "lu_embed.h"
#include <stdio.h>
#include <string.h>
static LuValue mkint(int64_t v) { LuValue x; memset(&x, 0, sizeof x); x.tag = LU_INT; x.u.i = v; return x; }
int main(void) {
  LuState* st = lu_state_new();
  if (lu_run(st) != 0) { printf("run fail %s\n", lu_last_error(st)); return 1; }
  LuValue rets[4]; char err[256];
  LuValue b; memset(&b, 0xFF, sizeof b); b.tag = LU_BOOL; b.u.b = 0;
  int n = lu_call(st, "boolret", 1, &b, rets, 4, err, sizeof err);
  printf("bool n=%d tag=%d b=%d\n", n, rets[0].tag, rets[0].u.b != 0);
  n = lu_call(st, "boom", 0, NULL, rets, 4, err, sizeof err);
  printf("boom n=%d err=%s\n", n, err);
  n = lu_call(st, "nosuch", 0, NULL, rets, 4, err, sizeof err);
  printf("missing n=%d last=%s\n", n, lu_last_error(st));
  LuValue d = mkint(200); int fails = 0;
  for (int i = 0; i < 6000; i++) {
    if (lu_call(st, "deep2", 1, &d, rets, 4, err, sizeof err) != 0) fails++;
  }
  printf("deep fails=%d last=%s\n", fails, lu_last_error(st));
  LuValue z = mkint(0); LuValue args[2]; args[0] = z; args[1] = z;
  n = lu_call(st, "add", 2, args, rets, 4, err, sizeof err);
  printf("add n=%d v=%lld err=%s\n", n, (long long)rets[0].u.i, err);
  lu_state_free(st);
  return 0;
}
`
	hostExe := r4ToolCompileHost(t, outDir, host, EmbedLibraryName("lib", runtime.GOOS))
	stdout, stderr, err := runCaptured(t, outDir, hostExe, "")
	if err != nil {
		t.Fatalf("embed host failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	want := strings.Join([]string{
		"bool n=1 tag=3 b=0",
		"boom n=-1 err=exploded",
		"missing n=-1 last=lu_call: function 'nosuch' not found",
		"deep fails=6000 last=bottom",
		"add n=1 v=0 err=",
	}, "\n")
	if strings.TrimSpace(stdout) != want {
		t.Fatalf("embed host output mismatch\nwant:\n%s\n\ngot:\n%s", want, stdout)
	}

	// A failed top-level chunk must also fail states created afterwards.
	badDir := filepath.Join(dir, "bad_out")
	r4ToolWrite(t, filepath.Join(dir, "bad.lu"), `print("before")
function f() return 7 end
error("topfail")
`)
	if stdout, stderr, err := runCaptured(t, dir, lucc, "", "embed", "bad.lu", "-o", badDir); err != nil {
		t.Fatalf("lucc embed bad: %v\n%s\n%s", err, stdout, stderr)
	}
	badHost := `#include "lu_embed.h"
#include <stdio.h>
int main(void) {
  LuState* s1 = lu_state_new(); int r1 = lu_run(s1);
  printf("st1 run=%d last=%s\n", r1, lu_last_error(s1));
  LuState* s2 = lu_state_new(); int r2 = lu_run(s2);
  LuValue rets[2]; char err[128];
  int n = lu_call(s2, "f", 0, NULL, rets, 2, err, sizeof err);
  printf("st2 run=%d last=%s call=%d\n", r2, lu_last_error(s2), n);
  lu_state_free(s1); lu_state_free(s2);
  return 0;
}
`
	badExe := r4ToolCompileHost(t, badDir, badHost, EmbedLibraryName("bad", runtime.GOOS))
	bout, berr, err := runCaptured(t, badDir, badExe, "")
	if err != nil {
		t.Fatalf("bad embed host failed: %v\nstdout:\n%s\nstderr:\n%s", err, bout, berr)
	}
	if strings.TrimSpace(bout) != "before\nst1 run=1 last=topfail\nst2 run=1 last=topfail call=-1" {
		t.Fatalf("bad embed host output mismatch: %q", bout)
	}
}

// N84: a directory input keeps its full name (dots become underscores only in
// the library file name, so my.mod -> my_mod.dll, not my.dll).
func TestR4EmbedDirectoryNamePreservesDots(t *testing.T) {
	findTestCC(t)
	lucc := buildTestCompiler(t)
	base := t.TempDir()
	src := filepath.Join(base, "my.mod")
	r4ToolWrite(t, filepath.Join(src, "main.lu"), "function f() return 1 end\n")
	stdout, stderr, err := runCaptured(t, base, lucc, "", "embed", "my.mod")
	if err != nil {
		t.Fatalf("lucc embed my.mod: %v\n%s\n%s", err, stdout, stderr)
	}
	outDir := filepath.Join(base, "my.mod_embed")
	if _, err := os.Stat(filepath.Join(outDir, EmbedLibraryName("my_mod", runtime.GOOS))); err != nil {
		t.Fatalf("expected the folder name to be preserved as my_mod: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, EmbedLibraryName("my", runtime.GOOS))); !os.IsNotExist(err) {
		t.Fatalf("library was truncated to the stem name manually (err=%v)", err)
	}
}
