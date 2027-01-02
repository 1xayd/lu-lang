package tests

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

func writeFileT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runGitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester", "GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=tester", "GIT_COMMITTER_EMAIL=tester@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func sharedExtForTest() string {
	switch runtime.GOOS {
	case "windows":
		return ".dll"
	case "darwin":
		return ".dylib"
	default:
		return ".so"
	}
}

func TestDeferUncaughtErrorRunsCleanup(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	writeFileT(t, filepath.Join(dir, "main.lu"), `defer print("cleanup-main")
local function inner()
    defer print("cleanup-inner")
    error("kaput")
end
inner()
print("unreachable")
`)
	stdout, stderr, err := runCaptured(t, dir, lucc, "", "run", "main.lu")
	if err == nil {
		t.Fatalf("expected uncaught error to fail the process")
	}
	if strings.TrimSpace(stdout) != "cleanup-inner\ncleanup-main" {
		t.Fatalf("unexpected cleanup output: %q", stdout)
	}
	if !strings.Contains(stderr, "runtime error: kaput") {
		t.Fatalf("expected runtime error message, got stderr: %q", stderr)
	}
	if strings.Contains(stdout, "unreachable") {
		t.Fatalf("statement after erroring call should not run")
	}
}

func TestFFICallbackIntegration(t *testing.T) {
	cc := findTestCC(t)
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	libName := "lu_cb_helper" + sharedExtForTest()
	helper := `#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#ifdef _WIN32
#define EXP __declspec(dllexport)
#else
#define EXP __attribute__((visibility("default")))
#endif
typedef int64_t (*cb_ii)(int64_t, int64_t);
typedef double (*cb_di)(double, int64_t);
typedef const char* (*cb_s)(int64_t);
typedef int (*cmp_fn)(const void*, const void*);
EXP int64_t cb_call_ii(cb_ii f, int64_t a, int64_t b) { return f(a, b); }
EXP double cb_call_di(cb_di f, double x, int64_t n) { return f(x, n); }
EXP const char* cb_call_s(cb_s f, int64_t x) { return f(x); }
EXP int64_t cb_call_void(int64_t (*f)(int64_t), int64_t x) { f(x); return 77; }
EXP void cb_qsort(int64_t* arr, int n, cmp_fn cmp) { qsort(arr, (size_t)n, sizeof(int64_t), cmp); }
`
	writeFileT(t, filepath.Join(dir, "helper.c"), helper)
	cmd := exec.Command(cc, "-shared", "-O2", "helper.c", "-o", libName)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile helper: %v\n%s", err, out)
	}
	writeFileT(t, filepath.Join(dir, "cb.lu"), `local lib = ffi.load("`+libName+`")
local function sym(n) return ffi.sym(lib, n) end

-- integer callback, both argument orders for ffi.callback
local add = ffi.callback(function(a, b) return a + b end, "iii")
print("add", ffi.call(sym("cb_call_ii"), "ipii", add, 20, 22))
local sub = ffi.callback("iii", function(a, b) return a - b end)
print("sub", ffi.call(sym("cb_call_ii"), "ipii", sub, 50, 8))

-- multiple callbacks with the same signature
local m1 = ffi.callback(function(a, b) return a * b end, "iii")
local m2 = ffi.callback(function(a, b) return a * 100 + b end, "iii")
print("multi", ffi.call(sym("cb_call_ii"), "ipii", m1, 6, 7), ffi.call(sym("cb_call_ii"), "ipii", m2, 6, 7))

-- double argument / double return
local scale = ffi.callback("ddi", function(x, n) return x * n end)
print("scale", ffi.call(sym("cb_call_di"), "dpdi", scale, 2.5, 4))

-- string return (const char* from a captured Lu string)
local greet = ffi.callback("si", function(x) return "cb-string" end)
print("str", ffi.call(sym("cb_call_s"), "ssi", greet, 1))

-- void callback
local seen = 0
local voidcb = ffi.callback(function(x)
    seen = x
end, "vi")
print("void", ffi.call(sym("cb_call_void"), "ipi", voidcb, 9), seen)

-- errors are caught at the C boundary: zero return, printed, no unwind
local bad = ffi.callback(function(a, b) error("cb boom") end, "iii")
print("bad", ffi.call(sym("cb_call_ii"), "ipii", bad, 1, 2))
print("after-bad")

-- GC must keep callback closures and their captures alive
local captured = { tag = "captured-ok" }
local gcCb = ffi.callback(function(a, b)
    gc.collect()
    return a + b + #captured.tag
end, "iii")
gc.collect()
gc.collect()
print("gc", ffi.call(sym("cb_call_ii"), "ipii", gcCb, 1, 2))

-- qsort comparator
local buf = ffi.alloc(8 * 5)
local init = {9, 3, 7, 1, 5}
for i = 0, 4 do ffi.write_i64(buf, init[i + 1], i * 8) end
local cmp = ffi.callback("ipp", function(a, b)
    local x = ffi.read_i64(a)
    local y = ffi.read_i64(b)
    if x < y then return -1 end
    if x > y then return 1 end
    return 0
end)
ffi.call(sym("cb_qsort"), "vpii", buf, 5, cmp)
local out = {}
for i = 0, 4 do out[i + 1] = ffi.read_i64(buf, i * 8) end
print("sorted", table.concat(out, ","))

-- free_callback releases the slot and rejects the stale pointer
print("free", ffi.free_callback(cmp), ffi.free_callback(bad), ffi.free_callback(gcCb))
`)
	stdout, stderr, err := runCaptured(t, dir, lucc, "", "run", "cb.lu")
	if err != nil {
		t.Fatalf("callback script failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	want := strings.Join([]string{
		"add\t42.000000",
		"sub\t42.000000",
		"multi\t42.000000\t607.000000",
		"scale\t10.000000",
		"str\tcb-string",
		"void\t77.000000\t9.000000",
		"bad\t0.000000",
		"after-bad",
		"gc\t14.000000",
		"sorted\t1.000000,3.000000,5.000000,7.000000,9.000000",
		"free\ttrue\ttrue\ttrue",
	}, "\n")
	if strings.TrimSpace(stdout) != want {
		t.Fatalf("callback stdout mismatch\nwant:\n%s\n\ngot:\n%s", want, stdout)
	}
	if !strings.Contains(stderr, "runtime error in ffi callback: cb boom") {
		t.Fatalf("expected clean callback error on stderr, got: %q", stderr)
	}
}

func TestDeferFileCleanup(t *testing.T) {
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	writeFileT(t, filepath.Join(dir, "main.lu"), `local path = "resource.txt"
local function writeResource()
    local f = assert(io.open(path, "w"))
    defer io.close(f)
    io.write(f, "closed-by-defer")
    print("writing")
end
writeResource()
print("read", io.readfile(path))

-- A resource is also closed when the function exits via an error unwind.
local function failingWriter()
    local f = assert(io.open("err.txt", "w"))
    defer io.close(f)
    io.write(f, "unwound")
    error("fail-after-write")
end
local ok, err = pcall(failingWriter)
print("caught", ok, err)
print("read2", io.readfile("err.txt"))
`)
	stdout, stderr, err := runCaptured(t, dir, lucc, "", "run", "main.lu")
	if err != nil {
		t.Fatalf("defer file cleanup script failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	want := "writing\nread\tclosed-by-defer\ncaught\tfalse\tfail-after-write\nread2\tunwound"
	if strings.TrimSpace(stdout) != want {
		t.Fatalf("defer file cleanup output mismatch\nwant:\n%s\n\ngot:\n%s", want, stdout)
	}
}

const embedTestLu = `local counter = 0
defer print("top-defer-ran")
function add(a, b)
    counter = counter + 1
    return a + b, counter
end
function greet(name)
    return "hello " .. name, #name
end
function boom()
    error("exploded")
end
function call_native(x)
    return ffi.call_i(native.twice, x)
end
function mix(a, b, c, s, p)
    return a == nil, b, c * 2, s .. "!", p ~= nil, type(p)
end
function ping()
    print("ping from embedded Lu")
end
`

const embedTestHost = `#include "lu_embed.h"
#include <stdio.h>
#include <string.h>
static int64_t twice(int64_t x) { return x * 2; }
static LuValue mkint(int64_t v) { LuValue x; memset(&x, 0, sizeof x); x.tag = LU_INT; x.u.i = v; return x; }
int main(void) {
  LuState* st = lu_state_new();
  if (!st) { printf("no state\n"); return 1; }
  if (lu_run(st) != 0) { printf("run failed: %s\n", lu_last_error(st)); return 1; }
  if (lu_run(st) != 0) { printf("second run failed\n"); return 1; }
  LuValue a[2]; a[0] = mkint(20); a[1] = mkint(22);
  LuValue rets[8]; char err[256];
  int n = lu_call(st, "add", 2, a, rets, 8, err, sizeof err);
  printf("add %d %lld %lld\n", n, (long long)rets[0].u.i, (long long)rets[1].u.i);
  LuValue s; memset(&s, 0, sizeof s); s.tag = LU_STRING; s.u.s = "Lu";
  n = lu_call(st, "greet", 1, &s, rets, 8, err, sizeof err);
  printf("greet %d %s %lld\n", n, rets[0].u.s, (long long)rets[1].u.i);
  n = lu_call(st, "boom", 0, NULL, rets, 8, err, sizeof err);
  printf("boom %d %s\n", n, err);
  printf("native %d\n", lu_register_native(st, "twice", (LuNativeFn)twice));
  LuValue x = mkint(21);
  n = lu_call(st, "call_native", 1, &x, rets, 8, err, sizeof err);
  printf("nativeres %d %lld\n", n, (long long)rets[0].u.i);
  n = lu_call(st, "missing", 0, NULL, rets, 8, err, sizeof err);
  printf("missing %d %d\n", n, strstr(err, "not found") != NULL);
  n = lu_call(st, "ping", 0, NULL, rets, 8, err, sizeof err);
  printf("ping %d\n", n);
  LuValue mix[5]; memset(mix, 0, sizeof mix);
  mix[0].tag = LU_NIL;
  mix[1].tag = LU_BOOL; mix[1].u.b = 1;
  mix[2].tag = LU_FLOAT; mix[2].u.f = 2.5;
  mix[3].tag = LU_STRING; mix[3].u.s = "arg";
  mix[4].tag = LU_POINTER; mix[4].u.p = (void*)&twice;
  n = lu_call(st, "mix", 5, mix, rets, 8, err, sizeof err);
  printf("mix %d %d %d %.1f %s %d %s\n", n, rets[0].tag == LU_BOOL && rets[0].u.b != 0,
         rets[1].u.i != 0, rets[2].u.f, rets[3].u.s, rets[4].u.b != 0, rets[5].u.s);
  lu_state_free(st);
  return 0;
}
`

const embedBadLu = `defer print("boot-defer")
error("boot-fail")
`

const embedBadHost = `#include "lu_embed.h"
#include <stdio.h>
#include <string.h>
int main(void) {
  LuState* st = lu_state_new();
  int rc = lu_run(st);
  printf("rc %d haserr %d\n", rc, strstr(lu_last_error(st), "boot-fail") != NULL);
  lu_state_free(st);
  return 0;
}
`

func TestEmbedAPIIntegration(t *testing.T) {
	cc := findTestCC(t)
	lucc := buildTestCompiler(t)
	dir := t.TempDir()
	outDir := filepath.Join(dir, "embed_out")
	writeFileT(t, filepath.Join(dir, "embedded.lu"), embedTestLu)
	if stdout, stderr, err := runCaptured(t, dir, lucc, "", "embed", "embedded.lu", "-o", outDir); err != nil {
		t.Fatalf("lucc embed failed: %v\n%s\n%s", err, stdout, stderr)
	}
	libName := EmbedLibraryName("embedded", runtime.GOOS)
	libPath := filepath.Join(outDir, libName)
	if _, err := os.Stat(libPath); err != nil {
		t.Fatalf("embed library not produced at %s: %v", libPath, err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "lu_embed.h")); err != nil {
		t.Fatalf("embed header not produced: %v", err)
	}
	hostSrc := filepath.Join(outDir, "host.c")
	writeFileT(t, hostSrc, embedTestHost)
	hostExe := filepath.Join(outDir, "host")
	if runtime.GOOS == "windows" {
		hostExe += ".exe"
	}
	args := []string{"-O2", "host.c", libName, "-o", "host"}
	if runtime.GOOS != "windows" {
		// Link against the shared object in the output directory and bake in
		// an rpath so the host can run without extra env vars.
		args = []string{"-O2", "host.c", libPath, "-Wl,-rpath," + outDir, "-o", "host"}
	}
	cmd := exec.Command(cc, args...)
	cmd.Dir = outDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile host: %v\n%s", err, out)
	}
	stdout, stderr, err := runCaptured(t, outDir, hostExe, "")
	if err != nil {
		t.Fatalf("host failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	want := strings.Join([]string{
		"top-defer-ran",
		"add 2 42 1",
		"greet 2 hello Lu 2",
		"boom -1 exploded",
		"native 0",
		"nativeres 1 42",
		"missing -1 1",
		"ping from embedded Lu",
		"ping 0",
		"mix 6 1 1 5.0 arg! 1 pointer",
	}, "\n")
	if strings.TrimSpace(stdout) != want {
		t.Fatalf("embed host stdout mismatch\nwant:\n%s\n\ngot:\n%s", want, stdout)
	}

	// A top-level error returns 1 from lu_run, stores the message, and still
	// runs pending top-level defers.
	badDir := filepath.Join(dir, "bad_out")
	writeFileT(t, filepath.Join(dir, "bad.lu"), embedBadLu)
	if _, _, err := runCaptured(t, dir, lucc, "", "embed", "bad.lu", "-o", badDir); err != nil {
		t.Fatalf("lucc embed bad.lu failed: %v", err)
	}
	writeFileT(t, filepath.Join(badDir, "badhost.c"), embedBadHost)
	badLib := EmbedLibraryName("bad", runtime.GOOS)
	badArgs := []string{"-O2", "badhost.c", badLib, "-o", "badhost"}
	if runtime.GOOS != "windows" {
		badArgs = []string{"-O2", "badhost.c", filepath.Join(badDir, badLib), "-Wl,-rpath," + badDir, "-o", "badhost"}
	}
	bcmd := exec.Command(cc, badArgs...)
	bcmd.Dir = badDir
	if out, err := bcmd.CombinedOutput(); err != nil {
		t.Fatalf("compile bad host: %v\n%s", err, out)
	}
	badHost := filepath.Join(badDir, "badhost")
	if runtime.GOOS == "windows" {
		badHost += ".exe"
	}
	bout, berr, err := runCaptured(t, badDir, badHost, "")
	if err != nil {
		t.Fatalf("bad host failed: %v\nstdout:\n%s\nstderr:\n%s", err, bout, berr)
	}
	if strings.TrimSpace(bout) != "boot-defer\nrc 1 haserr 1" {
		t.Fatalf("bad embed host output mismatch: %q", bout)
	}
}

func TestPackageManagerCLIEndToEnd(t *testing.T) {
	lucc := buildTestCompiler(t)
	base := t.TempDir()
	liba := filepath.Join(base, "liba")
	writeFileT(t, filepath.Join(liba, "lu.project"), "name = \"liba\"\nversion = \"1.2.3\"\n")
	writeFileT(t, filepath.Join(liba, "init.lu"), "local M = {}\nfunction M.greet(n) return \"hi \" .. n end\nreturn M\n")
	extraLib := filepath.Join(base, "extra")
	writeFileT(t, filepath.Join(extraLib, "lu.project"), "name = \"extra\"\nversion = \"0.3.0\"\n")
	writeFileT(t, filepath.Join(extraLib, "init.lu"), "return { n = 5 }\n")
	app := filepath.Join(base, "app")
	useGit := false
	if _, err := exec.LookPath("git"); err == nil {
		gitlib := filepath.Join(base, "gitlib")
		writeFileT(t, filepath.Join(gitlib, "lu.project"), "name = \"gitlib\"\nversion = \"0.1.5\"\n")
		writeFileT(t, filepath.Join(gitlib, "init.lu"), "return { val = 42 }\n")
		runGitT(t, gitlib, "init", "-q")
		runGitT(t, gitlib, "add", "-A")
		runGitT(t, gitlib, "commit", "-q", "-m", "initial")
		runGitT(t, gitlib, "tag", "v0.1.0")
		useGit = true
	}
	manifest := "name = \"app\"\nversion = \"0.1.0\"\n\n[dependencies]\nliba = { path = \"../liba\", version = \"^1.0.0\" }\n"
	mainLu := "local a = require(\"liba\")\nprint(a.greet(\"cli\"))\n"
	if useGit {
		manifest += "gitlib = { git = \"../gitlib\", tag = \"v0.1.0\", version = \"~0.1.0\" }\n"
		mainLu = "local a = require(\"liba\")\nlocal g = require(\"gitlib\")\nprint(a.greet(\"cli\"), g.val)\n"
	}
	writeFileT(t, filepath.Join(app, "lu.project"), manifest)
	writeFileT(t, filepath.Join(app, "main.lu"), mainLu)

	if stdout, stderr, err := runCaptured(t, base, lucc, "", "install", "app"); err != nil {
		t.Fatalf("lucc install failed: %v\n%s\n%s", err, stdout, stderr)
	}
	lock1, err := os.ReadFile(filepath.Join(app, "lu.lock"))
	if err != nil {
		t.Fatalf("lu.lock missing after install: %v", err)
	}
	// Second install is deterministic.
	if stdout, stderr, err := runCaptured(t, base, lucc, "", "sync", "app"); err != nil {
		t.Fatalf("lucc sync failed: %v\n%s\n%s", err, stdout, stderr)
	}
	lock2, _ := os.ReadFile(filepath.Join(app, "lu.lock"))
	if string(lock1) != string(lock2) {
		t.Fatalf("lu.lock is not deterministic across installs")
	}
	stdout, stderr, err := runCaptured(t, base, lucc, "", "run", "app")
	if err != nil {
		t.Fatalf("lucc run app failed: %v\n%s\n%s", err, stdout, stderr)
	}
	wantRun := "hi cli"
	if useGit {
		wantRun += "\t42.000000"
	}
	if strings.TrimSpace(stdout) != wantRun {
		t.Fatalf("run app output = %q, want %q", stdout, wantRun)
	}

	// lucc add adds a path dependency and makes require("extra") work.
	if stdout, stderr, err := runCaptured(t, base, lucc, "", "add", "extra", "extra", "--dir", "app", "--version", "^0.3.0"); err != nil {
		t.Fatalf("lucc add failed: %v\n%s\n%s", err, stdout, stderr)
	}
	writeFileT(t, filepath.Join(app, "main.lu"), "local a = require(\"liba\")\nlocal e = require(\"extra\")\nprint(a.greet(\"add\"), e.n)\n")
	stdout, stderr, err = runCaptured(t, base, lucc, "", "run", "app")
	if err != nil {
		t.Fatalf("lucc run after add failed: %v\n%s\n%s", err, stdout, stderr)
	}
	if strings.TrimSpace(stdout) != "hi add\t5.000000" {
		t.Fatalf("run after add output = %q", stdout)
	}
	man, _ := os.ReadFile(filepath.Join(app, "lu.project"))
	if !strings.Contains(string(man), "extra") {
		t.Fatalf("lu.project missing added dependency:\n%s", man)
	}

	// lucc remove removes it from the manifest and lock.
	if stdout, stderr, err := runCaptured(t, base, lucc, "", "remove", "extra", "--dir", "app"); err != nil {
		t.Fatalf("lucc remove failed: %v\n%s\n%s", err, stdout, stderr)
	}
	man, _ = os.ReadFile(filepath.Join(app, "lu.project"))
	if strings.Contains(string(man), "extra") {
		t.Fatalf("lu.project still mentions removed dependency:\n%s", man)
	}
	lockAfter, _ := os.ReadFile(filepath.Join(app, "lu.lock"))
	if strings.Contains(string(lockAfter), "name = \"extra\"") {
		t.Fatalf("lu.lock still contains removed dependency:\n%s", lockAfter)
	}
	if _, err := os.Stat(filepath.Join(app, ".lu", "packages", "extra")); !os.IsNotExist(err) {
		t.Errorf("removed package directory still present (err=%v)", err)
	}
}

